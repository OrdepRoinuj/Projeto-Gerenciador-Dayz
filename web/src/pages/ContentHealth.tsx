import { useMemo, useRef, useState } from "react";
import { Link, useParams } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  ApiError,
  getEconomyHealth,
  type EconomyHealthItem,
  type EconomyHealthRarity,
  type EconomyHealthSource,
  type EconomyHealthStatus,
} from "../api";

type StatusFilter = "all" | EconomyHealthStatus;

const statusLabels: Record<EconomyHealthStatus, string> = {
  dead: "Loot morto",
  overloaded: "Sobrecarregado",
  dynamic_event: "Evento dinâmico",
  attachment_preset: "Anexo / Preset",
  crafted: "Craftado",
  inactive: "Inativo",
  ok: "Saudável",
};

const statusTone: Record<EconomyHealthStatus, string> = {
  dead: "bad",
  overloaded: "warn",
  dynamic_event: "ok",
  attachment_preset: "",
  crafted: "",
  inactive: "",
  ok: "ok",
};

const sourceLabels: Record<EconomyHealthSource, string> = {
  map_spawn: "Mapa",
  dynamic_event: "Evento",
  attachment_preset: "Anexo/Preset",
  crafted: "Craftado",
  inactive: "Inativo",
};

const rarityLabels: Record<EconomyHealthRarity, string> = {
  muito_raro: "Muito raro",
  raro: "Raro",
  incomum: "Incomum",
  comum: "Comum",
  abundante: "Abundante",
  sem_spawn: "Sem spawn",
};

const rarityTone: Record<EconomyHealthRarity, string> = {
  muito_raro: "bad",
  raro: "warn",
  incomum: "",
  comum: "ok",
  abundante: "ok",
  sem_spawn: "",
};

const rarityOrder: EconomyHealthRarity[] = ["muito_raro", "raro", "incomum", "comum", "abundante", "sem_spawn"];

const errText = (e: unknown) => {
  if (e instanceof ApiError) {
    if (e.status === 403) return `Acesso restrito (403): ${e.message}`;
    return e.message;
  }
  return e ? "falha de rede" : null;
};

export function ContentHealth() {
  const { slug = "" } = useParams();
  const q = useQuery({
    queryKey: ["content", slug, "health"],
    queryFn: () => getEconomyHealth(slug),
    enabled: !!slug,
  });

  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [category, setCategory] = useState("");
  const [rarity, setRarity] = useState("");
  const [search, setSearch] = useState("");

  const items = q.data?.items ?? [];
  const summary = q.data?.summary;

  const categories = useMemo(
    () => [...new Set(items.map((it) => it.category ?? "").filter(Boolean))].sort(),
    [items],
  );

  const filtered = useMemo(() => {
    const term = search.trim().toLowerCase();
    return items.filter((it) => {
      if (statusFilter !== "all") {
        if (statusFilter === "attachment_preset") {
          if (it.status !== "attachment_preset" && !it.sources.includes("attachment_preset")) return false;
        } else if (statusFilter === "dynamic_event") {
          if (it.status !== "dynamic_event" && !it.sources.includes("dynamic_event")) return false;
        } else if (it.status !== statusFilter) {
          return false;
        }
      }
      if (category && (it.category ?? "") !== category) return false;
      if (rarity && it.rarity !== rarity) return false;
      if (term) {
        const hay = `${it.name} ${it.source_file} ${it.category ?? ""}`.toLowerCase();
        if (!hay.includes(term)) return false;
      }
      return true;
    });
  }, [items, statusFilter, category, rarity, search]);

  const parentRef = useRef<HTMLDivElement>(null);
  const virtual = useVirtualizer({
    count: filtered.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 52,
    overscan: 12,
    initialRect: { width: 1200, height: 600 },
  });

  const virtualItems = virtual.getVirtualItems();
  const visibleRows =
    virtualItems.length > 0
      ? virtualItems.map((v) => ({ item: filtered[v.index], top: v.start }))
      : filtered.slice(0, 50).map((item, idx) => ({ item, top: idx * 52 }));

  const statusTabs: Array<{ id: StatusFilter; label: string; count: number }> = [
    { id: "all", label: "Todos", count: summary?.total_types ?? 0 },
    { id: "dead", label: "Loot Morto", count: summary?.dead_loot ?? 0 },
    { id: "overloaded", label: "Sobrecarregado", count: summary?.overloaded_loot ?? 0 },
    { id: "dynamic_event", label: "Eventos Dinâmicos", count: summary?.by_source?.dynamic_event ?? 0 },
    { id: "attachment_preset", label: "Anexos/Presets", count: summary?.by_source?.attachment_preset ?? 0 },
    { id: "inactive", label: "Inativos", count: summary?.inactive ?? 0 },
    { id: "crafted", label: "Craftados", count: summary?.crafted ?? 0 },
  ];

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Saúde da Economia</h1>
          <p className="muted">
            {slug} · somente leitura (disco + rascunho)
            {summary
              ? ` · ${summary.total_types} itens efetivos · ${summary.map_group_instances.toLocaleString("pt-BR")} prédios (${summary.unique_pos_groups} classes)`
              : " · carregando…"}
          </p>
        </div>
        <div className="head-actions">
          <button type="button" className="btn" onClick={() => void q.refetch()} disabled={q.isFetching}>
            {q.isFetching ? "Analisando…" : "Atualizar"}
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
          <strong>Avisos de arquivos ausentes ou incompletos</strong>
          <ul className="health-warn-list">
            {q.data.warnings.map((w, idx) => (
              <li key={idx} className="small">
                {w}
              </li>
            ))}
          </ul>
        </div>
      )}

      {summary && (
        <div className="stats">
          <div className="card stat">
            <div className="kicker">Itens Efetivos</div>
            <div className="big">{summary.total_types}</div>
            <div className="sub">
              {summary.active_types} ativos · {summary.inactive} inativos · {summary.crafted} craftados
            </div>
          </div>
          <div className="card stat">
            <div className="kicker">Loot Morto</div>
            <div className={summary.dead_loot > 0 ? "big bad" : "big ok"}>{summary.dead_loot}</div>
            <div className="sub">
              {q.data?.has_map_data
                ? summary.dead_loot > 0
                  ? "nominal > 0 com 0 pontos elegíveis"
                  : "nenhum item com 0 pontos elegíveis"
                : "requer mapgroupproto + mapgrouppos"}
            </div>
          </div>
          <div className="card stat">
            <div className="kicker">Sobrecarregado</div>
            <div className={summary.overloaded_loot > 0 ? "big bad" : "big ok"}>{summary.overloaded_loot}</div>
            <div className="sub">
              {summary.overloaded_loot > 0 ? "nominal acima da capacidade real" : "capacidade de spawn suficiente"}
            </div>
          </div>
          <div className="card stat">
            <div className="kicker">Cobertura por Fonte</div>
            <div className="chips health-source-chips">
              <span className="chip">Mapa: {summary.by_source.map_spawn ?? 0}</span>
              <span className="chip">Eventos: {summary.by_source.dynamic_event ?? 0}</span>
              <span className="chip">Anexos/Presets: {summary.by_source.attachment_preset ?? 0}</span>
              <span className="chip">Craft: {summary.by_source.crafted ?? 0}</span>
            </div>
          </div>
        </div>
      )}

      <div className="card health-toolbar">
        <div className="chips console-chips" role="tablist" aria-label="Filtrar por status">
          {statusTabs.map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={statusFilter === tab.id}
              className={statusFilter === tab.id ? "chip active clickable" : "chip clickable"}
              onClick={() => setStatusFilter(tab.id)}
            >
              {tab.label} ({tab.count})
            </button>
          ))}
        </div>
        <div className="head-actions">
          <input
            type="search"
            placeholder="Buscar classname ou arquivo fonte"
            aria-label="Buscar classname ou arquivo fonte"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          <select value={category} onChange={(e) => setCategory(e.target.value)} aria-label="Filtrar por categoria">
            <option value="">todas as categorias</option>
            {categories.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
          <select value={rarity} onChange={(e) => setRarity(e.target.value)} aria-label="Filtrar por raridade">
            <option value="">todas as raridades</option>
            {rarityOrder.map((r) => (
              <option key={r} value={r}>
                {rarityLabels[r]}
              </option>
            ))}
          </select>
        </div>
      </div>

      <div className="card table-card health-table">
        <div className="health-head" role="row">
          <span>Item</span>
          <span>Arquivo Fonte</span>
          <span>Status</span>
          <span className="num">Nominal / Min</span>
          <span className="num">Pontos Elegíveis</span>
          <span>Fontes</span>
          <span>Raridade Efetiva</span>
        </div>
        <div ref={parentRef} className="health-body" role="grid" aria-rowcount={filtered.length} aria-label="Itens da economia">
          <div style={{ height: virtual.getTotalSize(), position: "relative" }}>
            {visibleRows.map(({ item, top }) => (
              <HealthRow key={`${item.source_file}|${item.name}`} slug={slug} item={item} top={top} />
            ))}
          </div>
        </div>
        {q.isSuccess && filtered.length === 0 && <p className="pad muted">Nenhum item encontrado com esses filtros.</p>}
      </div>
    </>
  );
}

function HealthRow({ slug, item, top }: { slug: string; item: EconomyHealthItem; top: number }) {
  const lootHref = `/content/${encodeURIComponent(slug)}/types?q=${encodeURIComponent(item.name)}&file=${encodeURIComponent(item.source_file)}`;
  return (
    <div className="health-row" role="row" style={{ transform: `translateY(${top}px)` }}>
      <div className="ellipsis">
        <Link className="strong-link" to={lootHref} title={`Abrir ${item.name} na tela Loot`}>
          {item.name}
        </Link>
        {item.category && <span className="small muted"> · {item.category}</span>}
      </div>
      <span className="mono small muted ellipsis" title={item.source_file}>
        {item.source_file}
      </span>
      <span>
        <span className={`badge ${statusTone[item.status]}`}>{statusLabels[item.status]}</span>
      </span>
      <span className="num mono">
        {item.nominal} <span className="muted">/ {item.min}</span>
      </span>
      <span className="num mono" title={`${item.eligible_groups} classe(s) de prédio elegível(is)`}>
        {item.eligible_points}
        {item.deficit > 0 && <span className="small bad"> (−{item.deficit})</span>}
      </span>
      <span className="chips health-row-chips">
        {item.sources.map((src) => (
          <span key={src} className="chip">
            {sourceLabels[src] ?? src}
          </span>
        ))}
      </span>
      <span>
        <span className={`badge ${rarityTone[item.rarity]}`}>
          {rarityLabels[item.rarity]}
          {item.rarity_score > 0 ? ` · ${item.rarity_score.toFixed(0)}` : ""}
        </span>
      </span>
    </div>
  );
}
