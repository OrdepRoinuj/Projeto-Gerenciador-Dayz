import type { Json, JSONOp } from "./json";
import { isObj } from "./json";

/** Tira comentarios de linha e de bloco do Enforce Script (sem tentar entender strings com barras). */
export function stripComments(src: string): string {
  return src.replace(/\/\*[\s\S]*?\*\//g, "").replace(/\/\/[^\n]*/g, "");
}

/**
 * O init.c equipa o jogador? (StartingEquipSetup criando itens). Nesse caso os itens do script
 * somam-se ao loadout do cfggameplay.json, ou o script pode apagar o que o loadout deu.
 */
export function initEquips(src: string): boolean {
  const code = stripComments(src);
  const at = code.search(/\bStartingEquipSetup\s*\(/);
  if (at < 0) return false;
  const open = code.indexOf("{", at);
  if (open < 0) return false;
  let depth = 0;
  for (let i = open; i < code.length; i++) {
    if (code[i] === "{") depth++;
    else if (code[i] === "}" && --depth === 0) return /CreateInInventory|CreateAttachment|SetQuickBarEntityShortcut|RemoveAllItems/.test(code.slice(open, i));
  }
  return false;
}

/** Arquivos de loadout registrados em PlayerData.spawnGearPresetFiles. */
export function presetFiles(gameplay: Json | undefined): string[] {
  const pd = isObj(gameplay) ? gameplay.PlayerData : undefined;
  const files = isObj(pd) ? pd.spawnGearPresetFiles : undefined;
  return Array.isArray(files) ? files.filter((f): f is string => typeof f === "string") : [];
}

/** Operacao que registra um arquivo de loadout no cfggameplay.json (cria a chave se faltar). */
export function registerOp(gameplay: Json | undefined, file: string): JSONOp | null {
  const pd = isObj(gameplay) ? gameplay.PlayerData : undefined;
  if (!isObj(pd)) return null;
  if (!Array.isArray(pd.spawnGearPresetFiles)) return { op: "add", path: ["PlayerData"], key: "spawnGearPresetFiles", value: JSON.stringify([file]) };
  if (presetFiles(gameplay).includes(file)) return null;
  return { op: "append", path: ["PlayerData", "spawnGearPresetFiles"], value: JSON.stringify(file) };
}

/** Operacao que tira um arquivo da lista (regrava so o array). */
export function unregisterOp(gameplay: Json | undefined, file: string): JSONOp {
  return { op: "set", path: ["PlayerData", "spawnGearPresetFiles"], value: JSON.stringify(presetFiles(gameplay).filter((f) => f !== file)) };
}

const attrs = { healthMin: 1.0, healthMax: 1.0, quantityMin: 1.0, quantityMax: 1.0 };
const item = (itemType: string, quickBarSlot = -1) => ({ itemType, spawnWeight: 1, attributes: attrs, quickBarSlot, simpleChildrenUseDefaultAttributes: false, simpleChildrenTypes: [], complexChildrenTypes: [] });
const child = (itemType: string, quickBarSlot: number) => ({ itemType, attributes: attrs, quickBarSlot, simpleChildrenUseDefaultAttributes: false, simpleChildrenTypes: [] });

/** Modelo de loadout (formato de spawn gear do DayZ 1.19+) para o operador ajustar. */
export function loadoutTemplate(name: string): string {
  const doc = {
    spawnWeight: 1,
    name,
    characterTypes: ["SurvivorM_Mirek", "SurvivorF_Eva"],
    attachmentSlotItemSets: [
      { slotName: "Body", discreteItemSets: [item("TShirt_Grey")] },
      { slotName: "Legs", discreteItemSets: [item("Jeans_Blue")] },
      { slotName: "Feet", discreteItemSets: [item("AthleticShoes_Black")] },
    ],
    discreteUnsortedItemSets: [
      {
        name: "Inicial",
        spawnWeight: 1,
        attributes: attrs,
        complexChildrenTypes: [child("BandageDressing", 1), child("Chemlight_White", 2)],
        simpleChildrenTypes: [],
        simpleChildrenUseDefaultAttributes: false,
      },
    ],
  };
  return JSON.stringify(doc, null, 4) + "\n";
}

export interface PresetSummary {
  name: string;
  weight: number;
  characters: number;
  slots: Array<{ slot: string; items: string[] }>;
  cargo: string[];
}

const itemTypes = (arr: Json | undefined): string[] => (Array.isArray(arr) ? arr.flatMap((x) => (isObj(x) && typeof x.itemType === "string" ? [x.itemType] : [])) : []);
const strings = (arr: Json | undefined): string[] => (Array.isArray(arr) ? arr.filter((x): x is string => typeof x === "string") : []);

/** Resumo de um arquivo de loadout para a lista. */
export function summarize(doc: Json | undefined): PresetSummary | null {
  if (!isObj(doc)) return null;
  const slots = Array.isArray(doc.attachmentSlotItemSets) ? doc.attachmentSlotItemSets.flatMap((s) => (isObj(s) ? [{ slot: String(s.slotName ?? "?"), items: itemTypes(s.discreteItemSets) }] : [])) : [];
  const cargo = Array.isArray(doc.discreteUnsortedItemSets) ? doc.discreteUnsortedItemSets.flatMap((s) => (isObj(s) ? [...itemTypes(s.complexChildrenTypes), ...strings(s.simpleChildrenTypes)] : [])) : [];
  return {
    name: typeof doc.name === "string" ? doc.name : "(sem nome)",
    weight: typeof doc.spawnWeight === "number" ? doc.spawnWeight : 1,
    characters: Array.isArray(doc.characterTypes) ? doc.characterTypes.length : 0,
    slots,
    cargo,
  };
}
