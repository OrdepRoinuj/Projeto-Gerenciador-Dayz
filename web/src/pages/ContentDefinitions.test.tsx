import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import type { DefinitionsView, DefinitionUsages } from "../api";
import { ContentDefinitions } from "./ContentDefinitions";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

const sampleDefs: DefinitionsView = {
  draft_rev: 2,
  has_limits_file: true,
  has_user_file: true,
  limits_in_draft: false,
  user_in_draft: false,
  categories: ["weapons", "food"],
  usages: ["Military", "Town"],
  values: ["Tier1", "Tier2"],
  tags: ["floor"],
  user_usages: [{ name: "MilOps", members: ["Military", "Town"], line: 5 }],
  user_values: [{ name: "LowTiers", members: ["Tier1"], line: 12 }],
  warnings: [],
};

const sampleUsages: DefinitionUsages = {
  kind: "usage",
  name: "Military",
  total: 2,
  by_file: { "db/types.xml": 1, "custom/mod_types.xml": 1 },
  usages: [
    { file: "db/types.xml", context: "AKM", line: 7, kind: "type" },
    { file: "custom/mod_types.xml", context: "ModRifle", line: 4, kind: "type" },
  ],
};

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <MemoryRouter initialEntries={["/content/chernarus_1/definitions"]}>
          <Routes>
            <Route path="/content/:slug/definitions" element={<ContentDefinitions />} />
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

describe("ContentDefinitions (/content/:slug/definitions)", () => {
  it("renderiza 4 colunas, grupos user, Find usages antes de Rename e confirma rascunho atualizado", async () => {
    const user = userEvent.setup();
    let renamePayload: unknown = null;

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
      if (url.includes("/content/definitions/usages")) return jsonResp(sampleUsages);
      if (url.includes("/content/definitions/rename")) {
        renamePayload = JSON.parse(String(init?.body ?? "{}"));
        return jsonResp({ draft_rev: 3, files: ["cfglimitsdefinition.xml", "db/types.xml", "custom/mod_types.xml"], updated_usages: 2 });
      }
      if (url.includes("/content/definitions/delete")) {
        return jsonResp({ draft_rev: 4, files: ["cfglimitsdefinition.xml", "db/types.xml"], removed_usages: 2 });
      }
      if (url.includes("/content/definitions")) return jsonResp(sampleDefs);
      return jsonResp({});
    });

    renderPage();

    // 4 colunas + secao de grupos user
    expect(await screen.findByText("Categories")).toBeTruthy();
    expect(screen.getByText("Usage")).toBeTruthy();
    expect(screen.getByText("Values")).toBeTruthy();
    expect(screen.getByText("Tags")).toBeTruthy();
    expect(screen.getByText("MilOps")).toBeTruthy();
    expect(screen.getByText("LowTiers")).toBeTruthy();

    // Abre Rename -> exibe Find Usages antes de aplicar
    await user.click(screen.getByRole("button", { name: "Renomear usage Military" }));
    expect(await screen.findByText(/2 referência\(s\)/)).toBeTruthy();
    expect(screen.getByText("AKM")).toBeTruthy();
    expect(screen.getByText("ModRifle")).toBeTruthy();

    const newNameInput = screen.getByLabelText("Novo nome");
    await user.clear(newNameInput);
    await user.type(newNameInput, "MilSpecial");
    await user.click(screen.getByRole("button", { name: "Renomear no rascunho" }));

    expect(renamePayload).toEqual({
      kind: "usage",
      old_name: "Military",
      new_name: "MilSpecial",
      update_usages: true,
      draft_rev: 2,
    });
    const statusBanner = await screen.findByRole("status");
    expect(statusBanner.textContent).toContain("rascunho atualizado");
    expect(screen.getByRole("link", { name: "Publicar / Diff" }).getAttribute("href")).toBe("/content/chernarus_1/publish");

    // Fluxo Delete exibindo usos antes de confirmar
    await user.click(screen.getByRole("button", { name: "Excluir usage Military" }));
    expect(await screen.findByText(/possui 2 referência\(s\) ativa\(s\)/)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Excluir no rascunho" }));
    expect(await screen.findByText(/Excluído Usage "Military"/)).toBeTruthy();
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
      if (url.includes("/content/definitions")) {
        return jsonResp({ error: "permissao insuficiente: exige viewer", exit_code: 5 }, 403);
      }
      return jsonResp({});
    });

    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("403");
    expect(screen.queryByRole("button", { name: /\+ Add/ })).toBeNull();
  });
});
