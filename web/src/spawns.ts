import { attr, byIndex, byKey, kid, kids, num, sameNameIndex, type Step, type TreeNode } from "./xml";

export interface SpawnPoint {
  x: number;
  z: number;
  /** Caminho ate o <pos> (para remover). */
  path: Step[];
  /** Grupo de jogadores ou nome do evento. */
  owner: string;
}

export interface SpawnGroup {
  label: string;
  /** Caminho ate o elemento que recebe novos <pos>. */
  path: Step[];
  points: SpawnPoint[];
}

const posOf = (parent: TreeNode, base: Step[], owner: string): SpawnPoint[] =>
  kids(parent, "pos").flatMap((p, i) => {
    const x = num(attr(p, "x"));
    const z = num(attr(p, "z"));
    return Number.isFinite(x) && Number.isFinite(z) ? [{ x, z, path: [...base, byIndex("pos", i)], owner }] : [];
  });

/** Grupos de spawn de jogador de uma secao (fresh, hop, travel) do cfgplayerspawnpoints.xml. */
export function playerGroups(root: TreeNode | null | undefined, section: string): SpawnGroup[] {
  const bubbles = kid(kid(root ?? undefined, section), "generator_posbubbles");
  if (!bubbles) return [];
  return kids(bubbles, "group").map((g) => {
    const name = attr(g, "name");
    const label = name ?? `grupo ${sameNameIndex(bubbles, g) + 1}`;
    const path = [{ name: section }, { name: "generator_posbubbles" }, name ? byKey("group", name) : byIndex("group", sameNameIndex(bubbles, g))];
    return { label, path, points: posOf(g, path, label) };
  });
}

/** Eventos com posicoes do cfgeventspawns.xml. */
export function eventGroups(root: TreeNode | null | undefined): SpawnGroup[] {
  return kids(root ?? undefined, "event").flatMap((e) => {
    const name = attr(e, "name");
    if (!name) return [];
    const path = [byKey("event", name)];
    return [{ label: name, path, points: posOf(e, path, name) }];
  });
}

/** XML de um novo ponto (eventos levam o angulo a="0"). */
export function posXML(x: number, z: number, withAngle: boolean): string {
  return `<pos x="${x.toFixed(2)}" z="${z.toFixed(2)}"${withAngle ? ' a="0"' : ""} />`;
}

/** DayZ (x, z) -> Leaflet CRS.Simple [lat, lng] = [z, x]; o norte (z maior) fica em cima. */
export const toLatLng = (x: number, z: number): [number, number] => [z, x];
