import { describe, expect, it } from "vitest";
import { eventGroups, playerGroups, posXML, toLatLng } from "./spawns";
import type { TreeNode } from "./xml";

const n = (name: string, attrs: Record<string, string> = {}, children: TreeNode[] = []): TreeNode => ({ name, attrs: Object.entries(attrs), line: 1, children });

describe("spawns no mapa (spec §13.2)", () => {
  it("le grupos de jogador por secao com o caminho de cada ponto", () => {
    const root = n("playerspawnpoints", {}, [
      n("fresh", {}, [n("spawn_params"), n("generator_posbubbles", {}, [n("group", { name: "WestCherno" }, [n("pos", { x: "6063.0", z: "1931.9" }), n("pos", { x: "nada", z: "1" })]), n("group", {}, [n("pos", { x: "1", z: "2" })])])]),
    ]);
    const g = playerGroups(root, "fresh");
    expect(g.map((x) => x.label)).toEqual(["WestCherno", "grupo 2"]);
    expect(g[0].points).toHaveLength(1);
    expect(g[0].points[0].path).toEqual([{ name: "fresh" }, { name: "generator_posbubbles" }, { name: "group", attr: "name", value: "WestCherno" }, { name: "pos", index: 0 }]);
    expect(g[1].path[2]).toEqual({ name: "group", index: 1 });
    expect(playerGroups(root, "hop")).toEqual([]);
  });

  it("le eventos e monta o XML de um ponto novo", () => {
    const root = n("eventposdef", {}, [n("event", { name: "VehicleSedan" }, [n("pos", { x: "10", z: "20", a: "30" })])]);
    const e = eventGroups(root);
    expect(e[0].points[0]).toMatchObject({ x: 10, z: 20, owner: "VehicleSedan" });
    expect(posXML(1.234, 5.6, true)).toBe('<pos x="1.23" z="5.60" a="0" />');
    expect(posXML(1, 2, false)).toBe('<pos x="1.00" z="2.00" />');
    expect(toLatLng(100, 900)).toEqual([900, 100]);
  });
});
