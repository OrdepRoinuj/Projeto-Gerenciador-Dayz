import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import type { EconomyCoreView, TypesView } from "../api";
import { ContentEconomyCore } from "./ContentEconomyCore";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

const sampleCore: EconomyCoreView = {
  draft_rev: 1,
  exists: true,
  in_draft: false,
  rootclasses: [
    { name: "DefaultWeapon", line: 4 },
    { name: "HouseNoDestruct", reportMemoryLOD: "no", line: 5 },
  ],
  ce_folders: [
    {
      folder: "custom",
      line: 10,
      files: [{ name: "mod_types.xml", type: "types", path: "custom/mod_types.xml", exists: true, in_draft: false, item_count: 12, line: 11 }],
    },
  ],
  chain: {
    total_types: 14,
    types_files: [
      { path: "db/types.xml", type: "types", source: "base", exists: true },
      { path: "custom/mod_types.xml", type: "types", source: "ce", folder: "custom", exists: true },
    ],
    duplicate_count: 0,
    override_count: 0,
    duplicates: [],
    overrides: [],
  },
  warnings: [],
};

const sampleTypes: TypesView = {
  draft_rev: 1,
  files: [
    { path: "db/types.xml", in_draft: false, count: 2 },
    { path: "custom/mod_types.xml", in_draft: false, count: 1 },
  ],
  types: [
    { file: "db/types.xml", name: "AKM", line: 3, numbers: { nominal: 10 }, flags: {}, category: "weapons", usage: [], value: [], tag: [] },
    { file: "db/types.xml", name: "M4A1", line: 10, numbers: { nominal: 4 }, flags: {}, category: "weapons", usage: [], value: [], tag: [] },
  ],
};

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <MemoryRouter initialEntries={["/content/chernarus_1/economy-core"]}>
          <Routes>
            <Route path="/content/:slug/economy-core" element={<ContentEconomyCore />} />
          </Routes>
        </MemoryRouter>
      </AuthProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("ContentEconomyCore (/content/:slug/economy-core)", () => {
  it("renderiza secoes <ce>, aviso didatico de rootclasses e executa Type Splitter com link para Publicar", async () => {
    const user = userEvent.setup();
    let splitPayload: unknown = null;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-admin",
          name: "adm",
          has_totp: false,
          global_role: "admin",
          max_role: "admin",
          instance_roles: {},
        });
      }
      if (url.includes("/content/economy-core/split")) {
        splitPayload = JSON.parse(String(init?.body ?? "{}"));
        return jsonResp({
          draft_rev: 2,
          files: ["cfgeconomycore.xml", "custom/weapons_types.xml", "db/types.xml"],
          target_path: "custom/weapons_types.xml",
          mode: "move",
          count: 2,
        });
      }
      if (url.includes("/content/economy-core")) return jsonResp(sampleCore);
      if (url.includes("/content/types")) return jsonResp(sampleTypes);
      return jsonResp({});
    });

    renderPage();

    // Secoes principais + aviso didatico contra listar itens comuns em <classes>
    expect(await screen.findByText("Economy Core & Type Splitter")).toBeTruthy();
    expect(await screen.findByText(/não liste itens comuns de loot aqui/i)).toBeTruthy();
    expect(screen.getByRole("cell", { name: "DefaultWeapon" })).toBeTruthy();
    expect(screen.getByRole("cell", { name: "mod_types.xml" })).toBeTruthy();

    // Seleciona itens no Type Splitter e executa
    await user.click(await screen.findByLabelText(/AKM/));
    await user.click(screen.getByLabelText(/M4A1/));
    await user.type(screen.getByLabelText("Arquivo destino"), "weapons_types.xml");
    await user.click(screen.getByRole("button", { name: /Mover 2 item\(ns\) no rascunho/ }));

    expect(splitPayload).toEqual({
      source_file: "db/types.xml",
      classnames: ["AKM", "M4A1"],
      target_folder: "custom",
      target_file: "weapons_types.xml",
      mode: "move",
      draft_rev: 1,
    });

    const status = await screen.findByRole("status");
    expect(status.textContent).toContain("custom/weapons_types.xml");
    expect(screen.getByRole("link", { name: "Publicar / Diff" }).getAttribute("href")).toBe("/content/chernarus_1/publish");
  });

  it("oculta botoes de mutacao para Viewer e exibe erro 403", async () => {
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-v",
          name: "leitor",
          has_totp: false,
          global_role: "viewer",
          max_role: "viewer",
          instance_roles: {},
        });
      }
      if (url.includes("/content/economy-core")) return jsonResp({ error: "permissao insuficiente: exige viewer", exit_code: 5 }, 403);
      if (url.includes("/content/types")) return jsonResp(sampleTypes);
      return jsonResp({});
    });

    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("403");
    expect(screen.queryByRole("button", { name: /Registrar arquivo CE/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Mover .* no rascunho/ })).toBeNull();
  });
});
