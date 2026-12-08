import { useState } from "react";
import { Link, useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type ContentRevision, type DraftStatus, type Instance, type Problem, type PublishResult, type ThreeWay } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { hhmm } from "../format";
import { useDialogs } from "../components/Dialogs";
import { DiffView } from "../components/DiffView";

function errText(e: unknown): string | null {
  if (!e) return null;
  if (e instanceof ApiError) {
    if (e.message === "cancelado") return null;
    if (e.status === 401) return `Não autenticado (401): ${e.message}`;
    if (e.status === 403) return `Acesso restrito (403): ${e.message}`;
    if (e.status === 409) return `Conflito (409): ${e.message}`;
    if (e.status >= 500) return `Serviço indisponível (${e.status}): ${e.message}`;
    return e.message;
  }
  return "Serviço indisponível: falha de rede ao comunicar com o servidor.";
}

const isDeferred = (p: Problem) => Boolean(p.deferred) && p.rule !== "syntax";
const when = (ms: number) => `${new Date(ms).toLocaleDateString("pt-BR")} ${hhmm(ms)}`;
const statusText: Record<string, string> = {
  editing: "editando",
  pending_publish: "publicação pendente: aplica no próximo boot",
  conflict: "conflito: o disco mudou depois que a edição começou",
};

export function ContentPublish() {
  const { slug = "" } = useParams();
  const { me } = useAuth();
  const qc = useQueryClient();
  const { confirm } = useDialogs();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const encSlug = encodeURIComponent(slug);
  const st = useQuery({ queryKey: ["content", slug, "status"], queryFn: () => api<DraftStatus>(`/v1/instances/${encSlug}/content`), enabled: !!slug });
  const inst = useQuery({ queryKey: ["instance", slug], queryFn: () => api<Instance>(`/v1/instances/${encSlug}`), enabled: !!slug });
  const hist = useQuery({ queryKey: ["content", slug, "history"], queryFn: () => api<ContentRevision[]>(`/v1/instances/${encSlug}/content/history`), enabled: !!slug });
  const val = useQuery({ queryKey: ["content", slug, "validate"], queryFn: () => api<Problem[]>(`/v1/instances/${encSlug}/content/validate`), enabled: !!slug });
  const [open, setOpen] = useState<string | null>(null);
  const [result, setResult] = useState<PublishResult | null>(null);
  const [problems, setProblems] = useState<Problem[]>([]);
  const refresh = () => void qc.invalidateQueries({ queryKey: ["content", slug] });
  const running = inst.data && !["stopped", "crashed", "crash_loop"].includes(inst.data.runtime.status);

  const publish = useMutation({
    mutationFn: (restart: boolean) => api<PublishResult>(`/v1/instances/${encSlug}/content/publish`, { method: "POST", body: { restart } }),
    onSuccess: (r) => {
      setResult(r);
      setProblems(r.problems ?? []);
      refresh();
      void qc.invalidateQueries({ queryKey: ["instance", slug] });
    },
    onError: async (e) => {
      setResult(null);
      setProblems([]);
      if (e instanceof ApiError && e.exitCode === 9) {
        setProblems(await api<Problem[]>(`/v1/instances/${encSlug}/content/validate`).catch(() => []));
      }
      if (e instanceof ApiError && e.status === 409) {
        refresh();
      }
    },
  });
  const drop = useMutation({
    mutationFn: (path: string) => api(`/v1/instances/${encSlug}/content/file?path=${encodeURIComponent(path)}&draft_rev=${st.data?.draft_rev ?? 0}`, { method: "DELETE" }),
    onSuccess: refresh,
  });
  const discard = useMutation({ mutationFn: () => api(`/v1/instances/${encSlug}/content`, { method: "DELETE" }), onSuccess: refresh });
  const revert = useMutation({
    mutationFn: (batch: string) => api<{ files: string[] }>(`/v1/instances/${encSlug}/content/revert`, { method: "POST", body: { batch_id: batch } }),
    onSuccess: refresh,
  });

  const activeProblems = problems.length > 0 ? problems : (val.data ?? []);
  const blockingErrors = activeProblems.filter((p) => p.severity === "error" && !isDeferred(p));
  const syntaxErrors = activeProblems.filter((p) => p.rule === "syntax");
  const deferredErrors = activeProblems.filter((p) => p.severity === "error" && isDeferred(p));
  const publishBlocked = blockingErrors.length > 0;

  const askPublish = async (restart: boolean) => {
    const baseMsg = restart
      ? "Confere conflitos antes de parar; os jogadores recebem os avisos e a instância volta com os arquivos novos."
      : running
        ? "A instância está rodando: os arquivos mudam no próximo boot (restart programado, atualização ou manual)."
        : "Os arquivos da missão são trocados de forma atômica, com revisão para reverter.";
    const pendingNote =
      deferredErrors.length > 0
        ? ` Atenção: ${deferredErrors.length} erro(s) marcado(s) como Pendente serão ignorados nesta publicação.`
        : "";
    const ok = await confirm({
      title: restart ? "Publicar e reiniciar?" : running ? "Agendar a publicação?" : "Publicar o rascunho?",
      message: baseMsg + pendingNote,
      confirmLabel: restart ? "Publicar e reiniciar" : "Publicar",
    });
    if (ok) publish.mutate(restart);
  };
  const askDiscard = async () => {
    const ok = await confirm({ title: "Descartar o rascunho?", message: "Todas as alterações não publicadas desta instância são perdidas.", typed: slug, danger: true, confirmLabel: "Descartar" });
    if (ok) discard.mutate();
  };
  const askRevert = async (batch: string) => {
    const ok = await confirm({ title: "Reverter este lote?", message: "Cria um rascunho com o conteúdo anterior de todos os arquivos do lote. Ele passa pela validação e publicação como qualquer edição.", confirmLabel: "Criar rascunho" });
    if (ok) revert.mutate(batch);
  };

  const files = st.data?.files ?? [];
  const batches = [...new Map((hist.data ?? []).map((h) => [h.batch_id, h])).values()];
  const failure = errText(publish.error) ?? errText(drop.error) ?? errText(discard.error) ?? errText(revert.error);
  const queryError = errText(st.error) ?? errText(val.error);

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Rascunho e publicação</h1>
          <p className="muted">
            {files.length > 0
              ? `${slug} · rev ${st.data?.draft_rev ?? 0} · ${statusText[st.data?.status ?? "editing"]}`
              : result
                ? `${slug} · publicação concluída · sem alterações pendentes`
                : `${slug} · sem alterações pendentes`}
          </p>
        </div>
        {canEdit && files.length > 0 && (
          <div className="head-actions">
            <button
              type="button"
              className="btn primary-btn"
              disabled={publish.isPending || publishBlocked}
              onClick={() => void askPublish(false)}
            >
              {running ? "Publicar no próximo boot" : "Publicar"}
            </button>
            {running && (
              <button
                type="button"
                className="btn"
                disabled={publish.isPending || publishBlocked}
                onClick={() => void askPublish(true)}
              >
                Publicar e reiniciar com aviso
              </button>
            )}
            <button type="button" className="btn danger" onClick={() => void askDiscard()}>
              Descartar
            </button>
          </div>
        )}
      </header>
      {queryError && (
        <div className="card alert" role="alert">
          {queryError}
        </div>
      )}
      {failure && (
        <div className="card alert" role="alert">
          {failure}
        </div>
      )}
      {result && (
        <div className="card notice" role="status">
          {result.pending
            ? `Agendado: ${result.files.length} arquivo(s) entram no próximo boot. Reinicie a instância DayZServer_x64 para aplicar as alterações na Central Economy (storage_1/data/types.bin é preservado).`
            : result.restarted
              ? `Publicado e reiniciado (lote ${result.batch_id}): ${result.files.join(", ")}.`
              : `Publicado (lote ${result.batch_id}): ${result.files.join(", ")}. Reinicie a instância DayZServer_x64 para que as alterações na Central Economy entrem em vigor (storage_1/data/types.bin não é apagado automaticamente).`}
          {(result.deferred_errors ?? 0) > 0 && (
            <>
              {" "}
              <strong>({result.deferred_errors} erro(s) pendente(s) ignorado(s) na publicação)</strong>
            </>
          )}
        </div>
      )}
      {publishBlocked && (
        <div className="card alert" role="alert">
          A publicação está bloqueada por {blockingErrors.length} erro(s) de validação
          {syntaxErrors.length > 0 ? ` (incluindo ${syntaxErrors.length} erro(s) de sintaxe XML/JSON que não podem ser marcados como pendentes)` : ""}. Veja o{" "}
          <Link to={`/content/${encSlug}/validate`}>Validador</Link>.
        </div>
      )}
      {!publishBlocked && deferredErrors.length > 0 && !result && (
        <div className="card warn-notice" role="status">
          Atenção: há <strong>{deferredErrors.length} erro(s) marcado(s) como Pendente</strong>. A publicação está liberada e esses itens pendentes serão ignorados. Revise no{" "}
          <Link to={`/content/${encSlug}/validate`}>Validador</Link>.
        </div>
      )}
      {st.data?.status === "conflict" && (
        <div className="card alert" role="alert">
          Conflito: algum arquivo mudou no disco por fora depois que a edição começou. Abra o arquivo para ver base, disco e rascunho.
        </div>
      )}

      <section className="card table-card">
        <h2>Arquivos no rascunho</h2>
        {files.length === 0 && (
          <p className="muted">
            {result
              ? "Publicação concluída: o rascunho foi esvaziado e não há alterações pendentes. Novas edições feitas em qualquer tela do Editor de Conteúdo aparecerão aqui antes de ir para o disco."
              : "Nenhuma alteração pendente no rascunho. Edições feitas em qualquer tela do Editor de Conteúdo (Loot, Economy Core, Eventos, Definições, Clima, Gameplay, Configs, Territórios ou Validador) aparecerão aqui para revisão antes de publicar."}
          </p>
        )}
        <ul className="draft-files">
          {files.map((f) => (
            <li key={f.path}>
              <div className="inline-form">
                <button type="button" className="link-btn strong" aria-expanded={open === f.path} onClick={() => setOpen(open === f.path ? null : f.path)}>
                  {open === f.path ? "▾" : "▸"} {f.path}
                </button>
                <span className="small muted grow">
                  {f.size < 0 ? "remoção" : f.base_sha256 ? `${f.size} bytes` : `arquivo novo · ${f.size} bytes`} · {f.updated_by} · {when(f.updated_at)}
                </span>
                {canEdit && (
                  <button type="button" className="btn" disabled={drop.isPending} onClick={() => drop.mutate(f.path)}>
                    Tirar do rascunho
                  </button>
                )}
              </div>
              {open === f.path && <FileDiff slug={slug} path={f.path} />}
            </li>
          ))}
        </ul>
      </section>

      <section className="card table-card">
        <h2>Publicações</h2>
        <table className="table">
          <thead>
            <tr>
              <th>Quando</th>
              <th>Lote</th>
              <th>Arquivos</th>
              <th>Gatilho</th>
              <th>Por</th>
              <th aria-label="Ações" />
            </tr>
          </thead>
          <tbody>
            {batches.map((b) => (
              <tr key={b.batch_id}>
                <td className="small">{when(b.published_at)}</td>
                <td className="mono small">{b.batch_id}</td>
                <td className="small">{(hist.data ?? []).filter((h) => h.batch_id === b.batch_id).map((h) => h.path + (h.removed ? " (removido)" : "")).join(", ")}</td>
                <td>{b.trigger}</td>
                <td className="small">{b.published_by}</td>
                <td className="row-actions">
                  {canEdit && b.status === "applied" && (
                    <button type="button" className="btn" disabled={revert.isPending} onClick={() => void askRevert(b.batch_id)}>
                      Reverter lote
                    </button>
                  )}
                </td>
              </tr>
            ))}
            {hist.isSuccess && batches.length === 0 && (
              <tr>
                <td colSpan={6} className="muted">
                  Nenhuma publicação ainda.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </section>
    </>
  );
}

function FileDiff({ slug, path }: { slug: string; path: string }) {
  const q = useQuery({ queryKey: ["content", slug, "diff", path], queryFn: () => api<ThreeWay>(`/v1/instances/${encodeURIComponent(slug)}/content/diff?path=${encodeURIComponent(path)}`) });
  if (q.isError) return <p className="form-error">{errText(q.error)}</p>;
  if (!q.data) return <p className="muted small">Carregando…</p>;
  return (
    <div className="stack">
      {q.data.conflict && (
        <>
          <p className="bad small">Conflito: o disco mudou depois que a edição começou (base → disco):</p>
          <DiffView text={q.data.base_to_disk} />
          <p className="small muted">Rascunho em relação ao disco atual:</p>
        </>
      )}
      <DiffView text={q.data.disk_to_draft} />
    </div>
  );
}
