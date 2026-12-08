/// <reference types="vitest/config" />
import { createHash } from "node:crypto";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";

const STATIC_ASSET_EXT_RE = /\.(?:js|css|html|svg|png|woff2)$/i;

function collectStaticAssets(rootDir: string, dir = rootDir): string[] {
  const urls: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      urls.push(...collectStaticAssets(rootDir, full));
      continue;
    }
    const rel = relative(rootDir, full).replace(/\\/g, "/");
    if (rel === "sw.js" || !STATIC_ASSET_EXT_RE.test(rel)) continue;
    urls.push(`/${rel}`);
  }
  return urls.sort();
}

function buildServiceWorkerSource(cacheName: string, precacheUrls: string[]): string {
  return `// ToxicLoopZ PWA Service Worker (gerado automaticamente no build de web/dist)
// Seguranca ADR-05 + CR-004 + ADR-08:
// - Faz cache EXCLUSIVAMENTE de assets estaticos do SPA (js, css, html, svg, png, woff2).
// - Regras NetworkOnly explicitas e navigateFallbackDenylist para /v1/, /api/ (incl. WS e SSE /api/events) e /cdn-cgi/.
// - Nunca armazena respostas de API, tokens ou cookies no Cache Storage.

const CACHE_NAME = ${JSON.stringify(cacheName)};
const PRECACHE_URLS = ${JSON.stringify(precacheUrls, null, 2)};
const PRECACHE_SET = new Set(PRECACHE_URLS);
const STATIC_ASSET_EXT_RE = /\\.(?:js|css|html|svg|png|woff2)$/i;
const NETWORK_ONLY_DENYLIST = [/^\\/api(?:\\/|$)/, /^\\/v1(?:\\/|$)/, /^\\/cdn-cgi(?:\\/|$)/];
const NAVIGATE_FALLBACK_DENYLIST = [/^\\/api(?:\\/|$)/, /^\\/v1(?:\\/|$)/, /^\\/cdn-cgi(?:\\/|$)/];

function isNetworkOnlyRequest(request, url) {
  if (request.method !== "GET") return true;
  if (url.origin !== self.location.origin) return true;
  if (NETWORK_ONLY_DENYLIST.some((re) => re.test(url.pathname))) return true;
  const upgrade = request.headers.get("upgrade");
  if (upgrade && upgrade.toLowerCase() === "websocket") return true;
  const accept = request.headers.get("accept");
  if (accept && accept.includes("text/event-stream")) return true;
  if (request.headers.has("authorization")) return true;
  return false;
}

function isCacheableStaticResponse(response, pathname) {
  if (!response || !response.ok || response.type !== "basic" || response.redirected) return false;
  const cc = response.headers.get("cache-control");
  if (cc && cc.toLowerCase().includes("no-store")) return false;
  const ct = (response.headers.get("content-type") || "").toLowerCase();
  if (!pathname.endsWith(".html") && ct.includes("text/html")) return false;
  return true;
}

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches
      .open(CACHE_NAME)
      .then(async (cache) => {
        for (const url of PRECACHE_URLS) {
          try {
            const resp = await fetch(new Request(url, { credentials: "same-origin", cache: "reload" }));
            if (isCacheableStaticResponse(resp, url)) {
              await cache.put(url, resp);
            }
          } catch {
            // Falha pontual de precache nao impede instalacao do SW.
          }
        }
      })
      .then(() => self.skipWaiting()),
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE_NAME).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  );
});

self.addEventListener("fetch", (event) => {
  const { request } = event;
  const url = new URL(request.url);

  // NetworkOnly estrito: nao intercepta /api/, /v1/, /cdn-cgi/, WS, SSE, non-GET ou cross-origin.
  if (isNetworkOnlyRequest(request, url)) return;

  // Navegacao SPA: Network-First (preserva Cloudflare Access e status HTTP reais), fallback /index.html apenas offline.
  if (request.mode === "navigate") {
    if (NAVIGATE_FALLBACK_DENYLIST.some((re) => re.test(url.pathname))) return;
    event.respondWith(
      fetch(request).catch(async () => {
        const cached = await caches.match("/index.html", { cacheName: CACHE_NAME });
        return cached || Response.error();
      }),
    );
    return;
  }

  // Assets estaticos permitidos (js, css, html, svg, png, woff2): Cache-First do precache versionado.
  if (url.pathname === "/sw.js" || !STATIC_ASSET_EXT_RE.test(url.pathname)) return;
  event.respondWith(
    caches.open(CACHE_NAME).then(async (cache) => {
      const cached = await cache.match(url.pathname);
      if (cached) return cached;
      const resp = await fetch(request);
      if (PRECACHE_SET.has(url.pathname) && isCacheableStaticResponse(resp, url.pathname)) {
        await cache.put(url.pathname, resp.clone());
      }
      return resp;
    }),
  );
});
`;
}

// O ordd embarca web/dist com go:embed, que exige a pasta com ao menos um arquivo mesmo sem build.
// O Vite esvazia dist/ a cada build; este plugin recoloca o .gitkeep e gera o Service Worker PWA seguro.
const keepDistAndPwaSw = (): Plugin => ({
  name: "ord-keep-dist-and-pwa-sw",
  apply: "build",
  closeBundle() {
    const distDir = "dist";
    const assets = collectStaticAssets(distDir);
    const hash = createHash("sha256");
    for (const url of assets) {
      hash.update(url);
      hash.update("\0");
      hash.update(readFileSync(join(distDir, url.slice(1))));
      hash.update("\0");
    }
    const cacheName = `toxicloopz-static-${hash.digest("hex").slice(0, 12)}`;
    writeFileSync(join(distDir, "sw.js"), buildServiceWorkerSource(cacheName, assets), "utf8");
    writeFileSync(join(distDir, ".gitkeep"), "");
  },
});

// Em desenvolvimento o Vite faz proxy da API para o ordd (ORD_API_BIND padrao).
const ordd = process.env.ORD_DEV_API ?? "http://127.0.0.1:8740";

export default defineConfig({
  plugins: [react(), keepDistAndPwaSw()],
  server: {
    port: 5173,
    proxy: { "/api": ordd, "/v1": ordd },
  },
  build: { outDir: "dist", emptyOutDir: true, sourcemap: false },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["src/test-setup.ts"],
  },
});
