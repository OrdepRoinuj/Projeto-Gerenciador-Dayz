import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AuthProvider } from "./auth";
import { App } from "./App";
import { DialogsProvider } from "./components/Dialogs";
import { api, getAccessToken, setAccessToken, setUnauthenticatedHandler } from "./api";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

const ownerMe = {
  kind: "user" as const,
  id: "u-owner",
  name: "dono",
  has_totp: true,
  global_role: "owner" as const,
  max_role: "owner" as const,
  instance_roles: {},
};

function renderApp(initialEntries: string[] = ["/ops/overview"], qc?: QueryClient) {
  const client = qc ?? new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={initialEntries}>
        <AuthProvider>
          <DialogsProvider>
            <App />
          </DialogsProvider>
        </AuthProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return { ...view, qc: client };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  delete (window.navigator as Navigator & { standalone?: boolean }).standalone;
  Reflect.deleteProperty(window, "matchMedia");
  setUnauthenticatedHandler(null);
  setAccessToken(null);
  localStorage.clear();
  sessionStorage.clear();
});

describe("CR-004 — Sessão não persistente, Login e Logout", () => {
  it("ao reabrir o app sem sessão válida no servidor ignora localStorage e exibe Login", async () => {
    // Simula chaves arbitrárias em storage local: nenhuma deve restaurar sessão automaticamente.
    localStorage.setItem("access_token", "token-forjado-em-localStorage");
    sessionStorage.setItem("access_token", "token-forjado-em-sessionStorage");

    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    const fetchMock = vi.fn((url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ error: "auth: sem sessao", exit_code: 5 }, 401);
      return jsonResp({ error: "auth: nao autenticado", exit_code: 5 }, 401);
    });
    vi.stubGlobal("fetch", fetchMock);

    renderApp(["/ops/instances"]);

    expect(await screen.findByRole("button", { name: "Entrar" })).toBeTruthy();
    expect(screen.getByLabelText("Usuário")).toBeTruthy();
    expect(screen.getByLabelText("Senha")).toBeTruthy();
    expect(getAccessToken()).toBeNull();
    expect(screen.queryByText("ToxicLoopZDaemon sem resposta")).toBeNull();
    expect(fetchMock).toHaveBeenCalledWith("/api/auth/refresh", expect.objectContaining({ method: "POST", credentials: "same-origin" }));
  });

  it("faz login mantendo token só em memória e preserva o link direto após autenticar", async () => {
    const user = userEvent.setup();
    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ error: "auth: sem sessao", exit_code: 5 }, 401);
      if (url.includes("/api/auth/login")) {
        return jsonResp({ access_token: "tok-login-mem", expires_at: "2026-12-02T21:00:00Z", user_id: "u-owner", username: "dono" });
      }
      if (url.includes("/api/auth/me")) return jsonResp(ownerMe);
      if (url.includes("/v1/health")) return jsonResp({ version: "0.9.0" });
      if (url.includes("/v1/instances")) return jsonResp([]);
      if (url.includes("/v1/service/status")) return jsonResp({ subsystems: [] });
      return jsonResp([]);
    }));

    renderApp(["/ops/instances"]);

    await user.type(await screen.findByLabelText("Usuário"), "dono");
    await user.type(screen.getByLabelText("Senha"), "senha-muito-secreta");
    await user.click(screen.getByRole("button", { name: "Entrar" }));

    expect(await screen.findByRole("heading", { name: "Instâncias" })).toBeTruthy();
    expect(getAccessToken()).toBe("tok-login-mem");
    expect(localStorage.getItem("access_token")).toBeNull();
    expect(sessionStorage.getItem("access_token")).toBeNull();
  });

  it("redireciona para Login com aviso de sessão expirada quando a API retorna 401 sem refresh válido", async () => {
    let sessionAlive = true;
    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      if (url.includes("/api/auth/refresh")) {
        return sessionAlive
          ? jsonResp({ access_token: "tok-ativo", expires_at: "2026-12-02T21:00:00Z" })
          : jsonResp({ error: "auth: sessao revogada no boot", exit_code: 5 }, 401);
      }
      if (url.includes("/api/auth/me")) return jsonResp(ownerMe);
      if (url.includes("/v1/health")) {
        return sessionAlive
          ? jsonResp({ version: "0.9.0" })
          : jsonResp({ error: "auth: nao autenticado", exit_code: 5 }, 401);
      }
      if (url.includes("/v1/instances")) return jsonResp([]);
      if (url.includes("/v1/service/status")) return jsonResp({ subsystems: [] });
      if (url.includes("/v1/jobs")) return jsonResp([]);
      if (url.includes("/v1/audit")) return jsonResp([]);
      return jsonResp({});
    }));

    const { qc } = renderApp(["/ops/overview"]);
    expect(await screen.findByText("ordd · online")).toBeTruthy();

    // Simula reinício do daemon: refresh tokens revogados e JWT inválido -> 401.
    sessionAlive = false;
    await act(async () => {
      await api("/v1/health").catch(() => undefined);
    });

    expect(await screen.findByRole("button", { name: "Entrar" })).toBeTruthy();
    expect(screen.getByText(/Sessão encerrada ou expirada/)).toBeTruthy();
    expect(screen.queryByText("ToxicLoopZDaemon sem resposta")).toBeNull();
    expect(getAccessToken()).toBeNull();
    expect(qc.getQueryCache().getAll()).toHaveLength(0);
  });

  it("no logout limpa estado em memória, chama /api/auth/logout e exige novo login ao reabrir", async () => {
    const user = userEvent.setup();
    let serverHasSession = true;
    const logoutCalls: string[] = [];

    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    vi.stubGlobal("fetch", vi.fn((url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/logout")) {
        serverHasSession = false;
        logoutCalls.push(`${init?.method ?? "GET"} ${url}`);
        return Promise.resolve(new Response(null, { status: 204 }));
      }
      if (url.includes("/api/auth/refresh")) {
        return serverHasSession
          ? jsonResp({ access_token: "tok-sessao", expires_at: "2026-12-02T21:00:00Z" })
          : jsonResp({ error: "auth: sem sessao", exit_code: 5 }, 401);
      }
      if (url.includes("/api/auth/me")) return jsonResp(ownerMe);
      if (url.includes("/v1/health")) return jsonResp({ version: "0.9.0" });
      if (url.includes("/v1/instances")) return jsonResp([]);
      if (url.includes("/v1/service/status")) return jsonResp({ subsystems: [] });
      if (url.includes("/v1/jobs")) return jsonResp([]);
      if (url.includes("/v1/audit")) return jsonResp([]);
      return jsonResp({});
    }));

    const { unmount, qc } = renderApp(["/ops/overview"]);
    expect(await screen.findByText("ordd · online")).toBeTruthy();
    expect(getAccessToken()).toBe("tok-sessao");

    await user.click(screen.getByRole("button", { name: /Sair/i }));

    expect(await screen.findByRole("button", { name: "Entrar" })).toBeTruthy();
    await waitFor(() => expect(logoutCalls).toEqual(["POST /api/auth/logout"]));
    expect(getAccessToken()).toBeNull();
    expect(qc.getQueryCache().getAll()).toHaveLength(0);
    expect(localStorage.getItem("access_token")).toBeNull();

    // Simula reabrir o navegador após logout/fechamento.
    unmount();
    renderApp(["/ops/overview"]);
    expect(await screen.findByRole("button", { name: "Entrar" })).toBeTruthy();
    expect(getAccessToken()).toBeNull();
  });

  it("diferencia erro de credenciais (401) de indisponibilidade (503 e falha de rede) na tela de Login sem vazar senha", async () => {
    const user = userEvent.setup();
    let loginMode: "401" | "503" | "network" = "401";

    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ error: "auth: sem sessao", exit_code: 5 }, 401);
      if (url.includes("/api/auth/login")) {
        if (loginMode === "401") return jsonResp({ error: "auth: nao autenticado: credenciais invalidas", exit_code: 5 }, 401);
        if (loginMode === "503") return jsonResp({ error: "internal proxy down" }, 503);
        return Promise.reject(new TypeError("Failed to fetch"));
      }
      return jsonResp({}, 401);
    }));

    renderApp(["/login"]);

    const secretPw = "MinhaSenhaSuperSecreta123!";
    await user.type(await screen.findByLabelText("Usuário"), "dono");
    await user.type(screen.getByLabelText("Senha"), secretPw);

    await user.click(screen.getByRole("button", { name: "Entrar" }));
    const err401 = await screen.findByRole("alert");
    expect(err401.textContent).toBe("credenciais invalidas");
    expect(err401.textContent).not.toContain(secretPw);

    loginMode = "503";
    await user.click(screen.getByRole("button", { name: "Entrar" }));
    const err503 = await screen.findByRole("alert");
    expect(err503.textContent).toContain("Serviço indisponível");
    expect(err503.textContent).not.toContain(secretPw);

    loginMode = "network";
    await user.click(screen.getByRole("button", { name: "Entrar" }));
    const errNet = await screen.findByRole("alert");
    expect(errNet.textContent).toContain("falha de rede");
    expect(errNet.textContent).not.toContain(secretPw);
  });

  it("exibe rodapé abaixo do botão Entrar com versão à esquerda e assinatura Powered by Gemi & Gravi à direita", async () => {
    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ error: "auth: sem sessao", exit_code: 5 }, 401);
      if (url.includes("/v1/health")) return jsonResp({ version: "v1.0.0-alpha" });
      return jsonResp({ error: "auth: nao autenticado", exit_code: 5 }, 401);
    }));

    const { container } = renderApp(["/login"]);

    const submitBtn = await screen.findByRole("button", { name: "Entrar" });
    const footer = container.querySelector(".login-footer");
    expect(footer).toBeTruthy();
    expect(submitBtn.compareDocumentPosition(footer!)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);

    const versionEl = footer?.querySelector(".login-version");
    const signatureEl = footer?.querySelector(".login-signature");
    expect(versionEl?.textContent).toBe("v1.0.0-alpha");
    expect(signatureEl?.textContent).toBe("Powered by Gemi & Gravi");
    expect(versionEl!.compareDocumentPosition(signatureEl!)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });

  it("usa versão de build embutida no Login quando /v1/health retorna 401 sem exibir erro", async () => {
    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ error: "auth: sem sessao", exit_code: 5 }, 401);
      return jsonResp({ error: "auth: nao autenticado", exit_code: 5 }, 401);
    }));

    const { container } = renderApp(["/login"]);

    expect(await screen.findByRole("button", { name: "Entrar" })).toBeTruthy();
    expect(container.querySelector(".login-version")?.textContent).toBe("v1.0.0-alpha");
    expect(container.querySelector(".login-signature")?.textContent).toBe("Powered by Gemi & Gravi");
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("PWA standalone — Exigir novo login ao fechar e reabrir (iOS e Android)", () => {
  function mockDisplayModeStandalone(matches: boolean) {
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: vi.fn((query: string) => ({
        matches: query === "(display-mode: standalone)" ? matches : false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
  }

  it("iOS standalone (navigator.standalone = true) sem flag em sessionStorage nao chama refresh, chama logout e exibe Login", async () => {
    Object.defineProperty(window.navigator, "standalone", {
      configurable: true,
      writable: true,
      value: true,
    });

    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    const fetchMock = vi.fn((url: string) => {
      if (url.includes("/api/auth/logout")) return Promise.resolve(new Response(null, { status: 204 }));
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "nao-deve-usar", expires_at: "2026-12-08T23:00:00Z" });
      return jsonResp({}, 401);
    });
    vi.stubGlobal("fetch", fetchMock);

    renderApp(["/ops/overview"]);

    expect(await screen.findByRole("button", { name: "Entrar" })).toBeTruthy();
    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/auth/logout",
        expect.objectContaining({ method: "POST", credentials: "same-origin" }),
      ),
    );
    expect(fetchMock).not.toHaveBeenCalledWith("/api/auth/refresh", expect.anything());
    expect(getAccessToken()).toBeNull();
  });

  it("Android standalone (display-mode: standalone) sem flag em sessionStorage nao chama refresh, chama logout e exibe Login", async () => {
    mockDisplayModeStandalone(true);

    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    const fetchMock = vi.fn((url: string) => {
      if (url.includes("/api/auth/logout")) return Promise.resolve(new Response(null, { status: 204 }));
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "nao-deve-usar", expires_at: "2026-12-08T23:00:00Z" });
      return jsonResp({}, 401);
    });
    vi.stubGlobal("fetch", fetchMock);

    renderApp(["/ops/overview"]);

    expect(await screen.findByRole("button", { name: "Entrar" })).toBeTruthy();
    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/auth/logout",
        expect.objectContaining({ method: "POST", credentials: "same-origin" }),
      ),
    );
    expect(fetchMock).not.toHaveBeenCalledWith("/api/auth/refresh", expect.anything());
    expect(getAccessToken()).toBeNull();
  });

  it("PWA standalone com flag ord_pwa_session=1 presente (reload interno) executa refresh e mantem a sessao", async () => {
    mockDisplayModeStandalone(true);
    sessionStorage.setItem("ord_pwa_session", "1");

    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    const fetchMock = vi.fn((url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok-reload", expires_at: "2026-12-08T23:00:00Z" });
      if (url.includes("/api/auth/me")) return jsonResp(ownerMe);
      if (url.includes("/v1/health")) return jsonResp({ version: "1.0.0" });
      if (url.includes("/v1/instances")) return jsonResp([]);
      if (url.includes("/v1/service/status")) return jsonResp({ subsystems: [] });
      if (url.includes("/v1/jobs")) return jsonResp([]);
      if (url.includes("/v1/audit")) return jsonResp([]);
      return jsonResp({});
    });
    vi.stubGlobal("fetch", fetchMock);

    renderApp(["/ops/overview"]);

    expect(await screen.findByText("ordd · online")).toBeTruthy();
    expect(fetchMock).toHaveBeenCalledWith("/api/auth/refresh", expect.objectContaining({ method: "POST" }));
    expect(fetchMock).not.toHaveBeenCalledWith("/api/auth/logout", expect.anything());
    expect(getAccessToken()).toBe("tok-reload");
  });

  it("login grava apenas a flag nao sensivel ord_pwa_session=1 (zero segredos) e logout remove a flag", async () => {
    mockDisplayModeStandalone(true);
    const user = userEvent.setup();

    vi.stubGlobal("WebSocket", class {
      send() {}
      close() {}
    });
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      if (url.includes("/api/auth/logout")) return Promise.resolve(new Response(null, { status: 204 }));
      if (url.includes("/api/auth/login")) {
        return jsonResp({ access_token: "jwt-secreto-em-memoria", expires_at: "2026-12-08T23:00:00Z", user_id: "u-owner", username: "dono" });
      }
      if (url.includes("/api/auth/me")) return jsonResp(ownerMe);
      if (url.includes("/v1/health")) return jsonResp({ version: "1.0.0" });
      if (url.includes("/v1/instances")) return jsonResp([]);
      if (url.includes("/v1/service/status")) return jsonResp({ subsystems: [] });
      if (url.includes("/v1/jobs")) return jsonResp([]);
      if (url.includes("/v1/audit")) return jsonResp([]);
      return jsonResp({});
    }));

    renderApp(["/ops/overview"]);

    await user.type(await screen.findByLabelText("Usuário"), "dono");
    await user.type(screen.getByLabelText("Senha"), "senha-secreta");
    await user.click(screen.getByRole("button", { name: "Entrar" }));

    expect(await screen.findByText("ordd · online")).toBeTruthy();
    expect(sessionStorage.getItem("ord_pwa_session")).toBe("1");
    expect(sessionStorage.length).toBe(1);
    expect(localStorage.length).toBe(0);
    expect(JSON.stringify(sessionStorage)).not.toContain("jwt-secreto-em-memoria");
    expect(JSON.stringify(sessionStorage)).not.toContain("senha-secreta");

    await user.click(screen.getByRole("button", { name: /Sair/i }));
    expect(await screen.findByRole("button", { name: "Entrar" })).toBeTruthy();
    expect(sessionStorage.getItem("ord_pwa_session")).toBeNull();
  });
});
