import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type ServiceStatus, type ServiceSubsystem } from "../api";
import { useAuth } from "../auth";
import { atLeast } from "../roles";
import { hhmm } from "../format";
import { useDialogs } from "../components/Dialogs";
import { DaemonUptime } from "../components/ClockLeaves";
import { BrandLogo } from "../components/BrandLogo";

const errText = (e: unknown) => (e instanceof ApiError ? e.message : e ? "falha de rede" : null);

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

export function Services() {
  const { me } = useAuth();
  const qc = useQueryClient();
  const { confirm, withOTP } = useDialogs();
  const isOwner = atLeast(me?.global_role, "owner");
  const isAdmin = atLeast(me?.global_role, "admin");
  const [pendingAction, setPendingAction] = useState<PendingAction>(null);
  const [successNotice, setSuccessNotice] = useState<SuccessNotice | null>(null);
  const baselineRef = useRef<ReconnectBaseline | null>(null);
  const [actionErr, setActionErr] = useState<string | null>(null);
  const [refreshingDoctor, setRefreshingDoctor] = useState(false);

  const reconnecting = pendingAction !== null;

  const q = useQuery({
    queryKey: ["service", "status"],
    queryFn: () => api<ServiceStatus>("/v1/service/status"),
    enabled: isAdmin,
    refetchInterval: reconnecting ? 2_000 : 15_000,
  });

  useEffect(() => {
    if (!pendingAction) return;
    if (q.isError) {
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
  }, [pendingAction, q.isError, q.isSuccess, q.data, q.dataUpdatedAt]);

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
      const t = errText(e);
      if (t !== "cancelado") setActionErr(t);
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
      const t = errText(e);
      if (t !== "cancelado") setActionErr(t);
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
      const t = errText(e);
      if (t !== "cancelado") setActionErr(t);
    }
  };

  const handleRefreshDoctor = async () => {
    setRefreshingDoctor(true);
    try {
      const data = await api<ServiceStatus>("/v1/service/status?refresh_doctor=1");
      qc.setQueryData(["service", "status"], data);
    } catch (e) {
      setActionErr(errText(e));
    } finally {
      setRefreshingDoctor(false);
    }
  };

  if (!isAdmin) {
    return (
      <>
        <header className="page-head">
          <h1>Serviços</h1>
        </header>
        <div className="card alert">Acesso restrito a administradores globais (Admin+).</div>
      </>
    );
  }

  const st = q.data;
  const paused = st?.subsystems.filter((s) => s.status === "stopped") ?? [];
  const memPct = st ? Math.min(100, Math.round((st.process.private_mb / Math.max(1, st.process.memory_budget_mb)) * 100)) : 0;
  const memWarn = st ? st.process.private_mb > st.process.memory_budget_mb : false;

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
        <div className="card alert" role="alert">
          {actionErr}
        </div>
      )}

      {q.isError && !reconnecting && <div className="card alert">{errText(q.error)}</div>}
      {!st && !q.isError && <div className="muted">Carregando status do serviço…</div>}

      {st && (
        <div className="stack">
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
        </div>
      )}
    </>
  );
}
