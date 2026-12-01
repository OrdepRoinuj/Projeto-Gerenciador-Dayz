import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import { Services } from "./Services";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

function makeStatus(pid: number, startedAt: number) {
  return {
    service: {
      name: "ToxicLoopZDaemon",
      installed: true,
      state: "running",
      start_type: "auto",
      account: "NT AUTHORITY\\NetworkService",
      binary: "C:\\ToxicLoopZ\\ordd.exe",
      mode: "service" as const,
    },
    process: {
      pid,
      started_at: startedAt,
      version: "0.2.0",
      commit: "abc1234",
      private_mb: 42.5,
      memory_budget_mb: 256,
    },
    listeners: {
      named_pipe: "\\\\.\\pipe\\ordd",
      http_bind: "0.0.0.0:8443",
      tls_enabled: true,
      ws_clients: 1,
      discord_configured: false,
    },
    subsystems: [],
    doctor_summary: null,
  };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("Services (fluxo de MFA, reinicio e parada)", () => {
  it("exibe banner imediato apos aceitar restart, detecta novo PID e mantem confirmacao fechavel", async () => {
    const user = userEvent.setup();
    let currentPid = 4100;
    let currentStartedAt = Date.now() - 60_000;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-owner",
          name: "dono",
          has_totp: true,
          global_role: "owner",
          max_role: "owner",
          instance_roles: {},
        });
      }
      if (url.includes("/v1/service/status")) {
        return jsonResp(makeStatus(currentPid, currentStartedAt));
      }
      if (url.includes("/v1/service/restart")) {
        const otp = (init?.headers as Record<string, string> | undefined)?.["X-Ord-OTP"];
        if (!otp) return jsonResp({ error: "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", exit_code: 5 }, 403);
        if (otp !== "222222") return jsonResp({ error: "auth: codigo TOTP invalido ou ja usado", exit_code: 5 }, 403);
        return jsonResp({ ok: true });
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <DialogsProvider>
            <Services />
          </DialogsProvider>
        </AuthProvider>
      </QueryClientProvider>,
    );

    const restartBtn = await screen.findByRole("button", { name: "Reiniciar Serviço" });
    await user.click(restartBtn);

    // Confirma dialogo inicial de reinicio
    await screen.findByRole("dialog", { name: "Reiniciar ToxicLoopZDaemon?" });
    const confirmRestartBtns = screen.getAllByRole("button", { name: "Reiniciar Serviço" });
    await user.click(confirmRestartBtns[confirmRestartBtns.length - 1]);

    // Dialogo de MFA: codigo errado mantem aberto com erro inline
    const otpInput = (await screen.findByLabelText("Código TOTP")) as HTMLInputElement;
    await user.type(otpInput, "111111");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));

    const otpAlert = await screen.findByRole("alert");
    expect(otpAlert.textContent).toContain("Código TOTP inválido");
    expect(otpInput.value).toBe("");

    // Codigo correto aceita restart e exibe aviso imediato em destaque
    await user.type(otpInput, "222222");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));

    expect(await screen.findByText("Código aceito. Reiniciando ToxicLoopZDaemon...")).toBeTruthy();
    expect(screen.getByText("As instâncias DayZ em execução permanecem online.")).toBeTruthy();

    // Simula novo PID retornado pelo polling
    currentPid = 4205;
    currentStartedAt = Date.now();
    await act(async () => {
      await qc.invalidateQueries({ queryKey: ["service", "status"] });
    });

    // Banner persistente de sucesso aparece com PID anterior -> novo PID
    expect(await screen.findByText("ToxicLoopZDaemon reiniciado com sucesso (PID 4100 -> 4205).")).toBeTruthy();
    expect(screen.queryByText("Código aceito. Reiniciando ToxicLoopZDaemon...")).toBeNull();

    // Botao Fechar dispensa o banner de sucesso
    await user.click(screen.getByRole("button", { name: "Fechar aviso" }));
    expect(screen.queryByText("ToxicLoopZDaemon reiniciado com sucesso (PID 4100 -> 4205).")).toBeNull();
  });

  it("exibe banner de acao aceita ao acionar Parar Servico", async () => {
    const user = userEvent.setup();

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-owner",
          name: "dono",
          has_totp: true,
          global_role: "owner",
          max_role: "owner",
          instance_roles: {},
        });
      }
      if (url.includes("/v1/service/status")) {
        return jsonResp(makeStatus(5100, Date.now() - 30_000));
      }
      if (url.includes("/v1/service/stop")) {
        const otp = (init?.headers as Record<string, string> | undefined)?.["X-Ord-OTP"];
        if (!otp) return jsonResp({ error: "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", exit_code: 5 }, 403);
        return jsonResp({ ok: true });
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <DialogsProvider>
            <Services />
          </DialogsProvider>
        </AuthProvider>
      </QueryClientProvider>,
    );

    const stopBtn = await screen.findByRole("button", { name: "Parar Serviço" });
    await user.click(stopBtn);

    const typedInput = await screen.findByLabelText(/Digite/);
    await user.type(typedInput, "ToxicLoopZDaemon");
    const confirmStopBtns = screen.getAllByRole("button", { name: "Parar Serviço" });
    await user.click(confirmStopBtns[confirmStopBtns.length - 1]);

    const otpInput = await screen.findByLabelText("Código TOTP");
    await user.type(otpInput, "333333");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));

    await waitFor(() => expect(screen.getByText("Código aceito. Parando ToxicLoopZDaemon...")).toBeTruthy());
  });
});
