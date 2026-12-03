import { useEffect, useRef, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router";
import {
  api,
  ApiError,
  getServiceConfig,
  updateServiceConfig,
  type ServiceConfigResponse,
  type ServiceConfigUpdatePayload,
  type ServicePolicyKey,
  type ServicePolicyView,
  type ServiceStatus,
  type ServiceSubsystem,
} from "../api";
import { useAuth } from "../auth";
import { atLeast } from "../roles";
import { duration, hhmm } from "../format";
import { useDialogs } from "../components/Dialogs";
import { DaemonUptime } from "../components/ClockLeaves";
import { BrandLogo } from "../components/BrandLogo";

type PendingAction = "restart" | "stop" | null;

interface ReconnectBaseline {
  action: "restart" | "stop";
  pid: number;
  startedAt: number;
  sawDisconnect: boolean;
}

interface SuccessNotice {
  title: string;
  detail?: string;
}

interface ClassifiedError {
  kind: "auth" | "unavailable" | "other";
  title: string;
  message: string;
}

const policyMeta: Record<ServicePolicyKey, { label: string; unit: string; hint: string }> = {
  client_update_max_delay_sec: {
    label: "Atraso máximo de rollout",
    unit: "segundos",
    hint: "Prazo máximo para aplicar mods de cliente/servidor no modo scheduled (0 = imediato).",
  },
  depot_keep_versions: {
    label: "Versões mantidas no depósito",
    unit: "versões",
    hint: "Versões recentes preservadas por mod durante o GC do depósito.",
  },
  log_retention_days: {
    label: "Retenção de logs",
    unit: "dias",
    hint: "Idade máxima de arquivos .RPT/.ADM/script_*.log antes da limpeza diária.",
  },
  wipe_retention_days: {
    label: "Retenção de snapshots de wipe",
    unit: "dias",
    hint: "Idade máxima de snapshots de wipe mantidos em disco (o mais recente permanece).",
  },
  steamcmd_retries: {
    label: "Retentativas do SteamCMD",
    unit: "tentativas",
    hint: "Novas tentativas automáticas em falhas transitórias do SteamCMD.",
  },
};

function classifyServiceError(e: unknown): ClassifiedError | null {
  if (!e) return null;
  if (e instanceof ApiError) {
    if (e.message === "cancelado") return null;
    if (e.status === 401 || e.status === 403) {
      return {
        kind: "auth",
        title: "Acesso restrito",
        message: e.message || "Sua conta não possui permissão para esta operação ou sua sessão expirou.",
      };
    }
    if (e.status >= 500) {
      return {
        kind: "unavailable",
        title: "Serviço indisponível",
        message: `Falha temporária no ordd (HTTP ${e.status}): ${e.message}. As instâncias DayZ em execução continuam online.`,
      };
    }
    return {
      kind: "other",
      title: "Erro na operação",
      message: e.message,
    };
  }
  return {
    kind: "unavailable",
    title: "Serviço sem resposta",
    message: "Falha de comunicação com o ordd (rede ou timeout). As instâncias DayZ em execução continuam online.",
  };
}

function formatPolicyValue(key: ServicePolicyKey, value: number): string {
  switch (key) {
    case "client_update_max_delay_sec":
      return value === 0 ? "0s (imediato)" : `${value}s (${duration(value * 1000)})`;
    case "depot_keep_versions":
      return `${value} versão(ões)`;
    case "log_retention_days":
    case "wipe_retention_days":
      return `${value} dia(s)`;
    case "steamcmd_retries":
      return `${value} tentativa(s)`;
  }
}

function formatPolicyRange(p: ServicePolicyView): string {
  return p.allow_zero ? `0 ou ${p.min}..${p.max}` : `${p.min}..${p.max}`;
}

function isPolicyValueValid(p: ServicePolicyView, value: number): boolean {
  if (!Number.isInteger(value)) return false;
  if (p.allow_zero && value === 0) return true;
  return value >= p.min && value <= p.max;
}

export function Services() {
  const { me } = useAuth();
  const qc = useQueryClient();
  const { confirm, withOTP } = useDialogs();
  const isOwner = atLeast(me?.global_role, "owner");
  const isAdmin = atLeast(me?.global_role, "admin");
  const [pendingAction, setPendingAction] = useState<PendingAction>(null);
  const [successNotice, setSuccessNotice] = useState<SuccessNotice | null>(null);
  const baselineRef = useRef<ReconnectBaseline | null>(null);
  const [actionErr, setActionErr] = useState<ClassifiedError | null>(null);
  const [refreshingDoctor, setRefreshingDoctor] = useState(false);

  const [policyDrafts, setPolicyDrafts] = useState<Partial<Record<ServicePolicyKey, string>>>({});
  const [dirtyKeys, setDirtyKeys] = useState<Record<string, boolean>>({});
  const [policyValidationErr, setPolicyValidationErr] = useState<string | null>(null);
  const [policyNotice, setPolicyNotice] = useState<string | null>(null);

  const reconnecting = pendingAction !== null;

  const q = useQuery({
    queryKey: ["service", "status"],
    queryFn: () => api<ServiceStatus>("/v1/service/status"),
    enabled: isAdmin,
    refetchInterval: reconnecting ? 2_000 : 15_000,
  });

  const configQ = useQuery({
    queryKey: ["service", "config"],
    queryFn: getServiceConfig,
    enabled: isAdmin,
    refetchInterval: reconnecting ? false : 30_000,
  });

  const policies = Array.isArray(configQ.data?.policies) ? configQ.data.policies : [];

  useEffect(() => {
    if (policies.length === 0) return;
    setPolicyDrafts((prev) => {
      let changed = false;
      const next = { ...prev };
      for (const p of policies) {
        if (!dirtyKeys[p.key]) {
          const sv = String(p.value);
          if (next[p.key] !== sv) {
            next[p.key] = sv;
            changed = true;
          }
        }
      }
      return changed ? next : prev;
    });
  }, [policies, dirtyKeys]);

  useEffect(() => {
    if (!pendingAction) return;
    if (q.isError) {
      // ADR-08: 401/403 indica acesso restrito/sessao expirada, nunca desconexao do daemon.
      if (q.error instanceof ApiError && (q.error.status === 401 || q.error.status === 403)) {
        baselineRef.current = null;
        setPendingAction(null);
        setActionErr(classifyServiceError(q.error));
        return;
      }
      if (baselineRef.current) {
        baselineRef.current.sawDisconnect = true;
      } else {
        baselineRef.current = { action: pendingAction, pid: 0, startedAt: 0, sawDisconnect: true };
      }
      return;
    }
    if (q.isSuccess && q.data) {
      const base = baselineRef.current;
      const changed = base !== null && (q.data.process.pid !== base.pid || q.data.process.started_at !== base.startedAt);
      if (changed || base?.sawDisconnect) {
        const newPid = q.data.process.pid;
        const prevPid = base?.pid ?? 0;
        const action = base?.action ?? pendingAction;
        baselineRef.current = null;
        setPendingAction(null);
        if (action === "restart") {
          setSuccessNotice({
            title:
              prevPid > 0
                ? `ToxicLoopZDaemon reiniciado com sucesso (PID ${prevPid} -> ${newPid}).`
                : `ToxicLoopZDaemon reiniciado com sucesso (PID ${newPid}).`,
            detail: "As instâncias DayZ em execução permaneceram online.",
          });
        } else {
          setSuccessNotice({
            title: `ToxicLoopZDaemon reconectado com sucesso (PID ${newPid}).`,
            detail: "O serviço voltou a responder normalmente.",
          });
        }
      }
    }
  }, [pendingAction, q.isError, q.error, q.isSuccess, q.data, q.dataUpdatedAt]);

  const subOp = useMutation({
    mutationFn: async ({ sub, action }: { sub: ServiceSubsystem; action: "start" | "stop" }) => {
      if (action === "stop" && sub.requires_mfa_stop) {
        return withOTP((otp) => api<ServiceSubsystem>(`/v1/service/subsystems/${sub.id}/stop`, { method: "POST", otp }));
      }
      return api<ServiceSubsystem>(`/v1/service/subsystems/${sub.id}/${action}`, { method: "POST" });
    },
    onSuccess: () => {
      setActionErr(null);
      void qc.invalidateQueries({ queryKey: ["service", "status"] });
    },
    onError: (e) => {
      const info = classifyServiceError(e);
      if (info) setActionErr(info);
    },
  });

  const policyOp = useMutation({
    mutationFn: (payload: ServiceConfigUpdatePayload) => updateServiceConfig(payload),
    onSuccess: (updated, payload) => {
      qc.setQueryData<ServiceConfigResponse>(["service", "config"], updated);
      const nextDrafts: Partial<Record<ServicePolicyKey, string>> = {};
      for (const p of updated.policies) {
        nextDrafts[p.key] = String(p.value);
      }
      setPolicyDrafts(nextDrafts);
      setDirtyKeys({});
      setPolicyValidationErr(null);
      if (payload.reset_all) {
        setPolicyNotice("Todas as políticas foram restauradas para os padrões do ord.toml (sem reiniciar instâncias DayZ).");
      } else if (payload.reset && payload.reset.length > 0 && Object.keys(payload).length === 1) {
        setPolicyNotice(`Política ${payload.reset.join(", ")} restaurada para o padrão do ord.toml (sem reiniciar instâncias DayZ).`);
      } else {
        setPolicyNotice("Políticas operacionais atualizadas em memória e persistidas em ord.db (sem reiniciar instâncias DayZ).");
      }
    },
    onError: () => {
      setPolicyNotice(null);
    },
  });

  const handleRestart = async () => {
    const ok = await confirm({
      title: "Reiniciar ToxicLoopZDaemon?",
      message: "O daemon será reiniciado via helper destacado (restart-self). As instâncias DayZ em execução NÃO serão encerradas e o painel reconectará automaticamente.",
      confirmLabel: "Reiniciar Serviço",
    });
    if (!ok) return;
    try {
      setActionErr(null);
      setSuccessNotice(null);
      baselineRef.current = {
        action: "restart",
        pid: q.data?.process.pid ?? 0,
        startedAt: q.data?.process.started_at ?? 0,
        sawDisconnect: false,
      };
      await withOTP((otp) => api("/v1/service/restart", { method: "POST", otp }));
      setPendingAction("restart");
    } catch (e) {
      baselineRef.current = null;
      const info = classifyServiceError(e);
      if (info) setActionErr(info);
    }
  };

  const handleStop = async () => {
    const ok = await confirm({
      title: "Parar ToxicLoopZDaemon?",
      message: "O painel web e a API ficarão indisponíveis até que o serviço seja iniciado novamente no servidor Windows. As instâncias DayZ em execução permanecerão online.",
      typed: "ToxicLoopZDaemon",
      danger: true,
      confirmLabel: "Parar Serviço",
    });
    if (!ok) return;
    try {
      setActionErr(null);
      setSuccessNotice(null);
      baselineRef.current = {
        action: "stop",
        pid: q.data?.process.pid ?? 0,
        startedAt: q.data?.process.started_at ?? 0,
        sawDisconnect: false,
      };
      await withOTP((otp) => api("/v1/service/stop", { method: "POST", otp }));
      setPendingAction("stop");
    } catch (e) {
      baselineRef.current = null;
      const info = classifyServiceError(e);
      if (info) setActionErr(info);
    }
  };

  const handleRefreshDoctor = async () => {
    setRefreshingDoctor(true);
    try {
      const data = await api<ServiceStatus>("/v1/service/status?refresh_doctor=1");
      qc.setQueryData(["service", "status"], data);
      setActionErr(null);
    } catch (e) {
      const info = classifyServiceError(e);
      if (info) setActionErr(info);
    } finally {
      setRefreshingDoctor(false);
    }
  };

  const handleSavePolicies = (e: FormEvent) => {
    e.preventDefault();
    setPolicyNotice(null);
    const payload: ServiceConfigUpdatePayload = {};
    let count = 0;

    for (const p of policies) {
      const raw = (policyDrafts[p.key] ?? String(p.value)).trim();
      if (raw === "") {
        setPolicyValidationErr(`Informe um valor inteiro para ${p.key} (${formatPolicyRange(p)}).`);
        return;
      }
      const num = Number(raw);
      if (!isPolicyValueValid(p, num)) {
        setPolicyValidationErr(`Valor inválido para ${p.key}: deve respeitar a faixa ${formatPolicyRange(p)}.`);
        return;
      }
      if (dirtyKeys[p.key] || num !== p.value) {
        payload[p.key] = num;
        count += 1;
      }
    }

    if (count === 0) {
      setPolicyValidationErr("Nenhuma alteração pendente para salvar.");
      return;
    }

    setPolicyValidationErr(null);
    policyOp.mutate(payload);
  };

  const handleResetPolicy = (key: ServicePolicyKey) => {
    setPolicyNotice(null);
    setPolicyValidationErr(null);
    policyOp.mutate({ reset: [key] });
  };

  const handleResetAllPolicies = () => {
    setPolicyNotice(null);
    setPolicyValidationErr(null);
    policyOp.mutate({ reset_all: true });
  };

  if (!isAdmin) {
    return (
      <>
        <header className="page-head">
          <h1>Serviços</h1>
        </header>
        <div className="card restricted-banner" role="alert">
          <strong>Acesso restrito</strong>
          <p className="muted small">Esta tela é restrita a administradores globais (Admin+).</p>
        </div>
      </>
    );
  }

  const st = q.data;
  const paused = st?.subsystems.filter((s) => s.status === "stopped") ?? [];
  const memPct = st ? Math.min(100, Math.round((st.process.private_mb / Math.max(1, st.process.memory_budget_mb)) * 100)) : 0;
  const memWarn = st ? st.process.private_mb > st.process.memory_budget_mb : false;

  const statusErr = q.isError && !reconnecting ? classifyServiceError(q.error) : null;
  const configErr = configQ.isError && !reconnecting ? classifyServiceError(configQ.error) : null;
  const policySaveErr = policyOp.isError ? classifyServiceError(policyOp.error) : null;
  const hasAnyOverride = policies.some((p) => p.source === "override");
  const hasDirtyPolicies = policies.some((p) => {
    const raw = (policyDrafts[p.key] ?? String(p.value)).trim();
    return Boolean(dirtyKeys[p.key]) && raw !== String(p.value);
  });

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Serviços do Daemon</h1>
          <p className="muted">Controle nativo do ToxicLoopZDaemon e dos 5 subsistemas internos (spec §12.9)</p>
        </div>
        {isOwner && st && (
          <div className="head-actions">
            <button type="button" className="btn" disabled={reconnecting || st.service.mode !== "service"} title={st.service.mode !== "service" ? "Disponível apenas quando rodando como serviço Windows" : undefined} onClick={() => void handleRestart()}>
              Reiniciar Serviço
            </button>
            <button type="button" className="btn danger" disabled={reconnecting} onClick={() => void handleStop()}>
              Parar Serviço
            </button>
          </div>
        )}
      </header>

      {pendingAction === "restart" && (
        <div className="card reconnect-banner" role="status">
          <BrandLogo version={st?.process.version} compact />
          <div>
            <strong>Código aceito. Reiniciando ToxicLoopZDaemon...</strong>
            <p className="muted small">As instâncias DayZ em execução permanecem online.</p>
          </div>
        </div>
      )}

      {pendingAction === "stop" && (
        <div className="card reconnect-banner" role="status">
          <BrandLogo version={st?.process.version} compact />
          <div>
            <strong>Código aceito. Parando ToxicLoopZDaemon...</strong>
            <p className="muted small">O painel web e a API ficarão indisponíveis até o serviço ser iniciado novamente no servidor Windows. As instâncias DayZ em execução permanecem online.</p>
          </div>
        </div>
      )}

      {successNotice && (
        <div className="card notice success-banner" role="status">
          <div>
            <strong>{successNotice.title}</strong>
            {successNotice.detail && <p className="muted small">{successNotice.detail}</p>}
          </div>
          <button type="button" className="btn" aria-label="Fechar aviso" onClick={() => setSuccessNotice(null)}>
            Fechar
          </button>
        </div>
      )}

      {paused.length > 0 && (
        <div className="card alert" role="alert">
          <strong>Subsistemas pausados em memória:</strong> {paused.map((s) => s.id).join(", ")}. Voltam automaticamente a <code>running</code> ao reiniciar o daemon.
        </div>
      )}

      {actionErr && (
        <div className={`card ${actionErr.kind === "auth" ? "restricted-banner" : "alert"}`} role="alert">
          <strong>{actionErr.title}</strong>
          <p className="muted small">{actionErr.message}</p>
        </div>
      )}

      {statusErr && (
        <div className={`card ${statusErr.kind === "auth" ? "restricted-banner" : "alert"}`} role="alert">
          <strong>{statusErr.title}</strong>
          <p className="muted small">{statusErr.message}</p>
        </div>
      )}

      {!st && !q.isError && <div className="muted">Carregando status do serviço…</div>}

      <div className="stack">
        {st && (
          <>
            <div className="detail-grid">
              <section className="card">
                <h2>ToxicLoopZDaemon</h2>
                <dl className="facts">
                  <div>
                    <dt>Estado SCM</dt>
                    <dd>
                      <span className={`badge ${st.service.state === "running" || st.service.mode === "console" ? "ok" : "warn"}`}>
                        <span className="dot" /> {st.service.state}
                      </span>{" "}
                      <span className="muted small">({st.service.mode})</span>
                    </dd>
                  </div>
                  <div>
                    <dt>Início</dt>
                    <dd className="mono">{st.service.start_type || "—"}</dd>
                  </div>
                  <div>
                    <dt>Conta</dt>
                    <dd className="mono small">{st.service.account || "—"}</dd>
                  </div>
                  <div>
                    <dt>PID</dt>
                    <dd className="mono">{st.process.pid}</dd>
                  </div>
                  <div>
                    <dt>Uptime</dt>
                    <dd className="mono">
                      <DaemonUptime startedAt={st.process.started_at} />
                    </dd>
                  </div>
                  <div>
                    <dt>Versão</dt>
                    <dd className="mono small">
                      {st.process.version} ({st.process.commit})
                    </dd>
                  </div>
                  <div>
                    <dt>Memória privada</dt>
                    <dd>
                      <div className="mono small">
                        {st.process.private_mb.toFixed(1)} MB / {st.process.memory_budget_mb} MB
                      </div>
                      <div className="mem-bar" aria-label="Uso de memória do daemon">
                        <div className={memWarn ? "mem-fill bad" : "mem-fill"} style={{ width: `${memPct}%` }} />
                      </div>
                    </dd>
                  </div>
                </dl>
              </section>

              <section className="card">
                <h2>Listeners e Diagnóstico</h2>
                <dl className="facts">
                  <div>
                    <dt>Named Pipe</dt>
                    <dd className="mono small">{st.listeners.named_pipe || "—"}</dd>
                  </div>
                  <div>
                    <dt>API HTTP</dt>
                    <dd className="mono small">
                      {st.listeners.http_bind || "desligada"} {st.listeners.tls_enabled ? "(TLS 1.3)" : ""}
                    </dd>
                  </div>
                  <div>
                    <dt>Clientes WS</dt>
                    <dd className="mono">{st.listeners.ws_clients}</dd>
                  </div>
                  <div>
                    <dt>Discord Webhook</dt>
                    <dd>{st.listeners.discord_configured ? "configurado" : "não configurado"}</dd>
                  </div>
                  <div>
                    <dt>ordd doctor (cache)</dt>
                    <dd>
                      {st.doctor_summary ? (
                        <span className="mono small">
                          {st.doctor_summary.ok} ok · {st.doctor_summary.warn} avisos · {st.doctor_summary.error} erros ({hhmm(st.doctor_summary.checked_at)})
                        </span>
                      ) : (
                        <span className="muted small">executando em segundo plano…</span>
                      )}
                    </dd>
                  </div>
                </dl>
                <div className="row-actions" style={{ marginTop: "0.75rem" }}>
                  <button type="button" className="btn" disabled={refreshingDoctor} onClick={() => void handleRefreshDoctor()}>
                    {refreshingDoctor ? "Verificando…" : "Atualizar doctor"}
                  </button>
                </div>
              </section>
            </div>

            <section className="card table-card">
              <h2>Subsistemas Internos (estado volátil em memória)</h2>
              <table className="table">
                <thead>
                  <tr>
                    <th>Subsistema</th>
                    <th>Status</th>
                    <th>Detalhes</th>
                    {isOwner && <th aria-label="Ações" />}
                  </tr>
                </thead>
                <tbody>
                  {st.subsystems.map((sub) => (
                    <tr key={sub.id}>
                      <td>
                        <strong>{sub.name}</strong> <span className="mono muted small">({sub.id})</span>
                        {sub.requires_mfa_stop && <span className="chip">MFA</span>}
                        <div className="muted small">{sub.description}</div>
                        {sub.id === "updates" && (
                          <div className="small service-sub-link">
                            Intervalos de verificação de mods/servidor:{" "}
                            <Link to="/ops/queue">Agendamento na Fila SteamCMD</Link>
                          </div>
                        )}
                      </td>
                      <td>
                        <span className={`badge ${sub.status === "running" ? "ok" : "warn"}`}>
                          <span className="dot" /> {sub.status}
                        </span>
                      </td>
                      <td className="mono small">
                        {sub.status === "stopped" && sub.paused_since ? (
                          <>
                            pausado às {hhmm(sub.paused_since)}
                            {sub.paused_by ? ` por ${sub.paused_by}` : ""}
                          </>
                        ) : (
                          "ativo"
                        )}
                      </td>
                      {isOwner && (
                        <td className="row-actions">
                          {sub.status === "running" ? (
                            <button type="button" className="btn" disabled={subOp.isPending} onClick={() => subOp.mutate({ sub, action: "stop" })}>
                              Parar
                            </button>
                          ) : (
                            <button type="button" className="btn primary-btn" disabled={subOp.isPending} onClick={() => subOp.mutate({ sub, action: "start" })}>
                              Iniciar
                            </button>
                          )}
                        </td>
                      )}
                    </tr>
                  ))}
                </tbody>
              </table>
            </section>
          </>
        )}

        <section className="card stack" aria-label="Políticas operacionais dos subsistemas">
          <div className="service-policies-head">
            <div>
              <h2>Políticas operacionais dos subsistemas</h2>
              <p className="muted small">
                Parâmetros não sensíveis persistidos em <code>ord.db</code> (<code>daemon_settings</code>) com aplicação a quente, sem editar <code>ord.toml</code> nem reiniciar instâncias DayZ.
              </p>
            </div>
            <Link to="/ops/queue" className="btn">
              Frequências de verificação (Fila SteamCMD)
            </Link>
          </div>

          {configErr && (
            <div className={`card ${configErr.kind === "auth" ? "restricted-banner" : "alert"}`} role="alert">
              <strong>{configErr.title}</strong>
              <p className="muted small">{configErr.message}</p>
            </div>
          )}

          {configQ.isLoading && !configErr && <div className="muted small">Carregando políticas operacionais…</div>}

          {policies.length > 0 && (
            <form className="stack" onSubmit={handleSavePolicies} noValidate>
              <div className="service-policies-list">
                {policies.map((p) => {
                  const meta = policyMeta[p.key];
                  const draft = policyDrafts[p.key] ?? String(p.value);
                  const isOverride = p.source === "override";
                  return (
                    <div key={p.key} className="service-policy-row">
                      <div className="service-policy-info">
                        <div className="service-policy-title">
                          <strong>{meta.label}</strong>
                          <code className="small muted">{p.key}</code>
                          <span className="chip">{p.subsystem}</span>
                          <span className={`badge ${isOverride ? "warn" : "ok"}`}>{p.source}</span>
                        </div>
                        <p className="muted small service-policy-hint">{meta.hint}</p>
                        <div className="service-policy-meta mono small">
                          <span>
                            Efetivo: <strong>{formatPolicyValue(p.key, p.value)}</strong>
                          </span>
                          <span>Padrão (ord.toml): {formatPolicyValue(p.key, p.default_value)}</span>
                          <span>Override: {p.override_value !== null ? formatPolicyValue(p.key, p.override_value) : "—"}</span>
                          <span>Faixa: {formatPolicyRange(p)}</span>
                        </div>
                        {p.updated_by && p.updated_at && (
                          <div className="muted small mono">
                            Atualizado por {p.updated_by} às {hhmm(p.updated_at)}
                          </div>
                        )}
                      </div>

                      {isOwner && (
                        <div className="service-policy-controls">
                          <label className="service-policy-input">
                            <span className="small muted">Novo valor ({meta.unit})</span>
                            <input
                              type="number"
                              min={p.allow_zero ? 0 : p.min}
                              max={p.max}
                              step={1}
                              value={draft}
                              aria-label={`Valor de ${p.key}`}
                              disabled={policyOp.isPending}
                              onChange={(ev) => {
                                setPolicyDrafts((prev) => ({ ...prev, [p.key]: ev.target.value }));
                                setDirtyKeys((prev) => ({ ...prev, [p.key]: true }));
                                setPolicyNotice(null);
                                setPolicyValidationErr(null);
                              }}
                            />
                          </label>
                          <button
                            type="button"
                            className="btn"
                            disabled={!isOverride || policyOp.isPending}
                            onClick={() => handleResetPolicy(p.key)}
                          >
                            Restaurar padrão
                          </button>
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>

              {policyValidationErr && (
                <p className="form-error" role="alert">
                  {policyValidationErr}
                </p>
              )}

              {policySaveErr && (
                <div className={`card ${policySaveErr.kind === "auth" ? "restricted-banner" : "alert"}`} role="alert">
                  <strong>{policySaveErr.title}</strong>
                  <p className="muted small">{policySaveErr.message}</p>
                </div>
              )}

              {policyNotice && (
                <p className="small ok" role="status">
                  {policyNotice}
                </p>
              )}

              {isOwner ? (
                <div className="service-policies-actions">
                  <button type="submit" className="btn primary-btn" disabled={policyOp.isPending || !hasDirtyPolicies}>
                    {policyOp.isPending ? "Salvando…" : "Salvar políticas"}
                  </button>
                  <button
                    type="button"
                    className="btn"
                    disabled={policyOp.isPending || !hasAnyOverride}
                    onClick={handleResetAllPolicies}
                  >
                    Restaurar tudo
                  </button>
                </div>
              ) : (
                <p className="muted small">
                  Modo somente leitura — alterar ou restaurar políticas operacionais requer papel Owner global.
                </p>
              )}
            </form>
          )}
        </section>
      </div>
    </>
  );
}
