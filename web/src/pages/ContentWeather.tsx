import { useEffect, useMemo, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { kid, kids, useXmlFile, type TreeNode, type XMLOp } from "../xml";
import { FileHead } from "../components/FileHead";

const channels: Array<{ id: string; label: string; desc: string; limitsHint: string; changeHint: string }> = [
  {
    id: "overcast",
    label: "Nuvens",
    desc: "Cobertura de nuvens (0.0 = céu limpo, 1.0 = totalmente nublado).",
    limitsHint: "min e max em 0.0–1.0 (min ≤ max).",
    changeHint: "variação máxima por ciclo em 0.0–1.0 (min ≤ max).",
  },
  {
    id: "fog",
    label: "Neblina",
    desc: "Densidade de neblina (0.0 = sem neblina, 1.0 = visibilidade mínima).",
    limitsHint: "min e max em 0.0–1.0 (min ≤ max).",
    changeHint: "variação máxima por ciclo em 0.0–1.0 (min ≤ max).",
  },
  {
    id: "rain",
    label: "Chuva",
    desc: "Intensidade de chuva (0.0 = seco, 1.0 = forte; depende dos thresholds de nuvens).",
    limitsHint: "min e max em 0.0–1.0 (min ≤ max).",
    changeHint: "variação máxima por ciclo em 0.0–1.0 (min ≤ max).",
  },
  {
    id: "windMagnitude",
    label: "Vento (m/s)",
    desc: "Velocidade do vento em m/s (valores ≥ 0; padrão vanilla 0.0 a 20.0 m/s).",
    limitsHint: "min e max em m/s ≥ 0 (min ≤ max).",
    changeHint: "variação máxima em m/s ≥ 0 (min ≤ max).",
  },
  {
    id: "windDirection",
    label: "Direção do vento (rad)",
    desc: "Direção do vento em radianos (-3.14 a +3.14 rad, equivalente a -π a +π).",
    limitsHint: "min e max em -3.14 a +3.14 rad (min ≤ max).",
    changeHint: "variação máxima em radianos (min ≤ max; ex.: -1.0 a 1.0).",
  },
  {
    id: "snowfall",
    label: "Neve",
    desc: "Intensidade de neve (0.0 = sem neve, 1.0 = nevasca; mapas com neve como Sakhal).",
    limitsHint: "min e max em 0.0–1.0 (min ≤ max).",
    changeHint: "variação máxima por ciclo em 0.0–1.0 (min ≤ max).",
  },
];

function rowDescription(channel: (typeof channels)[number], elemName: string): string {
  switch (elemName) {
    case "current":
      return "Estado inicial: actual (valor), time (segundos de transição) e duration (segundos mantido).";
    case "limits":
      return `Faixa permitida: ${channel.limitsHint}`;
    case "timelimits":
      return "Tempo de transição em segundos: min ≥ 0 e min ≤ max.";
    case "changelimits":
      return `Variação por ciclo: ${channel.changeHint}`;
    case "thresholds":
      return "Limiares de nuvens (overcast) para ativar: min e max em 0.0–1.0 (min ≤ max); end em segundos (≥ 0).";
    default:
      return "";
  }
}

function escapeXmlAttr(v: string): string {
  return v.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

/** Monta preview XML ao vivo de cfgweather.xml refletindo instantaneamente as alteracoes do formulario. */
export function buildWeatherXMLPreview(root: TreeNode, vals: Vals): string {
  const rootAttrs = root.attrs.map(([k]) => `${k}="${escapeXmlAttr(vals[`//${k}`] ?? "")}"`).join(" ");
  const lines: string[] = [
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>',
    rootAttrs ? `<${root.name} ${rootAttrs}>` : `<${root.name}>`,
  ];
  for (const ch of channels) {
    const chNode = kid(root, ch.id);
    if (!chNode) continue;
    lines.push(`    <${ch.id}>`);
    for (const el of kids(chNode)) {
      const attrs = el.attrs.map(([a]) => `${a}="${escapeXmlAttr(vals[`${ch.id}/${el.name}/${a}`] ?? "")}"`).join(" ");
      lines.push(attrs ? `        <${el.name} ${attrs}/>` : `        <${el.name}/>`);
    }
    lines.push(`    </${ch.id}>`);
  }
  const storm = kid(root, "storm");
  if (storm) {
    const attrs = storm.attrs.map(([a]) => `${a}="${escapeXmlAttr(vals[`storm//${a}`] ?? "")}"`).join(" ");
    lines.push(attrs ? `    <storm ${attrs}/>` : "    <storm/>");
  }
  lines.push(`</${root.name}>`);
  return lines.join("\n");
}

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
  const [searchParams] = useSearchParams();
  const focusChannel = searchParams.get("channel") ?? "";
  const focusField = searchParams.get("field") ?? "";
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const file = useXmlFile(slug, "cfgweather.xml");
  return (
    <>
      <FileHead title="Clima" slug={slug} view={file.view} />
      {(file.loadError || file.view?.error) && <div className="card alert">{file.loadError ?? file.view?.error}</div>}
      {file.view && !file.view.exists && <div className="card notice">Esta missão não tem cfgweather.xml: o clima segue o padrão do mapa.</div>}
      {file.view?.root && (
        <WeatherForm
          key={file.view.draft_rev}
          root={file.view.root}
          canEdit={canEdit}
          file={file}
          focusChannel={focusChannel}
          focusField={focusField}
        />
      )}
    </>
  );
}

function WeatherForm({
  root,
  canEdit,
  file,
  focusChannel,
  focusField,
}: {
  root: TreeNode;
  canEdit: boolean;
  file: ReturnType<typeof useXmlFile>;
  focusChannel: string;
  focusField: string;
}) {
  const original = collect(root);
  const [vals, setVals] = useState<Vals>(original);
  const [copied, setCopied] = useState(false);
  const focusRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (focusChannel && focusRef.current && typeof focusRef.current.scrollIntoView === "function") {
      focusRef.current.scrollIntoView({ behavior: "smooth", block: "center" });
    }
  }, [focusChannel, focusField]);
  const set = (k: string, v: string) => setVals({ ...vals, [k]: v });
  const enabled = vals["//enable"] === undefined || truthy(vals["//enable"]);
  const changed = Object.keys(vals).filter((k) => vals[k] !== original[k]);
  const previewXML = useMemo(() => buildWeatherXMLPreview(root, vals), [root, vals]);

  const copyPreview = async () => {
    try {
      await navigator.clipboard?.writeText(previewXML);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      /* ambiente sem clipboard */
    }
  };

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
      <div className="weather-layout">
        <div className="detail-grid">
          {channels
            .filter((c) => kid(root, c.id))
            .map((c) => {
              const isFocusedChannel = focusChannel.toLowerCase() === c.id.toLowerCase();
              return (
              <div
                key={c.id}
                ref={isFocusedChannel ? focusRef : undefined}
                className={isFocusedChannel ? "card stack weather-card-focus" : "card stack"}
                data-focused={isFocusedChannel ? "true" : undefined}
              >
                <div>
                  <h2>{c.label}</h2>
                  <p className="small muted weather-desc">{c.desc}</p>
                </div>
                {kids(kid(root, c.id)).map((el) => {
                  const hint = rowDescription(c, el.name);
                  const isFocusedField = isFocusedChannel && focusField.toLowerCase() === el.name.toLowerCase();
                  return (
                    <div key={el.name} className={isFocusedField ? "weather-field-group weather-field-focus" : "weather-field-group"}>
                      <div className="weather-row">
                        <span className="mono small muted">{el.name}</span>
                        {el.attrs.map(([a]) => (
                          <label key={a} className="inline-label">
                            {a}
                            <input
                              aria-label={`${c.id} ${el.name} ${a}`}
                              className="num-input"
                              value={vals[`${c.id}/${el.name}/${a}`] ?? ""}
                              disabled={!canEdit}
                              onChange={(e) => set(`${c.id}/${el.name}/${a}`, e.target.value)}
                            />
                          </label>
                        ))}
                      </div>
                      {hint && <p className="weather-hint">{hint}</p>}
                    </div>
                  );
                })}
              </div>
              );
            })}
          {kid(root, "storm") && (
            <div
              ref={focusChannel.toLowerCase() === "storm" ? focusRef : undefined}
              className={focusChannel.toLowerCase() === "storm" ? "card stack weather-card-focus" : "card stack"}
              data-focused={focusChannel.toLowerCase() === "storm" ? "true" : undefined}
            >
              <div>
                <h2>Tempestade</h2>
                <p className="small muted weather-desc">
                  Raios e trovoadas: density e threshold em 0.0–1.0; timeout em segundos (≥ 0).
                </p>
              </div>
              <div className="weather-row">
                {(kid(root, "storm")?.attrs ?? []).map(([a]) => (
                  <label key={a} className="inline-label">
                    {a}
                    <input
                      aria-label={`storm ${a}`}
                      className="num-input"
                      value={vals[`storm//${a}`] ?? ""}
                      disabled={!canEdit}
                      onChange={(e) => set(`storm//${a}`, e.target.value)}
                    />
                  </label>
                ))}
              </div>
            </div>
          )}
        </div>

        <aside className="card stack weather-preview-card" aria-label="Preview XML ao vivo">
          <div className="inline-form">
            <h2 className="grow">Preview XML ao vivo</h2>
            <button type="button" className="btn defs-add-btn" onClick={() => void copyPreview()}>
              {copied ? "Copiado!" : "Copiar XML"}
            </button>
          </div>
          <p className="small muted">Reflete instantaneamente as edições antes de salvar no rascunho.</p>
          <pre className="log weather-preview" data-testid="weather-xml-preview">
            {previewXML}
          </pre>
        </aside>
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
