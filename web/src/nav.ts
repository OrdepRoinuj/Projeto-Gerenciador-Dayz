import type { Me, RoleName } from "./api";
import { atLeast } from "./roles";

export type AreaId = "ops" | "content";

export interface Screen {
  id: string;
  label: string;
  path: string;
  /** Papel minimo (em qualquer escopo) para a tela aparecer no menu. */
  min: RoleName;
  /** Escopo do papel: global ou qualquer instancia. */
  scope: "any" | "global";
  icon: string;
}

export interface Area {
  id: AreaId;
  label: string;
  screens: Screen[];
}

// Spec §12.2. O Editor de Conteudo entra na F3; ate la a area nao aparece.
export const areas: Area[] = [
  {
    id: "ops",
    label: "Infra & Operações",
    screens: [
      { id: "overview", label: "Visão geral", path: "/ops/overview", min: "viewer", scope: "any", icon: "grid" },
      { id: "instances", label: "Instâncias", path: "/ops/instances", min: "viewer", scope: "any", icon: "server" },
      { id: "mods", label: "Mods e Depósito", path: "/ops/mods", min: "viewer", scope: "any", icon: "box" },
      { id: "queue", label: "Fila SteamCMD", path: "/ops/queue", min: "viewer", scope: "any", icon: "download" },
      { id: "backups", label: "Backups e Wipes", path: "/ops/backups", min: "viewer", scope: "any", icon: "archive" },
      { id: "rcon", label: "RCon e Jogadores", path: "/ops/rcon", min: "moderator", scope: "any", icon: "terminal" },
      { id: "audit", label: "Auditoria", path: "/ops/audit", min: "admin", scope: "global", icon: "shield" },
      { id: "settings", label: "Configurações", path: "/ops/settings", min: "owner", scope: "global", icon: "sliders" },
    ],
  },
];

/** Telas de cada area que o usuario pode ver; areas sem tela visivel somem (spec §12.2). */
export function visibleAreas(me: Me | null): Area[] {
  if (!me) return [];
  return areas
    .map((a) => ({
      ...a,
      screens: a.screens.filter((s) => atLeast(s.scope === "global" ? me.global_role : me.max_role, s.min)),
    }))
    .filter((a) => a.screens.length > 0);
}

/** Area e tela da rota atual. */
export function locate(pathname: string): { area: Area; screen?: Screen } {
  for (const a of areas) {
    const screen = a.screens.find((s) => pathname === s.path || pathname.startsWith(s.path + "/"));
    if (screen) return { area: a, screen };
  }
  return { area: areas[0] };
}