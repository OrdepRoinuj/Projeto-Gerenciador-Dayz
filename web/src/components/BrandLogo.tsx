import { memo } from "react";
import logo from "../assets/logo-ordmodding-256.png";
import { formatVersion } from "../version";

export interface BrandLogoProps {
  /** Versao do daemon/painel exibida abaixo da marca (ex.: "0.1.0" -> "v0.1.0"). */
  version?: string | null;
  /** Variante compacta horizontal para barra mobile ou cards de reconexao. */
  compact?: boolean;
}

/**
 * Identidade visual ToxicLoopZ — ORD Modding:
 * 1. Emblema oficial ORD Modding (PNG transparente)
 * 2. ToxicLoopZ (preservando maiusculas/minusculas exatas em Chakra Petch)
 * 3. by OrdepRoinuj
 * 4. Badge de versao em JetBrains Mono (omitido quando nao houver versao)
 */
export const BrandLogo = memo(function BrandLogo({ version, compact = false }: BrandLogoProps) {
  const size = compact ? 44 : 112;
  const ver = formatVersion(version);
  return (
    <div className={compact ? "brand brand-compact" : "brand"}>
      <img src={logo} alt="ToxicLoopZ — ORD Modding" width={size} height={size} />
      <div className="brand-lines">
        <div className="brand-name">
          ToxicLoop<span>Z</span>
        </div>
        <div className="brand-author">by OrdepRoinuj</div>
        {ver && <span className="brand-version mono">{ver}</span>}
      </div>
    </div>
  );
});
