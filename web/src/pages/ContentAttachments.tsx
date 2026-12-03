import { useEffect, useMemo, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { presetMap } from "../chance";
import { attr, byIndex, byKey, kids, useXmlFile } from "../xml";
import { FileHead } from "../components/FileHead";
import { ChanceBlock } from "../components/ChanceBlock";

export function ContentAttachments() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const initialQ = searchParams.get("q") ?? "";
  const focusItem = searchParams.get("item") ?? "";
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const file = useXmlFile(slug, "cfgspawnabletypes.xml");
  const presets = useXmlFile(slug, "cfgrandompresets.xml");
  const pmap = useMemo(() => presetMap(presets.view?.root), [presets.view]);
  const [filter, setFilter] = useState(initialQ);
  const [sel, setSel] = useState<string | null>(null);
  const autoPicked = useRef("");
  const types = kids(file.view?.root ?? undefined, "type");

  useEffect(() => {
    setFilter(initialQ);
  }, [initialQ]);

  useEffect(() => {
    if (!initialQ || autoPicked.current === initialQ || types.length === 0) return;
    const match = types.find((t) => (attr(t, "name") ?? "").toLowerCase() === initialQ.toLowerCase());
    if (match) {
      autoPicked.current = initialQ;
      setSel(attr(match, "name") ?? null);
    }
  }, [initialQ, types]);
  const list = types.filter((t) => {
    const n = (attr(t, "name") ?? "").toLowerCase();
    return (!filter || n.includes(filter.toLowerCase())) && (kids(t, "attachments").length + kids(t, "cargo").length > 0 || !!filter);
  });
  const current = types.find((t) => attr(t, "name") === sel);

  return (
    <>
      <FileHead title="Anexos e cargas" slug={slug} view={file.view} extra={<> · {types.length} tipos</>}>
        <input type="search" placeholder="Buscar tipo" aria-label="Buscar tipo" value={filter} onChange={(e) => setFilter(e.target.value)} />
      </FileHead>
      {(file.loadError || file.view?.error) && <div className="card alert">{file.loadError ?? file.view?.error}</div>}
      <div className="loot-split wide-editor">
        <div className="card table-card list-col">
          <table className="table">
            <thead>
              <tr>
                <th>Tipo</th>
                <th className="num">Anexos</th>
                <th className="num">Cargas</th>
              </tr>
            </thead>
            <tbody>
              {list.map((t) => {
                const n = attr(t, "name") ?? "";
                return (
                  <tr key={n} className={n === sel ? "clickable selected-row" : "clickable"} onClick={() => setSel(n)}>
                    <td className="strong">{n}</td>
                    <td className="num mono">{kids(t, "attachments").length || "—"}</td>
                    <td className="num mono">{kids(t, "cargo").length || "—"}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        <div className="card stack" key={sel + String(file.view?.draft_rev)}>
          {!current && <p className="muted">Escolha um tipo para ver a chance real de cada anexo e carga.</p>}
          {current && (
            <>
              <h2>{sel}</h2>
              {focusItem && (
                <p className="small warn" role="status">
                  Classe destacada pelo validador: <span className="mono">{focusItem}</span>
                </p>
              )}
              <p className="small muted">Cada bloco aparece com a sua chance; aparecendo, um item é sorteado pelo peso. Chance real = chance do bloco × peso ÷ soma dos pesos.</p>
              {(["attachments", "cargo"] as const).flatMap((kind) =>
                kids(current, kind).map((b, i) => (
                  <ChanceBlock
                    key={kind + i}
                    block={b}
                    path={[byKey("type", sel!), byIndex(kind, i)]}
                    presets={pmap}
                    canEdit={canEdit}
                    pending={file.edit.isPending}
                    onOps={(ops) => file.edit.mutate(ops)}
                  />
                )),
              )}
              {canEdit && (
                <div className="inline-form">
                  <button type="button" className="btn" onClick={() => file.edit.mutate([{ op: "append", path: [byKey("type", sel!)], xml: '<attachments chance="0.50" />' }])}>
                    + bloco de anexos
                  </button>
                  <button type="button" className="btn" onClick={() => file.edit.mutate([{ op: "append", path: [byKey("type", sel!)], xml: '<cargo chance="0.50" />' }])}>
                    + bloco de carga
                  </button>
                </div>
              )}
              {file.editError && <p className="form-error">{file.editError}</p>}
            </>
          )}
        </div>
      </div>
    </>
  );
}