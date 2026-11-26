import { useState } from "react";
import { Link, useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type DraftStatus, type Problem } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";

const err = (e: unknown) => (e instanceof ApiError ? e.message : e ? "falha de rede" : null);

export function ContentValidate() {
  const { slug = "" } = useParams();
  const { me } = useAuth();
  const qc = useQueryClient();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const q = useQuery({ queryKey: ["content", slug, "validate"], queryFn: () => api<Problem[]>(`/v1/instances/${slug}/content/validate`), enabled: !!slug });
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const fix = useMutation({
    mutationFn: async (ids: string[]) => {
      const st = await api<DraftStatus>(`/v1/instances/${slug}/content`);
      return api<{ draft_rev: number; files: string[] }>(`/v1/instances/${slug}/content/fix`, { method: "POST", body: { fix_ids: ids, draft_rev: st.draft_rev } });
    },
    onSuccess: () => {
      setPicked(new Set());
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
  });
  const ps = q.data ?? [];
  const errors = ps.filter((p) => p.severity === "error").length;
  const fixable = ps.filter((p) => p.fix);
  const toggle = (id: string) => {
    const n = new Set(picked);
    if (n.has(id)) n.delete(id);
    else n.add(id);
    setPicked(n);
  };

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Validador</h1>
          <p className="muted">
            {slug} · disco com o rascunho por cima (spec §13.5) · erros bloqueiam a publicação, avisos não
          </p>
        </div>
        <div className="head-actions">
          <button type="button" className="btn" onClick={() => void q.refetch()} disabled={q.isFetching}>
            Revalidar
          </button>
          {canEdit && fixable.length > 0 && (
            <>
              <button type="button" className="btn" onClick={() => setPicked(new Set(fixable.map((p) => p.fix!.id)))}>
                Marcar todas ({fixable.length})
              </button>
              <button type="button" className="btn primary-btn" disabled={picked.size === 0 || fix.isPending} onClick={() => fix.mutate([...picked])}>
                Aplicar {picked.size} correção(ões) no rascunho
              </button>
            </>
          )}
        </div>
      </header>
      {q.isError && <div className="card alert">{err(q.error)}</div>}
      {err(fix.error) && <div className="card alert">{err(fix.error)}</div>}
      {fix.data && (
        <div className="card notice" role="status">
          Correções aplicadas no rascunho: {fix.data.files.join(", ")}. Revise em <Link to={`/content/${slug}/publish`}>Rascunho e publicação</Link>.
        </div>
      )}
      {q.isSuccess && (
        <div className="stats">
          <div className="card stat">
            <div className="kicker">Erros</div>
            <div className={errors ? "big bad" : "big ok"}>{errors}</div>
            <div className="sub">{errors ? "a publicação está bloqueada" : "nada bloqueia a publicação"}</div>
          </div>
          <div className="card stat">
            <div className="kicker">Avisos</div>
            <div className="big">{ps.length - errors}</div>
            <div className="sub">não bloqueiam</div>
          </div>
          <div className="card stat">
            <div className="kicker">Com correção automática</div>
            <div className="big">{fixable.length}</div>
            <div className="sub">só alteram o rascunho</div>
          </div>
        </div>
      )}
      <div className="card table-card">
        <table className="table">
          <thead>
            <tr>
              <th aria-label="Selecionar" />
              <th>Severidade</th>
              <th>Arquivo</th>
              <th>Problema</th>
              <th>Correção proposta</th>
            </tr>
          </thead>
          <tbody>
            {ps.map((p, i) => (
              <tr key={i}>
                <td>
                  {canEdit && p.fix && (
                    <input type="checkbox" aria-label={`Selecionar correção: ${p.fix.description}`} checked={picked.has(p.fix.id)} onChange={() => toggle(p.fix!.id)} />
                  )}
                </td>
                <td>
                  <span className={`badge ${p.severity === "error" ? "bad" : "warn"}`}>{p.severity === "error" ? "erro" : "aviso"}</span>
                </td>
                <td className="mono small">
                  {p.path}
                  {p.line ? `:${p.line}` : ""}
                </td>
                <td>{p.message}</td>
                <td className="small">{p.fix?.description ?? <span className="muted">—</span>}</td>
              </tr>
            ))}
            {q.isSuccess && ps.length === 0 && (
              <tr>
                <td colSpan={5} className="ok">
                  Nenhum problema encontrado.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </>
  );
}