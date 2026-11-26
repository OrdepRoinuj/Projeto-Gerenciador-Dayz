import { attr, kids, num, type TreeNode } from "./xml";

export interface ItemChance {
  name: string;
  weight: number;
  real: number; // probabilidade final de o item aparecer por este bloco (0..1)
}

/**
 * Chance real de cada item de um bloco <attachments>/<cargo> (spec §13.2): o bloco aparece com
 * "chance"; aparecendo, um item e sorteado pelo peso. real = chance_bloco * peso / soma_pesos.
 * Blocos com preset="x" usam a chance e os itens do preset em cfgrandompresets.xml.
 */
export function blockChances(block: TreeNode, presets?: Map<string, TreeNode>): { chance: number; preset?: string; missingPreset?: boolean; items: ItemChance[] } {
  const preset = attr(block, "preset");
  let source = block;
  let chance = num(attr(block, "chance"));
  if (preset) {
    const p = presets?.get(preset.toLowerCase());
    if (!p) return { chance: NaN, preset, missingPreset: true, items: [] };
    source = p;
    if (Number.isNaN(chance)) chance = num(attr(p, "chance"));
  }
  if (Number.isNaN(chance)) chance = 1;
  const items = kids(source, "item").map((i) => ({ name: attr(i, "name") ?? "", weight: Number.isNaN(num(attr(i, "chance"))) ? 1 : num(attr(i, "chance")) }));
  const sum = items.reduce((s, i) => s + i.weight, 0);
  return { chance, preset, items: items.map((i) => ({ ...i, real: sum > 0 ? (chance * i.weight) / sum : 0 })) };
}

/** Presets de cfgrandompresets.xml por nome (minusculas). */
export function presetMap(root: TreeNode | null | undefined): Map<string, TreeNode> {
  const m = new Map<string, TreeNode>();
  for (const p of kids(root ?? undefined)) {
    const n = attr(p, "name");
    if (n) m.set(n.toLowerCase(), p);
  }
  return m;
}

export const pct = (v: number) => (Number.isNaN(v) ? "—" : `${(v * 100).toLocaleString("pt-BR", { maximumFractionDigits: 2 })}%`);