import { useState } from "react";
import { useParams } from "react-router";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { kid, kids, useXmlFile, type TreeNode, type XMLOp } from "../xml";
import { FileHead } from "../components/FileHead";

const channels: Array<{ id: string; label: string }> = [
  { id: "overcast", label: "Nuvens" },
  { id: "fog", label: "Neblina" },
  { id: "rain", label: "Chuva" },
  { id: "windMagnitude", label: "Vento (m/s)" },
  { id: "windDirection", label: "Direção do vento (rad)" },
  { id: "snowfall", label: "Neve" },
];

// Predefinicoes: so mexem no estado inicial (current) e em limites diretamente ligados.
const presets: Array<{ label: string; set: Record<string, Record<string, Record<string, string>>> }> = [
  { label: "Ensolarado", set: { overcast: { current: { actual: "0.10" } }, rain: { current: { actual: "0.0" } }, fog: { current: { actual: "0.02" } } } },
  { label: "Nublado com chuva", set: { overcast: { current: { actual: "0.85" } }, rain: { current: { actual: "0.60" } }, fog: { current: { actual: "0.05" } } } },
  { label: "Neblina densa", set: { fog: { current: { actual: "0.60" }, limits: { min: "0.30", max: "0.70" } }, overcast: { current: { actual: "0.50" } } } },
];

type Vals = Record<string, string>; // "<canal>/<elemento>/<atributo>" -> valor ("" = raiz)

function collect(root: TreeNode): Vals {
  const v: Vals = {};
  for (const ch of channels.map((c) => c.id)) {
    for (const el of kids(kid(root, ch))) for (const [k, val] of el.attrs) v[`${ch}/${el.name}/${k}`] = val;
  }
  for (const [k, val] of kid(root, "storm")?.attrs ?? []) v[`storm//${k}`] = val;
  for (const [k, val] of root.attrs) v[`//${k}`] = val;
  return v;
}

const truthy = (s: string | undefined) => ["1", "true", "yes"].includes((s ?? "").toLowerCase());

export function ContentWeather() {
  const { slug = "" } = useParams();
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const file = useXmlFile(slug, "cfgweather.xml");
  return (
    <>
      <FileHead title="Clima" slug={slug} view={file.view} />
      {(file.loadError || file.view?.error) && <div className="card alert">{file.loadError ?? file.view?.error}</div>}
      {file.view && !file.view.exists && <div className="card notice">Esta missão não tem cfgweather.xml: o clima segue o padrão do mapa.</div>}
      {file.view?.root && <WeatherForm key={file.view.draft_rev} root={file.view.root} canEdit={canEdit} file={file} />}
    </>
  );
}

function WeatherForm({ root, canEdit, file }: { root: TreeNode; canEdit: boolean; file: ReturnType<typeof useXmlFile> }) {
  const original = collect(root);
  const [vals, setVals] = useState<Vals>(original);
  const set = (k: string, v: string) => setVals({ ...vals, [k]: v });
  const enabled = vals["//enable"] === undefined || truthy(vals["//enable"]);
  const changed = Object.keys(vals).filter((k) => vals[k] !== original[k]);

  const applyPreset = (p: (typeof presets)[number]) => {
    const n = { ...vals };
    for (const [ch, els] of Object.entries(p.set)) for (const [el, attrs] of Object.entries(els)) for (const [a, v] of Object.entries(attrs)) if (`${ch}/${el}/${a}` in n) n[`${ch}/${el}/${a}`] = v;
    setVals(n);
  };
  const save = () => {
    const ops: XMLOp[] = changed.map((k) => {
      const [ch, el, a] = k.split("/");
      const path = ch === "" ? [] : el === "" ? [{ name: ch }] : [{ name: ch }, { name: el }];
      return { op: "set_attr", path, attr: a, value: vals[k] };
    });
    if (ops.length) file.edit.mutate(ops);
  };

  return (
    <div className="stack">
      <div className="card inline-form">
        {"//enable" in vals && (
          <label className="check">
            <input type="checkbox" checked={enabled} disabled={!canEdit} onChange={(e) => set("//enable", e.target.checked ? "1" : "0")} /> arquivo ativo (enable)
          </label>
        )}
        {"//reset" in vals && (
          <label className="check">
            <input type="checkbox" checked={truthy(vals["//reset"])} disabled={!canEdit} onChange={(e) => set("//reset", e.target.checked ? "1" : "0")} /> ignorar o clima salvo ao subir (reset)
          </label>
        )}
        {!enabled && <span className="warn small">Com enable=0 o servidor ignora este arquivo.</span>}
        {canEdit && (
          <span className="grow inline-form">
            <span className="small muted">Predefinições:</span>
            {presets.map((p) => (
              <button key={p.label} type="button" className="btn" onClick={() => applyPreset(p)}>
                {p.label}
              </button>
            ))}
          </span>
        )}
      </div>
      <div className="detail-grid">
        {channels
          .filter((c) => kid(root, c.id))
          .map((c) => (
            <div key={c.id} className="card stack">
              <h2>{c.label}</h2>
              {kids(kid(root, c.id)).map((el) => (
                <div key={el.name} className="weather-row">
                  <span className="mono small muted">{el.name}</span>
                  {el.attrs.map(([a]) => (
                    <label key={a} className="inline-label">
                      {a}
                      <input aria-label={`${c.id} ${el.name} ${a}`} className="num-input" value={vals[`${c.id}/${el.name}/${a}`] ?? ""} disabled={!canEdit} onChange={(e) => set(`${c.id}/${el.name}/${a}`, e.target.value)} />
                    </label>
                  ))}
                </div>
              ))}
            </div>
          ))}
        {kid(root, "storm") && (
          <div className="card stack">
            <h2>Tempestade</h2>
            <div className="weather-row">
              {(kid(root, "storm")?.attrs ?? []).map(([a]) => (
                <label key={a} className="inline-label">
                  {a}
                  <input aria-label={`storm ${a}`} className="num-input" value={vals[`storm//${a}`] ?? ""} disabled={!canEdit} onChange={(e) => set(`storm//${a}`, e.target.value)} />
                </label>
              ))}
            </div>
          </div>
        )}
      </div>
      {canEdit && (
        <div className="inline-form">
          <button type="button" className="btn primary-btn" disabled={changed.length === 0 || file.edit.isPending} onClick={save}>
            Salvar {changed.length} alteração(ões) no rascunho
          </button>
          {file.editError && <span className="form-error">{file.editError}</span>}
          {file.edit.isSuccess && <span className="ok small">Salvo no rascunho.</span>}
        </div>
      )}
      <p className="small muted">Os comentários do arquivo ficam intactos: só os valores alterados mudam.</p>
    </div>
  );
}
