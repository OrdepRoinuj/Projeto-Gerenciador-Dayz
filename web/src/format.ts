export const statusLabel: Record<string, string> = {
  stopped: "parada",
  starting: "iniciando",
  running: "rodando",
  stopping: "parando",
  updating: "atualizando",
  crashed: "caiu",
  crash_loop: "crash loop",
  frozen: "travada",
};

export type Tone = "ok" | "warn" | "bad" | "idle";

export function statusTone(s: string): Tone {
  if (s === "running") return "ok";
  if (s === "crashed" || s === "crash_loop" || s === "frozen") return "bad";
  if (s === "stopped") return "idle";
  return "warn";
}

/** Duracao curta: "4h 47m", "12m", "45s". */
export function duration(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (h > 0) return `${h}h ${String(m).padStart(2, "0")}m`;
  if (m > 0) return `${m}m`;
  return `${s}s`;
}

/** Memoria em MB: "812 MB" ou "9,8 GB". */
export function memory(mb: number): string {
  return mb >= 1024 ? `${(mb / 1024).toLocaleString("pt-BR", { maximumFractionDigits: 1 })} GB` : `${mb} MB`;
}

/** Jogadores do ultimo A2S, ou "—" sem leitura recente. */
export function playersText(live: { players: number; max_players: number; at: number } | null, max: number): string {
  return live && live.at > 0 ? `${live.players} / ${live.max_players || max}` : `— / ${max}`;
}

/** Contagem regressiva "01:12:40". */
export function clock(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  const p = (n: number) => String(n).padStart(2, "0");
  return `${p(Math.floor(s / 3600))}:${p(Math.floor((s % 3600) / 60))}:${p(s % 60)}`;
}

export function hhmm(ms: number): string {
  const d = new Date(ms);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

/** Devolve a URL oficial do item no Steam Workshop apenas para mods nao locais com ID numerico. */
export function workshopItemUrl(workshopId: string, source: string): string | null {
  if (source === "local") return null;
  const id = workshopId.trim();
  if (!/^\d+$/.test(id)) return null;
  return `https://steamcommunity.com/sharedfiles/filedetails/?id=${id}`;
}