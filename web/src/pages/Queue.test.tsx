import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AuthProvider } from "../auth";
import { setAccessToken, type Job, type RoleName, type UpdatesSchedule } from "../api";
import { Queue } from "./Queue";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

class FakeWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;
  static instances: FakeWebSocket[] = [];

  readonly url: string;
  readyState = FakeWebSocket.CONNECTING;
  sent: string[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: ((ev: { code: number; reason?: string }) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }

  send(data: string) {
    this.sent.push(data);
  }

  close() {
    this.readyState = FakeWebSocket.CLOSED;
  }

  emitOpen() {
    this.readyState = FakeWebSocket.OPEN;
    this.onopen?.();
  }

  emitMessage(payload: unknown) {
    this.onmessage?.({ data: JSON.stringify(payload) });
  }

  emitClose(code: number, reason = "") {
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.({ code, reason });
  }
}

const origWS = globalThis.WebSocket;
const origResizeObserver = globalThis.ResizeObserver;
const origGetBCR = Element.prototype.getBoundingClientRect;

function makeSchedule(overrides: Partial<UpdatesSchedule> = {}): UpdatesSchedule {
  return {
    mod_check_interval_sec: 900,
    server_check_interval_sec: 1800,
    paused: false,
    checking_mods: false,
    checking_server: false,
    last_mod_check_at: 1_764_700_000_000,
    next_mod_check_at: 1_764_700_900_000,
    last_server_check_at: 1_764_700_000_000,
    next_server_check_at: 1_764_701_800_000,
    last_mod_result: { status: "ok", at: 1_764_700_000_000, requested_by: "system", checked: 4, enqueued: 1 },
    last_server_result: { status: "ok", at: 1_764_700_000_000, requested_by: "system", checked: 1 },
    updated_by: "admin_pedro",
    updated_at: 1_764_699_000_000,
    ...overrides,
  };
}

function makeJobs(): Job[] {
  return [
    {
      id: "01JOBRUN",
      queue: "steamcmd",
      instance_id: "chernarus_1",
      type: "deploy",
      status: "running",
      progress_pct: 45,
      error: null,
      requested_by: "admin_pedro",
      created_at: 1_764_700_000_000,
      started_at: 1_764_700_001_000,
      finished_at: null,
    },
    {
      id: "01JOBQUEUED",
      queue: "steamcmd",
      instance_id: null,
      type: "download_mod",
      status: "queued",
      progress_pct: null,
      error: null,
      requested_by: "system",
      created_at: 1_764_700_002_000,
      started_at: null,
      finished_at: null,
    },
  ];
}

function renderQueue() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <MemoryRouter initialEntries={["/ops/queue"]}>
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <Queue />
        </AuthProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
}

function mockAuthFetch(role: RoleName, custom?: (url: string, init?: RequestInit) => Promise<Response> | null) {
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input.toString();
    if (url.includes("/api/auth/refresh")) {
      return jsonResp({ access_token: "tok-mem", expires_at: new Date(Date.now() + 900_000).toISOString(), user_id: "u1", username: role });
    }
    if (url.includes("/api/auth/me")) {
      return jsonResp({
        kind: "user",
        id: "u1",
        name: role,
        has_totp: true,
        global_role: role,
        max_role: role,
        instance_roles: {},
      });
    }
    const handled = custom?.(url, init);
    if (handled) return handled;
    if (url.includes("/v1/jobs")) return jsonResp(makeJobs());
    if (url.includes("/v1/updates/schedule")) return jsonResp(makeSchedule());
    return jsonResp({});
  });
}

describe("Queue e SteamCmdConsole", () => {
  beforeEach(() => {
    setAccessToken(null);
    FakeWebSocket.instances = [];
    globalThis.WebSocket = FakeWebSocket as unknown as typeof WebSocket;
    globalThis.ResizeObserver = class {
      private readonly cb: ResizeObserverCallback;
      constructor(cb: ResizeObserverCallback) {
        this.cb = cb;
      }
      observe(target: Element) {
        this.cb(
          [
            {
              target,
              contentRect: { width: 900, height: 420, top: 0, left: 0, bottom: 420, right: 900, x: 0, y: 0, toJSON: () => ({}) },
              borderBoxSize: [{ inlineSize: 900, blockSize: 420 }],
              contentBoxSize: [{ inlineSize: 900, blockSize: 420 }],
              devicePixelContentBoxSize: [{ inlineSize: 900, blockSize: 420 }],
            } as unknown as ResizeObserverEntry,
          ],
          this as unknown as ResizeObserver,
        );
      }
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
    Element.prototype.getBoundingClientRect = function () {
      return { x: 0, y: 0, top: 0, left: 0, right: 900, bottom: 420, width: 900, height: 420, toJSON: () => ({}) };
    };
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(420);
    vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(900);
  });

  afterEach(() => {
    cleanup();
    setAccessToken(null);
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    globalThis.WebSocket = origWS;
    globalThis.ResizeObserver = origResizeObserver;
    Element.prototype.getBoundingClientRect = origGetBCR;
  });

  it("renderiza fila, agendamento e console SteamCMD ao vivo com eventos sanitizados, filtros e dropped", async () => {
    const user = userEvent.setup();
    mockAuthFetch("admin");
    renderQueue();

    // Fila e agendamento carregados.
    expect(await screen.findByText("01JOBRUN · pedido por admin_pedro")).toBeTruthy();
    expect(screen.getByText(/4 mod\(s\), 1 download\(s\)/)).toBeTruthy();
    expect(screen.getByText(/1 AppID\(s\)/)).toBeTruthy();

    // Conecta o WebSocket de console SteamCMD sem token na URL.
    await waitFor(() => expect(FakeWebSocket.instances.length).toBeGreaterThan(0));
    const ws = FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
    expect(ws.url).toContain("/api/steamcmd/console/ws");
    expect(ws.url).not.toContain("token=");

    act(() => {
      ws.emitOpen();
    });
    expect(ws.sent).toHaveLength(1);
    expect(JSON.parse(ws.sent[0])).toEqual({ type: "auth", token: "tok-mem" });

    act(() => {
      ws.emitMessage({ type: "hello", read_only: true });
      ws.emitMessage({
        type: "event",
        seq: 1,
        at: 1_764_700_010_000,
        kind: "cmd",
        job_id: "01JOBRUN",
        operation: "deploy",
        text: "steamcmd +login dono_dayz [redacted] +app_update 223350 validate +quit",
      });
      ws.emitMessage({
        type: "event",
        seq: 2,
        at: 1_764_700_011_000,
        kind: "stdout",
        job_id: "01JOBRUN",
        operation: "deploy",
        text: "Update state (0x61) downloading, progress: 66.60",
        progress: 66.6,
      });
      ws.emitMessage({
        type: "event",
        seq: 3,
        at: 1_764_700_012_000,
        kind: "error",
        operation: "deploy",
        text: "steamcmd: timeout (codigo 10)",
      });
      ws.emitMessage({ type: "dropped", count: 7, at: 1_764_700_013_000 });
    });

    expect(await screen.findByText("ao vivo")).toBeTruthy();
    expect(screen.getByText("dropped: 7")).toBeTruthy();
    expect(screen.getByText("3 / 3 linhas")).toBeTruthy();
    expect(screen.getByText(/\[redacted\]/)).toBeTruthy();
    expect(screen.getByText("66.6%")).toBeTruthy();

    // Filtros por chip (PROGRESS / ERROR) e busca textual.
    await user.click(screen.getByRole("button", { name: "PROGRESS" }));
    expect(screen.getByText("1 / 3 linhas")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "PROGRESS" }));
    await user.click(screen.getByRole("button", { name: "ERROR" }));
    expect(screen.getByText("1 / 3 linhas")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "ERROR" }));
    await user.type(screen.getByLabelText("Filtrar linhas do console SteamCMD"), "223350");
    expect(screen.getByText("1 / 3 linhas")).toBeTruthy();

    // Limpar zera linhas e contador dropped.
    await user.click(screen.getByRole("button", { name: "Limpar" }));
    expect(screen.getByText("0 / 0 linhas")).toBeTruthy();
    expect(screen.queryByText(/dropped:/)).toBeNull();
  });

  it("oculta controles de escrita para Viewer e Moderator (sem disparar PUT/POST)", async () => {
    for (const role of ["viewer", "moderator"] as const) {
      let mutationsCalled = 0;
      mockAuthFetch(role, (url, init) => {
        if (init?.method === "PUT" || init?.method === "POST") mutationsCalled++;
        if (url.includes("/v1/jobs")) return jsonResp(makeJobs());
        if (url.includes("/v1/updates/schedule")) return jsonResp(makeSchedule());
        return null;
      });
      renderQueue();

      expect(await screen.findByText(/Modo somente leitura/)).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Salvar frequências" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Verificar agora" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Cancelar" })).toBeNull();
      expect(mutationsCalled).toBe(0);

      cleanup();
      vi.unstubAllGlobals();
    }
  });

  it("permite Admin validar/salvar frequências e disparar verificação forçada (incluindo conflito 409)", async () => {
    const user = userEvent.setup();
    let putBody: unknown = null;
    let checkCalls = 0;
    const checkScopes: string[] = [];

    mockAuthFetch("admin", (url, init) => {
      if (url.includes("/v1/updates/schedule") && init?.method === "PUT") {
        putBody = JSON.parse(String(init.body));
        return jsonResp(
          makeSchedule({
            mod_check_interval_sec: 300,
            server_check_interval_sec: 1200,
            updated_by: "admin",
          }),
        );
      }
      if (url.includes("/v1/updates/check") && init?.method === "POST") {
        const parsed = JSON.parse(String(init.body)) as { scope: string };
        checkScopes.push(parsed.scope);
        checkCalls++;
        if (checkCalls === 2) {
          return jsonResp({ error: "verificacao ja esta em andamento (mods)", exit_code: 6 }, 409);
        }
        return jsonResp(
          {
            accepted: true,
            scope: parsed.scope,
            triggered_mods: true,
            triggered_server: false,
            requested_by: "admin",
            schedule: makeSchedule({ checking_mods: false }),
          },
          202,
        );
      }
      return null;
    });

    renderQueue();
    const modInput = (await screen.findByLabelText("Intervalo de verificação de mods em segundos")) as HTMLInputElement;
    const srvInput = screen.getByLabelText("Intervalo de verificação do servidor em segundos") as HTMLInputElement;

    // Validacao client-side (< 60s) bloqueia envio.
    await user.clear(modInput);
    await user.type(modInput, "30");
    await user.click(screen.getByRole("button", { name: "Salvar frequências" }));
    expect(await screen.findByText(/entre 60s e 86400s/)).toBeTruthy();
    expect(putBody).toBeNull();

    // Valores validos disparam PUT e mostram confirmacao.
    await user.clear(modInput);
    await user.type(modInput, "300");
    await user.clear(srvInput);
    await user.type(srvInput, "1200");
    await user.click(screen.getByRole("button", { name: "Salvar frequências" }));

    expect(await screen.findByText(/Frequências atualizadas em memória e persistidas/)).toBeTruthy();
    expect(putBody).toEqual({ mod_check_interval_sec: 300, server_check_interval_sec: 1200 });

    // Verificacao forcada com escopo "mods": 1a chamada aceita (202), 2a retorna 409 amigavel.
    await user.selectOptions(screen.getByLabelText("Escopo da verificação forçada"), "mods");
    await user.click(screen.getByRole("button", { name: "Verificar agora" }));
    expect(await screen.findByText(/Verificação forçada iniciada \(mods\)/)).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Verificar agora" }));
    expect(await screen.findByText(/Já existe uma verificação em andamento para o escopo selecionado/)).toBeTruthy();
    expect(checkScopes).toEqual(["mods", "mods"]);
  });

  it("preserva semântica estrita ADR-08: 403 exibe acesso restrito e 503/rede exibe falha de comunicação", async () => {
    // Caso 1: 403 em /v1/updates/schedule e WS fechado com 1008 permissao insuficiente -> nunca diz daemon sem resposta.
    mockAuthFetch("viewer", (url) => {
      if (url.includes("/v1/updates/schedule")) {
        return jsonResp({ error: "permissao insuficiente", exit_code: 5 }, 403);
      }
      if (url.includes("/v1/jobs")) {
        return jsonResp([]);
      }
      return null;
    });
    renderQueue();

    expect(await screen.findByText(/Acesso restrito: sua conta não possui permissão/)).toBeTruthy();
    expect(screen.queryByText(/Falha de comunicação com o ordd/)).toBeNull();

    await waitFor(() => expect(FakeWebSocket.instances.length).toBeGreaterThan(0));
    act(() => {
      const ws = FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
      ws.emitOpen();
      ws.emitClose(1008, "permissao insuficiente");
    });
    expect(await screen.findByText("acesso restrito")).toBeTruthy();
    expect(screen.getByText("Acesso restrito ao console SteamCMD")).toBeTruthy();
    expect(screen.queryByText("sem resposta")).toBeNull();

    // Caso 2: 503 em /v1/jobs -> exibe servico indisponivel (sem confundir com acesso restrito).
    cleanup();
    vi.unstubAllGlobals();
    FakeWebSocket.instances = [];

    mockAuthFetch("viewer", (url) => {
      if (url.includes("/v1/jobs")) {
        return jsonResp({ error: "erro interno temporario", exit_code: 1 }, 503);
      }
      if (url.includes("/v1/updates/schedule")) {
        return jsonResp(makeSchedule());
      }
      return null;
    });
    renderQueue();

    expect(await screen.findByText(/Serviço indisponível \(503\)/)).toBeTruthy();
    expect(screen.queryByText(/Acesso restrito: sua conta não possui permissão/)).toBeNull();
  });

  it("exibe rotulo reparar mod e workshop_id para jobs download_mod com repair=true", async () => {
    mockAuthFetch("admin", (url) => {
      if (url.includes("/v1/jobs")) {
        return jsonResp([
          {
            id: "01REPAIRRUN",
            queue: "steamcmd",
            instance_id: null,
            type: "download_mod",
            status: "running",
            progress_pct: 60,
            workshop_id: "1559212036",
            repair: true,
            error: null,
            requested_by: "admin_pedro",
            created_at: 1_764_700_000_000,
            started_at: 1_764_700_001_000,
            finished_at: null,
          },
          {
            id: "01REPAIRDONE",
            queue: "steamcmd",
            instance_id: null,
            type: "download_mod",
            status: "completed",
            progress_pct: 100,
            workshop_id: "1564026768",
            repair: true,
            error: null,
            requested_by: "admin_pedro",
            created_at: 1_764_699_000_000,
            started_at: 1_764_699_001_000,
            finished_at: 1_764_699_010_000,
          },
        ] satisfies Job[]);
      }
      if (url.includes("/v1/updates/schedule")) {
        return jsonResp(makeSchedule());
      }
      return null;
    });

    renderQueue();
    expect(await screen.findAllByText("reparar mod")).toHaveLength(2);
    expect(screen.getByText("@1559212036")).toBeTruthy();
    expect(screen.getByText("depósito · @1564026768")).toBeTruthy();
  });
});
