import { useState, type FormEvent } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, apiText, type Instance, type ModFull, type Revision, type RoleName, type Settings } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { duration, memory, playersText, statusLabel, statusTone } from "../format";
import { useLifecycle } from "../actions";
import { useDialogs } from "../components/Dialogs";

const tabs = [
  { id: "resumo", label: "Resumo" },
  { id: "mods", label: "Mods" },
  { id: "config", label: "Configuração" },
  { id: "logs", label: "Logs" },
] as const;

type TabId = (typeof tabs)[number]["id"];

function errText(e: unknown): string | null {
  if (!e) return null;
  return e instanceof ApiError ? e.message : "falha de rede";
}

export function InstanceDetail() {
  const { slug = "" } = useParams();
  const { me } = useAuth();
  const [params, setParams] = useSearchParams();
  const tab = (tabs.find((t) => t.id === params.get("tab"))?.id ?? "resumo") as TabId;
  const q = useQuery({ queryKey: ["instance", slug], queryFn: () => api<Instance>(`/v1/instances/${slug}`), refetchInterval: 15_000 });
  const role = roleFor(me, slug);

  if (q.isError) {
    return (
      <>
        <header className="page-head">
          <h1>{slug}</h1>
        </header>
        <div className="card alert">{errText(q.error)}</div>
      </>
    );
  }
  if (!q.data) return <div className="muted">Carregando…</div>;
  const inst = q.data;
  return (
    <>
      <nav className="crumbs" aria-label="Trilha">
        <Link to="/ops/instances">Instâncias</Link> › <span className="mono">{inst.id}</span>
      </nav>
      <Header inst={inst} role={role} isOwner={atLeast(me?.global_role, "owner")} />
      <div className="tabs" role="tablist" aria-label="Seções da instância">
        {tabs.map((t) => (
          <button key={t.id} type="button" role="tab" aria-selected={tab === t.id} className={tab === t.id ? "tab active" : "tab"} onClick={() => setParams({ tab: t.id })}>
            {t.label}
          </button>
        ))}
      </div>
      <div role="tabpanel">
        {tab === "resumo" && <Summary inst={inst} />}
        {tab === "mods" && <ModsTab inst={inst} canEdit={atLeast(role, "admin")} />}
        {tab === "config" && <ConfigTab id={inst.id} canEdit={atLeast(role, "admin")} />}
        {tab === "logs" && <LogsTab id={inst.id} />}
      </div>
    </>
  );
}

function Header({ inst, role, isOwner }: { inst: Instance; role: RoleName; isOwner: boolean }) {
  const act = useLifecycle(inst);
  const { confirm, withOTP } = useDialogs();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const [delErr, setDelErr] = useState<string | null>(null);
  const rt = inst.runtime;
  const tone = statusTone(rt.status);
  const stopped = ["stopped", "crashed", "crash_loop"].includes(rt.status);
  const canOperate = atLeast(role, "moderator");

  const remove = async () => {
    const typed = await confirm({
      title: `Excluir ${inst.id}?`,
      message: "Remove a instância do banco (configs, mods vinculados, backups e histórico). Os arquivos ficam no disco. A auditoria é mantida.",
      typed: inst.id,
      danger: true,
      confirmLabel: "Excluir",
    });
    if (!typed) return;
    try {
      await withOTP((otp) => api(`/v1/instances/${inst.id}`, { method: "DELETE", otp }));
      void qc.invalidateQueries({ queryKey: ["instances"] });
      navigate("/ops/instances");
    } catch (e) {
      const t = errText(e);
      if (t !== "cancelado") setDelErr(t);
    }
  };

  return (
    <header className="page-head detail-head">
      <div>
        <h1>{inst.server_cfg.hostname || inst.name}</h1>
        <p className="muted">
          <span className={`badge ${tone}`}>
            <span className="dot" /> {statusLabel[rt.status] ?? rt.status}
          </span>{" "}
          <span className="mono small">
            {inst.id} · {rt.server_branch}
            {rt.server_build_id ? ` · build ${rt.server_build_id}` : ""}
          </span>
        </p>
      </div>
      <div className="head-actions">
        {canOperate && stopped && (
          <button type="button" className="btn" disabled={act.pending} onClick={() => void act.run("start")}>
            Iniciar
          </button>
        )}
        {canOperate && rt.status === "running" && (
          <>
            <button type="button" className="btn" disabled={act.pending} onClick={() => void act.run("restart")}>
              Reiniciar
            </button>
            <button type="button" className="btn" disabled={act.pending} onClick={() => void act.run("stop")}>
              Parar
            </button>
          </>
        )}
        {atLeast(role, "admin") && stopped && (
          <button type="button" className="btn" disabled={act.pending} onClick={() => void act.run("deploy")}>
            Reimplantar
          </button>
        )}
        {isOwner && stopped && (
          <button type="button" className="btn danger" onClick={() => void remove()}>
            Excluir
          </button>
        )}
      </div>
      {(act.error || delErr) && (
        <p className="form-error full" role="alert">
          {act.error ?? delErr}
        </p>
      )}
    </header>
  );
}

function Summary({ inst }: { inst: Instance }) {
  const rt = inst.runtime;
  const now = Date.now();
  const failure = rt.last_boot_failure;
  return (
    <div className="detail-grid">
      {failure?.message && (
        <div className="card failure-card">
          <h2>Última falha de boot</h2>
          <p>
            <span className="chip type">{failure.code}</span> {failure.message}
          </p>
          {rt.restart_paused && <p className="warn">Auto-restart pausado depois de {rt.crash_count} falhas. Um start manual tira a instância do crash loop.</p>}
        </div>
      )}
      <div className="card">
        <h2>Execução</h2>
        <dl className="facts">
          <Fact k="Jogadores" v={playersText(rt.live, inst.server_cfg.max_players)} />
          <Fact k="CPU" v={rt.live?.metrics_at ? `${rt.live.cpu_percent.toLocaleString("pt-BR")}% do host` : "—"} />
          <Fact k="RAM (privada)" v={rt.live?.metrics_at ? memory(rt.live.private_mb) : "—"} />
          <Fact k="Uptime" v={rt.pid_started_at ? duration(now - rt.pid_started_at) : "—"} />
          <Fact k="PID" v={rt.pid ?? "—"} mono />
          <Fact k="Readiness" v={rt.last_ready_ms ? duration(rt.last_ready_ms) : "—"} />
          <Fact k="Próximo restart" v={rt.next_restart_at ? `em ${duration(rt.next_restart_at - now)}` : "sem agenda"} />
          <Fact k="Estado desejado" v={rt.desired_state} />
          <Fact k="Config pendente" v={rt.config_pending_restart ? "sim, aplica no próximo restart" : "não"} />
          <Fact k="Crashes seguidos" v={rt.crash_count} />
        </dl>
      </div>
      <div className="card">
        <h2>Rede</h2>
        <dl className="facts">
          <Fact k="Slot" v={inst.network.port_slot} mono />
          <Fact k="Game" v={`${inst.network.game_port} (e ${inst.network.game_port + 2})`} mono />
          <Fact k="Query (A2S)" v={inst.network.query_port} mono />
          <Fact k="RCon" v={`${inst.network.rcon_bind_ip}:${inst.network.rcon_port}`} mono />
        </dl>
      </div>
      <div className="card">
        <h2>Recursos</h2>
        <dl className="facts">
          <Fact k="CPU" v={`${inst.resources.cpu_count} núcleos`} />
          <Fact k="Limite de FPS" v={inst.resources.limit_fps} />
          <Fact k="Máx. jogadores" v={inst.server_cfg.max_players} />
          <Fact k="Mods" v={inst.mods.length} />
        </dl>
      </div>
    </div>
  );
}

function Fact({ k, v, mono }: { k: string; v: string | number; mono?: boolean }) {
  return (
    <div>
      <dt>{k}</dt>
      <dd className={mono ? "mono" : undefined}>{v}</dd>
    </div>
  );
}

function ModsTab({ inst, canEdit }: { inst: Instance; canEdit: boolean }) {
  const qc = useQueryClient();
  const mods = inst.mods as ModFull[];
  const [ref, setRef] = useState("");
  const [kind, setKind] = useState<"mod" | "servermod">("mod");
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["instance", inst.id] });
    void qc.invalidateQueries({ queryKey: ["instances"] });
  };
  const add = useMutation({
    mutationFn: () => api<{ workshop_id: string; job_id?: string }>(`/v1/instances/${inst.id}/mods`, { method: "POST", body: { ref, type: kind } }),
    onSuccess: () => {
      setRef("");
      refresh();
    },
  });
  const op = useMutation({
    mutationFn: ({ path, method, body }: { path: string; method: string; body?: unknown }) => api(`/v1/instances/${inst.id}/mods${path}`, { method, body }),
    onSuccess: refresh,
  });
  const move = (type: "mod" | "servermod", id: string, delta: number) => {
    const ids = mods.filter((m) => m.type === type).map((m) => m.workshop_id);
    const i = ids.indexOf(id);
    const j = i + delta;
    if (j < 0 || j >= ids.length) return;
    [ids[i], ids[j]] = [ids[j], ids[i]];
    op.mutate({ path: "/reorder", method: "POST", body: { type, ids } });
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    add.mutate();
  };

  return (
    <div className="stack">
      {(["mod", "servermod"] as const).map((type) => {
        const group = mods.filter((m) => m.type === type);
        return (
          <div className="card table-card" key={type}>
            <h2>{type === "mod" ? "Mods (-mod)" : "Server mods (-serverMod)"}</h2>
            {group.length === 0 ? (
              <p className="muted">Nenhum.</p>
            ) : (
              <table className="table">
                <thead>
                  <tr>
                    <th>#</th>
                    <th>Mod</th>
                    <th>Versão ativa</th>
                    <th>Mais recente</th>
                    <th>Situação</th>
                    <th aria-label="Ações" />
                  </tr>
                </thead>
                <tbody>
                  {group.map((m, idx) => (
                    <tr key={m.workshop_id}>
                      <td className="mono">{idx + 1}</td>
                      <td>
                        <strong>{m.name || m.workshop_id}</strong>
                        <div className="mono small muted">@{m.workshop_id}</div>
                      </td>
                      <td className="mono small">
                        {m.active_version ?? "—"}
                        {m.pinned_version && <span className="chip">fixada</span>}
                      </td>
                      <td className="mono small">{m.latest_version ?? "—"}</td>
                      <td>{m.sync_status}</td>
                      <td className="row-actions">
                        {canEdit && (
                          <>
                            <button type="button" className="btn icon" aria-label={`Subir ${m.name}`} disabled={idx === 0 || op.isPending} onClick={() => move(type, m.workshop_id, -1)}>
                              ↑
                            </button>
                            <button type="button" className="btn icon" aria-label={`Descer ${m.name}`} disabled={idx === group.length - 1 || op.isPending} onClick={() => move(type, m.workshop_id, 1)}>
                              ↓
                            </button>
                            {m.pinned_version ? (
                              <button type="button" className="btn" disabled={op.isPending} onClick={() => op.mutate({ path: `/${m.workshop_id}/pin`, method: "DELETE" })}>
                                Desafixar
                              </button>
                            ) : (
                              <button type="button" className="btn" disabled={op.isPending || !m.active_version} onClick={() => op.mutate({ path: `/${m.workshop_id}/pin`, method: "POST", body: {} })}>
                                Fixar
                              </button>
                            )}
                            <button type="button" className="btn" disabled={op.isPending} onClick={() => op.mutate({ path: `/${m.workshop_id}`, method: "DELETE" })}>
                              Remover
                            </button>
                          </>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        );
      })}
      {errText(op.error) && <p className="form-error">{errText(op.error)}</p>}
      {canEdit && (
        <form className="card inline-form" onSubmit={submit}>
          <h2>Adicionar mod</h2>
          <input value={ref} onChange={(e) => setRef(e.target.value)} placeholder="ID ou link do Workshop" aria-label="ID ou link do Workshop" required />
          <select value={kind} onChange={(e) => setKind(e.target.value as "mod" | "servermod")} aria-label="Tipo">
            <option value="mod">mod</option>
            <option value="servermod">servermod</option>
          </select>
          <button type="submit" className="btn primary-btn" disabled={add.isPending}>
            Adicionar
          </button>
          <p className="muted small full">Se a versão ainda não está no depósito, o download entra na Fila SteamCMD. O mod passa a valer no próximo boot.</p>
          {errText(add.error) && <p className="form-error full">{errText(add.error)}</p>}
          {add.data?.job_id && <p className="ok small full">Download enfileirado (job {add.data.job_id}).</p>}
        </form>
      )}
    </div>
  );
}

const secretKeys = ["password", "admin_password", "rcon_password"];

function ConfigTab({ id, canEdit }: { id: string; canEdit: boolean }) {
  const qc = useQueryClient();
  const { withOTP } = useDialogs();
  const cfg = useQuery({ queryKey: ["instance", id, "config"], queryFn: () => api<Settings>(`/v1/instances/${id}/config`) });
  const hist = useQuery({ queryKey: ["instance", id, "history"], queryFn: () => api<Revision[]>(`/v1/instances/${id}/config/history`) });
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const [reason, setReason] = useState("");
  const set = useMutation({
    mutationFn: () => withOTP((otp) => api(`/v1/instances/${id}/config`, { method: "POST", body: { set: [`${key}=${value}`], reason }, otp })),
    onSuccess: () => {
      setValue("");
      setReason("");
      void qc.invalidateQueries({ queryKey: ["instance", id] });
    },
  });
  if (cfg.isError) return <div className="card alert">{errText(cfg.error)}</div>;
  if (!cfg.data) return <div className="muted">Carregando…</div>;
  const s = cfg.data.snapshot;
  const rows: Array<[string, unknown]> = [
    ...Object.entries(s.server_cfg).filter(([k]) => k !== "extra"),
    ...Object.entries(s.instance),
  ];
  const show = (v: unknown) => (v === null || v === undefined ? "—" : typeof v === "object" ? JSON.stringify(v) : String(v));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    set.mutate();
  };
  return (
    <div className="detail-grid">
      <div className="card table-card span-2">
        <h2>Valores no banco</h2>
        {cfg.data.pending_restart && <p className="warn">Há alterações que só valem no próximo restart.</p>}
        <table className="table">
          <tbody>
            {rows.map(([k, v]) => (
              <tr key={k}>
                <td className="mono small">{k}</td>
                <td className="mono small">{show(v)}</td>
                <td className="row-actions">
                  {canEdit && cfg.data.keys.includes(k) && (
                    <button
                      type="button"
                      className="btn"
                      onClick={() => {
                        setKey(k);
                        setValue(typeof v === "object" && v !== null ? JSON.stringify(v) : v == null ? "" : String(v));
                      }}
                    >
                      Editar
                    </button>
                  )}
                </td>
              </tr>
            ))}
            <tr>
              <td className="mono small">senhas</td>
              <td className="small muted">
                entrada: {s.secrets.has_password ? `definida (v${s.secrets.password_ver})` : "nenhuma"} · admin v{s.secrets.admin_password_ver} · rcon v{s.secrets.rcon_password_ver}
              </td>
              <td />
            </tr>
          </tbody>
        </table>
      </div>
      <div className="stack">
        {canEdit && (
          <form className="card stack" onSubmit={submit}>
            <h2>Alterar</h2>
            <label>
              Chave
              <select value={key} onChange={(e) => setKey(e.target.value)} required>
                <option value="">escolha…</option>
                {cfg.data.keys.map((k) => (
                  <option key={k} value={k}>
                    {k}
                  </option>
                ))}
              </select>
            </label>
            <label>
              Valor
              <input type={secretKeys.includes(key) ? "password" : "text"} value={value} onChange={(e) => setValue(e.target.value)} autoComplete="off" />
            </label>
            <label>
              Motivo (vai para o histórico)
              <input value={reason} onChange={(e) => setReason(e.target.value)} />
            </label>
            {secretKeys.includes(key) && <p className="small warn">Trocar senha pede o código TOTP.</p>}
            <button type="submit" className="btn primary-btn" disabled={!key || set.isPending}>
              Salvar
            </button>
            {errText(set.error) && errText(set.error) !== "cancelado" && <p className="form-error">{errText(set.error)}</p>}
            <p className="small muted">Grava no banco; o serverDZ.cfg é regerado no próximo boot (spec §4.8).</p>
          </form>
        )}
        <div className="card">
          <h2>Histórico</h2>
          <ul className="events">
            {(hist.data ?? []).slice(0, 12).map((h) => (
              <li key={h.rev} className="rev">
                <span className="mono">r{h.rev}</span>
                <span>
                  {h.reason ?? "—"} <span className="muted small">· {h.created_by}</span>
                </span>
              </li>
            ))}
          </ul>
        </div>
      </div>
    </div>
  );
}

function LogsTab({ id }: { id: string }) {
  const [type, setType] = useState("rpt");
  const [lines, setLines] = useState(200);
  const q = useQuery({ queryKey: ["instance", id, "logs", type, lines], queryFn: () => apiText(`/v1/instances/${id}/logs?type=${type}&lines=${lines}`), retry: false });
  return (
    <div className="card stack">
      <div className="inline-form">
        <select value={type} onChange={(e) => setType(e.target.value)} aria-label="Tipo de log">
          <option value="rpt">RPT</option>
          <option value="script">script</option>
          <option value="crash">crash</option>
          <option value="adm">ADM</option>
        </select>
        <select value={lines} onChange={(e) => setLines(Number(e.target.value))} aria-label="Linhas">
          {[100, 200, 500, 2000].map((n) => (
            <option key={n} value={n}>
              últimas {n}
            </option>
          ))}
        </select>
        <button type="button" className="btn" onClick={() => void q.refetch()}>
          Atualizar
        </button>
      </div>
      {q.isError ? <p className="muted">{errText(q.error)}</p> : <pre className="log">{q.data ?? "Carregando…"}</pre>}
    </div>
  );
}