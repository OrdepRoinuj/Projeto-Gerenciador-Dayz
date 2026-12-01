import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { DialogsProvider } from "./Dialogs";
import { ServerConsole } from "./ServerConsole";

vi.mock("../api", () => ({
  api: vi.fn(async () => []),
  apiText: vi.fn(async () => ""),
  getAccessToken: vi.fn(() => "tok-test"),
  refresh: vi.fn(async () => true),
}));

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
  onclose: ((ev: { code: number }) => void) | null = null;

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
}

const origWS = globalThis.WebSocket;
const origResizeObserver = globalThis.ResizeObserver;
const origGetBCR = Element.prototype.getBoundingClientRect;

function renderConsole(props: { canCommand: boolean; running?: boolean }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <DialogsProvider>
        <ServerConsole instanceId="chernarus_1" canCommand={props.canCommand} running={props.running ?? true} />
      </DialogsProvider>
    </QueryClientProvider>,
  );
}

async function connectFakeWS(): Promise<FakeWebSocket> {
  await waitFor(() => expect(FakeWebSocket.instances.length).toBeGreaterThan(0));
  const ws = FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
  act(() => {
    ws.emitOpen();
    ws.emitMessage({ type: "hello", can_command: true, source: "interactive" });
  });
  await waitFor(() => expect(screen.getByText("ao vivo")).toBeTruthy());
  return ws;
}

describe("ServerConsole", () => {
  beforeEach(() => {
    FakeWebSocket.instances = [];
    globalThis.WebSocket = FakeWebSocket as unknown as typeof WebSocket;
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
    Element.prototype.getBoundingClientRect = function () {
      return {
        x: 0,
        y: 0,
        top: 0,
        left: 0,
        right: 800,
        bottom: 400,
        width: 800,
        height: 400,
        toJSON: () => ({}),
      };
    };
  });

  afterEach(() => {
    cleanup();
    globalThis.WebSocket = origWS;
    globalThis.ResizeObserver = origResizeObserver;
    Element.prototype.getBoundingClientRect = origGetBCR;
  });

  it("oculta barra de comandos e atalhos para Viewer (canCommand=false)", async () => {
    renderConsole({ canCommand: false, running: true });
    await connectFakeWS();

    expect(screen.queryByLabelText("Comando RCon")).toBeNull();
    expect(screen.queryByRole("group", { name: "Atalhos RCon" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Enviar" })).toBeNull();
  });

  it("exige dialogo de confirmacao ao acionar #lock e #shutdown", async () => {
    const user = userEvent.setup();
    renderConsole({ canCommand: true, running: true });
    const ws = await connectFakeWS();

    const rconSent = () =>
      ws.sent
        .map((s) => JSON.parse(s) as { type: string; command?: string })
        .filter((m) => m.type === "rcon");

    // 1) #lock via atalho: abre dialogo e cancelar nao envia comando
    await user.click(screen.getByRole("button", { name: "#lock" }));
    expect(await screen.findByRole("dialog", { name: 'Executar "#lock"?' })).toBeTruthy();
    expect(rconSent()).toHaveLength(0);

    await user.click(screen.getByRole("button", { name: "Cancelar" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(rconSent()).toHaveLength(0);

    // Confirmar #lock envia o comando RCon
    await user.click(screen.getByRole("button", { name: "#lock" }));
    await screen.findByRole("dialog", { name: 'Executar "#lock"?' });
    await user.click(screen.getByRole("button", { name: "Executar" }));
    await waitFor(() => expect(rconSent().map((m) => m.command)).toEqual(["#lock"]));

    // 2) #shutdown via input: abre dialogo obrigatorio antes de enviar
    const input = screen.getByLabelText("Comando RCon");
    await user.type(input, "#shutdown{Enter}");
    expect(await screen.findByRole("dialog", { name: 'Executar "#shutdown"?' })).toBeTruthy();
    expect(rconSent().map((m) => m.command)).toEqual(["#lock"]);

    await user.click(screen.getByRole("button", { name: "Executar" }));
    await waitFor(() => expect(rconSent().map((m) => m.command)).toEqual(["#lock", "#shutdown"]));
  });

  it("navega pelo historico de comandos com setas para cima e para baixo", async () => {
    const user = userEvent.setup();
    renderConsole({ canCommand: true, running: true });
    await connectFakeWS();

    const input = screen.getByLabelText("Comando RCon") as HTMLInputElement;
    await user.type(input, "players{Enter}");
    await user.type(input, "admins{Enter}");
    expect(input.value).toBe("");

    await user.keyboard("{ArrowUp}");
    expect(input.value).toBe("admins");

    await user.keyboard("{ArrowUp}");
    expect(input.value).toBe("players");

    await user.keyboard("{ArrowDown}");
    expect(input.value).toBe("admins");

    await user.keyboard("{ArrowDown}");
    expect(input.value).toBe("");
  });

  it("filtra linhas por chips rapidos e busca textual", async () => {
    const user = userEvent.setup();
    renderConsole({ canCommand: true, running: true });
    const ws = await connectFakeWS();

    act(() => {
      ws.emitMessage({ type: "line", source: "rpt", at: 1000, text: "BOOTDIAG: server started" });
      ws.emitMessage({ type: "line", source: "rpt", at: 1001, text: "ERROR: failed to load mod" });
      ws.emitMessage({ type: "line", source: "rpt", at: 1002, text: "WARN: low fps detected" });
      ws.emitMessage({ type: "line", source: "rcon", at: 1003, text: "Player #0 connected" });
      ws.emitMessage({ type: "line", source: "chat", at: 1004, text: "(Global) Alice: hello" });
    });

    await waitFor(() => expect(screen.getByText("5 / 5 linhas")).toBeTruthy());

    // Filtra apenas ERROR
    await user.click(screen.getByRole("button", { name: "ERROR" }));
    expect(screen.getByText("1 / 5 linhas")).toBeTruthy();

    // Combina chips ERROR + CHAT
    await user.click(screen.getByRole("button", { name: "CHAT" }));
    expect(screen.getByText("2 / 5 linhas")).toBeTruthy();

    // Desmarca chips e usa busca textual
    await user.click(screen.getByRole("button", { name: "ERROR" }));
    await user.click(screen.getByRole("button", { name: "CHAT" }));
    expect(screen.getByText("5 / 5 linhas")).toBeTruthy();

    const search = screen.getByLabelText("Filtrar linhas do console");
    await user.type(search, "Alice");
    expect(screen.getByText("1 / 5 linhas")).toBeTruthy();

    await user.clear(search);
    await user.click(screen.getByRole("button", { name: "RCON" }));
    expect(screen.getByText("1 / 5 linhas")).toBeTruthy();
  });
});
