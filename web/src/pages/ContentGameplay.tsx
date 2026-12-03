import { useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { isObj, parseJson, useJsonFile, type Json, type JSONOp } from "../json";
import { FileHead } from "../components/FileHead";

// Descricoes PT-BR das chaves mais usadas do cfggameplay.json (spec §13.2); as demais aparecem sem descricao.
const known: Record<string, string> = {
  disableBaseDamage: "Bases não sofrem dano.",
  disableContainerDamage: "Contêineres (barris, caixas) não sofrem dano.",
  disableRespawnDialog: "Esconde o diálogo de respawn (sempre personagem novo).",
  disableRespawnInUnconsciousness: "Impede respawn enquanto inconsciente.",
  disablePersonalLight: "Desliga a luz pessoal noturna do jogador.",
  lightingConfig: "Iluminação noturna: 0 = clara, 1 = escura.",
  disableIsCollidingBBoxCheck: "Construção: ignora colisão com a caixa do objeto.",
  disableIsCollidingPlayerCheck: "Construção: ignora colisão com jogadores.",
  disableIsClippingRoofCheck: "Construção: permite atravessar telhados.",
  disableIsBaseViableCheck: "Construção: ignora se o chão é viável.",
  disableIsCollidingGPlotCheck: "Construção: ignora conflito com outras áreas.",
  disableIsCollidingAngleCheck: "Construção: ignora o ângulo do terreno.",
  disableIsPlacementPermittedCheck: "Construção: permite colocar em áreas proibidas.",
  disableHeightPlacementCheck: "Construção: ignora a altura do terreno.",
  disableIsUnderwaterCheck: "Construção: permite colocar debaixo d'água.",
  disableIsInTerrainCheck: "Construção: permite atravessar o terreno.",
  disableColdAreaPlacementCheck: "Construção: permite colocar em áreas frias.",
  use3DMap: "Mapa em 3D (o jogador vê o mapa no mundo).",
  ignoreMapOwnership: "Abre o mapa sem ter o item mapa.",
  ignoreNavItemsOwnership: "Mostra posição sem GPS/bússola.",
  displayPlayerPosition: "Mostra a posição do jogador no mapa.",
  displayNavInfo: "Mostra informações de navegação no mapa.",
  sprintStaminaModifierErc: "Gasto de estamina correndo em pé.",
  sprintStaminaModifierCro: "Gasto de estamina correndo agachado.",
  staminaWeightLimitThreshold: "Peso (g) a partir do qual a estamina cai.",
  staminaMax: "Estamina máxima.",
  staminaKgToStaminaPercentPenalty: "Penalidade de estamina por kg carregado.",
  staminaMinCap: "Estamina mínima, mesmo carregando muito peso.",
  sprintSwimmingStaminaModifier: "Gasto de estamina nadando rápido.",
  sprintLadderStaminaModifier: "Gasto de estamina subindo escadas rápido.",
  meleeStaminaModifier: "Gasto de estamina em ataques corpo a corpo.",
  obstacleTraversalStaminaModifier: "Gasto de estamina ao pular obstáculos.",
  holdBreathStaminaModifier: "Gasto de estamina prendendo a respiração.",
  environmentMinTemps: "Temperatura mínima por mês (12 valores).",
  environmentMaxTemps: "Temperatura máxima por mês (12 valores).",
  wetnessWeightModifiers: "Peso extra por nível de umidade.",
  boatDecayMultiplier: "Multiplicador de desgaste de barcos.",
  hitIndicationOverrideEnabled: "Usa as cores e o tempo abaixo para o indicador de dano.",
};

interface Leaf {
  path: string[];
  value: Json;
  kind: "bool" | "number" | "string" | "list";
}

/** Folhas editaveis: valores simples e listas de valores simples (arrays de objetos ficam no JSON bruto). */
function leaves(v: Json, path: string[] = []): Leaf[] {
  if (isObj(v)) return Object.entries(v).flatMap(([k, c]) => leaves(c, [...path, k]));
  if (Array.isArray(v)) return v.every((x) => x === null || typeof x !== "object") ? [{ path, value: v, kind: "list" }] : [];
  if (typeof v === "boolean") return [{ path, value: v, kind: "bool" }];
  if (typeof v === "number") return [{ path, value: v, kind: "number" }];
  if (typeof v === "string") return [{ path, value: v, kind: "string" }];
  return [];
}

const keyOf = (p: string[]) => p.join("\u0000");
const show = (l: Leaf) => (l.kind === "list" ? JSON.stringify(l.value) : l.kind === "string" ? (l.value as string) : String(l.value));

function invalid(l: Leaf, s: string): boolean {
  if (l.kind === "number") return !/^-?\d+(\.\d+)?([eE][-+]?\d+)?$/.test(s.trim());
  if (l.kind === "list") return !Array.isArray(parseJson(s));
  return false;
}

function encode(l: Leaf, s: string): string {
  if (l.kind === "number") return s.trim();
  if (l.kind === "string") return JSON.stringify(s);
  if (l.kind === "list") return JSON.stringify(parseJson(s));
  return s;
}

export function ContentGameplay() {
  const { slug = "" } = useParams();
  const [searchParams] = useSearchParams();
  const { me } = useAuth();
  const canEdit = atLeast(roleFor(me, slug), "admin");
  const file = useJsonFile(slug, "cfggameplay.json");
  const [raw, setRaw] = useState(searchParams.get("raw") === "1");
  const v = file.view;
  const doc = parseJson(v?.content);
  return (
    <>
      <FileHead title="Gameplay" slug={slug} view={v} />
      {file.loadError && <div className="card alert">{file.loadError}</div>}
      {v && !v.exists && <div className="card notice">Esta missão não tem cfggameplay.json: o servidor usa os padrões do jogo.</div>}
      {v?.exists && (
        <div className="card notice small">
          O servidor só lê este arquivo com <span className="mono">enableCfgGameplayFile = 1</span> no serverDZ.cfg. Ao publicar um rascunho que muda o cfggameplay.json, o ToxicLoopZ grava essa chave.
          {v.enable_gameplay && <strong> Este rascunho já vai ligá-la.</strong>}
        </div>
      )}
      {v?.exists && (
        <div className="tabs" role="tablist" aria-label="Modo de edição">
          <button type="button" role="tab" aria-selected={!raw} className={raw ? "tab" : "tab active"} onClick={() => setRaw(false)} disabled={!!v.error}>
            Formulário
          </button>
          <button type="button" role="tab" aria-selected={raw} className={raw ? "tab active" : "tab"} onClick={() => setRaw(true)}>
            JSON bruto
          </button>
        </div>
      )}
      {v?.exists && (raw || v.error) && <RawJson key={v.draft_rev} content={v.content} parseError={v.error} canEdit={canEdit} file={file} />}
      {v?.exists && !raw && !v.error && doc !== undefined && <GameplayForm key={v.draft_rev} doc={doc} canEdit={canEdit} file={file} />}
    </>
  );
}

function GameplayForm({ doc, canEdit, file }: { doc: Json; canEdit: boolean; file: ReturnType<typeof useJsonFile> }) {
  const all = leaves(doc);
  const original = Object.fromEntries(all.map((l) => [keyOf(l.path), show(l)]));
  const [vals, setVals] = useState<Record<string, string>>(original);
  const changed = all.filter((l) => vals[keyOf(l.path)] !== original[keyOf(l.path)]);
  const bad = changed.some((l) => invalid(l, vals[keyOf(l.path)]));
  const sections = [...new Set(all.map((l) => (l.path.length > 1 ? l.path[0] : "")))];
  const save = () => {
    const ops: JSONOp[] = changed.map((l) => ({ op: "set", path: l.path, value: encode(l, vals[keyOf(l.path)]) }));
    if (ops.length) file.edit.mutate(ops);
  };
  return (
    <div className="stack">
      {sections.map((sec) => (
        <div key={sec || "_"} className="card table-card">
          <h2 className="pad">{sec || "Geral"}</h2>
          <table className="table">
            <tbody>
              {all
                .filter((l) => (l.path.length > 1 ? l.path[0] : "") === sec)
                .map((l) => {
                  const k = keyOf(l.path);
                  const name = l.path[l.path.length - 1];
                  const label = l.path.slice(sec ? 1 : 0).join(" › ");
                  const isChanged = vals[k] !== original[k];
                  return (
                    <tr key={k} className={isChanged ? "changed-row" : undefined}>
                      <td className="mono small strong">{label}</td>
                      <td>
                        {l.kind === "bool" ? (
                          <input type="checkbox" aria-label={label} checked={vals[k] === "true"} disabled={!canEdit} onChange={(e) => setVals({ ...vals, [k]: String(e.target.checked) })} />
                        ) : (
                          <input
                            aria-label={label}
                            className={invalid(l, vals[k]) ? "num-input invalid" : l.kind === "number" ? "num-input" : "text-input"}
                            value={vals[k]}
                            disabled={!canEdit}
                            onChange={(e) => setVals({ ...vals, [k]: e.target.value })}
                          />
                        )}
                      </td>
                      <td className="small">{known[name] ?? <span className="muted">{l.kind === "list" ? "lista (JSON)" : ""}</span>}</td>
                    </tr>
                  );
                })}
            </tbody>
          </table>
        </div>
      ))}
      <p className="small muted">Listas de objetos (ex.: objetos de spawn, áreas de restrição) ficam no modo JSON bruto.</p>
      {canEdit && (
        <div className="inline-form">
          <button type="button" className="btn primary-btn" disabled={changed.length === 0 || bad || file.edit.isPending} onClick={save}>
            Salvar {changed.length} alteração(ões) no rascunho
          </button>
          {file.editError && <span className="form-error">{file.editError}</span>}
          {file.edit.isSuccess && <span className="ok small">Salvo no rascunho.</span>}
        </div>
      )}
    </div>
  );
}

/** Editor do texto inteiro; so grava JSON valido. */
export function RawJson({ content, parseError, canEdit, file }: { content: string; parseError?: string; canEdit: boolean; file: ReturnType<typeof useJsonFile> }) {
  const [text, setText] = useState(content);
  let err: string | null = null;
  try {
    JSON.parse(text);
  } catch (e) {
    err = e instanceof Error ? e.message : "JSON inválido";
  }
  return (
    <div className="stack">
      {parseError && text === content && <div className="card alert">O arquivo está malformado: {parseError}</div>}
      <textarea className="code-area" aria-label="JSON bruto" spellCheck={false} value={text} readOnly={!canEdit} onChange={(e) => setText(e.target.value)} rows={28} />
      {canEdit && (
        <div className="inline-form">
          <button type="button" className="btn primary-btn" disabled={text === content || !!err || file.saveRaw.isPending} onClick={() => file.saveRaw.mutate(text)}>
            Salvar JSON no rascunho
          </button>
          {err && text !== content && <span className="form-error">{err}</span>}
          {file.editError && <span className="form-error">{file.editError}</span>}
          {file.saveRaw.isSuccess && <span className="ok small">Salvo no rascunho.</span>}
        </div>
      )}
    </div>
  );
}
