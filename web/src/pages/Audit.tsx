import { Fragment, useState } from "react";
import { useInfiniteQuery, useMutation } from "@tanstack/react-query";
import { api, ApiError, type AuditEvent } from "../api";
import { hhmm } from "../format";

const PAGE = 50;
const resultText: Record<string, string> = { success: "sucesso", failure: "falha", denied: "negado" };
const resultTone: Record<string, string> = { success: "ok", failure: "warn", denied: "bad" };
const actorText: Record<string, string> = { user: "usuário", api_key: "API key", local_cli: "CLI local", system: "sistema" };

interface Filters {
  action: string;
  instance: string;
  actor: string;
  result: string;
}

export function Audit() {
  const [draft, setDraft] = useState<Filters>({ action: "", instance: "", actor: "", result: "" });
  const [filters, setFilters] = useState<Filters>(draft);
  const [open, setOpen] = useState<number | null>(null);
  const q = useInfiniteQuery({
    queryKey: ["audit", "list", filters],
    initialPageParam: 0,
    queryFn: ({ pageParam }) => {
      const p = new URLSearchParams({ limit: String(PAGE) });
      for (const [k, v] of Object.entries(filters)) if (v) p.set(k, v.trim());
      if (pageParam) p.set("before", String(pageParam));
      return api<AuditEvent[]>(`/v1/audit?${p}`);
    },
    getNextPageParam: (last) => (last.length === PAGE ? last[last.length - 1].id : undefined),
  });
  const verify = useMutation({ mutationFn: () => api<{ rows: number; ok: boolean; error?: string }>("/v1/audit/verify") });
  const rows = q.data?.pages.flat() ?? [];
  const set = (k: keyof Filters) => (e: { target: { value: string } }) => setDraft({ ...draft, [k]: e.target.value });

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Auditoria</h1>
          <p className="muted">Registro append-only com cadeia de hash (spec §8.1). Nunca guarda segredos.</p>
        </div>
        <div className="head-actions">
          <button type="button" className="btn" disabled={verify.isPending} onClick={() => verify.mutate()}>
            Verificar cadeia
          </button>
        </div>
      </header>
      {verify.data && (
        <div className={`card ${verify.data.ok ? "notice" : "alert"}`} role="status">
          {verify.data.ok ? `Cadeia íntegra: ${verify.data.rows} registros conferidos.` : `Cadeia quebrada: ${verify.data.error}`}
        </div>
      )}
      {verify.error && <div className="card alert">{verify.error instanceof ApiError ? verify.error.message : "falha"}</div>}

      <form
        className="card inline-form filters"
        onSubmit={(e) => {
          e.preventDefault();
          setFilters(draft);
        }}
      >
        <input value={draft.action} onChange={set("action")} placeholder="Ação (prefixo: instance., user.)" aria-label="Filtrar por ação" />
        <input value={draft.instance} onChange={set("instance")} placeholder="Instância" aria-label="Filtrar por instância" />
        <input value={draft.actor} onChange={set("actor")} placeholder="Ator" aria-label="Filtrar por ator" />
        <select value={draft.result} onChange={set("result")} aria-label="Filtrar por resultado">
          <option value="">todos os resultados</option>
          <option value="success">sucesso</option>
          <option value="failure">falha</option>
          <option value="denied">negado</option>
        </select>
        <button type="submit" className="btn primary-btn">
          Filtrar
        </button>
      </form>

      <div className="card table-card">
        <table className="table">
          <thead>
            <tr>
              <th>Quando</th>
              <th>Ator</th>
              <th>Ação</th>
              <th>Instância</th>
              <th>Resultado</th>
              <th>Origem</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((e) => (
              <Fragment key={e.id}>
                <tr className="clickable" onClick={() => setOpen(open === e.id ? null : e.id)} aria-expanded={open === e.id}>
                  <td className="small">
                    {new Date(e.created_at).toLocaleDateString("pt-BR")} {hhmm(e.created_at)}
                  </td>
                  <td>
                    <strong>{e.actor_id}</strong>
                    <div className="small muted">{actorText[e.actor_type] ?? e.actor_type}</div>
                  </td>
                  <td className="mono small">{e.action}</td>
                  <td className="small">{e.instance_id ?? "—"}</td>
                  <td>
                    <span className={`badge ${resultTone[e.result] ?? ""}`}>{resultText[e.result] ?? e.result}</span>
                  </td>
                  <td className="mono small">{e.actor_ip}</td>
                </tr>
                {open === e.id && (
                  <tr>
                    <td colSpan={6}>
                      <pre className="log">{JSON.stringify(e.metadata, null, 2)}</pre>
                    </td>
                  </tr>
                )}
              </Fragment>
            ))}
            {q.isSuccess && rows.length === 0 && (
              <tr>
                <td colSpan={6} className="muted">
                  Nenhum registro.
                </td>
              </tr>
            )}
          </tbody>
        </table>
        {q.hasNextPage && (
          <div className="pad">
            <button type="button" className="btn" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
              Carregar mais
            </button>
          </div>
        )}
      </div>
    </>
  );
}