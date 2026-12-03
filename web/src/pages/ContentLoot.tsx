import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useVirtualizer } from "@tanstack/react-virtual";
import { api, ApiError, type TypeChange, type TypeRow, type TypesView } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { useDialogs } from "../components/Dialogs";

const numbers = ["nominal", "min", "lifetime", "restock", "quantmin", "quantmax", "cost"] as const;
const flagNames = ["count_in_cargo", "count_in_hoarder", "count_in_map", "count_in_player", "crafted", "deloot"];
const err = (e: unknown) => (e instanceof ApiError ? e.message : e ? "falha de rede" : null);

export function ContentLoot() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const initialQ = searchParams.get("q") ?? "";
  const initialFile = searchParams.get("file") ?? "";
  const initialLine = Number(searchParams.get("line") ?? "0") || 0;
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const q = useQuery({ queryKey: ["content", slug, "types"], queryFn: () => api<TypesView>(`/v1/instances/${slug}/content/types`), enabled: !!slug });
  const [search, setSearch] = useState(initialQ);
  const [file, setFile] = useState(initialFile);
  const [category, setCategory] = useState("");
  const [selected, setSelected] = useState<string | null>(null);
  const autoPicked = useRef<string>("");

  useEffect(() => {
    setSearch(initialQ);
    setFile(initialFile);
  }, [initialQ, initialFile]);

  const rows = useMemo(() => {
    const s = search.trim().toLowerCase();
    return (q.data?.types ?? []).filter(
      (t) =>
        (!file || t.file === file) &&
        (!category || t.category === category) &&
        (!s || [t.name, t.category, ...t.usage, ...t.value, ...t.tag].some((v) => v.toLowerCase().includes(s))),
    );
  }, [q.data, search, file, category]);
  const categories = useMemo(() => [...new Set((q.data?.types ?? []).map((t) => t.category).filter(Boolean))].sort(), [q.data]);
  const current = (q.data?.types ?? []).find((t) => key(t) === selected) ?? null;

  const parent = useRef<HTMLDivElement>(null);
  const virtual = useVirtualizer({ count: rows.length, getScrollElement: () => parent.current, estimateSize: () => 44, overscan: 12 });

  useEffect(() => {
    const sig = `${initialQ}|${initialFile}|${initialLine}`;
    if ((!initialQ && !initialLine) || autoPicked.current === sig || !q.data) return;
    const match =
      (initialLine > 0 &&
        q.data.types.find(
          (t) =>
            t.line === initialLine &&
            (!initialFile || t.file === initialFile) &&
            (!initialQ || t.name.toLowerCase() === initialQ.toLowerCase()),
        )) ||
      (initialQ &&
        q.data.types.find(
          (t) => t.name.toLowerCase() === initialQ.toLowerCase() && (!initialFile || t.file === initialFile),
        )) ||
      null;
    if (match) {
      autoPicked.current = sig;
      setSelected(key(match));
      const idx = rows.findIndex((t) => key(t) === key(match));
      if (idx >= 0) {
        try {
          virtual.scrollToIndex(idx, { align: "center" });
        } catch {
          /* ambiente sem layout (ex.: jsdom) */
        }
      }
    }
  }, [initialQ, initialFile, initialLine, q.data, rows, virtual]);

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Loot</h1>
          <p className="muted">
            {slug} · {q.data ? `${q.data.types.length} tipos em ${q.data.files.length} arquivo(s)` : "carregando…"} · edições vão para o rascunho, nunca direto para o disco
          </p>
        </div>
        <div className="head-actions">
          <input type="search" placeholder="Buscar item, uso, tier, tag" aria-label="Buscar item" value={search} onChange={(e) => setSearch(e.target.value)} />
          <select value={file} onChange={(e) => setFile(e.target.value)} aria-label="Arquivo">
            <option value="">todos os arquivos</option>
            {(q.data?.files ?? []).map((f) => (
              <option key={f.path} value={f.path}>
                {f.path} ({f.count})
              </option>
            ))}
          </select>
          <select value={category} onChange={(e) => setCategory(e.target.value)} aria-label="Categoria">
            <option value="">todas as categorias</option>
            {categories.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
        </div>
      </header>
      {q.isError && <div className="card alert">{err(q.error)}</div>}
      <div className="chips files-bar">
        {(q.data?.files ?? []).map((f) => (
          <span key={f.path} className={f.error ? "chip bad-chip" : f.in_draft ? "chip draft-chip" : "chip"} title={f.error ?? (f.in_draft ? "alterado no rascunho" : "")}>
            {f.path}
            {f.in_draft && " · rascunho"}
            {f.error && ` · ${f.error}`}
          </span>
        ))}
      </div>

      <div className={current ? "loot-split" : undefined}>
        <div className="card table-card loot">
          <div className="loot-head" role="row">
            <span>Item</span>
            <span>Arquivo</span>
            <span className="num">Nominal</span>
            <span className="num">Min</span>
            <span className="num">Lifetime</span>
            <span>Categoria</span>
            <span>Usos · Tiers · Tags</span>
          </div>
          <div ref={parent} className="loot-body" role="grid" aria-rowcount={rows.length} aria-label="Tipos">
            <div style={{ height: virtual.getTotalSize(), position: "relative" }}>
              {virtual.getVirtualItems().map((v) => {
                const t = rows[v.index];
                const k = key(t);
                return (
                  <button
                    type="button"
                    key={k}
                    className={k === selected ? "loot-row selected" : "loot-row"}
                    style={{ transform: `translateY(${v.start}px)` }}
                    onClick={() => setSelected(k === selected ? null : k)}
                    aria-selected={k === selected}
                  >
                    <span className="strong">{t.name}</span>
                    <span className="mono small muted">{t.file}</span>
                    <span className="num mono">{t.numbers.nominal ?? "—"}</span>
                    <span className="num mono">{t.numbers.min ?? "—"}</span>
                    <span className="num mono">{t.numbers.lifetime ?? "—"}</span>
                    <span>{t.category || <span className="muted">—</span>}</span>
                    <span className="small muted ellipsis">{[...t.usage, ...t.value, ...t.tag].join(" · ")}</span>
                  </button>
                );
              })}
            </div>
          </div>
          {q.isSuccess && rows.length === 0 && <p className="pad muted">Nenhum tipo com esse filtro.</p>}
        </div>
        {current && q.data && (
          <TypeEditor key={key(current) + q.data.draft_rev} slug={slug} row={current} rev={q.data.draft_rev} canEdit={canEdit} categories={categories} onClose={() => setSelected(null)} />
        )}
      </div>
    </>
  );
}

const key = (t: TypeRow) => `${t.file}|${t.line}|${t.name}`;
const listText = (l: string[]) => l.join(", ");
const parseList = (s: string) => s.split(",").map((v) => v.trim()).filter(Boolean);

function TypeEditor(props: { slug: string; row: TypeRow; rev: number; canEdit: boolean; categories: string[]; onClose: () => void }) {
  const { slug, row, rev, canEdit, categories, onClose } = props;
  const qc = useQueryClient();
  const { confirm } = useDialogs();
  const [nums, setNums] = useState<Record<string, string>>(() => Object.fromEntries(numbers.map((n) => [n, row.numbers[n]?.toString() ?? ""])));
  const [flags, setFlags] = useState<Record<string, string>>({ ...row.flags });
  const [category, setCategory] = useState(row.category);
  const [usage, setUsage] = useState(listText(row.usage));
  const [value, setValue] = useState(listText(row.value));
  const [tag, setTag] = useState(listText(row.tag));

  const save = useMutation({
    mutationFn: (change: TypeChange) => api(`/v1/instances/${slug}/content/types`, { method: "PATCH", body: { draft_rev: rev, changes: [change] } }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) void qc.invalidateQueries({ queryKey: ["content", slug] });
    },
  });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const change: TypeChange = { file: row.file, name: row.name };
    const n: Record<string, number | null> = {};
    for (const f of numbers) {
      const before = row.numbers[f]?.toString() ?? "";
      if (nums[f] !== before) n[f] = nums[f] === "" ? null : Number(nums[f]);
    }
    if (Object.keys(n).length) change.numbers = n;
    const fl: Record<string, string> = {};
    for (const f of Object.keys(flags)) if (flags[f] !== row.flags[f]) fl[f] = flags[f];
    if (Object.keys(fl).length) change.flags = fl;
    if (category !== row.category) change.category = category;
    if (usage !== listText(row.usage)) change.usage = parseList(usage);
    if (value !== listText(row.value)) change.value = parseList(value);
    if (tag !== listText(row.tag)) change.tag = parseList(tag);
    if (Object.keys(change).length === 2) return;
    save.mutate(change);
  };

  const remove = async () => {
    const ok = await confirm({ title: `Remover ${row.name}?`, message: `O <type> sai de ${row.file} no rascunho. Nada muda no disco até a publicação.`, danger: true, confirmLabel: "Remover" });
    if (ok) save.mutate({ file: row.file, name: row.name, delete: true }, { onSuccess: onClose });
  };

  const minOverNominal = Number(nums.nominal) > 0 && Number(nums.min) > Number(nums.nominal);

  return (
    <form className="card type-editor stack" onSubmit={submit} aria-label={`Editar ${row.name}`}>
      <div className="inline-form">
        <h2 className="grow">{row.name}</h2>
        <button type="button" className="icon-btn" aria-label="Fechar editor" onClick={onClose}>
          ✕
        </button>
      </div>
      <p className="mono small muted">
        {row.file}:{row.line}
      </p>
      <fieldset disabled={!canEdit || save.isPending} className="stack">
        <div className="num-grid">
          {numbers.map((f) => (
            <label key={f}>
              {f}
              <input type="number" value={nums[f]} onChange={(e) => setNums({ ...nums, [f]: e.target.value })} />
            </label>
          ))}
        </div>
        {minOverNominal && <p className="warn small">min maior que nominal: o validador vai bloquear a publicação.</p>}
        <div className="flag-grid">
          {flagNames.map((f) => (
            <label key={f} className="check">
              <input type="checkbox" checked={flags[f] === "1"} onChange={(e) => setFlags({ ...flags, [f]: e.target.checked ? "1" : "0" })} /> {f}
            </label>
          ))}
        </div>
        <label>
          Categoria
          <input list="categories" value={category} onChange={(e) => setCategory(e.target.value)} placeholder="nenhuma" />
          <datalist id="categories">
            {categories.map((c) => (
              <option key={c} value={c} />
            ))}
          </datalist>
        </label>
        <label>
          Usos (separados por vírgula; grupo: user:TownVillage)
          <input value={usage} onChange={(e) => setUsage(e.target.value)} />
        </label>
        <label>
          Tiers
          <input value={value} onChange={(e) => setValue(e.target.value)} />
        </label>
        <label>
          Tags
          <input value={tag} onChange={(e) => setTag(e.target.value)} />
        </label>
        {canEdit && (
          <div className="inline-form">
            <button type="submit" className="btn primary-btn">
              Salvar no rascunho
            </button>
            <button type="button" className="btn danger" onClick={() => void remove()}>
              Remover tipo
            </button>
          </div>
        )}
      </fieldset>
      {!canEdit && <p className="small muted">Somente leitura: editar exige Admin nesta instância.</p>}
      {err(save.error) && <p className="form-error">{err(save.error)}</p>}
      {save.isSuccess && <p className="ok small">Salvo no rascunho. Publique em “Rascunho e publicação”.</p>}
    </form>
  );
}