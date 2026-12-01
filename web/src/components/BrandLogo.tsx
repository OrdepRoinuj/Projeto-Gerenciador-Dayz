import { memo } from "react";
import logo from "../assets/logo-die.jpg";

export interface BrandLogoProps {
  /** Versao do daemon/painel exibida na 4a linha (ex.: "0.1.0" -> "v0.1.0"). */
  version?: string | null;
  /** Variante compacta horizontal para barra mobile ou cards de reconexao. */
  compact?: boolean;
}

function formatVersion(version?: string | null): string | null {
  const trimmed = version?.trim();
  if (!trimmed) return null;
  return /^\d/.test(trimmed) ? `v${trimmed}` : trimmed;
}

/**
 * Identidade visual oficial em 4 linhas (CR-001 Rev. 2 / ToxicLoopZ-SPEC §12.1):
 * 1. ToxicLoopZ (preservando maiusculas/minusculas exatas em Chakra Petch)
 * 2. DIE · Divisão ADM
 * 3. by OrdepRoinuj
 * 4. Badge de versao em JetBrains Mono (omitido quando nao houver versao)
 */
export const BrandLogo = memo(function BrandLogo({ version, compact = false }: BrandLogoProps) {
  const size = compact ? 44 : 112;
  const ver = formatVersion(version);
  return (
    <div className={compact ? "brand brand-compact" : "brand"}>
      <img src={logo} alt="Logo ToxicLoopZ DIE" width={size} height={size} />
      <div className="brand-lines">
        <div className="brand-name">
          ToxicLoop<span>Z</span>
        </div>
        <div className="brand-sub">DIE · Divisão ADM</div>
        <div className="brand-author">by OrdepRoinuj</div>
        {ver && <span className="brand-version mono">{ver}</span>}
      </div>
    </div>
  );
});
