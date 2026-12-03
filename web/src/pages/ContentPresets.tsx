import { useEffect, useMemo, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { presetMap } from "../chance";
import { attr, byKey, kids, useXmlFile } from "../xml";
import { FileHead } from "../components/FileHead";
import { ChanceBlock } from "../components/ChanceBlock";

export function ContentPresets() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const initialQ = searchParams.get("q") ?? "";
  const focusItem = searchParams.get("item") ?? "";
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const file = useXmlFile(slug, "cfgrandompresets.xml");
  const spawnable = useXmlFile(slug, "cfgspawnabletypes.xml");
  const pmap = useMemo(() => presetMap(file.view?.root), [file.view]);
  const [filter, setFilter] = useState(initialQ);
  const [sel, setSel] = useState<string | null>(null);
  const autoPicked = useRef("");
  const presets = kids(file.view?.root ?? undefined).filter((p) => p.name === "cargo" || p.name === "attachments");

  useEffect(() => {
    setFilter(initialQ);
  }, [initialQ]);

  useEffect(() => {
    if (!initialQ || autoPicked.current === initialQ || presets.length === 0) return;
    const match = presets.find((p) => (attr(p, "name") ?? "").toLowerCase() === initialQ.toLowerCase());
    if (match) {
      autoPicked.current = initialQ;
      setSel(attr(match, "name") ?? null);
    }
  }, [initialQ, presets]);
  // onde cada preset e usado (spec §13.2: referenciaveis a partir de Anexos)
  const usedBy = useMemo(() => {
    const m = new Map<string, string[]>();
    for (const t of kids(spawnable.view?.root ?? undefined, "type")) {
      for (const b of kids(t)) {
        const p = attr(b, "preset");
        if (p) m.set(p.toLowerCase(), [...(m.get(p.toLowerCase()) ?? []), attr(t, "name") ?? ""]);
      }
    }
    return m;
  }, [spawnable.view]);
  const list = presets.filter((p) => !filter || (attr(p, "name") ?? "").toLowerCase().includes(filter.toLowerCase()));
  const current = presets.find((p) => attr(p, "name") === sel);

  return (
    <>
      <FileHead title="Presets" slug={slug} view={file.view} extra={<> · {presets.length} presets</>}>
        <input type="search" placeholder="Buscar preset" aria-label="Buscar preset" value={filter} onChange={(e) => setFilter(e.target.value)} />
      </FileHead>
      {(file.loadError || file.view?.error) && <div className="card alert">{file.loadError ?? file.view?.error}</div>}
      <div className="loot-split wide-editor">
        <div className="card table-card list-col">
          <table className="table">
            <thead>
              <tr>
                <th>Preset</th>
                <th>Tipo</th>
                <th className="num">Chance</th>
                <th className="num">Usado por</th>
              </tr>
            </thead>
            <tbody>
              {list.map((p) => {
                const n = attr(p, "name") ?? "";
                return (
                  <tr key={p.name + n} className={n === sel ? "clickable selected-row" : "clickable"} onClick={() => setSel(n)}>
                    <td className="strong">{n}</td>
                    <td>{p.name}</td>
                    <td className="num mono">{attr(p, "chance")}</td>
                    <td className="num mono">{usedBy.get(n.toLowerCase())?.length ?? 0}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        <div className="card stack" key={sel + String(file.view?.draft_rev)}>
          {!current && <p className="muted">Escolha um preset.</p>}
          {current && (
            <>
              <h2>{sel}</h2>
              {focusItem && (
                <p className="small warn" role="status">
                  Classe destacada pelo validador: <span className="mono">{focusItem}</span>
                </p>
              )}
              <ChanceBlock block={current} path={[byKey(current.name, sel!)]} presets={pmap} canEdit={canEdit} pending={file.edit.isPending} onOps={(ops) => file.edit.mutate(ops)} />
              <p className="small muted">Usado por: {(usedBy.get((sel ?? "").toLowerCase()) ?? []).join(", ") || "nenhum tipo"}</p>
              {file.editError && <p className="form-error">{file.editError}</p>}
            </>
          )}
        </div>
      </div>
    </>
  );
}