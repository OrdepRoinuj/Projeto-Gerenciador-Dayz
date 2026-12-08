export const DEFAULT_APP_VERSION = "v1.0.0-alpha";
export const BRAND_SIGNATURE = "Powered by Gemi & Gravi";

/** Formata versao (ex.: "0.1.0" -> "v0.1.0"); retorna null se vazia. */
export function formatVersion(version?: string | null): string | null {
  const trimmed = version?.trim();
  if (!trimmed) return null;
  return /^\d/.test(trimmed) ? `v${trimmed}` : trimmed;
}

/** Versao de build embutida no bundle (VITE_APP_VERSION ou fallback limpo). */
export function getBuildVersion(): string {
  const raw: unknown = import.meta.env?.VITE_APP_VERSION;
  const formatted = typeof raw === "string" ? formatVersion(raw) : null;
  if (!formatted || formatted.toLowerCase() === "dev") {
    return DEFAULT_APP_VERSION;
  }
  return formatted;
}

/** Resolve a versao exibida na UI: prioriza /v1/health e cai para a versao de build embutida (nunca "dev"). */
export function resolveDisplayVersion(version?: string | null): string {
  const formatted = formatVersion(version);
  if (!formatted || formatted.toLowerCase() === "dev") {
    return getBuildVersion();
  }
  return formatted;
}
