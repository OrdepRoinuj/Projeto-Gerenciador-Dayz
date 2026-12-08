import { useMemo, useState } from "react";
import { Link, useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  api,
  ApiError,
  deferValidatorProblem,
  deferValidatorProblems,
  undeferValidatorProblem,
  type DraftStatus,
  type Problem,
  type ProblemFix,
  type ProblemTarget,
} from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { useDialogs } from "../components/Dialogs";

type FilterTab = "all" | "error" | "warning" | "pending";

interface MutationFeedback {
  kind: "fix" | "fix_group" | "remove" | "defer" | "defer_group" | "undefer";
  count: number;
  files: string[];
  detail?: string;
}

function errText(e: unknown): string | null {
  if (!e) return null;
  if (e instanceof ApiError) {
    if (e.status === 401) return `Não autenticado (401): ${e.message}`;
    if (e.status === 403) return `Acesso restrito (403): ${e.message}`;
    if (e.status === 409) return `Conflito (409): ${e.message}`;
    if (e.status >= 500) return `Serviço indisponível (${e.status}): ${e.message}`;
    return e.message;
  }
  return "Serviço indisponível: falha de rede ao comunicar com o servidor.";
}

function isDeferred(p: Problem): boolean {
  return Boolean(p.deferred) && p.rule !== "syntax";
}

function isBlockingError(p: Problem): boolean {
  return p.severity === "error" && !isDeferred(p);
}

function fallbackTarget(p: Problem): ProblemTarget | null {
  const path = p.path.toLowerCase();
  if (path.startsWith("@")) {
    return { screen: "economy-core", label: "Economy Core", params: { section: "ce" } };
  }
  if (path === "db/types.xml" || (path.includes("type") && !path.includes("spawnable") && path.endsWith(".xml"))) {
    const params: Record<string, string> = { file: p.path };
    if (p.line) params.line = String(p.line);
    return { screen: "types", label: "Loot (types.xml)", params };
  }
  if (path === "db/events.xml") return { screen: "events", label: "Eventos" };
  if (path === "db/globals.xml") return { screen: "globals", label: "Globais" };
  if (path === "cfgspawnabletypes.xml") return { screen: "attachments", label: "Anexos e cargas" };
  if (path === "cfgrandompresets.xml") return { screen: "presets", label: "Presets" };
  if (path === "cfgweather.xml") return { screen: "weather", label: "Clima" };
  if (path === "cfglimitsdefinition.xml" || path === "cfglimitsdefinitionuser.xml") {
    return { screen: "definitions", label: "Definições" };
  }
  if (path === "cfgeconomycore.xml") return { screen: "economy-core", label: "Economy Core" };
  if (path === "cfgeventspawns.xml" || path === "cfgeventgroups.xml") {
    return { screen: "map", label: "Spawns no mapa", params: { layer: "event" } };
  }
  if (path === "cfgplayerspawnpoints.xml") {
    return { screen: "map", label: "Spawns no mapa", params: { layer: "player" } };
  }
  if (path === "cfggameplay.json") return { screen: "gameplay", label: "Gameplay" };
  if (path === "cfgenvironment.xml" || (path.startsWith("env/") && path.endsWith("_territories.xml"))) {
    return { screen: "territories", label: "Territórios", params: { file: p.path } };
  }
  if (path.endsWith(".xml") || path.endsWith(".json")) {
    return { screen: "configs", label: "Configs da missão", params: { file: p.path } };
  }
  return null;
}

/** Constrói a URL de deep-link para a aba/item correspondente a um achado do validador. */
export function problemLink(slug: string, p: Problem): { href: string; label: string } | null {
  const target = p.target ?? fallbackTarget(p);
  if (!target?.screen) return null;
  const base = `/content/${encodeURIComponent(slug)}/${target.screen}`;
  const entries = Object.entries(target.params ?? {}).filter(([, v]) => v !== "");
  if (entries.length === 0) {
    return { href: base, label: target.label || target.screen };
  }
  const qs = new URLSearchParams(entries).toString();
  return { href: `${base}?${qs}`, label: target.label || target.screen };
}

export function ContentValidate() {
  const { slug = "" } = useParams();
  const { me } = useAuth();
  const { confirm } = useDialogs();
  const qc = useQueryClient();
  const canEdit = atLeast(roleFor(me, slug), "admin");

  const q = useQuery({
    queryKey: ["content", slug, "validate"],
    queryFn: () => api<Problem[]>(`/v1/instances/${encodeURIComponent(slug)}/content/validate`),
    enabled: !!slug,
  });

  const [filterTab, setFilterTab] = useState<FilterTab>("all");
  const [search, setSearch] = useState("");
  const [pickedRemove, setPickedRemove] = useState<Set<string>>(new Set());
  const [activeActionKey, setActiveActionKey] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<MutationFeedback | null>(null);

  const applyMutation = useMutation({
    mutationFn: async (vars: {
      ids?: string[];
      fixGroup?: string;
      kind: "fix" | "fix_group" | "remove";
      count: number;
      detail?: string;
    }) => {
      const st = await api<DraftStatus>(`/v1/instances/${encodeURIComponent(slug)}/content`);
      const body = vars.fixGroup
        ? { fix_group: vars.fixGroup, draft_rev: st.draft_rev }
        : { fix_ids: vars.ids ?? [], draft_rev: st.draft_rev };
      const res = await api<{ draft_rev: number; files: string[] }>(`/v1/instances/${encodeURIComponent(slug)}/content/fix`, {
        method: "POST",
        body,
      });
      return { ...res, vars };
    },
    onSuccess: ({ files, vars }) => {
      setActiveActionKey(null);
      setPickedRemove(new Set());
      // Remove imediatamente da lista os achados resolvidos (inclusive semelhantes do mesmo fix_group)
      qc.setQueryData<Problem[]>(["content", slug, "validate"], (prev) => {
        if (!prev) return prev;
        if (vars.fixGroup) {
          return prev.filter((p) => {
            if (isDeferred(p)) return true;
            if (p.fix?.fix_group === vars.fixGroup) return false;
            if (p.remove?.fix_group === vars.fixGroup) return false;
            return true;
          });
        }
        const idSet = new Set(vars.ids ?? []);
        return prev.filter((p) => !(p.fix && idSet.has(p.fix.id)) && !(p.remove && idSet.has(p.remove.id)));
      });
      setFeedback({ kind: vars.kind, count: vars.count, files, detail: vars.detail });
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
    onError: (e) => {
      setActiveActionKey(null);
      if (e instanceof ApiError && e.status === 409) {
        setPickedRemove(new Set());
        void qc.invalidateQueries({ queryKey: ["content", slug] });
      }
    },
  });

  const deferMutation = useMutation({
    mutationFn: async (vars: { fingerprint: string; rule: string; detail: string }) => {
      const res = await deferValidatorProblem(slug, { fingerprint: vars.fingerprint, rule: vars.rule });
      return { res, detail: vars.detail };
    },
    onSuccess: ({ res, detail }) => {
      setActiveActionKey(null);
      qc.setQueryData<Problem[]>(["content", slug, "validate"], (prev) =>
        prev?.map((p) =>
          p.fingerprint === res.fingerprint
            ? {
                ...p,
                deferred: true,
                deferred_by: res.marked_by,
                deferred_at: res.marked_at,
                defer_reason: res.reason,
              }
            : p,
        ),
      );
      setFeedback({ kind: "defer", count: 1, files: [], detail });
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
    onError: (e) => {
      setActiveActionKey(null);
      if (e instanceof ApiError && e.status === 409) {
        void qc.invalidateQueries({ queryKey: ["content", slug] });
      }
    },
  });

  const deferGroupMutation = useMutation({
    mutationFn: async (vars: { deferGroup: string; count: number; detail: string }) => {
      const res = await deferValidatorProblems(slug, { defer_group: vars.deferGroup });
      return { res, vars };
    },
    onSuccess: ({ res, vars }) => {
      setActiveActionKey(null);
      const byFP = new Map(res.deferred.map((d) => [d.fingerprint, d]));
      const fallbackMeta = res.deferred[0];
      qc.setQueryData<Problem[]>(["content", slug, "validate"], (prev) =>
        prev?.map((p) => {
          if (p.rule === "syntax") return p;
          const hit = p.fingerprint ? byFP.get(p.fingerprint) : undefined;
          if (!hit && (isDeferred(p) || p.defer_group !== vars.deferGroup)) return p;
          return {
            ...p,
            deferred: true,
            deferred_by: hit?.marked_by ?? fallbackMeta?.marked_by ?? p.deferred_by,
            deferred_at: hit?.marked_at ?? fallbackMeta?.marked_at ?? p.deferred_at,
            defer_reason: hit?.reason ?? fallbackMeta?.reason ?? p.defer_reason,
          };
        }),
      );
      setFeedback({ kind: "defer_group", count: res.count || vars.count, files: [], detail: vars.detail });
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
    onError: (e) => {
      setActiveActionKey(null);
      if (e instanceof ApiError && e.status === 409) {
        void qc.invalidateQueries({ queryKey: ["content", slug] });
      }
    },
  });

  const undeferMutation = useMutation({
    mutationFn: async (vars: { fingerprint: string; detail: string }) => {
      const res = await undeferValidatorProblem(slug, vars.fingerprint);
      return { res, detail: vars.detail };
    },
    onSuccess: ({ res, detail }) => {
      setActiveActionKey(null);
      qc.setQueryData<Problem[]>(["content", slug, "validate"], (prev) =>
        prev?.map((p) =>
          p.fingerprint === res.fingerprint
            ? {
                ...p,
                deferred: false,
                deferred_by: undefined,
                deferred_at: undefined,
                defer_reason: undefined,
              }
            : p,
        ),
      );
      setFeedback({ kind: "undefer", count: 1, files: [], detail });
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
    onError: () => {
      setActiveActionKey(null);
    },
  });

  const ps = q.data ?? [];
  const blockingErrorCount = useMemo(() => ps.filter(isBlockingError).length, [ps]);
  const deferredCount = useMemo(() => ps.filter(isDeferred).length, [ps]);
  const deferredErrorCount = useMemo(() => ps.filter((p) => p.severity === "error" && isDeferred(p)).length, [ps]);
  const activeWarnCount = useMemo(() => ps.filter((p) => p.severity === "warning" && !isDeferred(p)).length, [ps]);

  const fixGroupCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const p of ps) {
      if (isDeferred(p) || !p.fix?.fix_group) continue;
      counts.set(p.fix.fix_group, (counts.get(p.fix.fix_group) ?? 0) + 1);
    }
    return counts;
  }, [ps]);

  const deferGroupCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const p of ps) {
      if (isDeferred(p) || p.rule === "syntax" || !p.defer_group) continue;
      counts.set(p.defer_group, (counts.get(p.defer_group) ?? 0) + 1);
    }
    return counts;
  }, [ps]);

  const uniqueFixIds = useMemo(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const p of ps) {
      if (isDeferred(p)) continue;
      if (p.fix && !seen.has(p.fix.id)) {
        seen.add(p.fix.id);
        out.push(p.fix.id);
      }
    }
    return out;
  }, [ps]);

  const uniqueRemovableIds = useMemo(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const p of ps) {
      if (isDeferred(p)) continue;
      if (p.remove && !seen.has(p.remove.id)) {
        seen.add(p.remove.id);
        out.push(p.remove.id);
      }
    }
    return out;
  }, [ps]);

  const filtered = useMemo(() => {
    const term = search.trim().toLowerCase();
    return ps.filter((p) => {
      if (filterTab === "error" && !isBlockingError(p)) return false;
      if (filterTab === "warning" && !(p.severity === "warning" && !isDeferred(p))) return false;
      if (filterTab === "pending" && !isDeferred(p)) return false;
      if (!term) return true;
      return (
        p.path.toLowerCase().includes(term) ||
        p.message.toLowerCase().includes(term) ||
        (p.fix?.description.toLowerCase().includes(term) ?? false) ||
        (p.fix?.suggested_value?.toLowerCase().includes(term) ?? false) ||
        (p.target?.label.toLowerCase().includes(term) ?? false)
      );
    });
  }, [ps, filterTab, search]);

  const visibleRemovableIds = useMemo(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const p of filtered) {
      if (isDeferred(p)) continue;
      if (p.remove && !seen.has(p.remove.id)) {
        seen.add(p.remove.id);
        out.push(p.remove.id);
      }
    }
    return out;
  }, [filtered]);

  // Mantem apenas selecoes ainda validas apos revalidacao
  const activePickedRemove = useMemo(() => {
    const valid = new Set(uniqueRemovableIds);
    const out = new Set<string>();
    for (const id of pickedRemove) {
      if (valid.has(id)) out.add(id);
    }
    return out;
  }, [pickedRemove, uniqueRemovableIds]);

  const allVisibleRemovablePicked =
    visibleRemovableIds.length > 0 && visibleRemovableIds.every((id) => activePickedRemove.has(id));

  const toggleRemove = (id: string) => {
    const next = new Set(activePickedRemove);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    setPickedRemove(next);
  };

  const toggleAllVisibleRemove = () => {
    const next = new Set(activePickedRemove);
    if (allVisibleRemovablePicked) {
      for (const id of visibleRemovableIds) next.delete(id);
    } else {
      for (const id of visibleRemovableIds) next.add(id);
    }
    setPickedRemove(next);
  };

  const resetMutationErrors = () => {
    applyMutation.reset();
    deferMutation.reset();
    deferGroupMutation.reset();
    undeferMutation.reset();
    setFeedback(null);
  };

  const applyOneFix = (fix: ProblemFix) => {
    resetMutationErrors();
    setActiveActionKey(`fix:${fix.id}`);
    applyMutation.mutate({ ids: [fix.id], kind: "fix", count: 1, detail: fix.description });
  };

  const applySimilarGroup = (fixGroup: string, count: number, detail: string) => {
    resetMutationErrors();
    setActiveActionKey(`group:${fixGroup}`);
    applyMutation.mutate({ fixGroup, kind: "fix_group", count, detail });
  };

  const applyAllFixes = () => {
    if (uniqueFixIds.length === 0) return;
    resetMutationErrors();
    setActiveActionKey("__all__");
    applyMutation.mutate({ ids: uniqueFixIds, kind: "fix", count: uniqueFixIds.length });
  };

  const removeSelected = async () => {
    const ids = [...activePickedRemove];
    if (ids.length === 0) return;
    const ok = await confirm({
      title: `Remover ${ids.length} item(ns) no rascunho?`,
      message:
        "Os itens selecionados serão removidos apenas no rascunho da Central Economy (via xmlpatch). Nada muda em mpmissions/ até a publicação e storage_1/data/types.bin não será apagado.",
      danger: true,
      confirmLabel: `Remover ${ids.length} no rascunho`,
    });
    if (!ok) return;
    resetMutationErrors();
    setActiveActionKey("__remove__");
    applyMutation.mutate({ ids, kind: "remove", count: ids.length });
  };

  const markPending = (p: Problem) => {
    if (!p.fingerprint || p.rule === "syntax") return;
    resetMutationErrors();
    setActiveActionKey(`defer:${p.fingerprint}`);
    deferMutation.mutate({ fingerprint: p.fingerprint, rule: p.rule, detail: p.message });
  };

  const markPendingGroup = (deferGroup: string, count: number, detail: string) => {
    if (!deferGroup || deferGroup === "syntax") return;
    resetMutationErrors();
    setActiveActionKey(`defer-group:${deferGroup}`);
    deferGroupMutation.mutate({ deferGroup, count, detail });
  };

  const unmarkPending = (p: Problem) => {
    if (!p.fingerprint) return;
    resetMutationErrors();
    setActiveActionKey(`undefer:${p.fingerprint}`);
    undeferMutation.mutate({ fingerprint: p.fingerprint, detail: p.message });
  };

  const busy =
    applyMutation.isPending || deferMutation.isPending || deferGroupMutation.isPending || undeferMutation.isPending;
  const mutationError = applyMutation.error ?? deferMutation.error ?? deferGroupMutation.error ?? undeferMutation.error;

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Validador</h1>
          <p className="muted">
            {slug} · disco com o rascunho por cima (spec §13.5) · erros bloqueiam a publicação (exceto marcados como pendente; sintaxe nunca pode ser pendente)
          </p>
        </div>
        <div className="head-actions">
          <button type="button" className="btn" onClick={() => void q.refetch()} disabled={q.isFetching || busy}>
            {q.isFetching ? "Revalidando…" : "Revalidar"}
          </button>
          {canEdit && uniqueRemovableIds.length > 0 && (
            <button
              type="button"
              className="btn danger"
              disabled={activePickedRemove.size === 0 || busy}
              onClick={() => void removeSelected()}
            >
              {activeActionKey === "__remove__"
                ? "Removendo…"
                : `Remover ${activePickedRemove.size} selecionado(s) no rascunho`}
            </button>
          )}
          {canEdit && uniqueFixIds.length > 0 && (
            <button
              type="button"
              className="btn primary-btn"
              disabled={busy}
              onClick={applyAllFixes}
            >
              {activeActionKey === "__all__"
                ? "Aplicando correções…"
                : `Aplicar todas as correções (${uniqueFixIds.length})`}
            </button>
          )}
        </div>
      </header>

      {q.isError && (
        <div className="card alert" role="alert">
          {errText(q.error)}
        </div>
      )}

      {mutationError && (
        <div className="card alert" role="alert">
          {errText(mutationError)}
        </div>
      )}

      {feedback && (
        <div className="card notice" role="status">
          {feedback.kind === "defer" ? (
            <>
              <strong>Achado marcado como pendente:</strong> {feedback.detail}. Ele não bloqueará a publicação até ser desmarcado.
            </>
          ) : feedback.kind === "defer_group" ? (
            <>
              <strong>{feedback.count} achado(s) semelhante(s) marcado(s) como pendente:</strong> {feedback.detail}. Eles não bloquearão a publicação até serem desmarcados.
            </>
          ) : feedback.kind === "undefer" ? (
            <>
              <strong>Pendência removida:</strong> {feedback.detail}.
            </>
          ) : (
            <>
              {feedback.kind === "remove" ? (
                <strong>{feedback.count} item(ns) removido(s) no rascunho</strong>
              ) : feedback.kind === "fix_group" ? (
                <strong>{feedback.count} correção(ões) semelhante(s) aplicada(s) no rascunho</strong>
              ) : feedback.detail ? (
                <>
                  <strong>Correção aplicada no rascunho:</strong> {feedback.detail}
                </>
              ) : (
                <strong>{feedback.count} correção(ões) aplicada(s) no rascunho</strong>
              )}{" "}
              {feedback.files.length > 0 && (
                <>
                  (<span className="mono">{feedback.files.join(", ")}</span>)
                </>
              )}
              . Validação atualizada; nada mudou em <code>mpmissions/</code> nem em <code>storage_1/data/types.bin</code>. Revise e publique em{" "}
              <Link to={`/content/${encodeURIComponent(slug)}/publish`}>Rascunho e publicação</Link>.
            </>
          )}
        </div>
      )}

      {q.isSuccess && (
        <div className="stats">
          <div className="card stat">
            <div className="kicker">Erros</div>
            <div className={blockingErrorCount ? "big bad" : "big ok"}>{blockingErrorCount}</div>
            <div className="sub">
              {blockingErrorCount
                ? "a publicação está bloqueada"
                : deferredErrorCount > 0
                  ? `publicação liberada (${deferredErrorCount} pendente(s))`
                  : "nada bloqueia a publicação"}
            </div>
          </div>
          <div className="card stat">
            <div className="kicker">Pendentes</div>
            <div className={deferredCount ? "big warn" : "big"}>{deferredCount}</div>
            <div className="sub">{deferredCount ? "ignorados na publicação" : "nenhum pendente"}</div>
          </div>
          <div className="card stat">
            <div className="kicker">Avisos</div>
            <div className="big">{activeWarnCount}</div>
            <div className="sub">não bloqueiam</div>
          </div>
          <div className="card stat">
            <div className="kicker">Correção proposta</div>
            <div className="big">{uniqueFixIds.length}</div>
            <div className="sub">aplicadas só no rascunho</div>
          </div>
          <div className="card stat">
            <div className="kicker">Itens removíveis</div>
            <div className="big">{uniqueRemovableIds.length}</div>
            <div className="sub">seleção segura no rascunho</div>
          </div>
        </div>
      )}

      <div className="card validate-toolbar">
        <div className="chips console-chips" role="tablist" aria-label="Filtrar por severidade">
          {(
            [
              { id: "all" as FilterTab, label: "Todos", count: ps.length },
              { id: "error" as FilterTab, label: "Erros", count: blockingErrorCount },
              { id: "warning" as FilterTab, label: "Avisos", count: activeWarnCount },
              { id: "pending" as FilterTab, label: "Pendentes", count: deferredCount },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={filterTab === tab.id}
              className={filterTab === tab.id ? "chip active clickable" : "chip clickable"}
              onClick={() => setFilterTab(tab.id)}
            >
              {tab.label} ({tab.count})
            </button>
          ))}
        </div>
        <div className="head-actions">
          <input
            type="search"
            placeholder="Filtrar por arquivo, item ou mensagem"
            aria-label="Filtrar achados"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          {canEdit && activePickedRemove.size > 0 && (
            <button type="button" className="btn defs-add-btn" onClick={() => setPickedRemove(new Set())} disabled={busy}>
              Limpar seleção ({activePickedRemove.size})
            </button>
          )}
          {!canEdit && <span className="chip">Somente leitura (Admin+ para corrigir, remover ou marcar pendente)</span>}
        </div>
      </div>

      <div className="card table-card">
        <table className="table">
          <thead>
            <tr>
              {canEdit && (
                <th className="validate-check-col">
                  <label className="validate-check-head" title="Selecionar todos os itens removíveis visíveis">
                    <input
                      type="checkbox"
                      aria-label="Selecionar todos os itens removíveis"
                      checked={allVisibleRemovablePicked}
                      disabled={visibleRemovableIds.length === 0 || busy}
                      onChange={toggleAllVisibleRemove}
                    />
                    <span>Remover</span>
                  </label>
                </th>
              )}
              <th>Severidade</th>
              <th>Arquivo / Destino</th>
              <th>Problema</th>
              <th>Correção proposta / Ações</th>
            </tr>
          </thead>
          <tbody>
            {filtered.map((p, i) => {
              const link = problemLink(slug, p);
              const pending = isDeferred(p);
              const isSyntax = p.rule === "syntax";
              const isRemovingThis = p.remove ? activePickedRemove.has(p.remove.id) : false;
              const isApplyingThis = p.fix ? activeActionKey === `fix:${p.fix.id}` && busy : false;
              const groupCount = p.fix?.fix_group && !pending ? (fixGroupCounts.get(p.fix.fix_group) ?? 0) : 0;
              const isApplyingGroup = p.fix?.fix_group ? activeActionKey === `group:${p.fix.fix_group}` && busy : false;
              const deferGroupCount =
                p.defer_group && !pending && !isSyntax ? (deferGroupCounts.get(p.defer_group) ?? 0) : 0;
              const isDeferringThis = p.fingerprint ? activeActionKey === `defer:${p.fingerprint}` && busy : false;
              const isDeferringGroup = p.defer_group ? activeActionKey === `defer-group:${p.defer_group}` && busy : false;
              const isUndeferringThis = p.fingerprint ? activeActionKey === `undefer:${p.fingerprint}` && busy : false;
              const isModDirectInsert = p.rule === "mod_items_not_in_economy" && !p.path.startsWith("@");

              return (
                <tr
                  key={p.fingerprint || `${p.rule}|${p.path}|${p.line ?? 0}|${i}`}
                  className={isRemovingThis ? "selected-row" : pending ? "validate-pending-row" : undefined}
                >
                  {canEdit && (
                    <td className="validate-check-col">
                      {p.remove && !pending ? (
                        <input
                          type="checkbox"
                          className="validate-checkbox"
                          aria-label={`Selecionar para remover: ${p.remove.description}`}
                          title={p.remove.description}
                          checked={isRemovingThis}
                          disabled={busy}
                          onChange={() => toggleRemove(p.remove!.id)}
                        />
                      ) : (
                        <span className="muted" title="Este achado não suporta remoção automática segura">
                          —
                        </span>
                      )}
                    </td>
                  )}
                  <td>
                    <div className="validate-sev-cell">
                      <span className={`badge ${p.severity === "error" ? "bad" : "warn"}`}>
                        {p.severity === "error" ? "erro" : "aviso"}
                      </span>
                      {pending && <span className="badge pending">pendente</span>}
                    </div>
                  </td>
                  <td>
                    <div className="validate-file-cell">
                      {link ? (
                        <Link className="strong-link mono small" to={link.href} title={`Abrir em ${link.label}`}>
                          {p.path}
                          {p.line ? `:${p.line}` : ""}
                        </Link>
                      ) : (
                        <span className="mono small">
                          {p.path}
                          {p.line ? `:${p.line}` : ""}
                        </span>
                      )}
                      {link && (
                        <Link className="validate-target-chip" to={link.href}>
                          {link.label} →
                        </Link>
                      )}
                    </div>
                  </td>
                  <td>
                    <div className="validate-problem-cell">
                      {link ? (
                        <Link className="validate-problem-link" to={link.href}>
                          {p.message}
                        </Link>
                      ) : (
                        p.message
                      )}
                      {pending && (p.deferred_by || p.defer_reason) && (
                        <span className="muted small">
                          Pendente{p.deferred_by ? ` por ${p.deferred_by}` : ""}
                          {p.defer_reason ? ` · ${p.defer_reason}` : ""}
                        </span>
                      )}
                    </div>
                  </td>
                  <td>
                    <div className="validate-fix-cell">
                      <div className="validate-fix-info">
                        {p.fix ? (
                          <span className="small">{p.fix.description}</span>
                        ) : (
                          <span className="muted">—</span>
                        )}
                        <div className="validate-detail-chips">
                          {p.fix?.suggested_value && (
                            <span className="validate-detail-chip">
                              Valor sugerido: <code>{p.fix.suggested_value}</code>
                            </span>
                          )}
                          {isModDirectInsert && (
                            <span className="validate-detail-chip">
                              Inserção direta no XML do mod: <code>{p.path}</code>
                            </span>
                          )}
                          {isSyntax && (
                            <span className="validate-syntax-note small">Sintaxe XML/JSON não pode ser pendente</span>
                          )}
                        </div>
                      </div>
                      {canEdit && (
                        <div className="validate-action-btns">
                          {p.fix && !pending && (
                            <button
                              type="button"
                              className="btn defs-add-btn primary-btn validate-apply-btn"
                              aria-label={`Aplicar correção: ${p.fix.description}`}
                              disabled={busy}
                              onClick={() => applyOneFix(p.fix!)}
                            >
                              {isApplyingThis ? "Aplicando…" : "Aplicar"}
                            </button>
                          )}
                          {p.fix?.fix_group && !pending && groupCount > 1 && (
                            <button
                              type="button"
                              className="btn defs-add-btn validate-apply-btn"
                              aria-label={`Aplicar ${groupCount} semelhantes: ${p.fix.description}`}
                              disabled={busy}
                              onClick={() => applySimilarGroup(p.fix!.fix_group!, groupCount, p.fix!.description)}
                            >
                              {isApplyingGroup ? "Aplicando…" : `Aplicar semelhantes (${groupCount})`}
                            </button>
                          )}
                          {pending && p.fingerprint && (
                            <button
                              type="button"
                              className="btn defs-add-btn validate-apply-btn"
                              aria-label={`Desmarcar pendente: ${p.message}`}
                              disabled={busy}
                              onClick={() => unmarkPending(p)}
                            >
                              {isUndeferringThis ? "Desmarcando…" : "Desmarcar pendente"}
                            </button>
                          )}
                          {!pending && !isSyntax && p.fingerprint && (
                            <button
                              type="button"
                              className="btn defs-add-btn validate-apply-btn"
                              aria-label={`Marcar como pendente: ${p.message}`}
                              disabled={busy}
                              onClick={() => markPending(p)}
                            >
                              {isDeferringThis ? "Marcando…" : "Marcar como pendente"}
                            </button>
                          )}
                          {!pending && !isSyntax && p.defer_group && deferGroupCount > 1 && (
                            <button
                              type="button"
                              className="btn defs-add-btn validate-apply-btn"
                              aria-label={`Pendente semelhantes (${deferGroupCount}): ${p.message}`}
                              disabled={busy}
                              onClick={() => markPendingGroup(p.defer_group!, deferGroupCount, p.message)}
                            >
                              {isDeferringGroup ? "Marcando…" : `Pendente semelhantes (${deferGroupCount})`}
                            </button>
                          )}
                        </div>
                      )}
                    </div>
                  </td>
                </tr>
              );
            })}
            {q.isSuccess && ps.length === 0 && (
              <tr>
                <td colSpan={canEdit ? 5 : 4} className="ok">
                  Nenhum problema encontrado.
                </td>
              </tr>
            )}
            {q.isSuccess && ps.length > 0 && filtered.length === 0 && (
              <tr>
                <td colSpan={canEdit ? 5 : 4} className="muted">
                  Nenhum achado corresponde aos filtros atuais.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </>
  );
}
