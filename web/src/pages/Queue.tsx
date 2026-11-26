import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router";
import { api, ApiError, type Job } from "../api";
import { useAuth } from "../auth";
import { atLeast } from "../roles";
import { duration, hhmm } from "../format";

const jobLabel: Record<string, string> = {
  deploy: "deploy",
  update_server: "atualizar servidor",
  download_mod: "baixar mod",
};

const statusText: Record<string, string> = {
  queued: "na fila",
  running: "em execução",
  completed: "concluído",
  failed: "falhou",
  cancelled: "cancelado",
};

const tone = (s: string) => (s === "completed" ? "ok" : s === "failed" ? "bad" : s === "running" ? "warn" : "idle");

export function Queue() {
  const { me } = useAuth();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["jobs", "steamcmd", "all"], queryFn: () => api<Job[]>("/v1/jobs?queue=steamcmd&limit=100"), refetchInterval: 15_000 });
  const cancel = useMutation({
    mutationFn: (id: string) => api<Job>(`/v1/jobs/${id}/cancel`, { method: "POST" }),
    onSettled: () => qc.invalidateQueries({ queryKey: ["jobs"] }),
  });
  const canCancel = atLeast(me?.global_role, "admin");
  const jobs = q.data ?? [];
  const active = jobs.filter((j) => j.status === "running" || j.status === "queued");
  const now = Date.now();

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Fila SteamCMD</h1>
          <p className="muted">Um job por vez, em ordem (spec §3.3). O progresso chega ao vivo pelo WebSocket.</p>
        </div>
      </header>
      {q.isError && <div className="card alert">{(q.error as Error).message}</div>}
      <section className="card">
        <h2>Agora</h2>
        {active.length === 0 && <p className="muted">Fila vazia.</p>}
        <ul className="jobs">
          {active.map((j) => (
            <li key={j.id} className={j.status === "running" ? "job running" : "job"}>
              <div className="job-row">
                <span className="chip type">{jobLabel[j.type] ?? j.type}</span>
                <span className="job-target">{j.instance_id ? <Link to={`/ops/instances/${j.instance_id}`}>{j.instance_id}</Link> : "depósito"}</span>
                <span className="muted small">
                  {j.status === "running" ? `${j.progress_pct ?? 0}% · há ${duration(now - (j.started_at ?? now))}` : "aguardando"}
                </span>
                {canCancel && j.status === "queued" && (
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
        {cancel.error && <p className="form-error">{cancel.error instanceof ApiError ? cancel.error.message : "falha"}</p>}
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
                  <td>{jobLabel[j.type] ?? j.type}</td>
                  <td>{j.instance_id ?? "depósito"}</td>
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
    </>
  );
}