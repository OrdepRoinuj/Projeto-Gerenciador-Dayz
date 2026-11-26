/// <reference types="vitest/config" />
import { writeFileSync } from "node:fs";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";

// O ordd embarca web/dist com go:embed, que exige a pasta com ao menos um arquivo mesmo sem build.
// O Vite esvazia dist/ a cada build; este plugin recoloca o .gitkeep.
const keepDist = (): Plugin => ({
  name: "ord-keep-dist",
  closeBundle() {
    writeFileSync("dist/.gitkeep", "");
  },
});

// Em desenvolvimento o Vite faz proxy da API para o ordd (ORD_API_BIND padrao).
const ordd = process.env.ORD_DEV_API ?? "http://127.0.0.1:8740";

export default defineConfig({
  plugins: [react(), keepDist()],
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