import { useEffect, useMemo, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { attr, byKey, kid, kids, sameNameIndex, byIndex, useXmlFile, type TreeNode, type XMLOp } from "../xml";
import { FileHead } from "../components/FileHead";

const numbers = ["nominal", "min", "max", "lifetime", "restock", "saferadius", "distanceradius", "cleanupradius"];
const childAttrs = ["type", "min", "max", "lootmin", "lootmax"];

const isAnimal = (ev: TreeNode) => {
  const n = (attr(ev, "name") ?? "").toLowerCase();
  return n.startsWith("animal") || n.startsWith("ambient") || kids(kid(ev, "children"), "child").some((c) => (attr(c, "type") ?? "").toLowerCase().startsWith("animal_"));
};

export function ContentEvents() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const initialQ = searchParams.get("q") ?? "";
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const events = useXmlFile(slug, "db/events.xml");
  const spawns = useXmlFile(slug, "cfgeventspawns.xml");
  const [filter, setFilter] = useState(initialQ);
  const [onlyActive, setOnlyActive] = useState(false);
  const [sel, setSel] = useState<string | null>(null);
  const autoPicked = useRef("");

  useEffect(() => {
    setFilter(initialQ);
  }, [initialQ]);

  useEffect(() => {
    if (!initialQ || autoPicked.current === initialQ || !events.view?.root) return;
    const match = kids(events.view.root, "event").find((e) => (attr(e, "name") ?? "").toLowerCase() === initialQ.toLowerCase());
    if (match) {
      autoPicked.current = initialQ;
      setSel(attr(match, "name") ?? null);
    }
  }, [initialQ, events.view]);

  const points = useMemo(() => {
    const m = new Map<string, number>();
    for (const e of kids(spawns.view?.root ?? undefined, "event")) m.set((attr(e, "name") ?? "").toLowerCase(), kids(e, "pos").length);
    return m;
  }, [spawns.view]);
  const list = kids(events.view?.root ?? undefined, "event").filter((e) => {
    const name = attr(e, "name") ?? "";
    return (!filter || name.toLowerCase().includes(filter.toLowerCase())) && (!onlyActive || kid(e, "active")?.text === "1");
  });
  const eventNames = new Set(kids(events.view?.root ?? undefined, "event").map((e) => (attr(e, "name") ?? "").toLowerCase()));
  const orphans = kids(spawns.view?.root ?? undefined, "event").filter((e) => !eventNames.has((attr(e, "name") ?? "").toLowerCase()));
  const current = kids(events.view?.root ?? undefined, "event").find((e) => attr(e, "name") === sel);

  const removeOrphan = (name: string) => spawns.edit.mutate([{ op: "remove", path: [byKey("event", name)] }]);

  return (
    <>
      <FileHead title="Eventos" slug={slug} view={events.view} extra={<> · pontos em <span className="mono">cfgeventspawns.xml</span></>}>
        <input type="search" placeholder="Buscar evento" aria-label="Buscar evento" value={filter} onChange={(e) => setFilter(e.target.value)} />
        <label className="check">
          <input type="checkbox" checked={onlyActive} onChange={(e) => setOnlyActive(e.target.checked)} /> só ativos
        </label>
      </FileHead>
      {(events.loadError || events.view?.error) && <div className="card alert">{events.loadError ?? events.view?.error}</div>}
      {orphans.length > 0 && (
        <div className="card notice">
          <strong>{orphans.length} grupo(s) de pontos sem evento</strong> em cfgeventspawns.xml:{" "}
          {orphans.map((o) => (
            <span key={attr(o, "name")} className="chip">
              {attr(o, "name")} ({kids(o, "pos").length} pontos)
              {canEdit && (
                <button type="button" className="link-btn" aria-label={`Remover pontos de ${attr(o, "name")}`} onClick={() => removeOrphan(attr(o, "name") ?? "")}>
                  ✕
                </button>
              )}
            </span>
          ))}
        </div>
      )}
      <div className={current ? "loot-split" : undefined}>
        <div className="card table-card">
          <table className="table">
            <thead>
              <tr>
                <th>Evento</th>
                <th className="num">Nominal</th>
                <th className="num">Min/Max</th>
                <th>Posição</th>
                <th>Ativo</th>
                <th className="num">Pontos</th>
                <th>Filhos</th>
              </tr>
            </thead>
            <tbody>
              {list.map((e) => {
                const name = attr(e, "name") ?? "";
                const pos = kid(e, "position")?.text;
                const n = points.get(name.toLowerCase()) ?? 0;
                const needs = pos === "fixed" && kid(e, "active")?.text === "1" && kid(e, "nominal")?.text !== "0" && !isAnimal(e);
                return (
                  <tr key={name} className={name === sel ? "clickable selected-row" : "clickable"} onClick={() => setSel(name === sel ? null : name)}>
                    <td className="strong">{name}</td>
                    <td className="num mono">{kid(e, "nominal")?.text}</td>
                    <td className="num mono">
                      {kid(e, "min")?.text}/{kid(e, "max")?.text}
                    </td>
                    <td>{pos}</td>
                    <td>{kid(e, "active")?.text === "1" ? <span className="ok">sim</span> : <span className="muted">não</span>}</td>
                    <td className="num mono">{needs && n === 0 ? <span className="badge warn">sem pontos</span> : n || "—"}</td>
                    <td className="small muted ellipsis">{kids(kid(e, "children"), "child").map((c) => attr(c, "type")).join(", ")}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        {current && <EventEditor key={sel + String(events.view?.draft_rev)} ev={current} canEdit={canEdit} file={events} onClose={() => setSel(null)} />}
      </div>
    </>
  );
}

function EventEditor({ ev, canEdit, file, onClose }: { ev: TreeNode; canEdit: boolean; file: ReturnType<typeof useXmlFile>; onClose: () => void }) {
  const name = attr(ev, "name") ?? "";
  const base = [byKey("event", name)];
  const [vals, setVals] = useState<Record<string, string>>(() => Object.fromEntries([...numbers, "active", "position", "limit"].map((f) => [f, kid(ev, f)?.text ?? ""])));
  const childrenNode = kid(ev, "children");
  const childList = kids(childrenNode, "child");
  const [childVals, setChildVals] = useState<Array<Record<string, string>>>(() => childList.map((c) => Object.fromEntries(childAttrs.map((a) => [a, attr(c, a) ?? ""]))));

  const save = () => {
    const ops: XMLOp[] = [];
    for (const f of Object.keys(vals)) {
      if (vals[f] !== (kid(ev, f)?.text ?? "") && kid(ev, f)) ops.push({ op: "set_text", path: [...base, { name: f }], text: vals[f] });
    }
    childList.forEach((c, i) => {
      for (const a of childAttrs) {
        if (childVals[i][a] !== (attr(c, a) ?? "")) ops.push({ op: "set_attr", path: [...base, { name: "children" }, byIndex("child", sameNameIndex(childrenNode!, c))], attr: a, value: childVals[i][a] });
      }
    });
    if (ops.length) file.edit.mutate(ops);
  };

  return (
    <div className="card type-editor stack" aria-label={`Editar ${name}`}>
      <div className="inline-form">
        <h2 className="grow">{name}</h2>
        <button type="button" className="icon-btn" aria-label="Fechar editor" onClick={onClose}>
          ✕
        </button>
      </div>
      <p className="mono small muted">db/events.xml:{ev.line}</p>
      <fieldset disabled={!canEdit || file.edit.isPending} className="stack">
        <div className="num-grid">
          {numbers.filter((f) => kid(ev, f)).map((f) => (
            <label key={f}>
              {f}
              <input type="number" value={vals[f]} onChange={(e) => setVals({ ...vals, [f]: e.target.value })} />
            </label>
          ))}
        </div>
        <div className="num-grid">
          <label>
            position
            <select value={vals.position} onChange={(e) => setVals({ ...vals, position: e.target.value })}>
              {["fixed", "player", "uniform"].map((p) => (
                <option key={p}>{p}</option>
              ))}
            </select>
          </label>
          <label>
            limit
            <select value={vals.limit} onChange={(e) => setVals({ ...vals, limit: e.target.value })}>
              {["child", "mixed", "custom", "parent"].map((p) => (
                <option key={p}>{p}</option>
              ))}
            </select>
          </label>
        </div>
        <label className="check">
          <input type="checkbox" checked={vals.active === "1"} onChange={(e) => setVals({ ...vals, active: e.target.checked ? "1" : "0" })} /> ativo
        </label>
        {childList.length > 0 && (
          <table className="table compact">
            <thead>
              <tr>
                {childAttrs.map((a) => (
                  <th key={a}>{a}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {childList.map((_, i) => (
                <tr key={i}>
                  {childAttrs.map((a) => (
                    <td key={a}>
                      <input
                        aria-label={`${a} do filho ${i + 1}`}
                        value={childVals[i][a]}
                        onChange={(e) => {
                          const n = childVals.slice();
                          n[i] = { ...n[i], [a]: e.target.value };
                          setChildVals(n);
                        }}
                      />
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {canEdit && (
          <button type="button" className="btn primary-btn" onClick={save}>
            Salvar no rascunho
          </button>
        )}
      </fieldset>
      {file.editError && <p className="form-error">{file.editError}</p>}
      {file.edit.isSuccess && <p className="ok small">Salvo no rascunho.</p>}
    </div>
  );
}