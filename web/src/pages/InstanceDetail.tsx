import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  api,
  ApiError,
  applyInstanceMods,
  getInstanceMissions,
  getInstanceUpdatePrecheck,
  importLocalMod,
  relinkInstance,
  setInstanceMission,
  syncInstanceMods,
  type ApplyInstanceModsResult,
  type DepotVersion,
  type Instance,
  type InstanceModInput,
  type JobRef,
  type ModFull,
  type RelinkResult,
  type Revision,
  type RoleName,
  type SetInstanceMissionResponse,
  type Settings,
  type UpdatePrecheck,
} from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { duration, memory, playersText, statusLabel, statusTone, workshopItemUrl } from "../format";
import { useLifecycle } from "../actions";
import { useDialogs } from "../components/Dialogs";
import { ServerConsole } from "../components/ServerConsole";
import { DaemonUptime, RestartCountdown } from "../components/ClockLeaves";
import { DeleteInstanceDialog } from "./Instances";

const tabs = [
  { id: "resumo", label: "Resumo" },
  { id: "mods", label: "Mods" },
  { id: "config", label: "Configuração" },
  { id: "logs", label: "Console & Logs" },
] as const;

type TabId = (typeof tabs)[number]["id"];

function errText(e: unknown): string | null {
  if (!e) return null;
  if (e instanceof ApiError) {
    if (e.status === 0 && e.message === "cancelado") return null;
    if (e.status === 401) return `Não autenticado (401): ${e.message || "sessão expirada; faça login novamente"}`;
    if (e.status === 403) return `Acesso negado (403): ${e.message || "permissão insuficiente para esta ação"}`;
    if (e.status === 409 || e.status === 412) return `Conflito (${e.status}): ${e.message || "instância indisponível para esta operação"}`;
    if (e.status === 413) return `Limite excedido (413): ${e.message || "arquivo acima do limite permitido"}`;
    if (e.status === 429) return `Limite de concorrência (429): ${e.message || "muitas operações simultâneas; tente novamente"}`;
    if (e.status === 0 || e.status >= 500) return `Serviço indisponível — Erro do servidor (${e.status || "rede"}): ${e.message || "falha interna"}`;
    return e.message;
  }
  return "Serviço indisponível ou falha de rede ao comunicar com o servidor.";
}

type LocalUiErrorKind = "auth" | "conflict" | "limit" | "rate_limit" | "network" | "validation";

function errKind(e: unknown): LocalUiErrorKind {
  if (e instanceof ApiError) {
    if (e.status === 401 || e.status === 403) return "auth";
    if (e.status === 409 || e.status === 412) return "conflict";
    if (e.status === 413) return "limit";
    if (e.status === 429) return "rate_limit";
    if (e.status === 0 || e.status >= 500) return "network";
    return "validation";
  }
  return "network";
}

function validateLocalPathClient(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return "Informe o caminho absoluto da pasta do mod no host.";
  if (/^(\\\\[.?]\\|\/\/[.?]\/|\\\\|\/\/)/.test(trimmed)) {
    return "Caminhos de dispositivo ou rede UNC não são aceitos.";
  }
  const segs = trimmed.replaceAll("\\", "/").split("/").filter(Boolean);
  if (segs.includes("..")) {
    return "O caminho não pode conter '..'.";
  }
  if (!(/^[a-zA-Z]:[\\/]/.test(trimmed) || trimmed.startsWith("/"))) {
    return "Informe um caminho absoluto (ex.: D:\\ModsLocais\\MeuMod).";
  }
  return null;
}

/** Deriva um slug valido (^[a-z0-9_]{2,40}$) e unico para mod local a partir do nome ou caminho. */
export function deriveLocalSlug(name: string, path: string, existingIds: Set<string>): string {
  const trimmedName = name.trim();
  const pathSegs = path.trim().replaceAll("\\", "/").split("/").filter(Boolean);
  const lastSeg = pathSegs[pathSegs.length - 1] ?? "";
  const raw = trimmedName || lastSeg;
  let base = raw
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase()
    .replace(/^@+/, "")
    .replace(/^local_+/, "")
    .replace(/[^a-z0-9]+/g, "_")
    .replace(/^_+|_+$/g, "");
  if (base.length === 0) {
    base = "mod_local";
  } else if (base.length === 1) {
    base = `${base}_mod`;
  }
  if (base.length > 40) {
    base = base.slice(0, 40).replace(/_+$/, "");
    if (base.length < 2) base = "mod_local";
  }
  if (!existingIds.has(`local_${base}`)) {
    return base;
  }
  for (let n = 2; n < 1000; n += 1) {
    const suffix = `_${n}`;
    const trimmedBase = base.slice(0, Math.max(2, 40 - suffix.length)).replace(/_+$/, "") || "m";
    const candidate = `${trimmedBase}${suffix}`;
    if (!existingIds.has(`local_${candidate}`)) {
      return candidate;
    }
  }
  return `${base.slice(0, 32)}_${Date.now() % 100000}`;
}

function parseWorkshopRefClient(raw: string): string | null {
  const s = raw.trim();
  if (!s) return null;
  if (/^\d+$/.test(s)) return s;
  const m = s.match(/[?&]id=(\d+)/);
  if (m) return m[1];
  return null;
}

function formatRelinkResult(res: RelinkResult): string {
  const s = res.summary;
  const parts: string[] = [];
  if (s.created > 0) parts.push(`${s.created} criado(s)`);
  if (s.retargeted > 0) parts.push(`${s.retargeted} reconstruído(s)`);
  if (s.removed > 0) parts.push(`${s.removed} removido(s)`);
  if (s.kept > 0) parts.push(`${s.kept} mantido(s)`);
  if (s.pending > 0) parts.push(`${s.pending} pendente(s) no depósito`);
  return parts.length > 0 ? `Links atualizados: ${parts.join(", ")}.` : "Nenhum mod habilitado para vincular.";
}

function pendingReasonLabel(reason: string): string {
  if (reason === "not_downloaded") return "aguardando download no depósito";
  if (reason === "missing_in_depot") return "versão ausente no depósito";
  return reason;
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
        {tab === "mods" && <ModsTab inst={inst} canEdit={atLeast(role, "admin")} canImportLocal={atLeast(me?.global_role, "admin")} />}
        {tab === "config" && <ConfigTab id={inst.id} canEdit={atLeast(role, "admin")} />}
        {tab === "logs" && <ServerConsole instanceId={inst.id} canCommand={atLeast(role, "moderator")} running={inst.runtime.status === "running"} />}
      </div>
    </>
  );
}

function Header({ inst, role, isOwner }: { inst: Instance; role: RoleName; isOwner: boolean }) {
  const act = useLifecycle(inst);
  const navigate = useNavigate();
  const qc = useQueryClient();
  const [deleting, setDeleting] = useState(false);
  const [updateModal, setUpdateModal] = useState<"sync" | "deploy" | null>(null);
  const [updateNotice, setUpdateNotice] = useState<string | null>(null);
  const [relinkRes, setRelinkRes] = useState<RelinkResult | null>(null);
  const [relinkErr, setRelinkErr] = useState<string | null>(null);
  const rt = inst.runtime;
  const tone = statusTone(rt.status);
  const stopped = ["stopped", "crashed", "crash_loop"].includes(rt.status);
  const canOperate = atLeast(role, "moderator");
  const canAdmin = atLeast(role, "admin");
  const relink = useMutation({
    mutationFn: () => relinkInstance(inst.id),
    onMutate: () => {
      setUpdateNotice(null);
    },
    onSuccess: (res) => {
      setRelinkErr(null);
      setRelinkRes(res);
      void qc.invalidateQueries({ queryKey: ["instance", inst.id] });
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (e) => {
      setRelinkRes(null);
      setRelinkErr(errText(e));
    },
  });

  return (
    <>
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
        {canAdmin && rt.status === "running" && (
          <button
            type="button"
            className="btn"
            disabled={act.pending}
            onClick={() => {
              setUpdateNotice(null);
              setUpdateModal("sync");
            }}
          >
            Aplicar atualização
          </button>
        )}
        {canAdmin && (
          <button
            type="button"
            className="btn"
            disabled={!stopped || relink.isPending}
            title={stopped ? "Recria as junctions NTFS dos mods habilitados" : "Pare a instância para recriar os links de mods"}
            onClick={() => relink.mutate()}
          >
            {relink.isPending ? "Recriando…" : "Recriar Links"}
          </button>
        )}
        {canAdmin && stopped && (
          <button
            type="button"
            className="btn"
            disabled={act.pending}
            onClick={() => {
              setUpdateNotice(null);
              setUpdateModal("deploy");
            }}
          >
            Reimplantar
          </button>
        )}
        {isOwner && stopped && (
          <button type="button" className="btn danger" onClick={() => setDeleting(true)}>
            Excluir
          </button>
        )}
      </div>
      {(act.notice || updateNotice || relinkRes) && (
        <p className="ok small full" role="status">
          {act.notice ?? updateNotice ?? (relinkRes ? formatRelinkResult(relinkRes) : null)}
        </p>
      )}
      {(act.error || relinkErr) && (
        <p className="form-error full" role="alert">
          {act.error ?? relinkErr}
        </p>
      )}
      </header>
      {updateModal && (
        <UpdatePrecheckDialog
          inst={inst}
          mode={updateModal}
          onClose={() => setUpdateModal(null)}
          onDone={(msg) => {
            setUpdateNotice(msg);
            setUpdateModal(null);
          }}
        />
      )}
      {deleting && (
        <DeleteInstanceDialog
          inst={inst}
          onClose={() => setDeleting(false)}
          onDeleted={() => navigate("/ops/instances")}
        />
      )}
    </>
  );
}

const precheckJobTypeLabel: Record<string, string> = {
  download_mod: "download de mod",
  deploy: "deploy do servidor",
  update_server: "atualização do servidor",
};

function formatFreeDiskBytes(bytes: number): string {
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toLocaleString("pt-BR", { maximumFractionDigits: 1 })} GiB`;
  if (bytes >= 1024 ** 2) return `${(bytes / 1024 ** 2).toLocaleString("pt-BR", { maximumFractionDigits: 0 })} MiB`;
  if (bytes >= 1024) return `${(bytes / 1024).toLocaleString("pt-BR", { maximumFractionDigits: 0 })} KiB`;
  return `${bytes} B`;
}

function describeSteamQueue(q: UpdatePrecheck["steamcmd_queue"]): { badge: string; tone: "ok" | "warn" | "bad"; text: string } {
  if (q.paused) {
    const extra = q.queued_count > 0 ? ` (${q.queued_count} job(s) aguardando)` : "";
    return {
      badge: "Pausada",
      tone: "bad",
      text: `A fila SteamCMD está pausada${extra}. Retome a fila antes de aplicar atualizações para evitar parada prematura da instância.`,
    };
  }
  if (q.busy) {
    const jobLabel = q.active_job_type ? (precheckJobTypeLabel[q.active_job_type] ?? q.active_job_type) : "";
    if (jobLabel && q.queued_count > 0) {
      return {
        badge: "Ocupada",
        tone: "warn",
        text: `Fila ocupada (${jobLabel} em andamento e ${q.queued_count} job(s) na fila). A atualização aguardará a vez.`,
      };
    }
    if (jobLabel) {
      return {
        badge: "Ocupada",
        tone: "warn",
        text: `Fila ocupada (${jobLabel} em andamento). A atualização aguardará a conclusão.`,
      };
    }
    return {
      badge: "Ocupada",
      tone: "warn",
      text: `Fila ocupada (${q.queued_count} job(s) na fila). A atualização aguardará a conclusão.`,
    };
  }
  return {
    badge: "Livre",
    tone: "ok",
    text: "Nenhum job ativo ou pendente na fila SteamCMD.",
  };
}

function UpdatePrecheckDialog({
  inst,
  mode,
  onClose,
  onDone,
}: {
  inst: Pick<Instance, "id" | "name">;
  mode: "sync" | "deploy";
  onClose: () => void;
  onDone: (notice: string) => void;
}) {
  const qc = useQueryClient();
  const [immediate, setImmediate] = useState(false);
  const [submitErr, setSubmitErr] = useState<unknown>(null);

  const precheckQ = useQuery({
    queryKey: ["instance", inst.id, "update-precheck", mode],
    queryFn: () => getInstanceUpdatePrecheck(inst.id),
    staleTime: 0,
    gcTime: 0,
    retry: false,
  });

  const submitMut = useMutation({
    mutationFn: async () => {
      if (mode === "sync") {
        const res = await syncInstanceMods(inst.id, immediate);
        return res.message || "Atualização e reinício seguro iniciados.";
      }
      const ref = await api<JobRef>(`/v1/instances/${encodeURIComponent(inst.id)}/deploy`, { method: "POST" });
      return ref?.job_id ? `Reimplantação enfileirada (job ${ref.job_id.slice(0, 10)}…).` : "Reimplantação enfileirada.";
    },
    onMutate: () => {
      setSubmitErr(null);
    },
    onSuccess: (msg) => {
      void qc.invalidateQueries({ queryKey: ["instances"] });
      void qc.invalidateQueries({ queryKey: ["instance", inst.id] });
      void qc.invalidateQueries({ queryKey: ["jobs"] });
      onDone(msg);
    },
    onError: (err) => {
      setSubmitErr(err);
    },
  });

  const precheck = precheckQ.data;
  const queueInfo = precheck ? describeSteamQueue(precheck.steamcmd_queue) : null;
  const title = mode === "sync" ? `Aplicar atualização em ${inst.name}?` : `Reimplantar ${inst.name}?`;
  const subtitle =
    mode === "sync"
      ? "Verifica mods pendentes, envia avisos RCon, para a instância com segurança e reinicia com as novas versões."
      : "Repete o app_update validate do servidor via SteamCMD (instância parada; job urgente na fila).";
  const canConfirm = !precheckQ.isLoading && !precheckQ.isFetching && !precheckQ.isError && Boolean(precheck?.ready) && !submitMut.isPending;

  const handleClose = () => {
    if (!submitMut.isPending) onClose();
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!canConfirm) return;
    submitMut.mutate();
  };

  return (
    <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && handleClose()}>
      <form
        className="dialog wide precheck-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onSubmit={handleSubmit}
        onKeyDown={(e) => e.key === "Escape" && handleClose()}
      >
        <h2>{title}</h2>
        <p className="muted small">{subtitle}</p>

        <section className="precheck-panel" aria-label="Pré-checagens de atualização">
          <div className="precheck-panel-head">
            <strong>Pré-checagens do ambiente</strong>
            <button
              type="button"
              className="btn"
              disabled={precheckQ.isFetching || submitMut.isPending}
              onClick={() => void precheckQ.refetch()}
            >
              {precheckQ.isFetching ? "Verificando…" : "Reverificar"}
            </button>
          </div>

          {precheckQ.isLoading && <p className="muted small">Carregando pré-checagens (fila SteamCMD, RCon e espaço em disco)…</p>}

          {precheckQ.isError && (
            <div className="precheck-error" role="alert" data-error-kind={errKind(precheckQ.error)}>
              {errText(precheckQ.error)}
            </div>
          )}

          {precheck && queueInfo && (
            <>
              <ul className="precheck-list">
                <li className="precheck-item">
                  <div className="precheck-item-head">
                    <strong>Fila SteamCMD</strong>
                    <span className={`badge ${queueInfo.tone}`}>
                      <span className="dot" /> {queueInfo.badge}
                    </span>
                  </div>
                  <p className="small muted">{queueInfo.text}</p>
                </li>

                <li className="precheck-item">
                  <div className="precheck-item-head">
                    <strong>RCon</strong>
                    <span className={`badge ${precheck.rcon.ok ? "ok" : "bad"}`}>
                      <span className="dot" /> {precheck.rcon.ok ? "OK" : "Indisponível"}
                    </span>
                  </div>
                  <p className="small muted">{precheck.rcon.detail || (precheck.rcon.ok ? "Conectado." : "Sem resposta RCon.")}</p>
                </li>

                <li className="precheck-item">
                  <div className="precheck-item-head">
                    <strong>Espaço em disco</strong>
                    <span className={`badge ${precheck.disk.sufficient ? "ok" : "warn"}`}>
                      <span className="dot" /> {precheck.disk.sufficient ? "OK" : "Espaço baixo"}
                    </span>
                  </div>
                  <p className="small muted">
                    {precheck.disk.free_bytes > 0 ? (
                      <>
                        <span className="mono">{formatFreeDiskBytes(precheck.disk.free_bytes)}</span> livres
                        {precheck.disk.warning ? ` · ${precheck.disk.warning}` : ""}
                      </>
                    ) : (
                      precheck.disk.warning || "Espaço livre indisponível."
                    )}
                  </p>
                </li>
              </ul>

              {precheck.warnings.length > 0 && (
                <ul className="precheck-warnings" aria-label="Avisos da pré-checagem">
                  {precheck.warnings.map((w, idx) => (
                    <li key={idx} className="small">
                      {w}
                    </li>
                  ))}
                </ul>
              )}

              {!precheck.ready && (
                <div className="precheck-blocker" role="alert">
                  Bloqueio crítico detectado: resolva a pendência acima (fila SteamCMD pausada ou RCon indisponível) antes de confirmar a atualização.
                </div>
              )}
            </>
          )}
        </section>

        {mode === "sync" && (
          <label className="omega-check small">
            <input
              type="checkbox"
              checked={immediate}
              disabled={submitMut.isPending}
              onChange={(e) => setImmediate(e.target.checked)}
            />
            <span>Reinício imediato (pular contagem de avisos RCon aos jogadores)</span>
          </label>
        )}

        {submitErr !== null && (
          <p className="dialog-error" role="alert" data-error-kind={errKind(submitErr)}>
            {errText(submitErr)}
          </p>
        )}

        <div className="dialog-actions">
          <button type="button" className="btn" onClick={handleClose} disabled={submitMut.isPending}>
            Cancelar
          </button>
          <button type="submit" className="btn primary-btn" disabled={!canConfirm}>
            {submitMut.isPending
              ? mode === "sync"
                ? "Aplicando…"
                : "Enfileirando…"
              : mode === "sync"
                ? "Confirmar atualização"
                : "Confirmar reimplantação"}
          </button>
        </div>
      </form>
    </div>
  );
}

function Summary({ inst }: { inst: Instance }) {
  const rt = inst.runtime;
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
          <Fact k="Uptime" v={<DaemonUptime startedAt={rt.pid_started_at} />} />
          <Fact k="PID" v={rt.pid ?? "—"} mono />
          <Fact k="Readiness" v={rt.last_ready_ms ? duration(rt.last_ready_ms) : "—"} />
          <Fact k="Próximo restart" v={<RestartCountdown targetMs={rt.next_restart_at} format="duration" prefix="em " empty="sem agenda" />} />
          <Fact k="Estado desejado" v={rt.desired_state} />
          <Fact k="Auto restart (arranque)" v={rt.auto_restart ? "ligado" : "desligado (somente manual)"} />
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

function Fact({ k, v, mono }: { k: string; v: ReactNode; mono?: boolean }) {
  return (
    <div>
      <dt>{k}</dt>
      <dd className={mono ? "mono" : undefined}>{v}</dd>
    </div>
  );
}

interface DraftMod {
  workshop_id: string;
  ref: string;
  name: string;
  source: string;
  type: "mod" | "servermod";
  enabled: boolean;
  active_version: string | null;
  latest_version: string | null;
  pinned_version: string | null;
  sync_status: string;
  isNew?: boolean;
}

function toDraftMods(list: ModFull[]): DraftMod[] {
  return list.map((m) => ({
    workshop_id: m.workshop_id,
    ref: m.workshop_id,
    name: m.name,
    source: m.source ?? (m.workshop_id.startsWith("local_") ? "local" : "steam"),
    type: m.type,
    enabled: m.enabled,
    active_version: m.active_version,
    latest_version: m.latest_version,
    pinned_version: m.pinned_version,
    sync_status: m.sync_status,
  }));
}

function countModChanges(serverMods: DraftMod[], draftMods: DraftMod[]): number {
  const serverById = new Map(serverMods.map((m) => [m.workshop_id, m]));
  const draftById = new Map(draftMods.map((m) => [m.workshop_id, m]));
  let changes = 0;

  for (const s of serverMods) {
    if (!draftById.has(s.workshop_id)) changes += 1;
  }
  const serverOrderByType = {
    mod: serverMods.filter((m) => m.type === "mod").map((m) => m.workshop_id),
    servermod: serverMods.filter((m) => m.type === "servermod").map((m) => m.workshop_id),
  };
  const draftOrderByType = {
    mod: draftMods.filter((m) => m.type === "mod").map((m) => m.workshop_id),
    servermod: draftMods.filter((m) => m.type === "servermod").map((m) => m.workshop_id),
  };

  for (const d of draftMods) {
    const s = serverById.get(d.workshop_id);
    if (!s) {
      changes += 1;
      continue;
    }
    const sIdx = serverOrderByType[s.type].indexOf(s.workshop_id);
    const dIdx = draftOrderByType[d.type].indexOf(d.workshop_id);
    if (
      s.type !== d.type ||
      s.enabled !== d.enabled ||
      (s.pinned_version ?? null) !== (d.pinned_version ?? null) ||
      sIdx !== dIdx
    ) {
      changes += 1;
    }
  }
  return changes;
}

function formatApplySummary(res: ApplyInstanceModsResult): string {
  const parts: string[] = [];
  if (res.added > 0) parts.push(`${res.added} adicionado(s)`);
  if (res.removed > 0) parts.push(`${res.removed} removido(s)`);
  if (res.updated > 0) parts.push(`${res.updated} atualizado(s)`);
  if (res.downloads.length > 0) parts.push(`${res.downloads.length} download(s) na fila SteamCMD`);
  const base = parts.length > 0 ? `Alterações aplicadas: ${parts.join(", ")}.` : "Nenhuma alteração pendente para aplicar.";
  return res.config_pending_restart
    ? `${base} Entram em vigor no próximo restart (DayZServer_x64.exe ativo não foi interrompido).`
    : base;
}

function ModsTab({ inst, canEdit, canImportLocal }: { inst: Instance; canEdit: boolean; canImportLocal: boolean }) {
  const qc = useQueryClient();
  const serverMods = useMemo(() => toDraftMods(inst.mods as ModFull[]), [inst.mods]);
  const [draftMods, setDraftMods] = useState<DraftMod[] | null>(null);
  const effectiveMods = draftMods ?? serverMods;
  const pendingCount = useMemo(() => (draftMods ? countModChanges(serverMods, draftMods) : 0), [serverMods, draftMods]);
  const hasPendingChanges = pendingCount > 0;

  const stopped = ["stopped", "crashed", "crash_loop"].includes(inst.runtime.status);
  const [ref, setRef] = useState("");
  const [kind, setKind] = useState<"mod" | "servermod">("mod");
  const [addInputErr, setAddInputErr] = useState<string | null>(null);
  const [applyBanner, setApplyBanner] = useState<string | null>(null);
  const [applyErr, setApplyErr] = useState<{ kind: LocalUiErrorKind; message: string } | null>(null);
  const [relinkRes, setRelinkRes] = useState<RelinkResult | null>(null);
  const [relinkErr, setRelinkErr] = useState<string | null>(null);

  // Mod local: vincular existente no deposito ou importar novo (com slug derivado automaticamente)
  const [selectedLocalId, setSelectedLocalId] = useState("");
  const [localAttachKind, setLocalAttachKind] = useState<"mod" | "servermod">("servermod");
  const [localPath, setLocalPath] = useState("");
  const [localName, setLocalName] = useState("");
  const [localImportKind, setLocalImportKind] = useState<"mod" | "servermod">("servermod");
  const [localBanner, setLocalBanner] = useState<string | null>(null);
  const [localErr, setLocalErr] = useState<{ kind: LocalUiErrorKind; message: string } | null>(null);

  const depotQ = useQuery({
    queryKey: ["depot"],
    queryFn: () => api<DepotVersion[]>("/v1/depot"),
    enabled: canEdit,
  });

  const existingLocalIds = useMemo(() => {
    const ids = new Set<string>();
    for (const v of depotQ.data ?? []) {
      if (v.source === "local") ids.add(v.workshop_id);
    }
    for (const m of effectiveMods) {
      if (m.source === "local" || m.workshop_id.startsWith("local_")) ids.add(m.workshop_id);
    }
    return ids;
  }, [depotQ.data, effectiveMods]);

  const derivedSlug = useMemo(
    () => (localPath.trim() || localName.trim() ? deriveLocalSlug(localName, localPath, existingLocalIds) : ""),
    [localName, localPath, existingLocalIds],
  );

  const localDepotMods = useMemo(() => {
    const attached = new Set(effectiveMods.map((m) => m.workshop_id));
    const byId = new Map<string, { id: string; name: string; version: string; attached: boolean }>();
    for (const v of depotQ.data ?? []) {
      if (v.source !== "local") continue;
      if (!byId.has(v.workshop_id)) {
        byId.set(v.workshop_id, {
          id: v.workshop_id,
          name: v.name || v.workshop_id,
          version: v.version,
          attached: attached.has(v.workshop_id),
        });
      }
    }
    return [...byId.values()].sort((a, b) => a.name.localeCompare(b.name));
  }, [depotQ.data, effectiveMods]);

  const availableLocalMods = useMemo(() => localDepotMods.filter((m) => !m.attached), [localDepotMods]);
  const effectiveLocalId =
    selectedLocalId && availableLocalMods.some((m) => m.id === selectedLocalId)
      ? selectedLocalId
      : (availableLocalMods[0]?.id ?? "");

  const updateDraft = (updater: (cur: DraftMod[]) => DraftMod[]) => {
    setApplyErr(null);
    setApplyBanner(null);
    setDraftMods((prev) => {
      const next = updater(prev ?? serverMods);
      return countModChanges(serverMods, next) === 0 ? null : next;
    });
  };

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["instance", inst.id] });
    void qc.invalidateQueries({ queryKey: ["instances"] });
    void qc.invalidateQueries({ queryKey: ["depot"] });
    void qc.invalidateQueries({ queryKey: ["jobs"] });
  };

  const relink = useMutation({
    mutationFn: () => relinkInstance(inst.id),
    onSuccess: (res) => {
      setRelinkErr(null);
      setRelinkRes(res);
      refresh();
    },
    onError: (e) => {
      setRelinkRes(null);
      setRelinkErr(errText(e));
    },
  });

  const applyMut = useMutation({
    mutationFn: (list: DraftMod[]) => {
      const payload: InstanceModInput[] = list.map((m) => ({
        ref: m.ref,
        type: m.type,
        enabled: m.enabled,
        pinned_version: m.pinned_version,
      }));
      return applyInstanceMods(inst.id, payload);
    },
    onMutate: () => {
      setApplyErr(null);
      setApplyBanner(null);
    },
    onSuccess: (res) => {
      setDraftMods(null);
      setApplyBanner(formatApplySummary(res));
      refresh();
    },
    onError: (e) => {
      const msg = errText(e);
      if (msg) setApplyErr({ kind: errKind(e), message: msg });
    },
  });

  const importLocalToDraftMut = useMutation({
    mutationFn: async () => {
      const slug = deriveLocalSlug(localName, localPath, existingLocalIds);
      const imported = await importLocalMod({
        slug,
        path: localPath.trim(),
        name: localName.trim() || undefined,
      });
      return {
        imported,
        displayName: localName.trim() || slug,
        modType: localImportKind,
      };
    },
    onMutate: () => {
      setLocalErr(null);
      setLocalBanner(null);
    },
    onSuccess: ({ imported, displayName, modType }) => {
      setLocalPath("");
      setLocalName("");
      updateDraft((cur) => {
        if (cur.some((m) => m.workshop_id === imported.workshop_id)) return cur;
        return [
          ...cur,
          {
            workshop_id: imported.workshop_id,
            ref: imported.workshop_id,
            name: displayName,
            source: "local",
            type: modType,
            enabled: true,
            active_version: imported.version,
            latest_version: imported.version,
            pinned_version: null,
            sync_status: "pendente (aplicar)",
            isNew: true,
          },
        ];
      });
      setLocalBanner(
        `Mod local ${imported.workshop_id} (${imported.version}) importado para o depósito e adicionado ao rascunho. Clique em "Aplicar" para gravar na instância.`,
      );
      void qc.invalidateQueries({ queryKey: ["depot"] });
    },
    onError: (e) => {
      const msg = errText(e);
      if (msg) setLocalErr({ kind: errKind(e), message: msg });
    },
  });

  const submitImportLocal = (e: FormEvent) => {
    e.preventDefault();
    const pathErr = validateLocalPathClient(localPath);
    if (pathErr) {
      setLocalErr({ kind: "validation", message: pathErr });
      return;
    }
    importLocalToDraftMut.mutate();
  };

  const attachLocalToDraft = (e: FormEvent) => {
    e.preventDefault();
    if (!effectiveLocalId) return;
    const found = availableLocalMods.find((m) => m.id === effectiveLocalId);
    if (!found) return;
    setLocalErr(null);
    updateDraft((cur) => {
      if (cur.some((m) => m.workshop_id === found.id)) return cur;
      return [
        ...cur,
        {
          workshop_id: found.id,
          ref: found.id,
          name: found.name,
          source: "local",
          type: localAttachKind,
          enabled: true,
          active_version: found.version,
          latest_version: found.version,
          pinned_version: null,
          sync_status: "pendente (aplicar)",
          isNew: true,
        },
      ];
    });
    setSelectedLocalId("");
    setLocalBanner(`Mod local ${found.id} (${found.version}) adicionado ao rascunho. Clique em "Aplicar" para gravar na instância.`);
  };

  const move = (type: "mod" | "servermod", id: string, delta: number) => {
    updateDraft((cur) => {
      const indices: number[] = [];
      cur.forEach((m, idx) => {
        if (m.type === type) indices.push(idx);
      });
      const pos = indices.findIndex((idx) => cur[idx].workshop_id === id);
      const targetPos = pos + delta;
      if (pos < 0 || targetPos < 0 || targetPos >= indices.length) return cur;
      const next = cur.slice();
      const a = indices[pos];
      const b = indices[targetPos];
      [next[a], next[b]] = [next[b], next[a]];
      return next;
    });
  };

  const toggleEnabled = (id: string) => {
    updateDraft((cur) => cur.map((m) => (m.workshop_id === id ? { ...m, enabled: !m.enabled } : m)));
  };

  const togglePin = (id: string) => {
    updateDraft((cur) =>
      cur.map((m) => {
        if (m.workshop_id !== id) return m;
        if (m.pinned_version) return { ...m, pinned_version: null };
        if (!m.active_version) return m;
        return { ...m, pinned_version: m.active_version };
      }),
    );
  };

  const removeFromDraft = (id: string) => {
    updateDraft((cur) => cur.filter((m) => m.workshop_id !== id));
  };

  const addWorkshopToDraft = (e: FormEvent) => {
    e.preventDefault();
    const raw = ref.trim();
    const wid = parseWorkshopRefClient(raw);
    if (!wid) {
      setAddInputErr("Informe um ID numérico ou link válido do Steam Workshop (ex.: 1559212036).");
      return;
    }
    if (effectiveMods.some((m) => m.workshop_id === wid)) {
      setAddInputErr(`O mod ${wid} já está na lista da instância.`);
      return;
    }
    setAddInputErr(null);
    const depotMatch = (depotQ.data ?? []).find((v) => v.workshop_id === wid);
    updateDraft((cur) => [
      ...cur,
      {
        workshop_id: wid,
        ref: raw,
        name: depotMatch?.name || wid,
        source: "steam",
        type: kind,
        enabled: true,
        active_version: depotMatch?.version ?? null,
        latest_version: depotMatch?.version ?? null,
        pinned_version: null,
        sync_status: "pendente (aplicar)",
        isNew: true,
      },
    ]);
    setRef("");
  };

  const discardDraft = () => {
    setDraftMods(null);
    setApplyErr(null);
    setApplyBanner(null);
    setAddInputErr(null);
  };

  return (
    <div className="stack">
      {canEdit && hasPendingChanges && (
        <section className="card" role="region" aria-label="Alterações pendentes de mods">
          <div className="row" style={{ alignItems: "center", justifyContent: "space-between", gap: 12, flexWrap: "wrap" }}>
            <div>
              <strong>{pendingCount} alteração(ões) pendente(s) na lista de mods</strong>
              <p className="muted small">
                Ao aplicar, as mudanças entram em vigor no próximo restart; processos <code className="mono">DayZServer_x64.exe</code> em execução não são interrompidos.
              </p>
            </div>
            <div className="row" style={{ gap: 8 }}>
              <button type="button" className="btn" disabled={applyMut.isPending} onClick={discardDraft}>
                Descartar
              </button>
              <button type="button" className="btn primary-btn" disabled={applyMut.isPending} onClick={() => applyMut.mutate(effectiveMods)}>
                {applyMut.isPending ? "Aplicando…" : "Aplicar"}
              </button>
            </div>
          </div>
          {applyErr && (
            <p className="form-error" role="alert" data-error-kind={applyErr.kind} style={{ marginTop: 10 }}>
              {applyErr.message}
            </p>
          )}
        </section>
      )}
      {applyBanner && (
        <div className="card" role="status">
          <p className="ok small">{applyBanner}</p>
        </div>
      )}
      {!stopped && inst.runtime.config_pending_restart && (
        <div className="card">
          <p className="warn small">
            Há alterações pendentes nesta instância que entrarão em vigor no próximo restart (o processo <code className="mono">DayZServer_x64.exe</code> ativo permanece em execução).
          </p>
        </div>
      )}
      {canEdit && (
        <div className="card">
          <div className="row" style={{ alignItems: "center", justifyContent: "space-between", gap: 12 }}>
            <div>
              <h2>Junctions de mods</h2>
              <p className="muted small">
                {stopped
                  ? hasPendingChanges
                    ? "Aplique ou descarte as alterações pendentes antes de recriar os links NTFS."
                    : "Reconstrói os links NTFS em server/ a partir do depósito. Mods pendentes são listados sem interromper os demais."
                  : "Instância em execução: pare o servidor para recriar links sem interferir no DayZServer_x64.exe."}
              </p>
            </div>
            <button
              type="button"
              className="btn"
              disabled={!stopped || relink.isPending || hasPendingChanges}
              title={
                !stopped
                  ? "Pare a instância para recriar os links de mods"
                  : hasPendingChanges
                    ? "Aplique ou descarte as alterações pendentes antes de recriar os links"
                    : "Recria as junctions NTFS dos mods habilitados"
              }
              onClick={() => relink.mutate()}
            >
              {relink.isPending ? "Recriando…" : "Recriar Links"}
            </button>
          </div>
          {relinkRes && (
            <div role="status" style={{ marginTop: 10 }}>
              <p className="ok small">{formatRelinkResult(relinkRes)}</p>
              {relinkRes.pending.length > 0 && (
                <ul className="muted small" style={{ marginTop: 6, paddingLeft: 18 }}>
                  {relinkRes.pending.map((p) => (
                    <li key={p.workshop_id} className="mono">
                      @{p.workshop_id}: {pendingReasonLabel(p.reason)}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}
          {relinkErr && (
            <p className="form-error" role="alert" style={{ marginTop: 10 }}>
              {relinkErr}
            </p>
          )}
        </div>
      )}
      {(["mod", "servermod"] as const).map((type) => {
        const group = effectiveMods.filter((m) => m.type === type);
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
                    <th>Ativo</th>
                    <th>Mod</th>
                    <th>Versão ativa</th>
                    <th>Mais recente</th>
                    <th>Situação</th>
                    <th aria-label="Ações" />
                  </tr>
                </thead>
                <tbody>
                  {group.map((m, idx) => {
                    const wsUrl = workshopItemUrl(m.workshop_id, m.source);
                    return (
                      <tr key={m.workshop_id}>
                        <td className="mono">{idx + 1}</td>
                        <td>
                          {canEdit ? (
                            <input
                              type="checkbox"
                              checked={m.enabled}
                              aria-label={`Habilitar ${m.name || m.workshop_id}`}
                              disabled={applyMut.isPending}
                              onChange={() => toggleEnabled(m.workshop_id)}
                            />
                          ) : m.enabled ? (
                            "sim"
                          ) : (
                            "não"
                          )}
                        </td>
                        <td>
                          {wsUrl ? (
                            <strong>
                              <a href={wsUrl} target="_blank" rel="noopener noreferrer" className="strong-link" title="Abrir no Steam Workshop">
                                {m.name || m.workshop_id}
                              </a>
                            </strong>
                          ) : (
                            <strong>{m.name || m.workshop_id}</strong>
                          )}
                          <div className="mono small muted">@{m.workshop_id}</div>
                        </td>
                        <td className="mono small">
                          {m.active_version ?? "—"}
                          {m.pinned_version && <span className="chip">fixada</span>}
                        </td>
                        <td className="mono small">{m.latest_version ?? "—"}</td>
                        <td>
                          {!m.enabled && <span className="badge idle">desabilitado</span>} {m.sync_status}
                        </td>
                        <td className="row-actions">
                          {canEdit && (
                            <>
                              <button type="button" className="btn icon" aria-label={`Subir ${m.name || m.workshop_id}`} disabled={idx === 0 || applyMut.isPending} onClick={() => move(type, m.workshop_id, -1)}>
                                ↑
                              </button>
                              <button type="button" className="btn icon" aria-label={`Descer ${m.name || m.workshop_id}`} disabled={idx === group.length - 1 || applyMut.isPending} onClick={() => move(type, m.workshop_id, 1)}>
                                ↓
                              </button>
                              {m.pinned_version ? (
                                <button type="button" className="btn" disabled={applyMut.isPending} onClick={() => togglePin(m.workshop_id)}>
                                  Desafixar
                                </button>
                              ) : (
                                <button type="button" className="btn" disabled={applyMut.isPending || !m.active_version} onClick={() => togglePin(m.workshop_id)}>
                                  Fixar
                                </button>
                              )}
                              <button type="button" className="btn" disabled={applyMut.isPending} onClick={() => removeFromDraft(m.workshop_id)}>
                                Remover
                              </button>
                            </>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
          </div>
        );
      })}
      {canEdit && (
        <form className="card inline-form" onSubmit={addWorkshopToDraft}>
          <h2>Adicionar mod</h2>
          <input value={ref} onChange={(e) => setRef(e.target.value)} placeholder="ID ou link do Workshop" aria-label="ID ou link do Workshop" required />
          <select value={kind} onChange={(e) => setKind(e.target.value as "mod" | "servermod")} aria-label="Tipo">
            <option value="mod">mod</option>
            <option value="servermod">servermod</option>
          </select>
          <button type="submit" className="btn primary-btn" disabled={applyMut.isPending}>
            Adicionar à lista
          </button>
          <p className="muted small full">
            As alterações ficam no rascunho até clicar em <strong>Aplicar</strong>. Se a versão ainda não está no depósito, o download entra na Fila SteamCMD e passa a valer no próximo boot.
          </p>
          {addInputErr && <p className="form-error full">{addInputErr}</p>}
        </form>
      )}
      {canEdit && (
        <section className="card stack" aria-labelledby="local-mods-card-title">
          <div>
            <h2 id="local-mods-card-title">Mod local</h2>
            <p className="muted small">
              Vincule um mod local já publicado no depósito (ou importe uma nova pasta local para o depósito imutável). Nunca interrompe nem reinicia <code className="mono">DayZServer_x64.exe</code> em execução.
            </p>
          </div>
          <form className="inline-form" onSubmit={attachLocalToDraft}>
            <select
              aria-label="Mod local do depósito"
              value={effectiveLocalId}
              onChange={(e) => setSelectedLocalId(e.target.value)}
              disabled={availableLocalMods.length === 0 || applyMut.isPending}
            >
              {availableLocalMods.length === 0 ? (
                <option value="">
                  {localDepotMods.length > 0 ? "Todos os mods locais do depósito já estão vinculados" : "Nenhum mod local disponível no depósito"}
                </option>
              ) : (
                availableLocalMods.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name} (@{m.id} · {m.version})
                  </option>
                ))
              )}
            </select>
            <select
              aria-label="Tipo do mod local"
              value={localAttachKind}
              onChange={(e) => setLocalAttachKind(e.target.value as "mod" | "servermod")}
              disabled={applyMut.isPending}
            >
              <option value="mod">mod</option>
              <option value="servermod">servermod</option>
            </select>
            <button type="submit" className="btn" disabled={!effectiveLocalId || applyMut.isPending}>
              Vincular mod local
            </button>
          </form>
          {canImportLocal && (
            <form className="inline-form" onSubmit={submitImportLocal}>
              <h3 className="full" style={{ margin: "6px 0 0", fontSize: "0.95rem" }}>
                Importar novo mod local e adicionar à lista
              </h3>
              <input
                value={localPath}
                onChange={(e) => setLocalPath(e.target.value)}
                placeholder="Caminho absoluto (ex.: D:\ModsLocais\Tweaks)"
                aria-label="Caminho do mod local"
                autoComplete="off"
                disabled={importLocalToDraftMut.isPending || applyMut.isPending}
                required
              />
              <input
                value={localName}
                onChange={(e) => setLocalName(e.target.value)}
                placeholder="Nome (opcional)"
                aria-label="Nome do mod local"
                autoComplete="off"
                disabled={importLocalToDraftMut.isPending || applyMut.isPending}
              />
              <select
                aria-label="Tipo ao importar mod local"
                value={localImportKind}
                onChange={(e) => setLocalImportKind(e.target.value as "mod" | "servermod")}
                disabled={importLocalToDraftMut.isPending || applyMut.isPending}
              >
                <option value="mod">mod</option>
                <option value="servermod">servermod</option>
              </select>
              <button type="submit" className="btn primary-btn" disabled={importLocalToDraftMut.isPending || applyMut.isPending}>
                {importLocalToDraftMut.isPending ? "Importando…" : "Importar e vincular"}
              </button>
              {derivedSlug && (
                <p className="muted small full">
                  ID gerado automaticamente: <code className="mono">local_{derivedSlug}</code>
                </p>
              )}
            </form>
          )}
          {localBanner && (
            <p className="ok small" role="status">
              {localBanner}
            </p>
          )}
          {localErr && (
            <p className="form-error" role="alert" data-error-kind={localErr.kind}>
              {localErr.message}
            </p>
          )}
        </section>
      )}
    </div>
  );
}

const secretKeys = ["password", "admin_password", "rcon_password"];

function MissionBadge({ label, present, storage }: { label: string; present: boolean; storage?: boolean }) {
  const tone = present ? "ok" : storage ? "neutral" : "warn";
  const statusText = present ? "presente" : "ausente";
  return (
    <span className={`badge mission-badge ${tone}`} title={`${label}: ${statusText}`}>
      <span className="dot" />
      <code className="mono">{label}</code>
      <span className="mission-badge-state">{statusText}</span>
    </span>
  );
}

function MissionCard({
  id,
  canEdit,
  hasUnsavedConfig,
  pendingRestart,
}: {
  id: string;
  canEdit: boolean;
  hasUnsavedConfig: boolean;
  pendingRestart: boolean;
}) {
  const qc = useQueryClient();
  const { withOTP } = useDialogs();
  const missionsQ = useQuery({
    queryKey: ["instance", id, "missions"],
    queryFn: () => getInstanceMissions(id),
  });
  const [picked, setPicked] = useState<string | null>(null);
  const [lastSaved, setLastSaved] = useState<SetInstanceMissionResponse | null>(null);
  const [submitErr, setSubmitErr] = useState<unknown>(null);

  const setMissionMut = useMutation({
    mutationFn: (mission: string) => withOTP((otp) => setInstanceMission(id, mission, otp)),
    onMutate: () => {
      setSubmitErr(null);
    },
    onSuccess: (res) => {
      setPicked(res.mission);
      setLastSaved(res);
      void qc.invalidateQueries({ queryKey: ["instance", id] });
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 0 && err.message === "cancelado") return;
      setSubmitErr(err);
    },
  });

  const data = missionsQ.data;
  const missions = data?.missions ?? [];
  const current = data?.current ?? "";
  const selected =
    picked !== null && missions.some((m) => m.name === picked)
      ? picked
      : missions.some((m) => m.name === current)
        ? current
        : "";
  const selectedInfo = missions.find((m) => m.name === selected) ?? null;
  const hasDraft = Boolean(data?.has_content_draft);
  const isSameMission = !selected || selected === current;
  const canSubmit = canEdit && !hasUnsavedConfig && !hasDraft && !isSameMission && !setMissionMut.isPending;

  return (
    <section className="card stack mission-card" aria-labelledby="mission-card-title">
      <div className="mission-head">
        <div>
          <h2 id="mission-card-title">
            Diretório da missão (<code className="mono">mpmissions</code>)
          </h2>
          <p className="muted small">Operação exclusiva e isolada dos demais parâmetros da instância.</p>
        </div>
        {current && (
          <span className="chip mission-current">
            Ativa: <strong>{current}</strong>
          </span>
        )}
      </div>

      {missionsQ.isLoading && <p className="muted">Carregando pastas de missão…</p>}
      {missionsQ.isError && (
        <div className="mission-banner bad-banner" role="alert">
          {errText(missionsQ.error)}
        </div>
      )}

      {data && (
        <>
          {!canEdit && (
            <p className="mission-banner info-banner">
              Modo somente leitura: requer permissão <strong>Admin</strong> ou superior para alterar o diretório da missão.
            </p>
          )}

          <div className="mission-controls">
            <label className="mission-select-label">
              Pasta em <code className="mono">server/mpmissions/</code>
              <select
                aria-label="Diretório da missão"
                value={selected}
                onChange={(e) => {
                  setPicked(e.target.value);
                  setLastSaved(null);
                  setSubmitErr(null);
                }}
                disabled={!canEdit || hasDraft || setMissionMut.isPending || missions.length === 0}
              >
                {missions.length === 0 && <option value="">Nenhuma pasta encontrada em mpmissions/</option>}
                {missions.length > 0 && !selected && <option value="">Selecione uma pasta…</option>}
                {missions.map((m) => (
                  <option key={m.name} value={m.name}>
                    {m.name}
                    {m.name === current ? " (ativa)" : ""}
                  </option>
                ))}
              </select>
            </label>

            {canEdit && (
              <button
                type="button"
                className="btn primary-btn mission-submit-btn"
                disabled={!canSubmit}
                onClick={() => setMissionMut.mutate(selected)}
              >
                {setMissionMut.isPending ? "Alterando…" : "Alterar diretório da missão"}
              </button>
            )}
          </div>

          {selectedInfo && (
            <div className="mission-integrity" aria-label="Integridade da pasta selecionada">
              <span className="small muted">
                Integridade de <code className="mono">{selectedInfo.name}</code>:
              </span>
              <div className="chips">
                <MissionBadge label="init.c" present={selectedInfo.has_init} />
                <MissionBadge label="cfgeconomycore.xml" present={selectedInfo.has_economy_core} />
                <MissionBadge label="db/types.xml" present={selectedInfo.has_types} />
                <MissionBadge label="storage_1" present={selectedInfo.has_storage} storage />
              </div>
            </div>
          )}

          {canEdit && hasUnsavedConfig && (
            <div className="mission-banner warn-banner" role="alert">
              <strong>Alterações pendentes no formulário geral:</strong> Salve ou descarte as demais alterações de configuração antes de trocar a missão.
            </div>
          )}

          {hasDraft && (
            <div className="mission-banner warn-banner" role="alert">
              <strong>Rascunho ativo no Editor de Conteúdo:</strong> Publique ou descarte o rascunho antes de trocar o diretório da missão.{" "}
              <Link to={`/content/${encodeURIComponent(id)}/publish`}>Ir para publicação de conteúdo</Link>
            </div>
          )}

          <div className="mission-lifecycle-note">
            <p className="small">
              <strong>Ciclo de vida e persistência (<code>storage_1</code>):</strong> A alteração vale apenas no{" "}
              <strong>próximo restart</strong> do servidor — o processo em execução não é parado nem reiniciado automaticamente. O diretório{" "}
              <code>storage_1</code> permanece vinculado à pasta da missão anterior (não é movido nem apagado automaticamente). Utilize a aba{" "}
              <Link to="/ops/backups">Backups</Link> antes de realizar a troca.
            </p>
          </div>

          {(lastSaved || pendingRestart) && (
            <div className="card success-banner mission-pending-banner" role="status">
              <div>
                <strong>Restart pendente</strong>
                <p className="small">
                  {lastSaved
                    ? `Diretório da missão alterado de ${lastSaved.previous_mission} para ${lastSaved.mission} (revisão r${lastSaved.rev}). O servidor não foi reiniciado automaticamente; a nova missão entra em vigor no próximo restart.`
                    : "Há alterações pendentes que só entram em vigor no próximo restart do servidor."}
                </p>
              </div>
            </div>
          )}

          {errText(submitErr) && (
            <p className="mission-banner bad-banner" role="alert">
              {errText(submitErr)}
            </p>
          )}
        </>
      )}
    </section>
  );
}

function ConfigTab({ id, canEdit }: { id: string; canEdit: boolean }) {
  const qc = useQueryClient();
  const { withOTP } = useDialogs();
  const cfg = useQuery({ queryKey: ["instance", id, "config"], queryFn: () => api<Settings>(`/v1/instances/${id}/config`) });
  const hist = useQuery({ queryKey: ["instance", id, "history"], queryFn: () => api<Revision[]>(`/v1/instances/${id}/config/history`) });
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const [reason, setReason] = useState("");
  const [joinPassword, setJoinPassword] = useState("");
  const [joinPwErr, setJoinPwErr] = useState<unknown>(null);
  const [joinPwMsg, setJoinPwMsg] = useState<string | null>(null);
  const [autoRestartErr, setAutoRestartErr] = useState<unknown>(null);
  const [autoRestartMsg, setAutoRestartMsg] = useState<string | null>(null);
  const isGeneralDirty = key !== "" || value !== "" || reason !== "" || joinPassword !== "";

  const set = useMutation({
    mutationFn: () => withOTP((otp) => api(`/v1/instances/${id}/config`, { method: "POST", body: { set: [`${key}=${value}`], reason }, otp })),
    onSuccess: () => {
      setKey("");
      setValue("");
      setReason("");
      void qc.invalidateQueries({ queryKey: ["instance", id] });
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
  });

  const joinPasswordMut = useMutation({
    mutationFn: (nextPassword: string) =>
      withOTP((otp) =>
        api<{ rev: number; pending_restart: boolean }>(`/v1/instances/${id}/config`, {
          method: "POST",
          body: {
            set: [`password=${nextPassword}`],
            reason: nextPassword === "" ? "remover senha de entrada" : "atualizar senha de entrada",
          },
          otp,
        }),
      ),
    onMutate: () => {
      setJoinPwErr(null);
      setJoinPwMsg(null);
    },
    onSuccess: (res, nextPassword) => {
      setJoinPassword("");
      const action = nextPassword === "" ? "Senha de entrada removida" : "Senha de entrada atualizada";
      setJoinPwMsg(
        res.pending_restart
          ? `${action} (r${res.rev}). Entra em vigor no próximo restart; o servidor ativo não foi reiniciado.`
          : `${action} (r${res.rev}).`,
      );
      void qc.invalidateQueries({ queryKey: ["instance", id] });
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 0 && err.message === "cancelado") return;
      setJoinPwErr(err);
    },
  });

  const autoRestartMut = useMutation({
    mutationFn: (enabled: boolean) =>
      api<{ rev: number; pending_restart: boolean }>(`/v1/instances/${id}/config`, {
        method: "POST",
        body: {
          set: [`auto_restart=${enabled ? "true" : "false"}`],
          reason: enabled ? "ligar auto restart no arranque" : "desligar auto restart no arranque",
        },
      }),
    onMutate: () => {
      setAutoRestartErr(null);
      setAutoRestartMsg(null);
    },
    onSuccess: (res, enabled) => {
      setAutoRestartMsg(
        enabled
          ? `Auto restart no arranque ligado (r${res.rev}).`
          : `Auto restart no arranque desligado (r${res.rev}): a instância só iniciará manualmente.`,
      );
      void qc.invalidateQueries({ queryKey: ["instance", id] });
      void qc.invalidateQueries({ queryKey: ["instances"] });
    },
    onError: (err) => {
      setAutoRestartErr(err);
    },
  });

  if (cfg.isError) return <div className="card alert">{errText(cfg.error)}</div>;
  if (!cfg.data) return <div className="muted">Carregando…</div>;
  const s = cfg.data.snapshot;
  const autoRestart = Boolean(s.instance.auto_restart);
  const serverEntries = Object.entries(s.server_cfg).filter(([k]) => k !== "extra");
  const hostnameEntry = serverEntries.find(([k]) => k === "hostname");
  const otherServerEntries = serverEntries.filter(([k]) => k !== "hostname");
  const instanceEntries = Object.entries(s.instance).filter(([k]) => k !== "auto_restart");
  const show = (v: unknown) => (v === null || v === undefined ? "—" : typeof v === "object" ? JSON.stringify(v) : String(v));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    set.mutate();
  };
  const renderConfigRow = ([k, v]: [string, unknown]) => (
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
  );
  return (
    <div className="stack">
      <MissionCard id={id} canEdit={canEdit} hasUnsavedConfig={isGeneralDirty} pendingRestart={cfg.data.pending_restart} />
      <div className="detail-grid">
        <div className="card table-card span-2">
          <h2>Valores no banco</h2>
          {cfg.data.pending_restart && <p className="warn">Há alterações que só valem no próximo restart.</p>}
          <table className="table">
            <tbody>
              {hostnameEntry && renderConfigRow(hostnameEntry)}
              <tr key="join_password" className="config-special-row">
                <td className="small">
                  <strong>Senha de entrada</strong>
                  <div className="mono small muted">password (serverDZ.cfg)</div>
                </td>
                <td colSpan={2}>
                  <div className="config-inline-block">
                    <div className="config-inline-head">
                      <span className={`badge ${s.secrets.has_password ? "ok" : "neutral"}`}>
                        <span className="dot" />
                        {s.secrets.has_password ? `Definida (v${s.secrets.password_ver})` : "Sem senha"}
                      </span>
                      <span className="small muted">
                        Distinta de <code className="mono">passwordAdmin</code> e RCon/BattlEye. Nunca é exibida após salva.
                      </span>
                    </div>
                    {canEdit && (
                      <div className="config-password-controls">
                        <input
                          type="password"
                          aria-label="Senha de entrada"
                          placeholder={s.secrets.has_password ? "Nova senha de entrada…" : "Definir senha de entrada…"}
                          value={joinPassword}
                          onChange={(e) => {
                            setJoinPassword(e.target.value);
                            if (joinPwErr) setJoinPwErr(null);
                            if (joinPwMsg) setJoinPwMsg(null);
                          }}
                          autoComplete="new-password"
                          disabled={joinPasswordMut.isPending}
                        />
                        <button
                          type="button"
                          className="btn primary-btn"
                          disabled={!joinPassword || joinPasswordMut.isPending}
                          onClick={() => joinPasswordMut.mutate(joinPassword)}
                        >
                          {joinPasswordMut.isPending ? "Salvando…" : s.secrets.has_password ? "Alterar senha" : "Definir senha"}
                        </button>
                        {s.secrets.has_password && (
                          <button
                            type="button"
                            className="btn"
                            disabled={joinPasswordMut.isPending}
                            onClick={() => joinPasswordMut.mutate("")}
                          >
                            Remover senha
                          </button>
                        )}
                        {joinPassword !== "" && (
                          <button
                            type="button"
                            className="btn"
                            disabled={joinPasswordMut.isPending}
                            onClick={() => {
                              setJoinPassword("");
                              setJoinPwErr(null);
                            }}
                          >
                            Limpar
                          </button>
                        )}
                      </div>
                    )}
                    {canEdit && <p className="small muted config-inline-note">Alterar ou remover a senha de entrada exige código TOTP e aplica no próximo restart.</p>}
                    {joinPwMsg && (
                      <p className="ok small config-inline-note" role="status">
                        {joinPwMsg}
                      </p>
                    )}
                    {errText(joinPwErr) && (
                      <p className="form-error config-inline-note" role="alert">
                        {errText(joinPwErr)}
                      </p>
                    )}
                  </div>
                </td>
              </tr>
              <tr key="auto_restart" className="config-special-row">
                <td className="small">
                  <strong>Auto restart (arranque)</strong>
                  <div className="mono small muted">auto_restart</div>
                </td>
                <td colSpan={2}>
                  <div className="config-inline-block">
                    <div className="config-switch-row">
                      <span className={`badge ${autoRestart ? "ok" : "neutral"}`}>
                        <span className="dot" />
                        {autoRestart ? "Ligado" : "Desligado (somente manual)"}
                      </span>
                      {canEdit && (
                        <button
                          type="button"
                          role="switch"
                          aria-checked={autoRestart}
                          aria-label="Auto restart no arranque (host/serviço)"
                          className={`btn config-switch-btn ${autoRestart ? "on" : "off"}`}
                          disabled={autoRestartMut.isPending}
                          onClick={() => autoRestartMut.mutate(!autoRestart)}
                        >
                          {autoRestartMut.isPending ? "Salvando…" : autoRestart ? "Desligar" : "Ligar"}
                        </button>
                      )}
                    </div>
                    <p className="small muted config-inline-note">
                      Desligado: a instância só inicia manualmente, independente de restart do serviço ou do host. Alterar esta opção não reinicia servidores em execução.
                    </p>
                    {autoRestartMsg && (
                      <p className="ok small config-inline-note" role="status">
                        {autoRestartMsg}
                      </p>
                    )}
                    {errText(autoRestartErr) && (
                      <p className="form-error config-inline-note" role="alert">
                        {errText(autoRestartErr)}
                      </p>
                    )}
                  </div>
                </td>
              </tr>
              {otherServerEntries.map(renderConfigRow)}
              {instanceEntries.map(renderConfigRow)}
              <tr>
                <td className="mono small">senhas admin / rcon</td>
                <td className="small muted">
                  admin v{s.secrets.admin_password_ver} · rcon v{s.secrets.rcon_password_ver}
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
              <div className="form-actions">
                <button type="submit" className="btn primary-btn" disabled={!key || set.isPending}>
                  Salvar
                </button>
                {isGeneralDirty && (
                  <button
                    type="button"
                    className="btn"
                    disabled={set.isPending}
                    onClick={() => {
                      setKey("");
                      setValue("");
                      setReason("");
                    }}
                  >
                    Descartar
                  </button>
                )}
              </div>
              {errText(set.error) && <p className="form-error">{errText(set.error)}</p>}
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
    </div>
  );
}