import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  addDefinition,
  ApiError,
  deleteDefinition,
  findDefinitionUsages,
  getDefinitions,
  renameDefinition,
  type DefinitionKind,
  type DefinitionMutationResult,
  type UserDefGroup,
} from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";

type ModalState =
  | { mode: "add"; kind: DefinitionKind; initialName?: string }
  | { mode: "usages"; kind: DefinitionKind; name: string }
  | { mode: "rename"; kind: DefinitionKind; name: string }
  | { mode: "delete"; kind: DefinitionKind; name: string }
  | null;

const kindLabels: Record<DefinitionKind, string> = {
  category: "Category",
  usage: "Usage",
  value: "Value",
  tag: "Tag",
  user_usage: "Grupo User Usage",
  user_value: "Grupo User Value",
};

const columns: Array<{ kind: DefinitionKind; title: string; key: "categories" | "usages" | "values" | "tags" }> = [
  { kind: "category", title: "Categories", key: "categories" },
  { kind: "usage", title: "Usage", key: "usages" },
  { kind: "value", title: "Values", key: "values" },
  { kind: "tag", title: "Tags", key: "tags" },
];

const usageKindLabel: Record<string, string> = {
  type: "types",
  user_group: "grupo user",
  mapgroupproto: "mapgroupproto",
};

const errText = (e: unknown) => {
  if (e instanceof ApiError) {
    if (e.status === 401) return `Não autenticado (401): ${e.message}`;
    if (e.status === 403) return `Acesso restrito (403): ${e.message}`;
    return e.message;
  }
  return e ? "falha de rede" : null;
};

export function ContentDefinitions() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const initialQ = searchParams.get("q") ?? "";
  const { me } = useAuth();
  const qc = useQueryClient();
  const canEdit = atLeast(roleFor(me, slug), "admin");

  const q = useQuery({
    queryKey: ["content", slug, "definitions"],
    queryFn: () => getDefinitions(slug),
    enabled: !!slug,
  });

  const [search, setSearch] = useState(initialQ);
  const [modal, setModal] = useState<ModalState>(null);
  const [feedback, setFeedback] = useState<{ label: string; res: DefinitionMutationResult } | null>(null);

  useEffect(() => {
    setSearch(initialQ);
  }, [initialQ]);

  const term = search.trim().toLowerCase();
  const filterStrings = (list: string[]) => (term ? list.filter((v) => v.toLowerCase().includes(term)) : list);
  const filterGroups = (list: UserDefGroup[]) =>
    term
      ? list.filter((g) => g.name.toLowerCase().includes(term) || g.members.some((m) => m.toLowerCase().includes(term)))
      : list;

  const onMutated = (label: string, res: DefinitionMutationResult) => {
    setFeedback({ label, res });
    setModal(null);
    void qc.invalidateQueries({ queryKey: ["content", slug] });
  };

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Definições</h1>
          <p className="muted">
            {slug} · cfglimitsdefinition.xml e cfglimitsdefinitionuser.xml · alterações vão para o rascunho via xmlpatch
          </p>
        </div>
        <div className="head-actions">
          <input
            type="search"
            placeholder="Filtrar definições e grupos"
            aria-label="Filtrar definições e grupos"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          <button type="button" className="btn" onClick={() => void q.refetch()} disabled={q.isFetching}>
            Atualizar
          </button>
        </div>
      </header>

      {q.isError && (
        <div className="card alert" role="alert">
          {errText(q.error)}
        </div>
      )}

      {q.data && q.data.warnings.length > 0 && (
        <div className="card warn-card health-warnings" role="status">
          {q.data.warnings.map((w, i) => (
            <div key={i} className="small">
              {w}
            </div>
          ))}
        </div>
      )}

      {feedback && (
        <div className="card notice" role="status">
          <strong>{feedback.label}</strong> · rascunho atualizado em {feedback.res.files.join(", ")}
          {feedback.res.updated_usages ? ` (${feedback.res.updated_usages} referência(s) atualizada(s))` : ""}
          {feedback.res.removed_usages ? ` (${feedback.res.removed_usages} referência(s) removida(s))` : ""}. Revise e publique em{" "}
          <Link to={`/content/${encodeURIComponent(slug)}/publish`}>Publicar / Diff</Link>.
        </div>
      )}

      {q.data && (
        <>
          <div className="chips files-bar">
            <span className={q.data.limits_in_draft ? "chip draft-chip" : "chip"}>
              cfglimitsdefinition.xml{q.data.limits_in_draft ? " · rascunho" : ""}
            </span>
            <span className={q.data.user_in_draft ? "chip draft-chip" : "chip"}>
              cfglimitsdefinitionuser.xml
              {!q.data.has_user_file ? " · ausente" : q.data.user_in_draft ? " · rascunho" : ""}
            </span>
            {!canEdit && <span className="chip">Somente leitura (Admin+ para editar)</span>}
          </div>

          <section className="defs-grid" aria-label="Definições de cfglimitsdefinition.xml">
            {columns.map((col) => {
              const allItems = q.data[col.key];
              const visible = filterStrings(allItems);
              return (
                <div key={col.kind} className="card defs-col">
                  <div className="defs-col-head">
                    <h2>
                      {col.title} <span className="small muted">({allItems.length})</span>
                    </h2>
                    {canEdit && (
                      <button
                        type="button"
                        className="btn defs-add-btn"
                        aria-label={`Adicionar ${col.title}`}
                        onClick={() => setModal({ mode: "add", kind: col.kind })}
                      >
                        + Add
                      </button>
                    )}
                  </div>
                  <ul className="defs-list">
                    {visible.map((item) => (
                      <li key={item} className="defs-item">
                        <span className="mono ellipsis" title={item}>
                          {item}
                        </span>
                        <div className="defs-item-actions">
                          <button
                            type="button"
                            className="defs-act"
                            title="Find usages"
                            aria-label={`Find usages ${col.kind} ${item}`}
                            onClick={() => setModal({ mode: "usages", kind: col.kind, name: item })}
                          >
                            Usos
                          </button>
                          {canEdit && (
                            <>
                              <button
                                type="button"
                                className="defs-act"
                                title="Renomear"
                                aria-label={`Renomear ${col.kind} ${item}`}
                                onClick={() => setModal({ mode: "rename", kind: col.kind, name: item })}
                              >
                                Renomear
                              </button>
                              <button
                                type="button"
                                className="defs-act bad"
                                title="Excluir"
                                aria-label={`Excluir ${col.kind} ${item}`}
                                onClick={() => setModal({ mode: "delete", kind: col.kind, name: item })}
                              >
                                Excluir
                              </button>
                            </>
                          )}
                        </div>
                      </li>
                    ))}
                    {visible.length === 0 && <li className="small muted">Nenhum item.</li>}
                  </ul>
                </div>
              );
            })}
          </section>

          <section className="defs-user-grid" aria-label="Grupos de cfglimitsdefinitionuser.xml">
            {(
              [
                { kind: "user_usage" as DefinitionKind, title: "User Usage (cfglimitsdefinitionuser.xml)", items: filterGroups(q.data.user_usages), total: q.data.user_usages.length },
                { kind: "user_value" as DefinitionKind, title: "User Values (cfglimitsdefinitionuser.xml)", items: filterGroups(q.data.user_values), total: q.data.user_values.length },
              ] as const
            ).map((sec) => (
              <div key={sec.kind} className="card defs-col">
                <div className="defs-col-head">
                  <h2>
                    {sec.title} <span className="small muted">({sec.total})</span>
                  </h2>
                  {canEdit && (
                    <button
                      type="button"
                      className="btn defs-add-btn"
                      aria-label={`Adicionar ${kindLabels[sec.kind]}`}
                      onClick={() => setModal({ mode: "add", kind: sec.kind })}
                    >
                      + Add grupo
                    </button>
                  )}
                </div>
                <ul className="defs-list">
                  {sec.items.map((grp) => (
                    <li key={grp.name} className="defs-user-item">
                      <div className="defs-item">
                        <span className="mono strong">{grp.name}</span>
                        <div className="defs-item-actions">
                          <button
                            type="button"
                            className="defs-act"
                            aria-label={`Find usages ${sec.kind} ${grp.name}`}
                            onClick={() => setModal({ mode: "usages", kind: sec.kind, name: grp.name })}
                          >
                            Usos
                          </button>
                          {canEdit && (
                            <>
                              <button
                                type="button"
                                className="defs-act"
                                aria-label={`Renomear ${sec.kind} ${grp.name}`}
                                onClick={() => setModal({ mode: "rename", kind: sec.kind, name: grp.name })}
                              >
                                Renomear
                              </button>
                              <button
                                type="button"
                                className="defs-act bad"
                                aria-label={`Excluir ${sec.kind} ${grp.name}`}
                                onClick={() => setModal({ mode: "delete", kind: sec.kind, name: grp.name })}
                              >
                                Excluir
                              </button>
                            </>
                          )}
                        </div>
                      </div>
                      <div className="chips defs-members">
                        {grp.members.map((m) => (
                          <span key={m} className="chip">
                            {m}
                          </span>
                        ))}
                        {grp.members.length === 0 && <span className="small muted">sem membros</span>}
                      </div>
                    </li>
                  ))}
                  {sec.items.length === 0 && <li className="small muted">Nenhum grupo definido.</li>}
                </ul>
              </div>
            ))}
          </section>
        </>
      )}

      {modal && q.data && (
        <DefinitionModal
          slug={slug}
          draftRev={q.data.draft_rev}
          modal={modal}
          onClose={() => setModal(null)}
          onMutated={onMutated}
        />
      )}
    </>
  );
}

function DefinitionModal(props: {
  slug: string;
  draftRev: number;
  modal: NonNullable<ModalState>;
  onClose: () => void;
  onMutated: (label: string, res: DefinitionMutationResult) => void;
}) {
  const { slug, draftRev, modal, onClose, onMutated } = props;
  const qc = useQueryClient();
  const [nameInput, setNameInput] = useState(modal.mode === "rename" ? modal.name : modal.mode === "add" ? (modal.initialName ?? "") : "");
  const [membersInput, setMembersInput] = useState("");
  const [updateUsages, setUpdateUsages] = useState(true);
  const [removeUsages, setRemoveUsages] = useState(true);

  const needsUsages = modal.mode !== "add";
  const targetName = modal.mode === "add" ? "" : modal.name;

  const usagesQ = useQuery({
    queryKey: ["content", slug, "definitions", "usages", modal.kind, targetName],
    queryFn: () => findDefinitionUsages(slug, modal.kind, targetName),
    enabled: needsUsages && !!slug && !!targetName,
  });

  const addMut = useMutation({
    mutationFn: () =>
      addDefinition(slug, {
        kind: modal.kind,
        name: nameInput.trim(),
        members:
          modal.kind === "user_usage" || modal.kind === "user_value"
            ? membersInput
                .split(",")
                .map((v) => v.trim())
                .filter(Boolean)
            : undefined,
        draft_rev: draftRev,
      }),
    onSuccess: (res) => onMutated(`Adicionado ${kindLabels[modal.kind]} "${nameInput.trim()}"`, res),
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) void qc.invalidateQueries({ queryKey: ["content", slug, "definitions"] });
    },
  });

  const renameMut = useMutation({
    mutationFn: () =>
      renameDefinition(slug, {
        kind: modal.kind,
        old_name: targetName,
        new_name: nameInput.trim(),
        update_usages: updateUsages,
        draft_rev: draftRev,
      }),
    onSuccess: (res) => onMutated(`Renomeado "${targetName}" para "${nameInput.trim()}"`, res),
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) void qc.invalidateQueries({ queryKey: ["content", slug, "definitions"] });
    },
  });

  const deleteMut = useMutation({
    mutationFn: () =>
      deleteDefinition(slug, {
        kind: modal.kind,
        name: targetName,
        force: !removeUsages,
        remove_usages: removeUsages,
        draft_rev: draftRev,
      }),
    onSuccess: (res) => onMutated(`Excluído ${kindLabels[modal.kind]} "${targetName}"`, res),
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) void qc.invalidateQueries({ queryKey: ["content", slug, "definitions"] });
    },
  });

  const activeErr = addMut.error ?? renameMut.error ?? deleteMut.error ?? usagesQ.error;
  const busy = addMut.isPending || renameMut.isPending || deleteMut.isPending;

  const groupedByFile = useMemo(() => {
    const map = new Map<string, number>();
    for (const [f, count] of Object.entries(usagesQ.data?.by_file ?? {})) map.set(f, count);
    return [...map.entries()].sort((a, b) => a[0].localeCompare(b[0]));
  }, [usagesQ.data]);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (modal.mode === "add") addMut.mutate();
    else if (modal.mode === "rename") renameMut.mutate();
    else if (modal.mode === "delete") deleteMut.mutate();
  };

  const title =
    modal.mode === "add"
      ? `Adicionar ${kindLabels[modal.kind]}`
      : modal.mode === "usages"
        ? `Find usages · ${kindLabels[modal.kind]} "${modal.name}"`
        : modal.mode === "rename"
          ? `Renomear ${kindLabels[modal.kind]} "${modal.name}"`
          : `Excluir ${kindLabels[modal.kind]} "${modal.name}"`;

  return (
    <div className="defs-backdrop" role="presentation" onClick={(e) => e.target === e.currentTarget && !busy && onClose()}>
      <form className="dialog wide" role="dialog" aria-modal="true" aria-label={title} onSubmit={submit}>
        <div className="inline-form">
          <h2 className="grow">{title}</h2>
          <button type="button" className="icon-btn" aria-label="Fechar" onClick={onClose} disabled={busy}>
            ✕
          </button>
        </div>

        {modal.mode === "add" && (
          <>
            <label>
              Nome
              <input
                aria-label="Nome da definição"
                value={nameInput}
                onChange={(e) => setNameInput(e.target.value)}
                placeholder="ex.: MilitaryTier5"
                required
                autoFocus
              />
            </label>
            {(modal.kind === "user_usage" || modal.kind === "user_value") && (
              <label>
                Membros (separados por vírgula; também adiciona a grupo existente)
                <input
                  aria-label="Membros do grupo"
                  value={membersInput}
                  onChange={(e) => setMembersInput(e.target.value)}
                  placeholder="ex.: Town, Village"
                />
              </label>
            )}
          </>
        )}

        {needsUsages && (
          <div className="stack">
            {usagesQ.isLoading && <p className="muted small">Buscando referências na missão…</p>}
            {usagesQ.data && (
              <>
                <p className="small">
                  <strong>{usagesQ.data.total} referência(s)</strong> encontrada(s) na missão efetiva.
                </p>
                {groupedByFile.length > 0 && (
                  <div className="chips">
                    {groupedByFile.map(([file, count]) => (
                      <span key={file} className="chip">
                        {file}: {count}
                      </span>
                    ))}
                  </div>
                )}
                {usagesQ.data.usages.length > 0 && (
                  <ul className="defs-usage-list" aria-label="Lista de referências">
                    {usagesQ.data.usages.map((u, i) => (
                      <li key={i} className="small">
                        <span className="mono">
                          {u.file}
                          {u.line ? `:${u.line}` : ""}
                        </span>{" "}
                        · <strong>{u.context}</strong> <span className="muted">({usageKindLabel[u.kind] ?? u.kind})</span>
                      </li>
                    ))}
                  </ul>
                )}
              </>
            )}
          </div>
        )}

        {modal.mode === "rename" && (
          <>
            <label>
              Novo nome
              <input
                aria-label="Novo nome"
                value={nameInput}
                onChange={(e) => setNameInput(e.target.value)}
                required
                autoFocus
              />
            </label>
            <label className="check">
              <input type="checkbox" checked={updateUsages} onChange={(e) => setUpdateUsages(e.target.checked)} />
              Atualizar referências na missão (rascunho)
            </label>
          </>
        )}

        {modal.mode === "delete" && usagesQ.data && usagesQ.data.total > 0 && (
          <div className="failure">
            <strong>Atenção:</strong> esta definição possui {usagesQ.data.total} referência(s) ativa(s).
            <label className="check" style={{ marginTop: 8 }}>
              <input type="checkbox" checked={removeUsages} onChange={(e) => setRemoveUsages(e.target.checked)} />
              Remover referências órfãs nos arquivos de tipos e grupos user (rascunho)
            </label>
          </div>
        )}

        {activeErr && (
          <p className="dialog-error" role="alert">
            {errText(activeErr)}
          </p>
        )}

        <div className="dialog-actions">
          <button type="button" className="btn" onClick={onClose} disabled={busy}>
            {modal.mode === "usages" ? "Fechar" : "Cancelar"}
          </button>
          {modal.mode === "add" && (
            <button type="submit" className="btn primary-btn" disabled={busy || !nameInput.trim()}>
              {busy ? "Salvando…" : "Adicionar no rascunho"}
            </button>
          )}
          {modal.mode === "rename" && (
            <button type="submit" className="btn primary-btn" disabled={busy || !nameInput.trim() || nameInput.trim() === targetName}>
              {busy ? "Aplicando…" : "Renomear no rascunho"}
            </button>
          )}
          {modal.mode === "delete" && (
            <button type="submit" className="btn danger" disabled={busy || usagesQ.isLoading}>
              {busy ? "Removendo…" : usagesQ.data && usagesQ.data.total > 0 && !removeUsages ? "Excluir mesmo assim" : "Excluir no rascunho"}
            </button>
          )}
        </div>
      </form>
    </div>
  );
}
