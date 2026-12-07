import { useEffect, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router";
import {
  api,
  ApiError,
  getUpdatesSchedule,
  triggerUpdatesCheck,
  updateUpdatesSchedule,
  type CheckSummary,
  type Job,
  type UpdateCheckScope,
  type UpdatesSchedule,
} from "../api";
import { useAuth } from "../auth";
import { SteamCmdConsole } from "../components/SteamCmdConsole";
import { duration, hhmm } from "../format";
import { atLeast } from "../roles";

const MIN_INTERVAL_SEC = 60;
const MAX_INTERVAL_SEC = 86_400;

const jobLabel: Record<string, string> = {
  deploy: "deploy",
  update_server: "atualizar servidor",
  download_mod: "baixar mod",
};

function jobTypeText(j: Job): string {
  if (j.type === "download_mod" && j.repair) return "reparar mod";
  return jobLabel[j.type] ?? j.type;
}

const statusText: Record<string, string> = {
  queued: "na fila",
  running: "em execução",
  completed: "concluído",
  failed: "falhou",
  cancelled: "cancelado",
};

const scopeLabel: Record<UpdateCheckScope, string> = {
  all: "Tudo (Mods e Servidor)",
  mods: "Apenas Mods",
  server: "Apenas Servidor",
};

const tone = (s: string) => (s === "completed" ? "ok" : s === "failed" ? "bad" : s === "running" ? "warn" : "idle");

function classifyError(err: unknown): { kind: "auth" | "conflict" | "unavailable" | "other"; message: string } {
  if (err instanceof ApiError) {
    if (err.status === 401 || err.status === 403) {
      return {
        kind: "auth",
        message: "Acesso restrito: sua conta não possui permissão para esta operação ou sua sessão expirou.",
      };
    }
    if (err.status === 409) {
      return {
        kind: "conflict",
        message: "Já existe uma verificação em andamento para o escopo selecionado.",
      };
    }
    if (err.status >= 500) {
      return {
        kind: "unavailable",
        message: `Serviço indisponível (${err.status}): ${err.message}`,
      };
    }
    return { kind: "other", message: err.message };
  }
  return {
    kind: "unavailable",
    message: "Falha de comunicação com o ordd (rede ou timeout). As instâncias DayZ continuam rodando.",
  };
}

function formatSummary(sum: CheckSummary | null, isMods: boolean): string {
  if (!sum) return "sem registro ainda";
  if (sum.status === "error") {
    return `erro (${sum.error || "falha na verificação"})`;
  }
  const by = sum.requested_by ? ` · por ${sum.requested_by}` : "";
  if (isMods) {
    return `ok · ${sum.checked} mod(s), ${sum.enqueued ?? 0} download(s)${by}`;
  }
  return `ok · ${sum.checked} AppID(s)${by}`;
}

function formatTimeOrDash(ms: number | null): string {
  return ms ? hhmm(ms) : "—";
}

export function Queue() {
  const { me } = useAuth();
  const qc = useQueryClient();
  const canManage = atLeast(me?.global_role, "admin");

  const [modSecInput, setModSecInput] = useState("900");
  const [srvSecInput, setSrvSecInput] = useState("1800");
  const [formDirty, setFormDirty] = useState(false);
  const [formValidationErr, setFormValidationErr] = useState<string | null>(null);
  const [saveNotice, setSaveNotice] = useState<string | null>(null);
  const [checkScope, setCheckScope] = useState<UpdateCheckScope>("all");
  const [checkNotice, setCheckNotice] = useState<{ tone: "ok" | "warn"; text: string } | null>(null);

  const q = useQuery({
    queryKey: ["jobs", "steamcmd", "all"],
    queryFn: () => api<Job[]>("/v1/jobs?queue=steamcmd&limit=100"),
    refetchInterval: 15_000,
  });

  const scheduleQ = useQuery({
    queryKey: ["updates", "schedule"],
    queryFn: getUpdatesSchedule,
    refetchInterval: (query) => {
      const data = query.state.data;
      return data && (data.checking_mods || data.checking_server) ? 3_000 : 15_000;
    },
  });

  useEffect(() => {
    if (!scheduleQ.data || formDirty) return;
    setModSecInput(String(scheduleQ.data.mod_check_interval_sec));
    setSrvSecInput(String(scheduleQ.data.server_check_interval_sec));
  }, [scheduleQ.data, formDirty]);

  const cancel = useMutation({
    mutationFn: (id: string) => api<Job>(`/v1/jobs/${id}/cancel`, { method: "POST" }),
    onSettled: () => qc.invalidateQueries({ queryKey: ["jobs"] }),
  });

  const saveSchedule = useMutation({
    mutationFn: updateUpdatesSchedule,
    onSuccess: (updated) => {
      qc.setQueryData<UpdatesSchedule>(["updates", "schedule"], updated);
      setModSecInput(String(updated.mod_check_interval_sec));
      setSrvSecInput(String(updated.server_check_interval_sec));
      setFormDirty(false);
      setFormValidationErr(null);
      setSaveNotice("Frequências atualizadas em memória e persistidas (sem reiniciar instâncias).");
    },
    onError: () => {
      setSaveNotice(null);
    },
  });

  const forceCheck = useMutation({
    mutationFn: (scope: UpdateCheckScope) => triggerUpdatesCheck(scope),
    onSuccess: (res) => {
      qc.setQueryData<UpdatesSchedule>(["updates", "schedule"], res.schedule);
      const targets = [res.triggered_mods ? "mods" : null, res.triggered_server ? "servidor" : null].filter(Boolean).join(" e ");
      setCheckNotice({
        tone: "ok",
        text: `Verificação forçada iniciada (${targets || res.scope}). Acompanhe no console abaixo.`,
      });
      void qc.invalidateQueries({ queryKey: ["jobs"] });
    },
    onError: (err) => {
      const info = classifyError(err);
      if (info.kind === "conflict") {
        setCheckNotice({ tone: "warn", text: info.message });
      } else {
        setCheckNotice(null);
      }
    },
  });

  const handleSaveSchedule = (e: FormEvent) => {
    e.preventDefault();
    setSaveNotice(null);
    const modVal = Number(modSecInput);
    const srvVal = Number(srvSecInput);
    if (!Number.isInteger(modVal) || modVal < MIN_INTERVAL_SEC || modVal > MAX_INTERVAL_SEC) {
      setFormValidationErr(`Intervalo de mods deve ser um inteiro entre ${MIN_INTERVAL_SEC}s e ${MAX_INTERVAL_SEC}s.`);
      return;
    }
    if (!Number.isInteger(srvVal) || srvVal < MIN_INTERVAL_SEC || srvVal > MAX_INTERVAL_SEC) {
      setFormValidationErr(`Intervalo do servidor deve ser um inteiro entre ${MIN_INTERVAL_SEC}s e ${MAX_INTERVAL_SEC}s.`);
      return;
    }
    setFormValidationErr(null);
    saveSchedule.mutate({
      mod_check_interval_sec: modVal,
      server_check_interval_sec: srvVal,
    });
  };

  const handleForceCheck = () => {
    setCheckNotice(null);
    forceCheck.mutate(checkScope);
  };

  const jobs = q.data ?? [];
  const active = jobs.filter((j) => j.status === "running" || j.status === "queued");
  const now = Date.now();
  const sched = scheduleQ.data;
  const jobsErr = q.isError ? classifyError(q.error) : null;
  const schedErr = scheduleQ.isError ? classifyError(scheduleQ.error) : null;
  const saveErr = saveSchedule.isError ? classifyError(saveSchedule.error) : null;
  const checkErr = forceCheck.isError ? classifyError(forceCheck.error) : null;

  const parsedModSec = Number(modSecInput);
  const parsedSrvSec = Number(srvSecInput);
  const scopeBusy =
    !!sched &&
    ((checkScope === "mods" && sched.checking_mods) ||
      (checkScope === "server" && sched.checking_server) ||
      (checkScope === "all" && sched.checking_mods && sched.checking_server));

  return (
    <div className="stack">
      <header className="page-head">
        <div>
          <h1>Fila SteamCMD</h1>
          <p className="muted">Um job por vez, em ordem (spec §3.3). O progresso e a saída sanitizada chegam ao vivo pelo WebSocket.</p>
        </div>
        <div className="head-actions">
          {sched?.paused && <span className="badge warn">updates pausado</span>}
          {sched?.checking_mods && <span className="badge warn">verificando mods…</span>}
          {sched?.checking_server && <span className="badge warn">verificando servidor…</span>}
        </div>
      </header>

      {jobsErr && (
        <div className={`card ${jobsErr.kind === "auth" ? "restricted-banner" : "alert"}`} role="alert">
          <strong>{jobsErr.kind === "auth" ? "Acesso restrito" : "Erro ao carregar fila"}</strong>
          <p className="muted small">{jobsErr.message}</p>
        </div>
      )}

      <section className="card stack" aria-label="Agendamento e verificação SteamCMD">
        <div className="queue-sched-head">
          <div>
            <h2>Agendamento e Verificação</h2>
            <p className="muted small">
              Frequência das checagens automáticas do Workshop e do build do servidor. Alterações valem na hora sem reiniciar instâncias DayZ.
            </p>
          </div>
          {sched?.updated_by && sched.updated_at && (
            <span className="muted small mono">
              Atualizado por {sched.updated_by} às {hhmm(sched.updated_at)}
            </span>
          )}
        </div>

        {schedErr && (
          <div className={`card ${schedErr.kind === "auth" ? "restricted-banner" : "alert"}`} role="alert">
            <strong>{schedErr.kind === "auth" ? "Acesso restrito" : "Erro ao carregar agendamento"}</strong>
            <p className="muted small">{schedErr.message}</p>
          </div>
        )}

        {sched && (
          <div className="queue-sched-grid">
            <div className="queue-sched-box">
              <div className="queue-sched-title">
                <strong>Mods (Steam Workshop)</strong>
                <span className={`badge ${sched.checking_mods ? "warn" : sched.last_mod_result?.status === "error" ? "bad" : "ok"}`}>
                  {sched.checking_mods ? "em andamento" : sched.last_mod_result?.status === "error" ? "erro" : "ativo"}
                </span>
              </div>
              <div className="mono small">
                Frequência: <strong>{duration(sched.mod_check_interval_sec * 1000)}</strong> ({sched.mod_check_interval_sec}s)
              </div>
              <div className="small muted">
                Última: <span className="mono">{formatTimeOrDash(sched.last_mod_check_at)}</span> · Próxima:{" "}
                <span className="mono">{formatTimeOrDash(sched.next_mod_check_at)}</span>
              </div>
              <div className="small muted">Resultado: {formatSummary(sched.last_mod_result, true)}</div>
            </div>

            <div className="queue-sched-box">
              <div className="queue-sched-title">
                <strong>Servidor DayZ (AppInfo)</strong>
                <span className={`badge ${sched.checking_server ? "warn" : sched.last_server_result?.status === "error" ? "bad" : "ok"}`}>
                  {sched.checking_server ? "em andamento" : sched.last_server_result?.status === "error" ? "erro" : "ativo"}
                </span>
              </div>
              <div className="mono small">
                Frequência: <strong>{duration(sched.server_check_interval_sec * 1000)}</strong> ({sched.server_check_interval_sec}s)
              </div>
              <div className="small muted">
                Última: <span className="mono">{formatTimeOrDash(sched.last_server_check_at)}</span> · Próxima:{" "}
                <span className="mono">{formatTimeOrDash(sched.next_server_check_at)}</span>
              </div>
              <div className="small muted">Resultado: {formatSummary(sched.last_server_result, false)}</div>
            </div>
          </div>
        )}

        {sched?.paused && (
          <p className="small warn">
            O subsistema <code>updates</code> está pausado: checagens periódicas estão suspensas (uma verificação forçada manual ainda pode ser disparada sem reiniciar instâncias).
          </p>
        )}

        {canManage ? (
          <div className="queue-controls-grid">
            <form className="queue-control-box" onSubmit={handleSaveSchedule} noValidate>
              <h3>Ajustar frequências</h3>
              <div className="queue-form-row">
                <label className="queue-field">
                  <span className="small">Intervalo de mods (s)</span>
                  <input
                    type="number"
                    min={MIN_INTERVAL_SEC}
                    max={MAX_INTERVAL_SEC}
                    step={1}
                    value={modSecInput}
                    onChange={(e) => {
                      setModSecInput(e.target.value);
                      setFormDirty(true);
                      setSaveNotice(null);
                      setFormValidationErr(null);
                    }}
                    aria-label="Intervalo de verificação de mods em segundos"
                  />
                  <span className="muted small mono">
                    {Number.isFinite(parsedModSec) && parsedModSec >= MIN_INTERVAL_SEC ? duration(parsedModSec * 1000) : "60s .. 86400s"}
                  </span>
                </label>

                <label className="queue-field">
                  <span className="small">Intervalo do servidor (s)</span>
                  <input
                    type="number"
                    min={MIN_INTERVAL_SEC}
                    max={MAX_INTERVAL_SEC}
                    step={1}
                    value={srvSecInput}
                    onChange={(e) => {
                      setSrvSecInput(e.target.value);
                      setFormDirty(true);
                      setSaveNotice(null);
                      setFormValidationErr(null);
                    }}
                    aria-label="Intervalo de verificação do servidor em segundos"
                  />
                  <span className="muted small mono">
                    {Number.isFinite(parsedSrvSec) && parsedSrvSec >= MIN_INTERVAL_SEC ? duration(parsedSrvSec * 1000) : "60s .. 86400s"}
                  </span>
                </label>

                <button type="submit" className="btn primary-btn" disabled={saveSchedule.isPending}>
                  {saveSchedule.isPending ? "Salvando…" : "Salvar frequências"}
                </button>
              </div>

              {formValidationErr && (
                <p className="form-error" role="alert">
                  {formValidationErr}
                </p>
              )}
              {saveErr && (
                <p className="form-error" role="alert">
                  {saveErr.message}
                </p>
              )}
              {saveNotice && (
                <p className="small ok" role="status">
                  {saveNotice}
                </p>
              )}
            </form>

            <div className="queue-control-box">
              <h3>Verificação forçada</h3>
              <div className="inline-form">
                <select
                  aria-label="Escopo da verificação forçada"
                  value={checkScope}
                  onChange={(e) => {
                    setCheckScope(e.target.value as UpdateCheckScope);
                    setCheckNotice(null);
                  }}
                >
                  {(Object.keys(scopeLabel) as UpdateCheckScope[]).map((sc) => (
                    <option key={sc} value={sc}>
                      {scopeLabel[sc]}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  className="btn primary-btn"
                  disabled={forceCheck.isPending || scopeBusy}
                  onClick={handleForceCheck}
                >
                  {forceCheck.isPending ? "Disparando…" : "Verificar agora"}
                </button>
              </div>

              {checkNotice && (
                <p className={`small ${checkNotice.tone}`} role="status">
                  {checkNotice.text}
                </p>
              )}
              {checkErr && checkErr.kind !== "conflict" && (
                <p className="form-error" role="alert">
                  {checkErr.message}
                </p>
              )}
            </div>
          </div>
        ) : (
          <p className="muted small">
            Modo somente leitura — alterar frequências ou disparar verificações forçadas requer papel Admin global.
          </p>
        )}
      </section>

      <SteamCmdConsole />

      <section className="card">
        <h2>Agora</h2>
        {active.length === 0 && <p className="muted">Fila vazia.</p>}
        <ul className="jobs">
          {active.map((j) => (
            <li key={j.id} className={j.status === "running" ? "job running" : "job"}>
              <div className="job-row">
                <span className="chip type">{jobTypeText(j)}</span>
                <span className="job-target">
                  {j.instance_id ? (
                    <Link to={`/ops/instances/${j.instance_id}`}>{j.instance_id}</Link>
                  ) : j.workshop_id ? (
                    <>
                      depósito · <span className="mono">@{j.workshop_id}</span>
                    </>
                  ) : (
                    "depósito"
                  )}
                </span>
                <span className="muted small">
                  {j.status === "running" ? `${j.progress_pct ?? 0}% · há ${duration(now - (j.started_at ?? now))}` : "aguardando"}
                </span>
                {canManage && j.status === "queued" && (
                  <button type="button" className="btn" disabled={cancel.isPending} onClick={() => cancel.mutate(j.id)}>
                    Cancelar
                  </button>
                )}
              </div>
              {j.status === "running" && (
                <div className="bar" role="progressbar" aria-valuenow={j.progress_pct ?? 0} aria-valuemin={0} aria-valuemax={100} aria-label={`Progresso de ${j.type}`}>
                  <span style={{ width: `${j.progress_pct ?? 0}%` }} />
                </div>
              )}
              <div className="mono small muted">
                {j.id} · pedido por {j.requested_by}
              </div>
            </li>
          ))}
        </ul>
        {cancel.error && <p className="form-error">{classifyError(cancel.error).message}</p>}
      </section>

      <section className="card table-card">
        <h2>Histórico</h2>
        <table className="table">
          <thead>
            <tr>
              <th>Quando</th>
              <th>Tipo</th>
              <th>Alvo</th>
              <th>Status</th>
              <th>Duração</th>
              <th>Pedido por</th>
              <th>Erro</th>
            </tr>
          </thead>
          <tbody>
            {jobs
              .filter((j) => j.status !== "running" && j.status !== "queued")
              .map((j) => (
                <tr key={j.id}>
                  <td className="mono small">{hhmm(j.created_at)}</td>
                  <td>{jobTypeText(j)}</td>
                  <td>{j.instance_id ?? (j.workshop_id ? `depósito · @${j.workshop_id}` : "depósito")}</td>
                  <td>
                    <span className={`badge ${tone(j.status)}`}>{statusText[j.status] ?? j.status}</span>
                  </td>
                  <td className="small">{j.started_at && j.finished_at ? duration(j.finished_at - j.started_at) : "—"}</td>
                  <td className="small">{j.requested_by}</td>
                  <td className="small bad">{j.error ?? ""}</td>
                </tr>
              ))}
          </tbody>
        </table>
      </section>
    </div>
  );
}
