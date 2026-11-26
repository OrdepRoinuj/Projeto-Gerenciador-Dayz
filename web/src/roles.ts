import type { Me, RoleName } from "./api";

const order: Record<RoleName, number> = { none: 0, viewer: 1, moderator: 2, admin: 3, owner: 4 };

export function atLeast(role: RoleName | undefined, min: RoleName): boolean {
  return order[role ?? "none"] >= order[min];
}

/** Papel do usuario numa instancia: o maior entre o global e o da instancia (spec §3.5). */
export function roleFor(me: Me | null, instance?: string): RoleName {
  if (!me) return "none";
  const inst = instance ? me.instance_roles[instance] : undefined;
  return inst && order[inst] > order[me.global_role] ? inst : me.global_role;
}