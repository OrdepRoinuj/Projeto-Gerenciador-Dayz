import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  api,
  ApiError,
  deferValidatorProblems,
  getEconomyCore,
  importModTypes,
  saveEconomyCoreCE,
  saveRootClass,
  splitTypes,
  undeferValidatorProblems,
  type CEFileType,
  type EconomyCoreModCandidate,
  type EconomyCoreView,
  type TypesView,
} from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";

const ceTypes: CEFileType[] = ["types", "spawnabletypes", "globals", "economy", "events", "messages"];

const errText = (e: unknown) => {
  if (!e) return null;
  if (e instanceof ApiError) {
    if (e.status === 401) return `Não autenticado (401): ${e.message}`;
    if (e.status === 403) return `Acesso restrito (403): ${e.message}`;
    if (e.status === 409) return `Conflito (409): ${e.message}`;
    if (e.status >= 500) return `Serviço indisponível (${e.status}): ${e.message}`;
    return e.message;
  }
  return "Serviço indisponível: falha de rede ao comunicar com o servidor.";
};

function previewRelPath(folder: string, file: string): string {
  const f = folder.trim().replace(/\\/g, "/").replace(/^\/+|\/+$/g, "");
  const n = file.trim().replace(/\\/g, "/").replace(/^\/+/, "");
  if (!n) return f ? `${f}/` : "";
  return f ? `${f}/${n}` : n;
}

export function ContentEconomyCore() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const initialFolder = searchParams.get("folder") ?? "";
  const initialName = searchParams.get("name") ?? "";
  const focusPath = (searchParams.get("q") ?? "").toLowerCase();
  const { me } = useAuth();
  const qc = useQueryClient();
  const canEdit = atLeast(roleFor(me, slug), "admin");

  const coreQ = useQuery({
    queryKey: ["content", slug, "economy-core"],
    queryFn: () => getEconomyCore(slug),
    enabled: !!slug,
  });

  const typesQ = useQuery({
    queryKey: ["content", slug, "types"],
    queryFn: () => api<TypesView>(`/v1/instances/${encodeURIComponent(slug)}/content/types`),
    enabled: !!slug,
  });

  // Seção 1: novo registro <ce><file>
  const [ceFolder, setCeFolder] = useState(initialFolder || "custom");
  const [ceName, setCeName] = useState(initialName);
  const [ceType, setCeType] = useState<CEFileType>("types");

  useEffect(() => {
    if (initialFolder) setCeFolder(initialFolder);
    if (initialName) setCeName(initialName);
  }, [initialFolder, initialName]);

  // Seção 2: novo <rootclass>
  const [rcName, setRcName] = useState("");
  const [rcLod, setRcLod] = useState("");
  const [rcAct, setRcAct] = useState("");

  // Seção 3: Type Splitter
  const [sourceFile, setSourceFile] = useState("db/types.xml");
  const [splitterSearch, setSplitterSearch] = useState("");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [targetFolder, setTargetFolder] = useState("custom");
  const [targetFile, setTargetFile] = useState("");
  const [splitMode, setSplitMode] = useState<"move" | "copy">("move");

  // Seção 1B: nomes/pastas editáveis por mod para consolidação em arquivo único
  const [modFolders, setModFolders] = useState<Record<string, string>>({});
  const [modFiles, setModFiles] = useState<Record<string, string>>({});
  const [activeModAction, setActiveModAction] = useState<string | null>(null);

  const [feedback, setFeedback] = useState<{ text: string; files: string[] } | null>(null);

  const draftRev = coreQ.data?.draft_rev ?? typesQ.data?.draft_rev ?? 0;

  const invalidate = () => void qc.invalidateQueries({ queryKey: ["content", slug] });

  const ceMut = useMutation({
    mutationFn: (vars: { action: "add" | "remove"; folder: string; name: string; type?: CEFileType }) =>
      saveEconomyCoreCE(slug, { ...vars, draft_rev: draftRev }),
    onSuccess: (res, vars) => {
      setFeedback({
        text: vars.action === "add" ? `Registrado ${vars.folder}/${vars.name} em cfgeconomycore.xml` : `Removido registro ${vars.folder}/${vars.name}`,
        files: res.files,
      });
      if (vars.action === "add") setCeName("");
      invalidate();
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) invalidate();
    },
  });

  const rcMut = useMutation({
    mutationFn: (vars: { action: "add" | "delete"; name: string; reportMemoryLOD?: string; act?: string }) =>
      saveRootClass(slug, { ...vars, draft_rev: draftRev }),
    onSuccess: (res, vars) => {
      setFeedback({
        text: vars.action === "add" ? `Adicionada rootclass "${vars.name}"` : `Removida rootclass "${vars.name}"`,
        files: res.files,
      });
      if (vars.action === "add") {
        setRcName("");
        setRcLod("");
        setRcAct("");
      }
      invalidate();
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) invalidate();
    },
  });

  const splitMut = useMutation({
    mutationFn: () =>
      splitTypes(slug, {
        source_file: sourceFile,
        classnames: [...selected],
        target_folder: targetFolder.trim(),
        target_file: targetFile.trim(),
        mode: splitMode,
        draft_rev: draftRev,
      }),
    onSuccess: (res) => {
      setFeedback({
        text: `Type Splitter (${res.mode === "move" ? "mover" : "copiar"}): ${res.count} item(ns) extraído(s) para ${res.target_path}`,
        files: res.files,
      });
      setSelected(new Set());
      setTargetFile("");
      invalidate();
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) invalidate();
    },
  });

  const modImportMut = useMutation({
    mutationFn: (vars: { mod_id: string; mod_name: string; target_folder: string; target_file: string }) =>
      importModTypes(slug, {
        mod_id: vars.mod_id,
        target_folder: vars.target_folder.trim(),
        target_file: vars.target_file.trim(),
        draft_rev: draftRev,
      }),
    onSuccess: (res, vars) => {
      setActiveModAction(null);
      const actionLabel = res.merged ? "mesclado(s)" : "consolidado(s)";
      const skippedPart = res.skipped_count > 0 ? ` (${res.skipped_count} já existente(s) preservado(s))` : "";
      qc.setQueryData<EconomyCoreView>(["content", slug, "economy-core"], (prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          draft_rev: res.draft_rev,
          in_draft: prev.in_draft || res.files.includes("cfgeconomycore.xml"),
          mod_candidates: prev.mod_candidates?.map((item) =>
            item.mod_id === vars.mod_id
              ? {
                  ...item,
                  missing_items: 0,
                  registered_path: res.target_path,
                  deferred: false,
                  deferred_count: 0,
                  deferred_by: undefined,
                  deferred_at: undefined,
                  defer_reason: undefined,
                  fingerprints: [],
                  pending_problems: [],
                }
              : item,
          ),
        };
      });
      setFeedback({
        text: `Mod ${vars.mod_name}: ${res.added_count} item(ns) ${actionLabel} em ${res.target_path}${skippedPart}`,
        files: res.files,
      });
      invalidate();
    },
    onError: (e) => {
      setActiveModAction(null);
      if (e instanceof ApiError && e.status === 409) invalidate();
    },
  });

  const modDeferMut = useMutation({
    mutationFn: (mod: EconomyCoreModCandidate) => {
      const items = (mod.pending_problems ?? []).map((pp) => ({
        fingerprint: pp.fingerprint,
        rule: pp.rule,
        file_path: pp.file_path,
        item_key: pp.item_key,
      }));
      if (items.length > 0) {
        return deferValidatorProblems(slug, { items });
      }
      return deferValidatorProblems(slug, { fingerprints: mod.fingerprints ?? [] });
    },
    onSuccess: (res, mod) => {
      setActiveModAction(null);
      const byFP = new Map(res.deferred.map((d) => [d.fingerprint, d]));
      const latest = res.deferred[0];
      qc.setQueryData<EconomyCoreView>(["content", slug, "economy-core"], (prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          mod_candidates: prev.mod_candidates?.map((item) =>
            item.mod_id === mod.mod_id
              ? {
                  ...item,
                  deferred: true,
                  deferred_count: res.count,
                  deferred_by: latest?.marked_by ?? item.deferred_by,
                  deferred_at: latest?.marked_at ?? item.deferred_at,
                  defer_reason: latest?.reason ?? item.defer_reason,
                  pending_problems: item.pending_problems?.map((pp) => {
                    const hit = byFP.get(pp.fingerprint);
                    return hit
                      ? {
                          ...pp,
                          deferred: true,
                          deferred_by: hit.marked_by,
                          deferred_at: hit.marked_at,
                          defer_reason: hit.reason,
                        }
                      : { ...pp, deferred: true };
                  }),
                }
              : item,
          ),
        };
      });
      setFeedback({
        text: `Mod ${mod.mod_name}: ${res.count} pendência(s) marcada(s) no Validador.`,
        files: [],
      });
      invalidate();
    },
    onError: (e) => {
      setActiveModAction(null);
      if (e instanceof ApiError && e.status === 409) invalidate();
    },
  });

  const modUndeferMut = useMutation({
    mutationFn: (mod: EconomyCoreModCandidate) => {
      const fps = mod.fingerprints?.length
        ? mod.fingerprints
        : (mod.pending_problems ?? []).map((pp) => pp.fingerprint);
      return undeferValidatorProblems(slug, { fingerprints: fps });
    },
    onSuccess: (res, mod) => {
      setActiveModAction(null);
      qc.setQueryData<EconomyCoreView>(["content", slug, "economy-core"], (prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          mod_candidates: prev.mod_candidates?.map((item) =>
            item.mod_id === mod.mod_id
              ? {
                  ...item,
                  deferred: false,
                  deferred_count: 0,
                  deferred_by: undefined,
                  deferred_at: undefined,
                  defer_reason: undefined,
                  pending_problems: item.pending_problems?.map((pp) => ({
                    ...pp,
                    deferred: false,
                    deferred_by: undefined,
                    deferred_at: undefined,
                    defer_reason: undefined,
                  })),
                }
              : item,
          ),
        };
      });
      setFeedback({
        text: `Mod ${mod.mod_name}: ${res.removed_count} pendência(s) desmarcada(s) no Validador.`,
        files: [],
      });
      invalidate();
    },
    onError: (e) => {
      setActiveModAction(null);
      if (e instanceof ApiError && e.status === 409) invalidate();
    },
  });

  const sourceFiles = useMemo(() => {
    const list = (typesQ.data?.files ?? []).map((f) => f.path);
    return list.length > 0 ? list : ["db/types.xml"];
  }, [typesQ.data]);

  const sourceItems = useMemo(() => {
    const term = splitterSearch.trim().toLowerCase();
    return (typesQ.data?.types ?? []).filter((t) => {
      if (t.file !== sourceFile) return false;
      if (!term) return true;
      return t.name.toLowerCase().includes(term) || t.category.toLowerCase().includes(term);
    });
  }, [typesQ.data, sourceFile, splitterSearch]);

  const toggleItem = (name: string) => {
    const next = new Set(selected);
    if (next.has(name)) next.delete(name);
    else next.add(name);
    setSelected(next);
  };

  const handleAddCE = (e: FormEvent) => {
    e.preventDefault();
    ceMut.mutate({ action: "add", folder: ceFolder.trim(), name: ceName.trim(), type: ceType });
  };

  const handleAddRC = (e: FormEvent) => {
    e.preventDefault();
    rcMut.mutate({ action: "add", name: rcName.trim(), reportMemoryLOD: rcLod.trim() || undefined, act: rcAct.trim() || undefined });
  };

  const handleSplit = (e: FormEvent) => {
    e.preventDefault();
    splitMut.mutate();
  };

  const resetModMutationErrors = () => {
    modImportMut.reset();
    modDeferMut.reset();
    modUndeferMut.reset();
    setFeedback(null);
  };

  const modBusy = modImportMut.isPending || modDeferMut.isPending || modUndeferMut.isPending;
  const mutErr =
    ceMut.error ?? rcMut.error ?? splitMut.error ?? modImportMut.error ?? modDeferMut.error ?? modUndeferMut.error;

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Economy Core &amp; Type Splitter</h1>
          <p className="muted">
            {slug} · cfgeconomycore.xml · alterações ficam apenas no rascunho até a publicação (disco intacto)
          </p>
        </div>
        <div className="head-actions">
          <button type="button" className="btn" onClick={invalidate} disabled={coreQ.isFetching}>
            Atualizar
          </button>
        </div>
      </header>

      {coreQ.isError && (
        <div className="card alert" role="alert">
          {errText(coreQ.error)}
        </div>
      )}

      {mutErr && (
        <div className="card alert" role="alert">
          {errText(mutErr)}
        </div>
      )}

      {feedback && (
        <div className="card notice" role="status">
          <strong>{feedback.text}</strong>
          {feedback.files.length > 0 && (
            <>
              {" "}
              · rascunho atualizado em {feedback.files.join(", ")}. Revise e publique em{" "}
              <Link to={`/content/${encodeURIComponent(slug)}/publish`}>Publicar / Diff</Link> (lembre-se de reiniciar o DayZServer após publicar).
            </>
          )}
        </div>
      )}

      {coreQ.data && (
        <div className="stack">
          <div className="chips files-bar">
            <span className={coreQ.data.in_draft ? "chip draft-chip" : "chip"}>
              cfgeconomycore.xml{!coreQ.data.exists ? " · ausente" : coreQ.data.in_draft ? " · rascunho" : ""}
            </span>
            <span className="chip">{coreQ.data.chain.total_types} tipos efetivos</span>
            <span className="chip">{coreQ.data.chain.types_files.length} arquivo(s) de tipos na cadeia</span>
            {coreQ.data.chain.override_count > 0 && <span className="chip">{coreQ.data.chain.override_count} override(s)</span>}
            {coreQ.data.chain.duplicate_count > 0 && <span className="chip bad-chip">{coreQ.data.chain.duplicate_count} duplicata(s)</span>}
            {!canEdit && <span className="chip">Somente leitura (Admin+ para editar)</span>}
          </div>

          {/* Seção 1: Pastas <ce> e arquivos extras registrados */}
          <section className="card stack" aria-label="Pastas CE e arquivos registrados">
            <h2>Pastas &lt;ce&gt; e Arquivos Extras</h2>
            {coreQ.data.ce_folders.length === 0 ? (
              <p className="small muted">Nenhum bloco &lt;ce folder&gt; registrado em cfgeconomycore.xml.</p>
            ) : (
              <div className="eco-folders">
                {coreQ.data.ce_folders.map((grp) => (
                  <div key={`${grp.folder}-${grp.line}`} className="eco-folder-card">
                    <div className="eco-folder-head">
                      <span className="mono strong">folder=&quot;{grp.folder || "."}&quot;</span>
                      <span className="small muted">{grp.files.length} arquivo(s)</span>
                    </div>
                    <table className="table compact">
                      <thead>
                        <tr>
                          <th>Arquivo</th>
                          <th>Tipo</th>
                          <th>Status</th>
                          <th className="num">Itens</th>
                          <th aria-label="Ações" />
                        </tr>
                      </thead>
                      <tbody>
                        {grp.files.map((f) => {
                          const isFocused = !!focusPath && (f.path.toLowerCase() === focusPath || f.name.toLowerCase() === focusPath);
                          return (
                          <tr key={`${f.path}-${f.type}`} className={isFocused ? "selected-row" : undefined}>
                            <td className="mono small">{f.name}</td>
                            <td>
                              <span className="chip">{f.type || "—"}</span>
                            </td>
                            <td>
                              {!f.exists ? (
                                <span className="badge bad">ausente</span>
                              ) : f.in_draft ? (
                                <span className="badge warn">rascunho</span>
                              ) : (
                                <span className="badge ok">ok</span>
                              )}
                            </td>
                            <td className="num mono small">{f.type === "types" ? f.item_count ?? 0 : "—"}</td>
                            <td className="row-actions">
                              {canEdit && (
                                <button
                                  type="button"
                                  className="defs-act bad"
                                  disabled={ceMut.isPending}
                                  onClick={() => ceMut.mutate({ action: "remove", folder: grp.folder, name: f.name, type: f.type as CEFileType })}
                                >
                                  Remover
                                </button>
                              )}
                            </td>
                          </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                ))}
              </div>
            )}

            {canEdit && (
              <form className="inline-form" onSubmit={handleAddCE} aria-label="Registrar arquivo CE">
                <input
                  aria-label="Pasta CE"
                  placeholder="Pasta (ex.: custom)"
                  value={ceFolder}
                  onChange={(e) => setCeFolder(e.target.value)}
                />
                <input
                  aria-label="Nome do arquivo CE"
                  placeholder="Arquivo (ex.: extra_types.xml)"
                  value={ceName}
                  onChange={(e) => setCeName(e.target.value)}
                  required
                />
                <select aria-label="Tipo CE" value={ceType} onChange={(e) => setCeType(e.target.value as CEFileType)}>
                  {ceTypes.map((t) => (
                    <option key={t} value={t}>
                      {t}
                    </option>
                  ))}
                </select>
                <button type="submit" className="btn primary-btn" disabled={ceMut.isPending || !ceName.trim()}>
                  Registrar arquivo CE
                </button>
              </form>
            )}
          </section>

          {/* Seção 1B: Importação consolidada de types de mods ativos (1 arquivo por mod com nome editável) */}
          {(coreQ.data.mod_candidates?.length ?? 0) > 0 && (
            <section className="card stack" aria-label="Types de mods ativos">
              <h2>Types de Mods Ativos (1 arquivo por mod)</h2>
              <p className="small muted">
                Todos os arquivos <code>*types*.xml</code> de um mesmo mod são consolidados em um único arquivo XML no rascunho (sem duplicar itens já
                presentes e sem alterar <code>mpmissions/</code> até publicar). Você pode editar livremente o nome do arquivo antes de incluir.
              </p>
              <div className="stack">
                {(coreQ.data.mod_candidates ?? []).map((m) => {
                  const folderVal = modFolders[m.mod_id] ?? m.target_folder;
                  const fileVal = modFiles[m.mod_id] ?? m.suggested_file;
                  const preview = previewRelPath(folderVal, fileVal);
                  const isMerged = m.missing_items === 0;
                  const isDeferredMod = Boolean(m.deferred);
                  const pendingFPs = m.fingerprints?.length
                    ? m.fingerprints
                    : (m.pending_problems ?? []).map((pp) => pp.fingerprint);
                  const canTogglePending = canEdit && m.missing_items > 0 && pendingFPs.length > 0;
                  const isImportingThis = activeModAction === `import:${m.mod_id}` && modImportMut.isPending;
                  const isDeferringThis = activeModAction === `defer:${m.mod_id}` && modDeferMut.isPending;
                  const isUndeferringThis = activeModAction === `undefer:${m.mod_id}` && modUndeferMut.isPending;
                  return (
                    <div key={m.mod_id} className="eco-folder-card stack">
                      <div className="eco-folder-head">
                        <span className="strong">
                          {m.mod_name}{" "}
                          {isDeferredMod && <span className="badge pending">pendente</span>}
                        </span>
                        <span className="small muted">
                          {m.source_files.length} XML(s) no mod · {m.total_items} item(ns) ·{" "}
                          {m.missing_items > 0 ? `${m.missing_items} ausente(s)` : "todos já na economia"}
                        </span>
                      </div>
                      <div className="small muted">
                        Caminho final: <code className="mono">{preview || "—"}</code>
                        {m.registered_path && (
                          <>
                            {" "}
                            · <span className="badge ok">registrado: {m.registered_path}</span>
                          </>
                        )}
                        {isDeferredMod && (m.deferred_by || m.defer_reason) && (
                          <>
                            {" "}
                            · Pendente{m.deferred_by ? ` por ${m.deferred_by}` : ""}
                            {m.defer_reason ? ` (${m.defer_reason})` : ""}
                          </>
                        )}
                      </div>
                      {canEdit && (
                        <form
                          className="inline-form"
                          aria-label={`Consolidar types do mod ${m.mod_name}`}
                          onSubmit={(e) => {
                            e.preventDefault();
                            if (isMerged) return;
                            resetModMutationErrors();
                            setActiveModAction(`import:${m.mod_id}`);
                            modImportMut.mutate({
                              mod_id: m.mod_id,
                              mod_name: m.mod_name,
                              target_folder: folderVal,
                              target_file: fileVal,
                            });
                          }}
                        >
                          <input
                            aria-label={`Pasta destino para ${m.mod_name}`}
                            placeholder="custom"
                            value={folderVal}
                            disabled={isMerged || modBusy}
                            onChange={(e) => setModFolders((prev) => ({ ...prev, [m.mod_id]: e.target.value }))}
                          />
                          <input
                            aria-label={`Nome do arquivo para ${m.mod_name}`}
                            placeholder="nome_do_mod.xml"
                            value={fileVal}
                            disabled={isMerged || modBusy}
                            onChange={(e) => setModFiles((prev) => ({ ...prev, [m.mod_id]: e.target.value }))}
                            required
                          />
                          <button
                            type="submit"
                            className="btn primary-btn"
                            disabled={modBusy || isMerged || !fileVal.trim()}
                          >
                            {isImportingThis
                              ? "Consolidando…"
                              : isMerged
                                ? "Mesclado no rascunho"
                                : m.registered_path
                                  ? "Mesclar no rascunho"
                                  : "Incluir no rascunho"}
                          </button>
                          {canTogglePending && !isDeferredMod && (
                            <button
                              type="button"
                              className="btn"
                              aria-label={`Marcar como pendente: ${m.mod_name}`}
                              disabled={modBusy}
                              onClick={() => {
                                resetModMutationErrors();
                                setActiveModAction(`defer:${m.mod_id}`);
                                modDeferMut.mutate(m);
                              }}
                            >
                              {isDeferringThis ? "Marcando…" : "Marcar como pendente"}
                            </button>
                          )}
                          {canTogglePending && isDeferredMod && (
                            <button
                              type="button"
                              className="btn"
                              aria-label={`Desmarcar pendente: ${m.mod_name}`}
                              disabled={modBusy}
                              onClick={() => {
                                resetModMutationErrors();
                                setActiveModAction(`undefer:${m.mod_id}`);
                                modUndeferMut.mutate(m);
                              }}
                            >
                              {isUndeferringThis ? "Desmarcando…" : "Desmarcar pendente"}
                            </button>
                          )}
                        </form>
                      )}
                    </div>
                  );
                })}
              </div>
            </section>
          )}

          {/* Seção 2: CE Managed Classes (<classes>) */}
          <section className="card stack" aria-label="CE Managed Classes">
            <h2>CE Managed Classes (&lt;classes&gt;)</h2>
            <div className="card warn-card eco-didactic" role="note">
              <strong>Atenção — não liste itens comuns de loot aqui:</strong> a seção <code>&lt;classes&gt;</code> (<code>&lt;rootclass&gt;</code>)
              destina-se apenas a classes raiz/especiais do motor DayZ (como <code>DefaultWeapon</code>, <code>DefaultMagazine</code>,{" "}
              <code>Inventory_Base</code>, <code>HouseNoDestruct</code>, <code>SurvivorBase</code>, <code>ZombieBase</code> e <code>CarScript</code>).
              Listar itens comuns de loot aqui pode desativar ou corromper o spawn da Central Economy.
            </div>
            <div className="table-card">
              <table className="table compact">
                <thead>
                  <tr>
                    <th>Rootclass</th>
                    <th>reportMemoryLOD</th>
                    <th>act</th>
                    <th aria-label="Ações" />
                  </tr>
                </thead>
                <tbody>
                  {coreQ.data.rootclasses.map((rc) => (
                    <tr key={rc.name}>
                      <td className="mono strong">{rc.name}</td>
                      <td className="mono small">{rc.reportMemoryLOD || <span className="muted">—</span>}</td>
                      <td className="mono small">{rc.act || <span className="muted">—</span>}</td>
                      <td className="row-actions">
                        {canEdit && (
                          <button
                            type="button"
                            className="defs-act bad"
                            disabled={rcMut.isPending}
                            onClick={() => rcMut.mutate({ action: "delete", name: rc.name })}
                          >
                            Remover
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
                  {coreQ.data.rootclasses.length === 0 && (
                    <tr>
                      <td colSpan={4} className="small muted">
                        Nenhuma rootclass listada em &lt;classes&gt;.
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>

            {canEdit && (
              <form className="inline-form" onSubmit={handleAddRC} aria-label="Adicionar rootclass">
                <input
                  aria-label="Nome da rootclass"
                  placeholder="Classe raiz (ex.: DefaultWeapon)"
                  value={rcName}
                  onChange={(e) => setRcName(e.target.value)}
                  required
                />
                <input
                  aria-label="reportMemoryLOD"
                  placeholder="reportMemoryLOD (opcional: no)"
                  value={rcLod}
                  onChange={(e) => setRcLod(e.target.value)}
                />
                <input
                  aria-label="act"
                  placeholder="act (opcional: character/car)"
                  value={rcAct}
                  onChange={(e) => setRcAct(e.target.value)}
                />
                <button type="submit" className="btn" disabled={rcMut.isPending || !rcName.trim()}>
                  Adicionar rootclass
                </button>
              </form>
            )}
          </section>

          {/* Seção 3: Assistente Type Splitter */}
          <section className="card stack" aria-label="Assistente Type Splitter">
            <h2>Assistente Type Splitter</h2>
            <p className="small muted">
              Mova ou copie itens selecionados para arquivos modulares no rascunho com registro automático em <code>cfgeconomycore.xml</code>. O
              disco só muda ao publicar.
            </p>
            <form className="stack" onSubmit={handleSplit}>
              <div className="eco-split-controls">
                <label>
                  Arquivo de origem
                  <select
                    aria-label="Arquivo de origem"
                    value={sourceFile}
                    onChange={(e) => {
                      setSourceFile(e.target.value);
                      setSelected(new Set());
                    }}
                  >
                    {sourceFiles.map((f) => (
                      <option key={f} value={f}>
                        {f}
                      </option>
                    ))}
                  </select>
                </label>
                <label>
                  Pasta destino
                  <input
                    aria-label="Pasta destino"
                    value={targetFolder}
                    onChange={(e) => setTargetFolder(e.target.value)}
                    placeholder="custom"
                  />
                </label>
                <label>
                  Arquivo destino (.xml)
                  <input
                    aria-label="Arquivo destino"
                    value={targetFile}
                    onChange={(e) => setTargetFile(e.target.value)}
                    placeholder="weapons_types.xml"
                    required
                  />
                </label>
                <label>
                  Modo
                  <select aria-label="Modo do Type Splitter" value={splitMode} onChange={(e) => setSplitMode(e.target.value as "move" | "copy")}>
                    <option value="move">Mover (remove da origem)</option>
                    <option value="copy">Copiar (mantém na origem)</option>
                  </select>
                </label>
              </div>

              <div className="inline-form">
                <input
                  type="search"
                  aria-label="Buscar itens para o Type Splitter"
                  placeholder="Filtrar itens por classname ou categoria"
                  value={splitterSearch}
                  onChange={(e) => setSplitterSearch(e.target.value)}
                />
                <button
                  type="button"
                  className="btn"
                  onClick={() => setSelected(new Set(sourceItems.slice(0, 200).map((t) => t.name)))}
                  disabled={sourceItems.length === 0}
                >
                  Marcar visíveis ({Math.min(sourceItems.length, 200)})
                </button>
                <button type="button" className="btn" onClick={() => setSelected(new Set())} disabled={selected.size === 0}>
                  Limpar seleção ({selected.size})
                </button>
              </div>

              <div className="eco-picker-list" role="group" aria-label="Itens selecionáveis">
                {sourceItems.slice(0, 200).map((t) => (
                  <label key={t.name} className="check eco-picker-item">
                    <input
                      type="checkbox"
                      checked={selected.has(t.name)}
                      disabled={!canEdit}
                      onChange={() => toggleItem(t.name)}
                    />
                    <span className="mono">{t.name}</span>
                    {t.category && <span className="small muted">· {t.category}</span>}
                  </label>
                ))}
                {sourceItems.length === 0 && <p className="small muted">Nenhum item neste arquivo/filtro.</p>}
                {sourceItems.length > 200 && (
                  <p className="small muted">Mostrando 200 de {sourceItems.length} itens — refine a busca para selecionar outros.</p>
                )}
              </div>

              {canEdit && (
                <div className="inline-form">
                  <button
                    type="submit"
                    className="btn primary-btn"
                    disabled={splitMut.isPending || selected.size === 0 || !targetFile.trim()}
                  >
                    {splitMut.isPending
                      ? "Extraindo no rascunho…"
                      : `${splitMode === "move" ? "Mover" : "Copiar"} ${selected.size} item(ns) no rascunho`}
                  </button>
                </div>
              )}
            </form>
          </section>
        </div>
      )}
    </>
  );
}
