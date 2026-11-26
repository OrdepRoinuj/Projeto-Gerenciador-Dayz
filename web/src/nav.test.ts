import { describe, expect, it } from "vitest";
import type { Me } from "./api";
import { locate, visibleAreas } from "./nav";
import { roleFor } from "./roles";

const me = (global_role: Me["global_role"], instance_roles: Me["instance_roles"] = {}): Me => {
  const order = ["none", "viewer", "moderator", "admin", "owner"];
  const max = [global_role, ...Object.values(instance_roles)].sort((a, b) => order.indexOf(b) - order.indexOf(a))[0];
  return { kind: "user", id: "u", name: "u", has_totp: false, global_role, max_role: max, instance_roles };
};

const ids = (m: Me) => visibleAreas(m).flatMap((a) => a.screens.map((s) => s.id));

describe("menu por papel (spec §3.5, §12.2)", () => {
  it("owner ve todas as telas de Infra & Operacoes", () => {
    expect(ids(me("owner"))).toEqual(["overview", "instances", "mods", "queue", "backups", "rcon", "audit", "settings"]);
  });
  it("viewer nao ve RCon, Auditoria nem Configuracoes", () => {
    expect(ids(me("viewer"))).toEqual(["overview", "instances", "mods", "queue", "backups"]);
  });
  it("moderador de uma instancia ve RCon, mas nao a auditoria global", () => {
    const v = ids(me("none", { chernarus_1: "moderator" }));
    expect(v).toContain("rcon");
    expect(v).not.toContain("audit");
  });
  it("admin so de instancia nao ve Auditoria (exige papel global)", () => {
    expect(ids(me("viewer", { chernarus_1: "admin" }))).not.toContain("audit");
  });
  it("sem papel nenhum, nenhuma area aparece", () => {
    expect(visibleAreas(me("none"))).toEqual([]);
  });
  it("papel efetivo e o maior entre global e instancia", () => {
    const m = me("viewer", { chernarus_1: "admin" });
    expect(roleFor(m, "chernarus_1")).toBe("admin");
    expect(roleFor(m, "deerisle_1")).toBe("viewer");
  });
  it("locate acha a tela por prefixo de rota", () => {
    expect(locate("/ops/instances/chernarus_1").screen?.id).toBe("instances");
    expect(locate("/qualquer").area.id).toBe("ops");
  });
});