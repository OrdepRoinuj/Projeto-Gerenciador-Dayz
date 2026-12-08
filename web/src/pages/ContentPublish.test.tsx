import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import type { DraftStatus, Problem } from "../api";
import { ContentPublish } from "./ContentPublish";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

function mockMe(role: "admin" | "viewer") {
  return {
    kind: "user",
    id: `u-${role}`,
    name: role,
    has_totp: false,
    global_role: role,
    max_role: role,
    instance_roles: {},
  };
}

const sampleDraft: DraftStatus = {
  draft_rev: 2,
  status: "editing",
  updated_by: "admin",
  updated_at: 1700000000000,
  files: [{ path: "db/types.xml", base_sha256: "abc", size: 512, updated_by: "admin", updated_at: 1700000000000 }],
};

const sampleInstance = {
  id: "chernarus_1",
  name: "Chernarus 1",
  runtime: { status: "stopped" },
};

function renderPublish() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <DialogsProvider>
          <MemoryRouter initialEntries={["/content/chernarus_1/publish"]}>
            <Routes>
              <Route path="/content/:slug/publish" element={<ContentPublish />} />
              <Route path="/content/:slug/validate" element={<div>Tela do Validador</div>} />
            </Routes>
          </MemoryRouter>
        </DialogsProvider>
      </AuthProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("ContentPublish (/content/:slug/publish)", () => {
  it("libera publicação quando restam apenas erros marcados como Pendente e exibe contagem ignorada", async () => {
    const user = userEvent.setup();
    const deferredOnly: Problem[] = [
      {
        rule: "type_invalid",
        path: "db/types.xml",
        line: 8,
        severity: "error",
        fingerprint: "fp-1",
        deferred: true,
        deferred_by: "admin",
        message: 'BadLife: lifetime invalido "0" (precisa ser > 0)',
      },
    ];
    let published = false;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) return jsonResp(deferredOnly);
      if (url.includes("/content/history")) return jsonResp([]);
      if (url.includes("/content/publish") && init?.method === "POST") {
        published = true;
        return jsonResp({
          batch_id: "01BATCH",
          files: ["db/types.xml"],
          pending: false,
          restarted: false,
          deferred_errors: 1,
        });
      }
      if (url.endsWith("/content")) return jsonResp(sampleDraft);
      if (url.endsWith("/instances/chernarus_1")) return jsonResp(sampleInstance);
      return jsonResp({});
    });

    renderPublish();

    const warnBanner = await screen.findByRole("status");
    expect(warnBanner.textContent).toContain("1 erro(s) marcado(s) como Pendente");

    const pubBtn = screen.getByRole("button", { name: "Publicar" });
    expect((pubBtn as HTMLButtonElement).disabled).toBe(false);
    await user.click(pubBtn);

    const dialog = await screen.findByRole("dialog", { name: "Publicar o rascunho?" });
    expect(dialog.textContent).toContain("1 erro(s) marcado(s) como Pendente serão ignorados");
    await user.click(within(dialog).getByRole("button", { name: "Publicar" }));

    await waitFor(() => expect(published).toBe(true));
    const status = await screen.findByRole("status");
    expect(status.textContent).toContain("01BATCH");
    expect(status.textContent).toContain("1 erro(s) pendente(s) ignorado(s)");
  });

  it("mantém publicação bloqueada quando há erro de sintaxe XML", async () => {
    const syntaxProblems: Problem[] = [
      {
        rule: "syntax",
        path: "db/types.xml",
        line: 3,
        severity: "error",
        fingerprint: "fp-syn",
        message: "XML malformado: unexpected EOF",
      },
    ];

    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) return jsonResp(syntaxProblems);
      if (url.includes("/content/history")) return jsonResp([]);
      if (url.endsWith("/content")) return jsonResp(sampleDraft);
      if (url.endsWith("/instances/chernarus_1")) return jsonResp(sampleInstance);
      return jsonResp({});
    });

    renderPublish();

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("bloqueada por 1 erro(s)");
    expect(alert.textContent).toContain("sintaxe XML/JSON");

    const pubBtn = screen.getByRole("button", { name: "Publicar" });
    expect((pubBtn as HTMLButtonElement).disabled).toBe(true);
  });

  it("respeita RBAC (Viewer) e diferencia 503 preservando o rascunho em erro", async () => {
    const user = userEvent.setup();
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("viewer"));
      if (url.includes("/content/validate")) return jsonResp([]);
      if (url.includes("/content/history")) return jsonResp([]);
      if (url.endsWith("/content")) return jsonResp(sampleDraft);
      if (url.endsWith("/instances/chernarus_1")) return jsonResp(sampleInstance);
      return jsonResp({});
    });

    renderPublish();
    expect(await screen.findByText(/db\/types\.xml/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Publicar" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Descartar" })).toBeNull();
    cleanup();

    // Admin recebendo 503 ao publicar: exibe Serviço indisponível e mantém rascunho visível
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) return jsonResp([]);
      if (url.includes("/content/history")) return jsonResp([]);
      if (url.includes("/content/publish") && init?.method === "POST") {
        return jsonResp({ error: "serviço temporariamente indisponível" }, 503);
      }
      if (url.endsWith("/content")) return jsonResp(sampleDraft);
      if (url.endsWith("/instances/chernarus_1")) return jsonResp(sampleInstance);
      return jsonResp({});
    });

    renderPublish();
    await user.click(await screen.findByRole("button", { name: "Publicar" }));
    const dialog503 = await screen.findByRole("dialog", { name: "Publicar o rascunho?" });
    await user.click(within(dialog503).getByRole("button", { name: "Publicar" }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Serviço indisponível (503)");
    expect(screen.getByText(/db\/types\.xml/)).toBeTruthy();
  });

  it("exibe textos coerentes para rascunho vazio, com alterações pendentes e pós-publicação", async () => {
    const user = userEvent.setup();
    let currentDraft: DraftStatus = {
      draft_rev: 0,
      status: "editing",
      updated_by: null,
      updated_at: 0,
      files: [],
    };

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) return jsonResp([]);
      if (url.includes("/content/history")) return jsonResp([]);
      if (url.includes("/content/publish") && init?.method === "POST") {
        currentDraft = { draft_rev: 0, status: "editing", updated_by: null, updated_at: 0, files: [] };
        return jsonResp({
          batch_id: "01PUBEMPTY",
          files: ["db/types.xml"],
          pending: false,
          restarted: false,
        });
      }
      if (url.endsWith("/content")) return jsonResp(currentDraft);
      if (url.endsWith("/instances/chernarus_1")) return jsonResp(sampleInstance);
      return jsonResp({});
    });

    // 1. Rascunho vazio inicial: não exibe "rev 0 · editando" e cita todo o Editor de Conteúdo
    renderPublish();
    expect(await screen.findByText("chernarus_1 · sem alterações pendentes")).toBeTruthy();
    expect(screen.queryByText(/rev 0 · editando/)).toBeNull();
    expect(screen.getByText(/qualquer tela do Editor de Conteúdo/)).toBeTruthy();
    cleanup();

    // 2. Com alterações pendentes: exibe "rev 2 · editando"; após publicar, indica rascunho esvaziado pós-publicação
    currentDraft = sampleDraft;
    renderPublish();
    expect(await screen.findByText("chernarus_1 · rev 2 · editando")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Publicar" }));
    const dialog = await screen.findByRole("dialog", { name: "Publicar o rascunho?" });
    await user.click(within(dialog).getByRole("button", { name: "Publicar" }));

    expect(await screen.findByText("chernarus_1 · publicação concluída · sem alterações pendentes")).toBeTruthy();
    expect(screen.getByText(/Publicação concluída: o rascunho foi esvaziado/)).toBeTruthy();
  });
});
