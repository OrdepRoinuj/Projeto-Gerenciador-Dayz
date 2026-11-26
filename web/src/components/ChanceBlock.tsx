import { useState } from "react";
import { blockChances, pct } from "../chance";
import { attr, byIndex, escapeAttr, kids, type Step, type TreeNode, type XMLOp } from "../xml";

/** Um bloco <attachments>/<cargo> com a chance real de cada item e edicao das chances. */
export function ChanceBlock(props: { block: TreeNode; path: Step[]; presets: Map<string, TreeNode>; canEdit: boolean; pending: boolean; onOps: (ops: XMLOp[]) => void }) {
  const { block, path, presets, canEdit, pending, onOps } = props;
  const c = blockChances(block, presets);
  const [chance, setChance] = useState(attr(block, "chance") ?? "");
  const items = kids(block, "item");
  const [weights, setWeights] = useState(items.map((i) => attr(i, "chance") ?? ""));
  const [newItem, setNewItem] = useState("");

  const save = () => {
    const ops: XMLOp[] = [];
    if (chance !== (attr(block, "chance") ?? "") && chance !== "") ops.push({ op: "set_attr", path, attr: "chance", value: chance });
    items.forEach((it, i) => {
      if (weights[i] !== (attr(it, "chance") ?? "") && weights[i] !== "") ops.push({ op: "set_attr", path: [...path, byIndex("item", i)], attr: "chance", value: weights[i] });
    });
    if (ops.length) onOps(ops);
  };

  return (
    <div className="chance-block">
      <div className="inline-form">
        <strong className="grow">
          {block.name}
          {c.preset && (
            <span className="muted">
              {" "}
              · preset <span className="mono">{c.preset}</span>
            </span>
          )}
        </strong>
        <label className="inline-label">
          chance
          <input aria-label={`chance do bloco ${block.name}`} value={chance} disabled={!canEdit || pending} onChange={(e) => setChance(e.target.value)} placeholder={c.preset ? "do preset" : "1"} />
        </label>
        {canEdit && (
          <button type="button" className="link-btn" aria-label={`Remover bloco ${block.name}`} disabled={pending} onClick={() => onOps([{ op: "remove", path }])}>
            remover bloco
          </button>
        )}
      </div>
      {c.missingPreset && <p className="bad small">Preset “{c.preset}” não existe em cfgrandompresets.xml.</p>}
      <table className="table compact">
        <thead>
          <tr>
            <th>Item</th>
            <th className="num">Peso</th>
            <th className="num">Chance real</th>
            <th aria-label="Ações" />
          </tr>
        </thead>
        <tbody>
          {c.items.map((it, i) => (
            <tr key={i}>
              <td className="mono small">{it.name}</td>
              <td className="num">
                {c.preset ? (
                  <span className="mono small">{it.weight}</span>
                ) : (
                  <input
                    aria-label={`peso de ${it.name}`}
                    className="num-input"
                    value={weights[i] ?? ""}
                    disabled={!canEdit || pending}
                    onChange={(e) => {
                      const n = weights.slice();
                      n[i] = e.target.value;
                      setWeights(n);
                    }}
                  />
                )}
              </td>
              <td className="num mono">{pct(it.real)}</td>
              <td className="row-actions">
                {canEdit && !c.preset && (
                  <button type="button" className="link-btn" aria-label={`Remover ${it.name}`} disabled={pending} onClick={() => onOps([{ op: "remove", path: [...path, byIndex("item", i)] }])}>
                    ✕
                  </button>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {canEdit && (
        <div className="inline-form">
          {!c.preset && (
            <>
              <input aria-label={`novo item em ${block.name}`} placeholder="classe do item" value={newItem} onChange={(e) => setNewItem(e.target.value)} />
              <button
                type="button"
                className="btn"
                disabled={!newItem.trim() || pending}
                onClick={() => {
                  onOps([{ op: "append", path, xml: `<item name="${escapeAttr(newItem.trim())}" chance="1.00" />` }]);
                  setNewItem("");
                }}
              >
                Adicionar item
              </button>
            </>
          )}
          <button type="button" className="btn primary-btn" disabled={pending} onClick={save}>
            Salvar chances
          </button>
        </div>
      )}
    </div>
  );
}