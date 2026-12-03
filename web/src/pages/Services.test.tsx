import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import { setAccessToken, type ServiceConfigResponse, type ServicePolicyView } from "../api";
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
    subsystems: [
      {
        id: "updates",
        name: "Atualizações e Restarts",
        description: "Checagem periódica de mods/servidor e agendador de restart_cron.",
        status: "running" as const,
        paused_since: null,
        paused_by: null,
        requires_mfa_stop: false,
      },
    ],
    doctor_summary: null,
  };
}

function makePolicies(overrides?: Partial<Record<ServicePolicyView["key"], Partial<ServicePolicyView>>>): ServiceConfigResponse {
  const base: ServicePolicyView[] = [
    {
      key: "client_update_max_delay_sec",
      subsystem: "updates",
      value: 1800,
      default_value: 1800,
      override_value: null,
      source: "default",
      min: 60,
      max: 86400,
      allow_zero: true,
      updated_at: null,
    },
    {
      key: "depot_keep_versions",
      subsystem: "maintenance",
      value: 5,
      default_value: 2,
      override_value: 5,
      source: "override",
      min: 1,
      max: 20,
      updated_by: "dono",
      updated_at: Date.UTC(2026, 11, 3, 13, 30, 0),
    },
    {
      key: "log_retention_days",
      subsystem: "maintenance",
      value: 14,
      default_value: 14,
      override_value: null,
      source: "default",
      min: 1,
      max: 365,
      updated_at: null,
    },
    {
      key: "wipe_retention_days",
      subsystem: "maintenance",
      value: 30,
      default_value: 30,
      override_value: null,
      source: "default",
      min: 1,
      max: 365,
      updated_at: null,
    },
    {
      key: "steamcmd_retries",
      subsystem: "steamcmd_worker",
      value: 3,
      default_value: 3,
      override_value: null,
      source: "default",
      min: 0,
      max: 10,
      updated_at: null,
    },
  ];
  return {
    policies: base.map((p) => ({ ...p, ...(overrides?.[p.key] ?? {}) })),
  };
}

function renderServices() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <MemoryRouter initialEntries={["/ops/services"]}>
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <DialogsProvider>
            <Services />
          </DialogsProvider>
        </AuthProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
  return qc;
}

afterEach(() => {
  setAccessToken(null);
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
      if (url.includes("/v1/service/config")) {
        return jsonResp(makePolicies());
      }
      if (url.includes("/v1/service/restart")) {
        const otp = (init?.headers as Record<string, string> | undefined)?.["X-Ord-OTP"];
        if (!otp) return jsonResp({ error: "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", exit_code: 5 }, 403);
        if (otp !== "222222") return jsonResp({ error: "auth: codigo TOTP invalido ou ja usado", exit_code: 5 }, 403);
        return jsonResp({ ok: true });
      }
      return jsonResp({});
    });

    const qc = renderServices();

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
      if (url.includes("/v1/service/config")) {
        return jsonResp(makePolicies());
      }
      if (url.includes("/v1/service/stop")) {
        const otp = (init?.headers as Record<string, string> | undefined)?.["X-Ord-OTP"];
        if (!otp) return jsonResp({ error: "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", exit_code: 5 }, 403);
        return jsonResp({ ok: true });
      }
      return jsonResp({});
    });

    renderServices();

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

describe("Services (politicas operacionais, RBAC e ADR-08)", () => {
  it("renderiza as 5 politicas, origem default vs override, atalho para /ops/queue e modo somente leitura para Admin", async () => {
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok-adm", expires_in: 900 });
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
      if (url.includes("/v1/service/status")) return jsonResp(makeStatus(6000, Date.now() - 10_000));
      if (url.includes("/v1/service/config")) return jsonResp(makePolicies());
      return jsonResp({});
    });

    renderServices();

    const section = await screen.findByRole("region", { name: "Políticas operacionais dos subsistemas" });
    expect(await within(section).findByText("client_update_max_delay_sec")).toBeTruthy();
    expect(within(section).getByText("depot_keep_versions")).toBeTruthy();
    expect(within(section).getByText("log_retention_days")).toBeTruthy();
    expect(within(section).getByText("wipe_retention_days")).toBeTruthy();
    expect(within(section).getByText("steamcmd_retries")).toBeTruthy();

    // Origens default e override + metadados
    expect(within(section).getAllByText("default").length).toBe(4);
    expect(within(section).getByText("override")).toBeTruthy();
    expect(within(section).getByText(/Atualizado por dono/)).toBeTruthy();

    // Atalho direto para /ops/queue no bloco de politicas e no subsistema updates
    const queueLinks = screen.getAllByRole("link", { name: /Fila SteamCMD/i });
    expect(queueLinks.length).toBeGreaterThanOrEqual(2);
    for (const link of queueLinks) {
      expect(link.getAttribute("href")).toBe("/ops/queue");
    }

    // Admin global ve apenas leitura (nenhum input nem botao de mutacao)
    expect(within(section).queryByRole("spinbutton")).toBeNull();
    expect(within(section).queryByRole("button", { name: "Salvar políticas" })).toBeNull();
    expect(within(section).queryByRole("button", { name: "Restaurar tudo" })).toBeNull();
    expect(within(section).getByText(/Modo somente leitura/)).toBeTruthy();
  });

  it("permite Owner editar, salvar, restaurar item individual e restaurar tudo", async () => {
    const user = userEvent.setup();
    let current = makePolicies();
    const sentPayloads: Array<Record<string, unknown>> = [];

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok-owner", expires_in: 900 });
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
      if (url.includes("/v1/service/status")) return jsonResp(makeStatus(7000, Date.now() - 10_000));
      if (url.includes("/v1/service/config") && (!init?.method || init.method === "GET")) {
        return jsonResp(current);
      }
      if (url.includes("/v1/service/config") && init?.method === "PUT") {
        const body = JSON.parse(String(init.body)) as Record<string, unknown>;
        sentPayloads.push(body);
        if (body.reset_all) {
          current = {
            policies: current.policies.map((p) => ({
              ...p,
              value: p.default_value,
              override_value: null,
              source: "default",
              updated_by: undefined,
              updated_at: null,
            })),
          };
        } else {
          const resets = new Set(Array.isArray(body.reset) ? (body.reset as string[]) : []);
          current = {
            policies: current.policies.map((p) => {
              if (resets.has(p.key)) {
                return { ...p, value: p.default_value, override_value: null, source: "default", updated_by: undefined, updated_at: null };
              }
              if (typeof body[p.key] === "number") {
                const nv = body[p.key] as number;
                return { ...p, value: nv, override_value: nv, source: "override", updated_by: "dono", updated_at: Date.now() };
              }
              return p;
            }),
          };
        }
        return jsonResp(current);
      }
      return jsonResp({});
    });

    renderServices();

    const retriesInput = (await screen.findByLabelText("Valor de steamcmd_retries")) as HTMLInputElement;
    // Validacao client-side para valor fora da faixa (11 > 10) nao dispara PUT
    await user.clear(retriesInput);
    await user.type(retriesInput, "11");
    await user.click(screen.getByRole("button", { name: "Salvar políticas" }));
    expect(await screen.findByText(/Valor inválido para steamcmd_retries/)).toBeTruthy();
    expect(sentPayloads).toHaveLength(0);

    // Valor valido envia PUT e atualiza estado
    await user.clear(retriesInput);
    await user.type(retriesInput, "6");
    await user.click(screen.getByRole("button", { name: "Salvar políticas" }));
    expect(await screen.findByText(/Políticas operacionais atualizadas em memória/)).toBeTruthy();
    expect(sentPayloads[0]).toEqual({ steamcmd_retries: 6 });

    // Restaurar item individual (depot_keep_versions que ja comecou como override)
    const resetButtons = screen.getAllByRole("button", { name: "Restaurar padrão" });
    await user.click(resetButtons[1]);
    expect(await screen.findByText(/Política depot_keep_versions restaurada/)).toBeTruthy();
    expect(sentPayloads[1]).toEqual({ reset: ["depot_keep_versions"] });

    // Restaurar tudo (steamcmd_retries ainda esta em override)
    await user.click(screen.getByRole("button", { name: "Restaurar tudo" }));
    expect(await screen.findByText(/Todas as políticas foram restauradas/)).toBeTruthy();
    expect(sentPayloads[2]).toEqual({ reset_all: true });
  });

  it("separa erro 403 (acesso restrito) de falha 5xx/rede (ADR-08) sem rotular 403 como daemon caido", async () => {
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok-adm", expires_in: 900 });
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
      if (url.includes("/v1/service/status")) return jsonResp(makeStatus(8000, Date.now() - 10_000));
      if (url.includes("/v1/service/config")) {
        return jsonResp({ error: "permissao insuficiente: exige admin", exit_code: 5 }, 403);
      }
      return jsonResp({});
    });

    renderServices();

    const section = await screen.findByRole("region", { name: "Políticas operacionais dos subsistemas" });
    const authBanner = await within(section).findByRole("alert");
    expect(authBanner.className).toContain("restricted-banner");
    expect(authBanner.textContent).toContain("Acesso restrito");
    expect(authBanner.textContent).not.toContain("sem resposta");
    expect(authBanner.textContent).not.toContain("indisponível");

    // Agora testa falha 503 em /v1/service/config: exibida como indisponivel/rede, nunca acesso restrito
    cleanup();
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok-adm", expires_in: 900 });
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
      if (url.includes("/v1/service/status")) return jsonResp(makeStatus(8000, Date.now() - 10_000));
      if (url.includes("/v1/service/config")) {
        return jsonResp({ error: "banco temporariamente ocupado", exit_code: 1 }, 503);
      }
      return jsonResp({});
    });

    renderServices();
    const section503 = await screen.findByRole("region", { name: "Políticas operacionais dos subsistemas" });
    const unavailBanner = await within(section503).findByRole("alert");
    expect(unavailBanner.className).toContain("alert");
    expect(unavailBanner.className).not.toContain("restricted-banner");
    expect(unavailBanner.textContent).toContain("Serviço indisponível");
    expect(unavailBanner.textContent).toContain("As instâncias DayZ em execução continuam online");
  });
});
