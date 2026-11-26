import { useEffect, useState } from "react";
import { Link } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type AuditEvent, type Instance, type Job } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { clock, duration, hhmm, statusLabel, statusTone } from "../format";
import { Icon } from "../components/Icon";

function useNow(intervalMs: number) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), intervalMs);
    return () => clearInterval(t);
  }, [intervalMs]);
  return now;
}

export function Overview() {
  const { me } = useAuth();
  const now = useNow(1000);
  const instances = useQuery({ queryKey: ["instances"], queryFn: () => api<Instance[]>("/v1/instances"), refetchInterval: 5_000 });
  const jobs = useQuery({ queryKey: ["jobs", "steamcmd"], queryFn: () => api<Job[]>("/v1/jobs?queue=steamcmd&limit=20"), refetchInterval: 3_000 });
  const canAudit = atLeast(me?.global_role, "admin");
  const audit = useQuery({
    queryKey: ["audit", 8],
    queryFn: () => api<AuditEvent[]>("/v1/audit?limit=8"),
    refetchInterval: 10_000,
    enabled: canAudit,
  });

  const list = instances.data ?? [];
  const running = list.filter((i) => i.runtime.status === "running");
  const crashLoop = list.filter((i) => i.runtime.status === "crash_loop").length;
  const players = running.reduce((n, i) => n + (i.runtime.live?.players ?? 0), 0);
  const slots = running.reduce((n, i) => n + (i.runtime.live?.max_players ?? i.server_cfg.max_players), 0);
  const active = (jobs.data ?? []).filter((j) => j.status === "running" || j.status === "queued");
  const runningJobs = active.filter((j) => j.status === "running").length;
  const next = list
    .filter((i) => i.runtime.next_restart_at)
    .sort((a, b) => (a.runtime.next_restart_at ?? 0) - (b.runtime.next_restart_at ?? 0))[0];

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Visão geral</h1>
          <p className="muted">
            {list.length} {list.length === 1 ? "servidor DayZ gerenciado" : "servidores DayZ gerenciados"} neste host
          </p>
        </div>
      </header>

      {instances.isError && (
        <div className="card alert" role="alert">
          Não foi possível ler as instâncias: {(instances.error as Error).message}
        </div>
      )}

      <section className="stats" aria-label="Resumo">
        <div className="card stat">
          <div className="kicker">Instâncias ativas</div>
          <div className="big">
            {running.length}
            <small> / {list.length}</small>
          </div>
          <div className={crashLoop ? "sub bad" : "sub"}>{crashLoop ? `${crashLoop} em crash loop` : "nenhuma em crash loop"}</div>
        </div>
        <div className="card stat">
          <div className="kicker">Jogadores online</div>
          <div className="big">
            {players}
            <small> / {slots}</small>
          </div>
          <div className="sub">via A2S</div>
        </div>
        <div className="card stat">
          <div className="kicker">Fila SteamCMD</div>
          <div className="big">
            {runningJobs}
            <small> em execução</small>
          </div>
          <div className="sub warn">{active.length - runningJobs} aguardando</div>
        </div>
        <div className="card stat restart">
          <Ring frac={next?.runtime.next_restart_at ? Math.min(1, (next.runtime.next_restart_at - now) / 86_400_000) : 0} />
          <div>
            <div className="kicker">Próximo restart</div>
            <div className="big mono">{next?.runtime.next_restart_at ? clock(next.runtime.next_restart_at - now) : "—"}</div>
            <div className="sub">{next ? next.name : "nenhum agendado"}</div>
          </div>
        </div>
      </section>

      <section className="inst-grid" aria-label="Instâncias">
        {list.map((i) => (
          <InstanceCard key={i.id} inst={i} now={now} role={roleFor(me, i.id)} />
        ))}
        {instances.isSuccess && list.length === 0 && (
          <div className="card empty">
            Nenhuma instância visível. Crie uma com <code>ord instance create</code>.
          </div>
        )}
      </section>

      <section className="bottom-grid">
        <div className="card">
          <h2>Fila SteamCMD</h2>
          {active.length === 0 && <p className="muted">Fila vazia.</p>}
          <ul className="jobs">
            {active.map((j) => (
              <li key={j.id} className={j.status === "running" ? "job running" : "job"}>
                <div className="job-row">
                  <span className="chip type">{j.type}</span>
                  <span className="job-target">{j.instance_id ?? "depósito"}</span>
                  <span className="muted">{j.status === "running" ? (j.progress_pct != null ? `${j.progress_pct}%` : "em execução") : "na fila"}</span>
                </div>
                {j.status === "running" && j.progress_pct != null && (
                  <div className="bar">
                    <span style={{ width: `${j.progress_pct}%` }} />
                  </div>
                )}
              </li>
            ))}
          </ul>
        </div>
        {canAudit && (
          <div className="card">
            <h2>Eventos recentes</h2>
            <ul className="events">
              {(audit.data ?? []).map((e) => (
                <li key={e.id}>
                  <span className="mono muted">{hhmm(e.created_at)}</span>
                  <span className={`dot ${e.result === "success" ? "ok" : e.result === "denied" ? "bad" : "warn"}`} />
                  <span>
                    <strong>{e.actor_id}</strong> {e.action}
                    {e.instance_id ? ` · ${e.instance_id}` : ""}
                  </span>
                </li>
              ))}
            </ul>
          </div>
        )}
      </section>
    </>
  );
}

function Ring({ frac }: { frac: number }) {
  const c = 2 * Math.PI * 28;
  return (
    <svg width="68" height="68" viewBox="0 0 68 68" aria-hidden="true" className="ring">
      <circle cx="34" cy="34" r="28" stroke="var(--line)" strokeWidth="6" fill="none" />
      <circle cx="34" cy="34" r="28" stroke="var(--red)" strokeWidth="6" fill="none" strokeLinecap="round"
        strokeDasharray={c} strokeDashoffset={c * (1 - frac)} transform="rotate(-90 34 34)" />
    </svg>
  );
}

function InstanceCard({ inst, now, role }: { inst: Instance; now: number; role: ReturnType<typeof roleFor> }) {
  const qc = useQueryClient();
  const rt = inst.runtime;
  const tone = statusTone(rt.status);
  const canOperate = atLeast(role, "moderator");
  const act = useMutation({
    mutationFn: (op: "start" | "stop" | "restart") => api<Instance>(`/v1/instances/${inst.id}/${op}`, { method: "POST" }),
    onSettled: () => qc.invalidateQueries({ queryKey: ["instances"] }),
  });
  const run = (op: "start" | "stop" | "restart") => {
    if (op !== "start" && !window.confirm(`${op === "stop" ? "Parar" : "Reiniciar"} ${inst.name}? Os jogadores recebem os avisos configurados.`)) return;
    act.mutate(op);
  };
  const live = rt.live;
  const maxP = live?.max_players ?? inst.server_cfg.max_players;
  const pending = inst.mods.filter((m) => m.latest_version && m.active_version && m.latest_version !== m.active_version).length;
  const isRunning = rt.status === "running";

  return (
    <article className={`card inst tone-${tone}`} aria-label={inst.name}>
      <header className="inst-head">
        <div>
          <h2>{inst.server_cfg.hostname || inst.name}</h2>
          <div className="mono small muted">{inst.id}</div>
        </div>
        <span className={`badge ${tone}`}>
          <span className="dot" /> {statusLabel[rt.status] ?? rt.status}
        </span>
      </header>

      <div className="inst-body">
        {(rt.restart_paused || rt.status === "crash_loop") && rt.last_boot_failure?.message && (
          <div className="failure">
            <strong>Auto-restart pausado</strong>
            <p>{rt.crash_count} boots consecutivos falharam.</p>
            <code>{rt.last_boot_failure.message}</code>
          </div>
        )}
        {isRunning && (
          <>
            <div className="row">
              <span>Jogadores</span>
              <strong>{live ? `${live.players} / ${maxP}` : `— / ${maxP}`}</strong>
            </div>
            <div className="bar">
              <span style={{ width: `${live && maxP ? (100 * live.players) / maxP : 0}%` }} />
            </div>
            <dl className="facts">
              <div>
                <dt>CPU</dt>
                <dd>{inst.resources.cpu_count} núcleos</dd>
              </div>
              <div>
                <dt>Uptime</dt>
                <dd>{rt.pid_started_at ? duration(now - rt.pid_started_at) : "—"}</dd>
              </div>
              <div>
                <dt>Próximo restart</dt>
                <dd>{rt.next_restart_at ? `em ${duration(rt.next_restart_at - now)}` : "sem agenda"}</dd>
              </div>
              <div>
                <dt>Readiness</dt>
                <dd>{rt.last_ready_ms ? duration(rt.last_ready_ms) : "—"}</dd>
              </div>
            </dl>
          </>
        )}
        <div className="chips">
          <span className="chip">game {inst.network.game_port}</span>
          <span className="chip">query {inst.network.query_port}</span>
          <span className="chip">rcon {inst.network.rcon_port} · local</span>
          {inst.runtime.server_branch !== "stable" && <span className="chip">branch {inst.runtime.server_branch}</span>}
        </div>
        <div className="mods-line">
          <Icon name="box" size={16} /> {inst.mods.length} mods
          {pending > 0 ? <span className="warn"> · {pending} atualização(ões) pendente(s)</span> : <span className="ok"> · tudo em dia</span>}
          {rt.config_pending_restart && <span className="warn"> · config pendente de restart</span>}
        </div>
      </div>

      <footer className="inst-actions">
        <Link className="btn" to={`/ops/instances/${inst.id}`}>
          Detalhes
        </Link>
        {canOperate && !isRunning && rt.status !== "starting" && (
          <button type="button" className="btn icon" aria-label={`Iniciar ${inst.name}`} title="Iniciar" disabled={act.isPending} onClick={() => run("start")}>
            <Icon name="play" />
          </button>
        )}
        {canOperate && isRunning && (
          <>
            <button type="button" className="btn icon" aria-label={`Reiniciar ${inst.name}`} title="Reiniciar" disabled={act.isPending} onClick={() => run("restart")}>
              <Icon name="restart" />
            </button>
            <button type="button" className="btn icon" aria-label={`Parar ${inst.name}`} title="Parar" disabled={act.isPending} onClick={() => run("stop")}>
              <Icon name="stop" />
            </button>
          </>
        )}
      </footer>
      {act.isError && (
        <p className="form-error" role="alert">
          {act.error instanceof ApiError ? act.error.message : "falha"}
        </p>
      )}
    </article>
  );
}