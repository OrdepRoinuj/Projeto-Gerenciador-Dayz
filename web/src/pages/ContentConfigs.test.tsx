import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import type { MissionConfigFile, MissionConfigsList } from "../api";
import { ContentConfigs } from "./ContentConfigs";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

const sampleList: MissionConfigsList = {
  draft_rev: 1,
  files: [
    { path: "cfgeffectarea.json", display_name: "cfgEffectArea.json", format: "json", in_draft: false, size_bytes: 20 },
    { path: "db/economy.xml", display_name: "db/economy.xml", format: "xml", in_draft: false, size_bytes: 50 },
  ],
  blocked: [
    { path: "db/types.xml", editor: "loot", editor_label: "Loot (types.xml)", redirect_path: "/content/:slug/loot" },
  ],
};

const sampleFile: MissionConfigFile = {
  path: "cfgeffectarea.json",
  display_name: "cfgEffectArea.json",
  format: "json",
  exists: true,
  in_draft: false,
  draft_rev: 1,
  content: '{\n  "Areas": []\n}\n',
};

function renderAt(initialUrl: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <MemoryRouter initialEntries={[initialUrl]}>
          <Routes>
            <Route path="/content/:slug/configs" element={<ContentConfigs />} />
            <Route path="/content/:slug/loot" element={<div>Tela de Loot</div>} />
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

describe("ContentConfigs (/content/:slug/configs — T-50)", () => {
  it("T-50: bloqueia db/types.xml com aviso claro e redireciona para /content/:slug/loot", async () => {
    const user = userEvent.setup();
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({ kind: "user", id: "u-a", name: "adm", has_totp: false, global_role: "admin", max_role: "admin", instance_roles: {} });
      }
      if (url.includes("/content/configs/file")) {
        return jsonResp(
          {
            error: "content: db/types.xml possui editor estruturado proprio",
            exit_code: 6,
            blocked: true,
            path: "db/types.xml",
            editor: "loot",
            editor_label: "Loot (types.xml)",
            redirect_path: "/content/chernarus_1/loot",
          },
          409,
        );
      }
      if (url.includes("/content/configs")) return jsonResp(sampleList);
      return jsonResp({});
    });

    renderAt("/content/chernarus_1/configs?file=db/types.xml");

    expect(await screen.findByText(/Edição bruta bloqueada para db\/types\.xml/)).toBeTruthy();
    const link = screen.getByRole("link", { name: /Abrir em Loot/ });
    expect(link.getAttribute("href")).toBe("/content/chernarus_1/loot");

    await user.click(link);
    expect(await screen.findByText("Tela de Loot")).toBeTruthy();
  });

  it("abre cfgEffectArea.json, acusa JSON invalido, corrige e salva no rascunho com atalho para Publicar", async () => {
    const user = userEvent.setup();
    let savedPayload: unknown = null;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({ kind: "user", id: "u-a", name: "adm", has_totp: false, global_role: "admin", max_role: "admin", instance_roles: {} });
      }
      if (url.includes("/content/configs/file") && init?.method === "PUT") {
        savedPayload = JSON.parse(String(init.body ?? "{}"));
        return jsonResp({ path: "cfgeffectarea.json", format: "json", draft_rev: 2 });
      }
      if (url.includes("/content/configs/file")) return jsonResp(sampleFile);
      if (url.includes("/content/configs")) return jsonResp(sampleList);
      return jsonResp({});
    });

    renderAt("/content/chernarus_1/configs");

    const editor = (await screen.findByLabelText("Conteúdo de cfgEffectArea.json")) as HTMLTextAreaElement;
    expect(editor.value).toContain('"Areas"');

    // JSON invalido -> mostra alerta e desabilita Salvar
    fireEvent.change(editor, { target: { value: '{"Areas": [}' } });
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect((screen.getByRole("button", { name: "Salvar no rascunho" }) as HTMLButtonElement).disabled).toBe(true);

    // JSON valido -> habilita e salva no rascunho
    const validText = '{\n  "Areas": [{"AreaName": "Rify"}]\n}\n';
    fireEvent.change(editor, { target: { value: validText } });
    const saveBtn = screen.getByRole("button", { name: "Salvar no rascunho" }) as HTMLButtonElement;
    expect(saveBtn.disabled).toBe(false);
    await user.click(saveBtn);

    expect(savedPayload).toEqual({ path: "cfgeffectarea.json", content: validText, draft_rev: 1 });
    const banner = await screen.findByRole("status");
    expect(banner.textContent).toContain("salvo no rascunho");
    expect(screen.getByRole("link", { name: "Publicar / Diff" }).getAttribute("href")).toBe("/content/chernarus_1/publish");
  });

  it("oculta botao de salvar para Viewer e exibe erro 403", async () => {
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({ kind: "user", id: "u-v", name: "leitor", has_totp: false, global_role: "viewer", max_role: "viewer", instance_roles: {} });
      }
      if (url.includes("/content/configs")) return jsonResp({ error: "permissao insuficiente: exige viewer", exit_code: 5 }, 403);
      return jsonResp({});
    });

    renderAt("/content/chernarus_1/configs");
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("403");
    expect(screen.queryByRole("button", { name: "Salvar no rascunho" })).toBeNull();
  });
});
