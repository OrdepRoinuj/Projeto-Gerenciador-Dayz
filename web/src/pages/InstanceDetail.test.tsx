import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import { InstanceDetail } from "./InstanceDetail";
import type { Instance, InstanceMissionsResponse, RoleName, Settings } from "../api";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

function makeInstance(pendingRestart = false): Instance {
  return {
    id: "chernarus_1",
    name: "Chernarus 1",
    runtime: {
      status: "running",
      desired_state: "running",
      restart_paused: false,
      crash_count: 0,
      config_pending_restart: pendingRestart,
      last_boot_failure: null,
      pid: 1234,
      pid_started_at: Date.now() - 60_000,
      last_ready_ms: 45_000,
      server_branch: "stable",
      server_build_id: "123456",
      live: { players: 5, max_players: 60, at: Date.now(), cpu_percent: 12.5, private_mb: 1024, metrics_at: Date.now() },
      next_restart_at: null,
    },
    network: { port_slot: 0, game_port: 2302, query_port: 27016, rcon_port: 2310, rcon_bind_ip: "127.0.0.1" },
    server_cfg: { hostname: "ToxicLoopZ Chernarus", max_players: 60 },
    resources: { cpu_count: 4, limit_fps: 60 },
    mods: [],
  };
}

function makeSettings(missionFolder = "dayzOffline.chernarusplus", pendingRestart = false): Settings {
  return {
    snapshot: {
      instance: { name: "Chernarus 1", mission_folder: missionFolder, cpu_count: 4, limit_fps: 60 },
      server_cfg: { hostname: "ToxicLoopZ Chernarus", max_players: 60 },
      secrets: { has_password: false, password_ver: 0, admin_password_ver: 1, rcon_password_ver: 1 },
    },
    pending_restart: pendingRestart,
    keys: ["hostname", "max_players", "cpu_count", "limit_fps"],
  };
}

function makeMissions(overrides: Partial<InstanceMissionsResponse> = {}): InstanceMissionsResponse {
  return {
    current: "dayzOffline.chernarusplus",
    has_content_draft: false,
    missions: [
      {
        name: "dayzOffline.chernarusplus",
        has_init: true,
        has_economy_core: true,
        has_types: true,
        has_storage: true,
      },
      {
        name: "custom.chernarusplus",
        has_init: true,
        has_economy_core: false,
        has_types: true,
        has_storage: false,
      },
    ],
    ...overrides,
  };
}

interface RenderOpts {
  role?: RoleName;
  missions?: InstanceMissionsResponse;
  onSetMission?: (body: unknown, otp?: string) => Promise<Response>;
  onGetMissions?: () => Promise<Response>;
}

function renderConfigTab(opts: RenderOpts = {}) {
  const role = opts.role ?? "admin";
  let currentMission = opts.missions?.current ?? "dayzOffline.chernarusplus";
  let pendingRestart = false;

  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
    if (url.includes("/api/auth/me")) {
      return jsonResp({
        kind: "user",
        id: `u-${role}`,
        name: role,
        has_totp: true,
        global_role: role === "owner" ? "owner" : "none",
        max_role: role,
        instance_roles: { chernarus_1: role },
      });
    }
    if (url.endsWith("/v1/instances/chernarus_1")) {
      return jsonResp(makeInstance(pendingRestart));
    }
    if (url.endsWith("/v1/instances/chernarus_1/config")) {
      return jsonResp(makeSettings(currentMission, pendingRestart));
    }
    if (url.endsWith("/v1/instances/chernarus_1/config/history")) {
      return jsonResp([{ rev: 1, reason: "criacao", restored_from_rev: null, created_by: "dono", created_at: Date.now() }]);
    }
    if (url.endsWith("/v1/instances/chernarus_1/missions")) {
      if (opts.onGetMissions) return opts.onGetMissions();
      return jsonResp(makeMissions({ ...(opts.missions ?? {}), current: currentMission }));
    }
    if (url.endsWith("/v1/instances/chernarus_1/config/mission") && init?.method === "PUT") {
      const otp = (init.headers as Record<string, string> | undefined)?.["X-Ord-OTP"];
      const parsed = init.body ? (JSON.parse(String(init.body)) as { mission: string }) : { mission: "" };
      if (opts.onSetMission) return opts.onSetMission(parsed, otp);
      if (!otp) return jsonResp({ error: "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", exit_code: 5 }, 403);
      if (otp !== "654321") return jsonResp({ error: "auth: codigo TOTP invalido ou ja usado", exit_code: 5 }, 403);
      const prev = currentMission;
      currentMission = parsed.mission;
      pendingRestart = true;
      return jsonResp({
        rev: 2,
        changed: true,
        previous_mission: prev,
        mission: parsed.mission,
        pending_restart: true,
      });
    }
    return jsonResp({});
  });

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <DialogsProvider>
          <MemoryRouter initialEntries={["/ops/instances/chernarus_1?tab=config"]}>
            <Routes>
              <Route path="/ops/instances/:slug" element={<InstanceDetail />} />
            </Routes>
          </MemoryRouter>
        </DialogsProvider>
      </AuthProvider>
    </QueryClientProvider>,
  );
  return { qc };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("InstanceDetail — CR-003 Diretório da missão (T-54)", () => {
  it("renderiza pastas reais e badges de integridade (init.c, cfgeconomycore.xml, db/types.xml, storage_1)", async () => {
    const user = userEvent.setup();
    renderConfigTab();

    const heading = await screen.findByRole("heading", { name: /Diretório da missão/i });
    const card = heading.closest("section")!;
    expect(card).toBeTruthy();

    const select = (await within(card).findByLabelText("Diretório da missão")) as HTMLSelectElement;
    expect(Array.from(select.options).map((o) => o.value)).toEqual(["dayzOffline.chernarusplus", "custom.chernarusplus"]);
    expect(select.value).toBe("dayzOffline.chernarusplus");

    const integrity = within(card).getByLabelText("Integridade da pasta selecionada");
    expect(within(integrity).getByTitle("init.c: presente")).toBeTruthy();
    expect(within(integrity).getByTitle("cfgeconomycore.xml: presente")).toBeTruthy();
    expect(within(integrity).getByTitle("db/types.xml: presente")).toBeTruthy();
    expect(within(integrity).getByTitle("storage_1: presente")).toBeTruthy();

    // Troca a pasta selecionada e verifica atualizacao dos badges.
    await user.selectOptions(select, "custom.chernarusplus");
    expect(within(integrity).getByTitle("init.c: presente")).toBeTruthy();
    expect(within(integrity).getByTitle("cfgeconomycore.xml: ausente")).toBeTruthy();
    expect(within(integrity).getByTitle("db/types.xml: presente")).toBeTruthy();
    expect(within(integrity).getByTitle("storage_1: ausente")).toBeTruthy();

    // Verifica aviso explicito de ciclo de vida, storage_1 e link de Backups.
    expect(within(card).getByText(/próximo restart/i)).toBeTruthy();
    expect(within(card).getByText(/não é movido nem apagado automaticamente/i)).toBeTruthy();
    const backupsLink = within(card).getByRole("link", { name: "Backups" });
    expect(backupsLink.getAttribute("href")).toBe("/ops/backups");
  });

  it("bloqueia a troca com aviso explicito quando ha alteracoes nao salvas nos demais campos de configuracao", async () => {
    const user = userEvent.setup();
    renderConfigTab();

    const heading = await screen.findByRole("heading", { name: /Diretório da missão/i });
    const card = heading.closest("section")!;
    const select = await within(card).findByLabelText("Diretório da missão");
    const submitBtn = within(card).getByRole("button", { name: "Alterar diretório da missão" }) as HTMLButtonElement;

    await user.selectOptions(select, "custom.chernarusplus");
    expect(submitBtn.disabled).toBe(false);

    // Suja o formulario geral de parametros.
    const keySelect = screen.getByLabelText("Chave");
    await user.selectOptions(keySelect, "hostname");
    const valInput = screen.getByLabelText("Valor");
    await user.type(valInput, "Novo Nome");

    expect(submitBtn.disabled).toBe(true);
    expect(within(card).getByText(/Salve ou descarte as demais alterações de configuração antes de trocar a missão/i)).toBeTruthy();

    // Ao descartar as alteracoes gerais, destrava o botao de missao.
    await user.click(screen.getByRole("button", { name: "Descartar" }));
    expect(submitBtn.disabled).toBe(false);
    expect(within(card).queryByText(/Salve ou descarte as demais alterações de configuração antes de trocar a missão/i)).toBeNull();
  });

  it("bloqueia a troca e exibe link direto para /content/:slug/publish quando has_content_draft === true", async () => {
    renderConfigTab({ missions: makeMissions({ has_content_draft: true }) });

    const heading = await screen.findByRole("heading", { name: /Diretório da missão/i });
    const card = heading.closest("section")!;

    const submitBtn = (await within(card).findByRole("button", { name: "Alterar diretório da missão" })) as HTMLButtonElement;
    const select = within(card).getByLabelText("Diretório da missão") as HTMLSelectElement;
    expect(submitBtn.disabled).toBe(true);
    expect(select.disabled).toBe(true);

    const publishLink = within(card).getByRole("link", { name: /publicação de conteúdo/i });
    expect(publishLink.getAttribute("href")).toBe("/content/chernarus_1/publish");
  });

  it("aciona withOTP ao confirmar (ADR-08) e exibe aviso de restart pendente apos sucesso", async () => {
    const user = userEvent.setup();
    renderConfigTab();

    const heading = await screen.findByRole("heading", { name: /Diretório da missão/i });
    const card = heading.closest("section")!;
    const select = await within(card).findByLabelText("Diretório da missão");
    await user.selectOptions(select, "custom.chernarusplus");

    const submitBtn = within(card).getByRole("button", { name: "Alterar diretório da missão" });
    await user.click(submitBtn);

    // Modal de MFA aberto pelo withOTP.
    const otpInput = (await screen.findByLabelText("Código TOTP")) as HTMLInputElement;
    // Codigo errado mantem modal aberto com erro inline (ADR-08).
    await user.type(otpInput, "111111");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Código TOTP inválido");
    expect(otpInput.value).toBe("");

    // Codigo correto conclui a alteracao e exibe banner de restart pendente.
    await user.type(otpInput, "654321");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));

    await waitFor(() => {
      expect(within(card).getByText("Restart pendente")).toBeTruthy();
    });
    expect(within(card).getByText(/dayzOffline\.chernarusplus para custom\.chernarusplus/i)).toBeTruthy();
  });

  it("exibe modo somente leitura para Viewer e Moderator e diferencia erro 403 de erro de rede/5xx", async () => {
    // 1. Viewer: modo somente leitura, sem botao de mutacao e select desabilitado.
    renderConfigTab({ role: "viewer" });
    let heading = await screen.findByRole("heading", { name: /Diretório da missão/i });
    let card = heading.closest("section")!;
    expect(await within(card).findByText(/Modo somente leitura/i)).toBeTruthy();
    expect(within(card).queryByRole("button", { name: "Alterar diretório da missão" })).toBeNull();
    expect((within(card).getByLabelText("Diretório da missão") as HTMLSelectElement).disabled).toBe(true);
    cleanup();

    // 2. Moderator: igualmente somente leitura.
    renderConfigTab({ role: "moderator" });
    heading = await screen.findByRole("heading", { name: /Diretório da missão/i });
    card = heading.closest("section")!;
    expect(await within(card).findByText(/Modo somente leitura/i)).toBeTruthy();
    expect(within(card).queryByRole("button", { name: "Alterar diretório da missão" })).toBeNull();
    cleanup();

    // 3. Tratamento explicito de erro 403 (permissao negada no backend) distinto de rede/5xx.
    const user = userEvent.setup();
    renderConfigTab({
      role: "admin",
      onSetMission: () => jsonResp({ error: "permissao insuficiente: exige admin", exit_code: 5 }, 403),
    });
    heading = await screen.findByRole("heading", { name: /Diretório da missão/i });
    card = heading.closest("section")!;
    await user.selectOptions(await within(card).findByLabelText("Diretório da missão"), "custom.chernarusplus");
    await user.click(within(card).getByRole("button", { name: "Alterar diretório da missão" }));

    const err403 = await within(card).findByRole("alert");
    expect(err403.textContent).toContain("Acesso negado (403)");
    expect(err403.textContent).toContain("permissao insuficiente");
  });
});
