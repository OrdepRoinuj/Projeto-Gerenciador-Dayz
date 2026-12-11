import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

const webRoot = resolve(__dirname, "..");

interface ManifestIcon {
  src: string;
  sizes: string;
  type: string;
  purpose?: string;
}

interface WebManifest {
  name: string;
  short_name: string;
  start_url: string;
  scope: string;
  display: string;
  background_color: string;
  theme_color: string;
  orientation: string;
  icons: ManifestIcon[];
}

describe("PWA instalabilidade e seguranca", () => {
  it("configura manifest.webmanifest com metadados e icones validos", () => {
    const manifestPath = resolve(webRoot, "public/manifest.webmanifest");
    const manifest = JSON.parse(readFileSync(manifestPath, "utf8")) as WebManifest;

    expect(manifest.name).toBe("ToxicLoopZ");
    expect(manifest.short_name).toBe("ToxicLoopZ");
    expect(manifest.start_url).toBe("/");
    expect(manifest.scope).toBe("/");
    expect(manifest.display).toBe("standalone");
    expect(manifest.background_color).toBe("#0d0b0c");
    expect(manifest.theme_color).toBe("#0d0b0c");
    expect(manifest.orientation).toBe("any");

    const bySrc = new Map(manifest.icons.map((i) => [i.src, i]));
    expect(bySrc.get("/icons/icon-192.png?v=3")).toMatchObject({ sizes: "192x192", type: "image/png" });
    expect(bySrc.get("/icons/icon-512.png?v=3")).toMatchObject({ sizes: "512x512", type: "image/png" });
    expect(bySrc.get("/icons/icon-maskable-512.png?v=3")).toMatchObject({
      sizes: "512x512",
      type: "image/png",
      purpose: "maskable",
    });

    for (const icon of manifest.icons) {
      const cleanPath = icon.src.split("?")[0].replace(/^\//, "");
      const diskPath = resolve(webRoot, "public", cleanPath);
      expect(existsSync(diskPath), `icone ausente: ${icon.src}`).toBe(true);
    }
    expect(existsSync(resolve(webRoot, "public/icons/apple-touch-icon-180.png"))).toBe(true);
  });

  it("inclui meta tags PWA e crossorigin=use-credentials no manifest em index.html", () => {
    const html = readFileSync(resolve(webRoot, "index.html"), "utf8");

    expect(html).toContain('content="width=device-width, initial-scale=1.0, viewport-fit=cover"');
    expect(html).toContain('<meta name="theme-color" content="#0d0b0c" />');
    expect(html).toContain('<meta name="apple-mobile-web-app-capable" content="yes" />');
    expect(html).toContain('<meta name="apple-mobile-web-app-status-bar-style" content="black-translucent" />');
    expect(html).toContain('<link rel="manifest" href="/manifest.webmanifest?v=3" crossorigin="use-credentials" />');
    expect(html).toContain('<link rel="apple-touch-icon" sizes="180x180" href="/icons/apple-touch-icon-180.png?v=3" />');
    expect(html).toContain('<link rel="icon" type="image/png" sizes="32x32" href="/icons/favicon-32.png?v=3" />');
    expect(html).toContain('<link rel="icon" type="image/png" sizes="192x192" href="/icons/icon-192.png?v=3" />');
  });
});
