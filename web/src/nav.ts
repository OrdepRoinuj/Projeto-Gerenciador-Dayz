import type { Me, RoleName } from "./api";
import { atLeast } from "./roles";

export type AreaId = "ops" | "content";

export interface Screen {
  id: string;
  label: string;
  /** Rota; ":slug" e trocado pela instancia selecionada (area Editor). */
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
  /** A area trabalha sobre uma instancia escolhida (seletor no menu). */
  perInstance?: boolean;
  screens: Screen[];
}

// Spec §12.2.
export const areas: Area[] = [
  {
    id: "ops",
    label: "Infra & Operações",
    screens: [
      { id: "overview", label: "Visão geral", path: "/ops/overview", min: "viewer", scope: "any", icon: "grid" },
      { id: "instances", label: "Instâncias", path: "/ops/instances", min: "viewer", scope: "any", icon: "server" },
      { id: "services", label: "Serviços", path: "/ops/services", min: "admin", scope: "global", icon: "sliders" },
      { id: "mods", label: "Mods e Depósito", path: "/ops/mods", min: "viewer", scope: "any", icon: "box" },
      { id: "queue", label: "Fila SteamCMD", path: "/ops/queue", min: "viewer", scope: "any", icon: "download" },
      { id: "backups", label: "Backups e Wipes", path: "/ops/backups", min: "viewer", scope: "any", icon: "archive" },
      { id: "rcon", label: "RCon e Jogadores", path: "/ops/rcon", min: "moderator", scope: "any", icon: "terminal" },
      { id: "audit", label: "Auditoria", path: "/ops/audit", min: "admin", scope: "global", icon: "shield" },
      { id: "settings", label: "Configurações", path: "/ops/settings", min: "owner", scope: "global", icon: "sliders" },
    ],
  },
  {
    id: "content",
    label: "Editor de Conteúdo",
    perInstance: true,
    screens: [
      { id: "types", label: "Loot (types.xml)", path: "/content/:slug/types", min: "viewer", scope: "any", icon: "box" },
      { id: "health", label: "Saúde da economia", path: "/content/:slug/health", min: "viewer", scope: "any", icon: "activity" },
      { id: "definitions", label: "Definições", path: "/content/:slug/definitions", min: "viewer", scope: "any", icon: "sliders" },
      { id: "economy-core", label: "Economy Core", path: "/content/:slug/economy-core", min: "viewer", scope: "any", icon: "archive" },
      { id: "events", label: "Eventos", path: "/content/:slug/events", min: "viewer", scope: "any", icon: "grid" },
      { id: "attachments", label: "Anexos e cargas", path: "/content/:slug/attachments", min: "viewer", scope: "any", icon: "archive" },
      { id: "presets", label: "Presets", path: "/content/:slug/presets", min: "viewer", scope: "any", icon: "box" },
      { id: "globals", label: "Globais", path: "/content/:slug/globals", min: "viewer", scope: "any", icon: "sliders" },
      { id: "weather", label: "Clima", path: "/content/:slug/weather", min: "viewer", scope: "any", icon: "server" },
      { id: "gameplay", label: "Gameplay", path: "/content/:slug/gameplay", min: "viewer", scope: "any", icon: "sliders" },
      { id: "loadout", label: "Loadout de spawn", path: "/content/:slug/loadout", min: "viewer", scope: "any", icon: "box" },
      { id: "configs", label: "Configs da missão", path: "/content/:slug/configs", min: "viewer", scope: "any", icon: "sliders" },
      { id: "map", label: "Spawns no mapa", path: "/content/:slug/map", min: "viewer", scope: "any", icon: "grid" },
      { id: "territories", label: "Territórios", path: "/content/:slug/territories", min: "viewer", scope: "any", icon: "grid" },
      { id: "validate", label: "Validador", path: "/content/:slug/validate", min: "viewer", scope: "any", icon: "shield" },
      { id: "publish", label: "Rascunho e publicação", path: "/content/:slug/publish", min: "viewer", scope: "any", icon: "archive" },
    ],
  },
];

/** Rota da tela para a instancia. */
export function screenPath(s: Screen, slug: string): string {
  return s.path.replace(":slug", encodeURIComponent(slug || "_"));
}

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

function matches(template: string, pathname: string): boolean {
  const re = new RegExp("^" + template.replace(":slug", "[^/]+") + "(/.*)?$");
  return re.test(pathname);
}

/** Area e tela da rota atual (e a instancia, nas rotas /content/:slug/...). */
export function locate(pathname: string): { area: Area; screen?: Screen; slug?: string } {
  for (const a of areas) {
    const screen = a.screens.find((s) => matches(s.path, pathname));
    if (screen) {
      const m = pathname.match(/^\/content\/([^/]+)/);
      return { area: a, screen, slug: m ? decodeURIComponent(m[1]) : undefined };
    }
  }
  return { area: areas[0] };
}