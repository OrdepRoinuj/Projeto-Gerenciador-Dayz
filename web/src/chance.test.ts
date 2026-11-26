import { describe, expect, it } from "vitest";
import { blockChances, pct, presetMap } from "./chance";
import type { TreeNode } from "./xml";

const node = (name: string, attrs: Record<string, string>, children: TreeNode[] = []): TreeNode => ({
  name,
  attrs: Object.entries(attrs),
  line: 1,
  children,
});

describe("chance real (spec §13.2)", () => {
  it("chance do bloco x peso / soma dos pesos", () => {
    const b = node("attachments", { chance: "0.5" }, [node("item", { name: "A", chance: "3" }), node("item", { name: "B", chance: "1" })]);
    const c = blockChances(b);
    expect(c.chance).toBe(0.5);
    expect(c.items[0].real).toBeCloseTo(0.375);
    expect(c.items[1].real).toBeCloseTo(0.125);
  });

  it("bloco com preset usa a chance e os itens do preset", () => {
    const presets = presetMap(
      node("randompresets", {}, [node("cargo", { name: "foodVillage", chance: "0.16" }, [node("item", { name: "Apple", chance: "0.02" }), node("item", { name: "Pear", chance: "0.02" })])]),
    );
    const c = blockChances(node("cargo", { preset: "FoodVillage" }), presets);
    expect(c.preset).toBe("FoodVillage");
    expect(c.chance).toBe(0.16);
    expect(c.items.map((i) => i.real)).toEqual([0.08, 0.08]);
    expect(blockChances(node("cargo", { preset: "nada" }), presets).missingPreset).toBe(true);
  });

  it("sem chance o bloco e certo e item sem peso vale 1", () => {
    const c = blockChances(node("attachments", {}, [node("item", { name: "X" })]));
    expect(c.items[0].real).toBe(1);
    expect(pct(0.125)).toBe("12,5%");
    expect(pct(NaN)).toBe("—");
  });
});
