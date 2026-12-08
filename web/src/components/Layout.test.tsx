import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AuthProvider } from "../auth";
import { Layout } from "./Layout";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

function renderLayout(
  me: {
    id: string;
    name: string;
    global_role: string;
    max_role: string;
    instance_roles?: Record<string, string>;
  },
  healthHandler: () => Promise<Response>,
  refreshHandler?: (call: number) => Promise<Response>,
) {
  let refreshCalls = 0;
  vi.stubGlobal("WebSocket", class {
    send() {}
    close() {}
  });
  vi.stubGlobal("fetch", (url: string) => {
    if (url.includes("/api/auth/refresh")) {
      refreshCalls += 1;
      return refreshHandler ? refreshHandler(refreshCalls) : jsonResp({ access_token: "tok", expires_in: 900 });
    }
    if (url.includes("/api/auth/me")) {
      return jsonResp({
        kind: "user",
        id: me.id,
        name: me.name,
        has_totp: false,
        global_role: me.global_role,
        max_role: me.max_role,
        instance_roles: me.instance_roles ?? {},
      });
    }
    if (url.includes("/v1/health")) return healthHandler();
    if (url.includes("/v1/instances")) {
      return me.max_role === "none"
        ? jsonResp({ error: "permissao insuficiente: exige viewer", exit_code: 5 }, 403)
        : jsonResp([]);
    }
    if (url.includes("/v1/service/status")) return jsonResp({ subsystems: [] });
    return jsonResp({});
  });

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <MemoryRouter initialEntries={["/ops/overview"]}>
          <Routes>
            <Route element={<Layout />}>
              <Route path="/ops/overview" element={<div>Conteúdo principal</div>} />
              <Route path="/ops/instances" element={<div>Instâncias</div>} />
              <Route path="/content/:slug/*" element={<div>Editor de conteúdo</div>} />
            </Route>
          </Routes>
        </MemoryRouter>
      </AuthProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe("Layout (tratamento de status de /v1/health)", () => {
  it("nao exibe banner de daemon sem resposta quando /v1/health retorna 403 para usuario sem papel", async () => {
    renderLayout(
      { id: "u-norole", name: "sempapel", global_role: "none", max_role: "none" },
      () => jsonResp({ error: "permissao insuficiente: exige viewer", exit_code: 5 }, 403),
    );

    expect(await screen.findByText("ordd · acesso restrito")).toBeTruthy();
    expect(screen.getByText("Acesso restrito")).toBeTruthy();
    expect(screen.queryByText("ToxicLoopZDaemon sem resposta")).toBeNull();
    expect(screen.queryByText("ordd · sem resposta")).toBeNull();
  });

  it("nao exibe banner de daemon sem resposta quando /v1/health retorna 401 (sessao expirada)", async () => {
    renderLayout(
      { id: "u-viewer", name: "leitor", global_role: "viewer", max_role: "viewer" },
      () => jsonResp({ error: "auth: nao autenticado", exit_code: 5 }, 401),
      (call) => (call === 1 ? jsonResp({ access_token: "tok", expires_in: 900 }) : jsonResp({ error: "auth: sessao expirada", exit_code: 5 }, 401)),
    );

    expect(await screen.findByText("ordd · acesso restrito")).toBeTruthy();
    expect(screen.getByText("Sessão expirada")).toBeTruthy();
    expect(screen.queryByText("ToxicLoopZDaemon sem resposta")).toBeNull();
    expect(screen.queryByText("ordd · sem resposta")).toBeNull();
  });

  it("exibe banner de daemon sem resposta quando /v1/health retorna 503", async () => {
    renderLayout(
      { id: "u-viewer", name: "leitor", global_role: "viewer", max_role: "viewer" },
      () => jsonResp({ error: "service unavailable", exit_code: 1 }, 503),
    );

    expect(await screen.findByText("ToxicLoopZDaemon sem resposta")).toBeTruthy();
    expect(screen.getByText("ordd · sem resposta")).toBeTruthy();
    expect(screen.queryByText("Acesso restrito")).toBeNull();
  });

  it("exibe banner de daemon sem resposta quando /v1/health falha por erro de rede", async () => {
    renderLayout(
      { id: "u-viewer", name: "leitor", global_role: "viewer", max_role: "viewer" },
      () => Promise.reject(new TypeError("Failed to fetch")),
    );

    expect(await screen.findByText("ToxicLoopZDaemon sem resposta")).toBeTruthy();
    expect(screen.getByText("ordd · sem resposta")).toBeTruthy();
    expect(screen.queryByText("Acesso restrito")).toBeNull();
  });

  it("exibe banner de daemon sem resposta quando /v1/health sofre timeout (AbortError)", async () => {
    renderLayout(
      { id: "u-viewer", name: "leitor", global_role: "viewer", max_role: "viewer" },
      () => Promise.reject(new DOMException("The operation was aborted", "AbortError")),
    );

    expect(await screen.findByText("ToxicLoopZDaemon sem resposta")).toBeTruthy();
    expect(screen.getByText("ordd · sem resposta")).toBeTruthy();
    expect(screen.queryByText("Acesso restrito")).toBeNull();
  });

  it("exibe versão do sistema abaixo do logo (substituindo Dev) e assinatura Powered by Gemi & Gravi abaixo de Sair", async () => {
    const { container } = renderLayout(
      { id: "u-viewer", name: "leitor", global_role: "viewer", max_role: "viewer" },
      () => jsonResp({ version: "v1.0.0-alpha" }),
    );

    expect(await screen.findByText("ordd · online")).toBeTruthy();

    const brandVersion = container.querySelector(".sidebar .brand-version");
    expect(brandVersion?.textContent).toBe("v1.0.0-alpha");
    expect(screen.queryByText(/^dev$/i)).toBeNull();

    const logoutBtn = screen.getByRole("button", { name: /Sair/i });
    const signature = container.querySelector(".sidebar .side-brand-signature");
    expect(signature?.textContent).toBe("Powered by Gemi & Gravi");
    expect(logoutBtn.compareDocumentPosition(signature!)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });

  it("substitui 'Dev' retornado por /v1/health pela versão de build embutida sem flicker", async () => {
    const { container } = renderLayout(
      { id: "u-viewer", name: "leitor", global_role: "viewer", max_role: "viewer" },
      () => jsonResp({ version: "Dev" }),
    );

    expect(await screen.findByText("ordd · online")).toBeTruthy();

    const brandVersion = container.querySelector(".sidebar .brand-version");
    expect(brandVersion?.textContent).toBe("v1.0.0-alpha");
    expect(screen.queryByText(/^dev$/i)).toBeNull();
  });

  it("abre o drawer mobile e fecha automaticamente ao selecionar rota ou trocar de área", async () => {
    const { container } = renderLayout(
      { id: "u-admin", name: "admin", global_role: "admin", max_role: "admin" },
      () => jsonResp({ version: "v1.0.0-alpha" }),
    );
    const user = userEvent.setup();

    expect(await screen.findByText("ordd · online")).toBeTruthy();

    const sidebar = container.querySelector("#mobile-nav-drawer");
    expect(sidebar?.classList.contains("drawer-open")).toBe(false);

    // Abre o drawer mobile
    const toggleBtn = screen.getByRole("button", { name: "Abrir menu" });
    await user.click(toggleBtn);
    expect(sidebar?.classList.contains("drawer-open")).toBe(true);
    expect(screen.getByRole("button", { name: "Fechar menu" }).getAttribute("aria-expanded")).toBe("true");

    // Seleciona outra rota e confirma fechamento automático
    await user.click(screen.getByRole("link", { name: "Instâncias" }));
    expect(await screen.findByText("Instâncias", { selector: "div" })).toBeTruthy();
    expect(sidebar?.classList.contains("drawer-open")).toBe(false);

    // Abre novamente e troca de área no AreaSwitcher
    await user.click(screen.getByRole("button", { name: "Abrir menu" }));
    expect(sidebar?.classList.contains("drawer-open")).toBe(true);

    await user.click(screen.getByRole("button", { name: /Infra & Operações/i }));
    await user.click(screen.getByRole("menuitemradio", { name: /Editor de Conteúdo/i }));
    expect(sidebar?.classList.contains("drawer-open")).toBe(false);
  });
});
