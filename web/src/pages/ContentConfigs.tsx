import { useEffect, useMemo, useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, listMissionConfigs, readMissionConfig, saveMissionConfig, type BlockedConfigRule } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";

function errText(e: unknown): string | null {
  if (e instanceof ApiError) {
    if (e.status === 401) return `Não autenticado (401): ${e.message}`;
    if (e.status === 403) return `Acesso restrito (403): ${e.message}`;
    return e.message;
  }
  return e ? "falha de rede" : null;
}

function validateClientSyntax(format: "json" | "xml", text: string): string | null {
  if (!text.trim()) return format === "json" ? "JSON vazio." : "XML vazio.";
  if (format === "json") {
    try {
      JSON.parse(text);
      return null;
    } catch (e) {
      return e instanceof Error ? `JSON inválido: ${e.message}` : "JSON inválido.";
    }
  }
  if (typeof DOMParser !== "undefined") {
    const doc = new DOMParser().parseFromString(text, "application/xml");
    const errNode = doc.querySelector("parsererror");
    if (errNode) {
      return `XML inválido: ${(errNode.textContent ?? "erro de sintaxe").trim().split("\n")[0]}`;
    }
  }
  return null;
}

function blockedFromError(e: unknown, slug: string): BlockedConfigRule | null {
  if (!(e instanceof ApiError) || !e.body?.blocked) return null;
  const rawRedirect = typeof e.body.redirect_path === "string" ? e.body.redirect_path : "";
  return {
    path: typeof e.body.path === "string" ? e.body.path : "",
    editor: typeof e.body.editor === "string" ? e.body.editor : "",
    editor_label: typeof e.body.editor_label === "string" ? e.body.editor_label : "editor dedicado",
    redirect_path: rawRedirect.replace(":slug", encodeURIComponent(slug)),
  };
}

export function ContentConfigs() {
  const { slug = "" } = useParams();
  const [searchParams, setSearchParams] = useSearchParams();
  const { me } = useAuth();
  const qc = useQueryClient();
  const canEdit = atLeast(roleFor(me, slug), "admin");

  const listQ = useQuery({
    queryKey: ["content", slug, "configs"],
    queryFn: () => listMissionConfigs(slug),
    enabled: !!slug,
  });

  const requestedFile = searchParams.get("file") ?? "";
  const activePath = requestedFile || (listQ.data?.files[0]?.path ?? "");

  const fileQ = useQuery({
    queryKey: ["content", slug, "configs", "file", activePath],
    queryFn: () => readMissionConfig(slug, activePath),
    enabled: !!slug && !!activePath,
    retry: false,
  });

  const [draftText, setDraftText] = useState("");
  const [loadedKey, setLoadedKey] = useState("");
  const [savedBanner, setSavedBanner] = useState<string | null>(null);

  useEffect(() => {
    if (!fileQ.data) return;
    const nextKey = `${fileQ.data.path}|${fileQ.data.draft_rev}`;
    if (nextKey !== loadedKey) {
      setLoadedKey(nextKey);
      setDraftText(fileQ.data.content);
    }
  }, [fileQ.data, loadedKey]);

  const selectFile = (path: string) => {
    setSavedBanner(null);
    setLoadedKey("");
    setSearchParams({ file: path });
  };

  const blocked = useMemo(() => {
    const fromErr = blockedFromError(fileQ.error, slug);
    if (fromErr) return fromErr;
    if (!activePath || !listQ.data) return null;
    const hit = listQ.data.blocked.find((b) => b.path.toLowerCase() === activePath.toLowerCase());
    if (!hit) return null;
    return { ...hit, redirect_path: hit.redirect_path.replace(":slug", encodeURIComponent(slug)) };
  }, [fileQ.error, activePath, listQ.data, slug]);

  const format = fileQ.data?.format ?? (activePath.toLowerCase().endsWith(".json") ? "json" : "xml");
  const syntaxErr = fileQ.data ? validateClientSyntax(format, draftText) : null;
  const dirty = fileQ.data !== undefined && draftText !== fileQ.data.content;

  const saveMut = useMutation({
    mutationFn: () =>
      saveMissionConfig(slug, {
        path: fileQ.data!.path,
        content: draftText,
        draft_rev: fileQ.data!.draft_rev,
      }),
    onSuccess: (res) => {
      setSavedBanner(res.path);
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) {
        void qc.invalidateQueries({ queryKey: ["content", slug, "configs"] });
      }
    },
  });

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Configs da Missão</h1>
          <p className="muted">
            {slug} · arquivos secundários JSON/XML · validação estrita antes de gravar no rascunho (disco intacto)
          </p>
        </div>
        <div className="head-actions">
          <button type="button" className="btn" onClick={() => void qc.invalidateQueries({ queryKey: ["content", slug, "configs"] })}>
            Atualizar
          </button>
        </div>
      </header>

      {listQ.isError && (
        <div className="card alert" role="alert">
          {errText(listQ.error)}
        </div>
      )}

      {savedBanner && (
        <div className="card notice" role="status">
          <strong>{savedBanner}</strong> salvo no rascunho. Revise e publique em{" "}
          <Link to={`/content/${encodeURIComponent(slug)}/publish`}>Publicar / Diff</Link>.
        </div>
      )}

      <div className="configs-layout">
        <aside className="card stack configs-sidebar" aria-label="Arquivos secundários da missão">
          <h2>Arquivos secundários</h2>
          {listQ.isLoading && <p className="small muted">Carregando lista…</p>}
          {listQ.data && listQ.data.files.length === 0 && (
            <p className="small muted">Nenhum arquivo secundário JSON/XML encontrado na missão.</p>
          )}
          <ul className="defs-list">
            {(listQ.data?.files ?? []).map((f) => {
              const selected = activePath.toLowerCase() === f.path.toLowerCase();
              return (
                <li key={f.path}>
                  <button
                    type="button"
                    className={selected ? "configs-file-btn active" : "configs-file-btn"}
                    aria-current={selected ? "true" : undefined}
                    onClick={() => selectFile(f.path)}
                  >
                    <span className="mono ellipsis">{f.display_name || f.path}</span>
                    <span className="chips health-row-chips">
                      <span className="chip">{f.format.toUpperCase()}</span>
                      {f.in_draft && <span className="chip draft-chip">rascunho</span>}
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>

          {listQ.data && listQ.data.blocked.length > 0 && (
            <div className="stack">
              <div className="kicker">Editores dedicados (bloqueados aqui)</div>
              <p className="small muted">
                Arquivos estruturados como <code>db/types.xml</code>, <code>cfgweather.xml</code> e <code>cfgeconomycore.xml</code> abrem apenas no seu editor próprio.
              </p>
            </div>
          )}
        </aside>

        <section className="card stack configs-editor" aria-label="Editor de arquivo secundário">
          {blocked ? (
            <div className="failure stack" role="alert">
              <strong>Edição bruta bloqueada para {blocked.path || activePath}</strong>
              <p>
                Este arquivo possui editor estruturado próprio (<strong>{blocked.editor_label}</strong>) para evitar sobrescrita acidental e
                preservar o formato via <code>xmlpatch</code>/<code>jsonpatch</code>.
              </p>
              <div>
                <Link className="btn primary-btn" to={blocked.redirect_path}>
                  Abrir em {blocked.editor_label}
                </Link>
              </div>
            </div>
          ) : fileQ.isError ? (
            <div className="card alert" role="alert">
              {errText(fileQ.error)}
            </div>
          ) : !activePath ? (
            <p className="muted">Selecione um arquivo secundário na barra lateral para visualizar ou editar no rascunho.</p>
          ) : fileQ.isLoading ? (
            <p className="muted">Carregando {activePath}…</p>
          ) : (
            fileQ.data && (
              <>
                <div className="inline-form">
                  <h2 className="grow mono">{fileQ.data.display_name || fileQ.data.path}</h2>
                  <span className="chip">{fileQ.data.format.toUpperCase()}</span>
                  {fileQ.data.in_draft && <span className="chip draft-chip">rascunho</span>}
                  {!canEdit && <span className="chip">Somente leitura (Admin+ para editar)</span>}
                </div>

                <textarea
                  aria-label={`Conteúdo de ${fileQ.data.display_name || fileQ.data.path}`}
                  className={syntaxErr ? "code-area invalid" : "code-area"}
                  spellCheck={false}
                  readOnly={!canEdit}
                  value={draftText}
                  onChange={(e) => {
                    setDraftText(e.target.value);
                    setSavedBanner(null);
                  }}
                />

                {syntaxErr && (
                  <p className="dialog-error" role="alert">
                    {syntaxErr}
                  </p>
                )}

                {saveMut.isError && (
                  <p className="dialog-error" role="alert">
                    {errText(saveMut.error)}
                  </p>
                )}

                {canEdit && (
                  <div className="inline-form">
                    <button
                      type="button"
                      className="btn primary-btn"
                      disabled={!dirty || !!syntaxErr || saveMut.isPending}
                      onClick={() => saveMut.mutate()}
                    >
                      {saveMut.isPending ? "Salvando…" : "Salvar no rascunho"}
                    </button>
                    <button
                      type="button"
                      className="btn"
                      disabled={!dirty || saveMut.isPending}
                      onClick={() => setDraftText(fileQ.data!.content)}
                    >
                      Reverter alterações locais
                    </button>
                  </div>
                )}
              </>
            )
          )}
        </section>
      </div>
    </>
  );
}
