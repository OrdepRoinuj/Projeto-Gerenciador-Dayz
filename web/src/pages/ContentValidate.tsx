import { useMemo, useState } from "react";
import { Link, useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type DraftStatus, type Problem, type ProblemTarget } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { useDialogs } from "../components/Dialogs";

type SeverityFilter = "all" | "error" | "warning";

interface MutationFeedback {
  kind: "fix" | "remove";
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
    if (e.status >= 500) return `Erro do servidor (${e.status}): ${e.message}`;
    return e.message;
  }
  return "Falha de rede ao comunicar com o servidor.";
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

  const [severityFilter, setSeverityFilter] = useState<SeverityFilter>("all");
  const [search, setSearch] = useState("");
  const [pickedRemove, setPickedRemove] = useState<Set<string>>(new Set());
  const [activeFixId, setActiveFixId] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<MutationFeedback | null>(null);

  const applyMutation = useMutation({
    mutationFn: async (vars: { ids: string[]; kind: "fix" | "remove"; detail?: string }) => {
      const st = await api<DraftStatus>(`/v1/instances/${encodeURIComponent(slug)}/content`);
      const res = await api<{ draft_rev: number; files: string[] }>(`/v1/instances/${encodeURIComponent(slug)}/content/fix`, {
        method: "POST",
        body: { fix_ids: vars.ids, draft_rev: st.draft_rev },
      });
      return { ...res, kind: vars.kind, count: vars.ids.length, detail: vars.detail };
    },
    onSuccess: (res) => {
      setActiveFixId(null);
      setPickedRemove(new Set());
      setFeedback({ kind: res.kind, count: res.count, files: res.files, detail: res.detail });
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
    onError: (e) => {
      setActiveFixId(null);
      if (e instanceof ApiError && e.status === 409) {
        setPickedRemove(new Set());
        void qc.invalidateQueries({ queryKey: ["content", slug] });
      }
    },
  });

  const ps = q.data ?? [];
  const errorCount = useMemo(() => ps.filter((p) => p.severity === "error").length, [ps]);
  const warnCount = ps.length - errorCount;

  const uniqueFixIds = useMemo(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const p of ps) {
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
      if (severityFilter !== "all" && p.severity !== severityFilter) return false;
      if (!term) return true;
      return (
        p.path.toLowerCase().includes(term) ||
        p.message.toLowerCase().includes(term) ||
        (p.fix?.description.toLowerCase().includes(term) ?? false) ||
        (p.target?.label.toLowerCase().includes(term) ?? false)
      );
    });
  }, [ps, severityFilter, search]);

  const visibleRemovableIds = useMemo(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const p of filtered) {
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

  const applyOneFix = (fix: NonNullable<Problem["fix"]>) => {
    setFeedback(null);
    setActiveFixId(fix.id);
    applyMutation.mutate({ ids: [fix.id], kind: "fix", detail: fix.description });
  };

  const applyAllFixes = () => {
    if (uniqueFixIds.length === 0) return;
    setFeedback(null);
    setActiveFixId("__all__");
    applyMutation.mutate({ ids: uniqueFixIds, kind: "fix" });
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
    setFeedback(null);
    setActiveFixId("__remove__");
    applyMutation.mutate({ ids, kind: "remove" });
  };

  const busy = applyMutation.isPending;

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Validador</h1>
          <p className="muted">
            {slug} · disco com o rascunho por cima (spec §13.5) · erros bloqueiam a publicação, avisos não · clique em um achado para abrir a aba correspondente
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
              {activeFixId === "__remove__"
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
              {activeFixId === "__all__"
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

      {applyMutation.isError && (
        <div className="card alert" role="alert">
          {errText(applyMutation.error)}
        </div>
      )}

      {feedback && (
        <div className="card notice" role="status">
          {feedback.kind === "remove" ? (
            <>
              <strong>{feedback.count} item(ns) removido(s) no rascunho</strong>
            </>
          ) : feedback.detail ? (
            <>
              <strong>Correção aplicada no rascunho:</strong> {feedback.detail}
            </>
          ) : (
            <>
              <strong>{feedback.count} correção(ões) aplicada(s) no rascunho</strong>
            </>
          )}{" "}
          {feedback.files.length > 0 && (
            <>
              (<span className="mono">{feedback.files.join(", ")}</span>)
            </>
          )}
          . Validação atualizada; nada mudou em <code>mpmissions/</code> nem em <code>storage_1/data/types.bin</code>. Revise e publique em{" "}
          <Link to={`/content/${encodeURIComponent(slug)}/publish`}>Rascunho e publicação</Link>.
        </div>
      )}

      {q.isSuccess && (
        <div className="stats">
          <div className="card stat">
            <div className="kicker">Erros</div>
            <div className={errorCount ? "big bad" : "big ok"}>{errorCount}</div>
            <div className="sub">{errorCount ? "a publicação está bloqueada" : "nada bloqueia a publicação"}</div>
          </div>
          <div className="card stat">
            <div className="kicker">Avisos</div>
            <div className="big">{warnCount}</div>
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
              { id: "all" as SeverityFilter, label: "Todos", count: ps.length },
              { id: "error" as SeverityFilter, label: "Erros", count: errorCount },
              { id: "warning" as SeverityFilter, label: "Avisos", count: warnCount },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={severityFilter === tab.id}
              className={severityFilter === tab.id ? "chip active clickable" : "chip clickable"}
              onClick={() => setSeverityFilter(tab.id)}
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
          {!canEdit && <span className="chip">Somente leitura (Admin+ para corrigir ou remover)</span>}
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
              <th>Correção proposta</th>
            </tr>
          </thead>
          <tbody>
            {filtered.map((p, i) => {
              const link = problemLink(slug, p);
              const isRemovingThis = p.remove ? activePickedRemove.has(p.remove.id) : false;
              const isApplyingThis = p.fix ? activeFixId === p.fix.id && busy : false;
              return (
                <tr key={`${p.rule}|${p.path}|${p.line ?? 0}|${i}`} className={isRemovingThis ? "selected-row" : undefined}>
                  {canEdit && (
                    <td className="validate-check-col">
                      {p.remove ? (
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
                    <span className={`badge ${p.severity === "error" ? "bad" : "warn"}`}>
                      {p.severity === "error" ? "erro" : "aviso"}
                    </span>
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
                    {link ? (
                      <Link className="validate-problem-link" to={link.href}>
                        {p.message}
                      </Link>
                    ) : (
                      p.message
                    )}
                  </td>
                  <td>
                    {p.fix ? (
                      <div className="validate-fix-cell">
                        <span className="small">{p.fix.description}</span>
                        {canEdit && (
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
                      </div>
                    ) : (
                      <span className="muted">—</span>
                    )}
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
