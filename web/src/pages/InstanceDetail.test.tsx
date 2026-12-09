import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import { deriveLocalSlug, InstanceDetail } from "./InstanceDetail";
import type { Instance, InstanceMissionsResponse, InstanceModInput, ModFull, RoleName, Settings, UpdatePrecheck } from "../api";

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
      auto_restart: false,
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
    server_cfg: { hostname: "ToxicLoopZ Chernarus", has_password: false, max_players: 60 },
    resources: { cpu_count: 4, limit_fps: 60 },
    mods: [],
  };
}

function makeSettings(
  missionFolder = "dayzOffline.chernarusplus",
  pendingRestart = false,
  opts: { autoRestart?: boolean; hasPassword?: boolean; passwordVer?: number } = {},
): Settings {
  return {
    snapshot: {
      instance: { name: "Chernarus 1", mission_folder: missionFolder, auto_restart: opts.autoRestart ?? false, cpu_count: 4, limit_fps: 60 },
      server_cfg: { hostname: "ToxicLoopZ Chernarus", max_players: 60 },
      secrets: { has_password: opts.hasPassword ?? false, password_ver: opts.passwordVer ?? 0, admin_password_ver: 1, rcon_password_ver: 1 },
    },
    pending_restart: pendingRestart,
    keys: ["auto_restart", "hostname", "max_players", "cpu_count", "limit_fps", "password", "admin_password", "rcon_password"],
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
  autoRestart?: boolean;
  hasPassword?: boolean;
  passwordVer?: number;
  onSetMission?: (body: unknown, otp?: string) => Promise<Response>;
  onGetMissions?: () => Promise<Response>;
  onSetConfig?: (body: { set: string[]; reason?: string }, otp?: string) => Promise<Response>;
}

function renderConfigTab(opts: RenderOpts = {}) {
  const role = opts.role ?? "admin";
  let currentMission = opts.missions?.current ?? "dayzOffline.chernarusplus";
  let pendingRestart = false;
  let autoRestart = opts.autoRestart ?? false;
  let hasPassword = opts.hasPassword ?? false;
  let passwordVer = opts.passwordVer ?? (hasPassword ? 1 : 0);
  let rev = 1;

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
      const inst = makeInstance(pendingRestart);
      inst.runtime.auto_restart = autoRestart;
      inst.server_cfg.has_password = hasPassword;
      return jsonResp(inst);
    }
    if (url.endsWith("/v1/instances/chernarus_1/config") && init?.method === "POST") {
      const otp = (init.headers as Record<string, string> | undefined)?.["X-Ord-OTP"];
      const parsed = init.body ? (JSON.parse(String(init.body)) as { set: string[]; reason?: string }) : { set: [] };
      if (opts.onSetConfig) return opts.onSetConfig(parsed, otp);
      const touchesSecret = parsed.set.some((a) => ["password", "admin_password", "rcon_password"].includes(a.split("=")[0].trim().toLowerCase()));
      if (touchesSecret) {
        if (!otp) return jsonResp({ error: "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", exit_code: 5 }, 403);
        if (otp !== "654321") return jsonResp({ error: "auth: codigo TOTP invalido ou ja usado", exit_code: 5 }, 403);
      }
      for (const a of parsed.set) {
        const idx = a.indexOf("=");
        const k = a.slice(0, idx).trim().toLowerCase();
        const v = a.slice(idx + 1);
        if (k === "auto_restart") {
          autoRestart = v === "true" || v === "1";
        } else if (k === "password") {
          hasPassword = v !== "";
          passwordVer += 1;
          pendingRestart = true;
        } else {
          pendingRestart = true;
        }
      }
      rev += 1;
      return jsonResp({
        rev,
        pending_restart: pendingRestart,
        warnings: [],
        snapshot: makeSettings(currentMission, pendingRestart, { autoRestart, hasPassword, passwordVer }).snapshot,
      });
    }
    if (url.endsWith("/v1/instances/chernarus_1/config")) {
      return jsonResp(makeSettings(currentMission, pendingRestart, { autoRestart, hasPassword, passwordVer }));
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

describe("InstanceDetail — Senha de entrada e Auto restart", () => {
  it("renderiza Senha de entrada logo abaixo do hostname, exige TOTP para definir/remover e nunca exibe o segredo (ADR-05)", async () => {
    const user = userEvent.setup();
    renderConfigTab();

    const table = (await screen.findByRole("heading", { name: "Valores no banco" })).closest(".table-card") as HTMLElement;
    const rows = within(table).getAllByRole("row");
    expect(rows[0].textContent).toContain("hostname");
    expect(rows[1].textContent).toContain("Senha de entrada");
    expect(rows[1].textContent).toContain("password (serverDZ.cfg)");
    expect(rows[1].textContent).toContain("Sem senha");

    const pwInput = within(rows[1]).getByLabelText("Senha de entrada") as HTMLInputElement;
    expect(pwInput.type).toBe("password");
    expect(pwInput.value).toBe("");

    await user.type(pwInput, "MinhaSenha#123");
    // Digitar senha suja o formulario geral e trava a troca de missao.
    const missionBtn = screen.getByRole("button", { name: "Alterar diretório da missão" }) as HTMLButtonElement;
    expect(missionBtn.disabled).toBe(true);

    await user.click(within(rows[1]).getByRole("button", { name: "Definir senha" }));
    const otpInput = await screen.findByLabelText("Código TOTP");
    await user.type(otpInput, "654321");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));

    await waitFor(() => {
      expect(within(rows[1]).getByText(/Definida \(v1\)/)).toBeTruthy();
    });
    expect(pwInput.value).toBe("");
    expect(table.textContent).not.toContain("MinhaSenha#123");

    // Remover senha tambem passa por withOTP e limpa o estado para "Sem senha".
    await user.click(within(rows[1]).getByRole("button", { name: "Remover senha" }));
    const otpInput2 = await screen.findByLabelText("Código TOTP");
    await user.type(otpInput2, "654321");
    await user.click(screen.getByRole("button", { name: "Confirmar" }));

    await waitFor(() => {
      expect(within(rows[1]).getByText("Sem senha")).toBeTruthy();
    });
  });

  it("alterna auto_restart (padrao desligado) sem exigir restart e respeita modo somente leitura", async () => {
    const user = userEvent.setup();
    renderConfigTab();

    const toggle = (await screen.findByRole("switch", { name: /Auto restart no arranque/i })) as HTMLButtonElement;
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    expect(screen.getByText("Desligado (somente manual)")).toBeTruthy();

    await user.click(toggle);
    await waitFor(() => {
      expect(toggle.getAttribute("aria-checked")).toBe("true");
    });
    expect(screen.getByText(/Auto restart no arranque ligado/i)).toBeTruthy();
    cleanup();

    // Viewer: somente leitura (sem switch nem input de senha).
    renderConfigTab({ role: "viewer", hasPassword: true, passwordVer: 3 });
    expect(await screen.findByText(/Definida \(v3\)/)).toBeTruthy();
    expect(screen.queryByLabelText("Senha de entrada")).toBeNull();
    expect(screen.queryByRole("switch", { name: /Auto restart no arranque/i })).toBeNull();
  });

  it("preserva semantica estrita de erro (ADR-08): distingue 403 de 500/rede ao salvar opcoes", async () => {
    const user = userEvent.setup();
    renderConfigTab({
      onSetConfig: () => jsonResp({ error: "permissao insuficiente: exige admin", exit_code: 5 }, 403),
    });

    const toggle = await screen.findByRole("switch", { name: /Auto restart no arranque/i });
    await user.click(toggle);
    const alert403 = await screen.findByRole("alert");
    expect(alert403.textContent).toContain("Acesso negado (403)");
    cleanup();

    renderConfigTab({
      onSetConfig: () => jsonResp({ error: "banco ocupado", exit_code: 1 }, 500),
    });
    const toggle500 = await screen.findByRole("switch", { name: /Auto restart no arranque/i });
    await user.click(toggle500);
    const alert500 = await screen.findByRole("alert");
    expect(alert500.textContent).toContain("Erro do servidor (500)");
  });

  it("expoe Recriar Links no cabecalho e aba Mods, bloqueia quando rodando e mostra resumo + pendentes quando parada", async () => {
    const user = userEvent.setup();
    const renderMods = (status: string, role: RoleName = "admin", onRelink?: () => Promise<Response>) => {
      vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
        if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
        if (url.includes("/api/auth/me")) {
          return jsonResp({
            kind: "user",
            id: `u-${role}`,
            name: role,
            has_totp: true,
            global_role: "none",
            max_role: role,
            instance_roles: { chernarus_1: role },
          });
        }
        if (url.endsWith("/v1/instances/chernarus_1")) {
          const inst = makeInstance(false);
          inst.runtime.status = status;
          inst.runtime.desired_state = status;
          return jsonResp(inst);
        }
        if (url.endsWith("/v1/instances/chernarus_1/relink") && init?.method === "POST") {
          return onRelink
            ? onRelink()
            : jsonResp({
                changes: [
                  { link: "C:\\x\\server\\@100", action: "created", target: "C:\\depot\\mods\\100\\1" },
                  { link: "C:\\x\\server\\@200", action: "retargeted", target: "C:\\depot\\mods\\200\\2" },
                ],
                pending: [{ workshop_id: "300", reason: "not_downloaded" }],
                summary: { created: 1, retargeted: 1, removed: 0, kept: 0, pending: 1 },
              });
        }
        return jsonResp({ message: `unhandled ${url}` }, 404);
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      return render(
        <QueryClientProvider client={qc}>
          <MemoryRouter initialEntries={["/ops/instances/chernarus_1?tab=mods"]}>
            <AuthProvider>
              <DialogsProvider>
                <Routes>
                  <Route path="/ops/instances/:slug" element={<InstanceDetail />} />
                </Routes>
              </DialogsProvider>
            </AuthProvider>
          </MemoryRouter>
        </QueryClientProvider>,
      );
    };

    // Instancia rodando: botoes visiveis para admin mas desabilitados
    renderMods("running", "admin");
    const runningBtns = (await screen.findAllByRole("button", { name: "Recriar Links" })) as HTMLButtonElement[];
    expect(runningBtns).toHaveLength(2);
    expect(runningBtns.every((b) => b.disabled)).toBe(true);
    cleanup();

    // Instancia parada: aciona relink na aba Mods e mostra resumo + pendentes
    renderMods("stopped", "admin");
    const stoppedBtns = (await screen.findAllByRole("button", { name: "Recriar Links" })) as HTMLButtonElement[];
    expect(stoppedBtns.every((b) => !b.disabled)).toBe(true);
    await user.click(stoppedBtns[1]);

    const status = await screen.findByRole("status");
    expect(status.textContent).toMatch(/1 criado\(s\)/);
    expect(status.textContent).toMatch(/1 reconstruído\(s\)/);
    expect(status.textContent).toMatch(/1 pendente\(s\) no depósito/);
    expect(status.textContent).toMatch(/@300/);
    cleanup();

    // Erro 412 / 403 tratados conforme ADR-08
    renderMods("stopped", "admin", () => jsonResp({ error: "permissao insuficiente", exit_code: 5 }, 403));
    const btns403 = await screen.findAllByRole("button", { name: "Recriar Links" });
    await user.click(btns403[0]);
    const alert403 = await screen.findByRole("alert");
    expect(alert403.textContent).toContain("Acesso negado (403)");
  });

  it("permite vincular mod local do deposito e importar com auto-slug sem campo manual, respeitando RBAC e ADR-08", async () => {
    const user = userEvent.setup();
    const appliedPayloads: InstanceModInput[][] = [];

    const renderModsLocal = (opts: {
      globalRole?: RoleName;
      instanceRole?: RoleName;
      onImportLocal?: (body: { slug: string; path: string; name?: string }) => Promise<Response>;
      onApplyMods?: (body: { mods: InstanceModInput[] }) => Promise<Response>;
    }) => {
      const globalRole = opts.globalRole ?? "none";
      const instanceRole = opts.instanceRole ?? "admin";
      vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
        if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
        if (url.includes("/api/auth/me")) {
          return jsonResp({
            kind: "user",
            id: "u-test",
            name: "operador",
            has_totp: true,
            global_role: globalRole,
            max_role: globalRole !== "none" ? globalRole : instanceRole,
            instance_roles: { chernarus_1: instanceRole },
          });
        }
        if (url.endsWith("/v1/instances/chernarus_1")) {
          return jsonResp(makeInstance(false));
        }
        if (url.endsWith("/v1/depot")) {
          return jsonResp([
            {
              workshop_id: "local_meu_mod",
              name: "Meu Mod Local",
              source: "local",
              version: "sha256-abcdef0123456789",
              path: "C:\\ToxicLoopZ\\depot\\mods\\local_meu_mod\\sha256-abcdef0123456789",
              size_bytes: 1024,
              used_by: [],
              collect: false,
            },
          ]);
        }
        if (url.endsWith("/v1/mods/local") && init?.method === "POST") {
          const parsed = init.body ? (JSON.parse(String(init.body)) as { slug: string; path: string; name?: string }) : { slug: "", path: "" };
          return opts.onImportLocal
            ? opts.onImportLocal(parsed)
            : jsonResp({ workshop_id: `local_${parsed.slug}`, version: "sha256-9999999999999999" });
        }
        if (url.endsWith("/v1/instances/chernarus_1/mods") && init?.method === "PUT") {
          const parsed = init.body ? (JSON.parse(String(init.body)) as { mods: InstanceModInput[] }) : { mods: [] };
          appliedPayloads.push(parsed.mods);
          return opts.onApplyMods
            ? opts.onApplyMods(parsed)
            : jsonResp({ added: parsed.mods.length, removed: 0, updated: 0, downloads: [], config_pending_restart: true });
        }
        return jsonResp({ error: `unhandled ${url}` }, 404);
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      return render(
        <QueryClientProvider client={qc}>
          <MemoryRouter initialEntries={["/ops/instances/chernarus_1?tab=mods"]}>
            <AuthProvider>
              <DialogsProvider>
                <Routes>
                  <Route path="/ops/instances/:slug" element={<InstanceDetail />} />
                </Routes>
              </DialogsProvider>
            </AuthProvider>
          </MemoryRouter>
        </QueryClientProvider>,
      );
    };

    // 1. Moderator: nao ve a secao Mod local.
    renderModsLocal({ globalRole: "none", instanceRole: "moderator" });
    expect(await screen.findByText("Mods (-mod)")).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Mod local" })).toBeNull();
    cleanup();

    // 2. Admin apenas de instancia: adiciona do deposito ao rascunho e aplica via PUT.
    renderModsLocal({ globalRole: "none", instanceRole: "admin" });
    const localHeading = await screen.findByRole("heading", { name: "Mod local" });
    const card = localHeading.closest("section")!;
    expect(within(card).queryByRole("button", { name: "Importar e vincular" })).toBeNull();
    await waitFor(() => {
      expect((within(card).getByLabelText("Mod local do depósito") as HTMLSelectElement).value).toBe("local_meu_mod");
    });
    await user.click(within(card).getByRole("button", { name: "Vincular mod local" }));
    const pendingBar = await screen.findByRole("region", { name: "Alterações pendentes de mods" });
    expect(pendingBar.textContent).toContain("1 alteração(ões) pendente(s)");
    await user.click(within(pendingBar).getByRole("button", { name: "Aplicar" }));
    await waitFor(() => expect(appliedPayloads).toHaveLength(1));
    expect(appliedPayloads[0]).toEqual([{ ref: "local_meu_mod", type: "servermod", enabled: true, pinned_version: null }]);
    cleanup();

    // 3. Admin global: nao existe campo manual de slug; deriva automaticamente e trata 403/409/503 (ADR-08).
    let attempt = 0;
    const receivedSlugs: string[] = [];
    renderModsLocal({
      globalRole: "admin",
      instanceRole: "admin",
      onImportLocal: async (body) => {
        attempt += 1;
        receivedSlugs.push(body.slug);
        if (attempt === 1) return jsonResp({ error: "permissao negada" }, 403);
        if (attempt === 2) return jsonResp({ error: "conflito de revisao" }, 409);
        if (attempt === 3) return jsonResp({ error: "indisponivel" }, 503);
        return jsonResp({ workshop_id: `local_${body.slug}`, version: "sha256-7777777777777777" });
      },
    });
    const cardGlobal = (await screen.findByRole("heading", { name: "Mod local" })).closest("section")!;
    expect(within(cardGlobal).queryByLabelText("Slug do mod local")).toBeNull();
    await user.type(within(cardGlobal).getByLabelText("Caminho do mod local"), "D:\\ModsLocais\\Novo Tweaks");
    expect(cardGlobal.textContent).toContain("local_novo_tweaks");
    const importBtn = within(cardGlobal).getByRole("button", { name: "Importar e vincular" });

    await user.click(importBtn);
    expect((await within(cardGlobal).findByRole("alert")).getAttribute("data-error-kind")).toBe("auth");

    await user.click(importBtn);
    expect((await within(cardGlobal).findByRole("alert")).getAttribute("data-error-kind")).toBe("conflict");

    await user.click(importBtn);
    expect((await within(cardGlobal).findByRole("alert")).getAttribute("data-error-kind")).toBe("network");

    await user.click(importBtn);
    const okStatus = await within(cardGlobal).findByRole("status");
    expect(okStatus.textContent).toContain("local_novo_tweaks");
    expect(okStatus.textContent).toContain("sha256-7777777777777777");
    expect(receivedSlugs.every((s) => s === "novo_tweaks")).toBe(true);
    // Mod recem-importado entra no rascunho pendente para confirmar no Aplicar.
    expect(await screen.findByRole("region", { name: "Alterações pendentes de mods" })).toBeTruthy();
  });

  it("acumula alteracoes no rascunho (reordenar, enabled, remover, adicionar), bloqueia Recriar Links, suporta Descartar, links Workshop e preserva rascunho em erro ADR-08", async () => {
    const user = userEvent.setup();
    const initialMods: ModFull[] = [
      {
        workshop_id: "1559212036",
        name: "CF",
        source: "steam",
        type: "mod",
        load_order: 1,
        enabled: true,
        copy_keys: true,
        auto_update: true,
        active_version: "1700000000",
        latest_version: "1700000000",
        pinned_version: null,
        sync_status: "sincronizado",
      },
      {
        workshop_id: "local_custom",
        name: "Custom Local",
        source: "local",
        type: "mod",
        load_order: 2,
        enabled: true,
        copy_keys: true,
        auto_update: false,
        active_version: "sha256-1111111111111111",
        latest_version: "sha256-1111111111111111",
        pinned_version: null,
        sync_status: "local",
      },
    ];

    let applyAttempt = 0;
    let lastApplied: InstanceModInput[] | null = null;
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-admin",
          name: "admin",
          has_totp: true,
          global_role: "admin",
          max_role: "admin",
          instance_roles: { chernarus_1: "admin" },
        });
      }
      if (url.endsWith("/v1/instances/chernarus_1")) {
        const inst = makeInstance(false);
        inst.runtime.status = "stopped";
        inst.runtime.desired_state = "stopped";
        inst.mods = initialMods;
        return jsonResp(inst);
      }
      if (url.endsWith("/v1/depot")) {
        return jsonResp([]);
      }
      if (url.endsWith("/v1/instances/chernarus_1/mods") && init?.method === "PUT") {
        applyAttempt += 1;
        const parsed = init.body ? (JSON.parse(String(init.body)) as { mods: InstanceModInput[] }) : { mods: [] };
        if (applyAttempt === 1) return jsonResp({ error: "permissao negada" }, 403);
        if (applyAttempt === 2) return jsonResp({ error: "conflito" }, 409);
        if (applyAttempt === 3) return jsonResp({ error: "indisponivel" }, 503);
        lastApplied = parsed.mods;
        return jsonResp({ added: 1, removed: 0, updated: 2, downloads: [{ workshop_id: "1564026768", job_id: "J1", deduplicated: false }], config_pending_restart: false });
      }
      return jsonResp({ error: `unhandled ${url}` }, 404);
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/ops/instances/chernarus_1?tab=mods"]}>
          <AuthProvider>
            <DialogsProvider>
              <Routes>
                <Route path="/ops/instances/:slug" element={<InstanceDetail />} />
              </Routes>
            </DialogsProvider>
          </AuthProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    // Link Workshop apenas para mod Steam; mod local sem link.
    const cfLink = (await screen.findByRole("link", { name: "CF" })) as HTMLAnchorElement;
    expect(cfLink.href).toBe("https://steamcommunity.com/sharedfiles/filedetails/?id=1559212036");
    expect(cfLink.target).toBe("_blank");
    expect(cfLink.rel).toContain("noopener");
    expect(screen.getByText("Custom Local")).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Custom Local" })).toBeNull();

    // Desabilita CF -> abre barra de pendencias e bloqueia Recriar Links na aba Mods.
    await user.click(screen.getByLabelText("Habilitar CF"));
    const pending = await screen.findByRole("region", { name: "Alterações pendentes de mods" });
    const relinkBtns = screen.getAllByRole("button", { name: "Recriar Links" }) as HTMLButtonElement[];
    expect(relinkBtns[1].disabled).toBe(true);

    // Descartar restaura o estado original sem chamar API.
    await user.click(within(pending).getByRole("button", { name: "Descartar" }));
    expect(screen.queryByRole("region", { name: "Alterações pendentes de mods" })).toBeNull();
    expect((screen.getByLabelText("Habilitar CF") as HTMLInputElement).checked).toBe(true);
    expect(applyAttempt).toBe(0);

    // Nova edicao: desabilita CF, sobe Custom Local, adiciona 1564026768.
    await user.click(screen.getByLabelText("Habilitar CF"));
    await user.click(screen.getByLabelText("Subir Custom Local"));
    await user.type(screen.getByLabelText("ID ou link do Workshop"), "https://steamcommunity.com/sharedfiles/filedetails/?id=1564026768");
    await user.click(screen.getByRole("button", { name: "Adicionar à lista" }));

    const pending2 = await screen.findByRole("region", { name: "Alterações pendentes de mods" });
    const applyBtn = within(pending2).getByRole("button", { name: "Aplicar" });

    // 403, 409 e 503 preservam o rascunho (ADR-08).
    await user.click(applyBtn);
    expect((await within(pending2).findByRole("alert")).getAttribute("data-error-kind")).toBe("auth");
    await user.click(applyBtn);
    expect((await within(pending2).findByRole("alert")).getAttribute("data-error-kind")).toBe("conflict");
    await user.click(applyBtn);
    expect((await within(pending2).findByRole("alert")).getAttribute("data-error-kind")).toBe("network");

    // 4a tentativa: sucesso 200.
    await user.click(applyBtn);
    await waitFor(() => expect(lastApplied).not.toBeNull());
    expect(lastApplied).toEqual([
      { ref: "local_custom", type: "mod", enabled: true, pinned_version: null },
      { ref: "1559212036", type: "mod", enabled: false, pinned_version: null },
      { ref: "https://steamcommunity.com/sharedfiles/filedetails/?id=1564026768", type: "mod", enabled: true, pinned_version: null },
    ]);
  });

  it("deriveLocalSlug normaliza acentos, cai para caminho e desambigua colisoes dentro de 40 chars", () => {
    const existing = new Set(["local_server_tweaks", "local_server_tweaks_2"]);
    expect(deriveLocalSlug("Server Tweaks", "D:\\Mods\\Outro", existing)).toBe("server_tweaks_3");
    expect(deriveLocalSlug("", "D:\\Mods\\@Ação Especial!", new Set())).toBe("acao_especial");
    expect(deriveLocalSlug("x", "", new Set())).toBe("x_mod");
    expect(deriveLocalSlug("a".repeat(50), "", new Set()).length).toBeLessThanOrEqual(40);
  });
});

describe("InstanceDetail — Pré-checagens antes de apply_update (M4)", () => {
  function renderForPrecheck(opts: {
    status?: string;
    role?: RoleName;
    precheck?: UpdatePrecheck | (() => Promise<Response>);
    onSync?: (body: { immediate: boolean }) => Promise<Response>;
    onDeploy?: () => Promise<Response>;
  }) {
    const status = opts.status ?? "running";
    const role = opts.role ?? "admin";
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: `u-${role}`,
          name: role,
          has_totp: true,
          global_role: "none",
          max_role: role,
          instance_roles: { chernarus_1: role },
        });
      }
      if (url.endsWith("/v1/instances/chernarus_1")) {
        const inst = makeInstance(false);
        inst.runtime.status = status;
        inst.runtime.desired_state = status;
        return jsonResp(inst);
      }
      if (url.endsWith("/v1/instances/chernarus_1/updates/precheck")) {
        if (typeof opts.precheck === "function") return opts.precheck();
        return jsonResp(
          opts.precheck ?? {
            steamcmd_queue: { paused: false, busy: false, active_job_type: "", queued_count: 0 },
            rcon: { ok: true, detail: "conectado" },
            disk: { free_bytes: 25 * 1024 ** 3, sufficient: true, warning: "" },
            ready: true,
            warnings: [],
          },
        );
      }
      if (url.endsWith("/v1/instances/chernarus_1/mods/sync") && init?.method === "POST") {
        const body = init.body ? (JSON.parse(String(init.body)) as { immediate: boolean }) : { immediate: false };
        if (opts.onSync) return opts.onSync(body);
        return jsonResp({ downloads: {}, apply: ["1559212036"], skipped: {}, restart: true, message: "restart seguro assim que os downloads terminarem", immediate: body.immediate });
      }
      if (url.endsWith("/v1/instances/chernarus_1/deploy") && init?.method === "POST") {
        if (opts.onDeploy) return opts.onDeploy();
        return jsonResp({ instance_id: "chernarus_1", job_id: "01JDEPLOYJOB123" }, 202);
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/ops/instances/chernarus_1"]}>
          <AuthProvider>
            <DialogsProvider>
              <Routes>
                <Route path="/ops/instances/:slug" element={<InstanceDetail />} />
              </Routes>
            </DialogsProvider>
          </AuthProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );
  }

  it("exibe pré-checagens (fila livre, RCon OK, disco OK) e permite confirmar apply_update", async () => {
    const user = userEvent.setup();
    let syncCalledWith: { immediate: boolean } | null = null;
    renderForPrecheck({
      onSync: (body) => {
        syncCalledWith = body;
        return jsonResp({ downloads: {}, apply: ["1559212036"], skipped: {}, restart: true, message: "restart seguro iniciado", immediate: body.immediate });
      },
    });

    const openBtn = await screen.findByRole("button", { name: "Aplicar atualização" });
    await user.click(openBtn);

    const dialog = await screen.findByRole("dialog", { name: /Aplicar atualização em Chernarus 1/i });
    expect(await within(dialog).findByText("Livre")).toBeTruthy();
    expect(within(dialog).getByText("conectado")).toBeTruthy();
    expect(within(dialog).getByText(/25 GiB/)).toBeTruthy();

    const confirmBtn = within(dialog).getByRole("button", { name: "Confirmar atualização" }) as HTMLButtonElement;
    expect(confirmBtn.disabled).toBe(false);

    await user.click(confirmBtn);
    await waitFor(() => expect(syncCalledWith).toEqual({ immediate: false }));
    expect((await screen.findByRole("status")).textContent).toContain("restart seguro iniciado");
  });

  it("exibe alerta explícito e bloqueia confirmação quando a fila SteamCMD está pausada (C10)", async () => {
    const user = userEvent.setup();
    renderForPrecheck({
      precheck: {
        steamcmd_queue: { paused: true, busy: false, active_job_type: "", queued_count: 2 },
        rcon: { ok: true, detail: "conectado" },
        disk: { free_bytes: 20 * 1024 ** 3, sufficient: true, warning: "" },
        ready: false,
        warnings: ["Fila SteamCMD esta pausada; retome a fila antes de aplicar atualizacoes."],
      },
    });

    await user.click(await screen.findByRole("button", { name: "Aplicar atualização" }));
    const dialog = await screen.findByRole("dialog");

    expect(await within(dialog).findByText("Pausada")).toBeTruthy();
    expect(within(dialog).getByText(/Bloqueio crítico detectado/i)).toBeTruthy();
    const confirmBtn = within(dialog).getByRole("button", { name: "Confirmar atualização" }) as HTMLButtonElement;
    expect(confirmBtn.disabled).toBe(true);
  });

  it("exibe avisos de fila ocupada por lote e espaço baixo em disco mantendo decisão consciente do admin", async () => {
    const user = userEvent.setup();
    renderForPrecheck({
      precheck: {
        steamcmd_queue: { paused: false, busy: true, active_job_type: "download_mod", queued_count: 3 },
        rcon: { ok: true, detail: "conectado" },
        disk: { free_bytes: 2.5 * 1024 ** 3, sufficient: false, warning: "Espaco livre baixo (< 5 GiB)." },
        ready: true,
        warnings: [
          "Fila SteamCMD ocupada por lote em andamento (download_mod, 2 jobs ativos; 3 aguardando).",
          "Espaco livre baixo (< 5 GiB).",
        ],
      },
    });

    await user.click(await screen.findByRole("button", { name: "Aplicar atualização" }));
    const dialog = await screen.findByRole("dialog");

    expect(await within(dialog).findByText("Ocupada")).toBeTruthy();
    expect(within(dialog).getByText("Espaço baixo")).toBeTruthy();
    expect(within(dialog).getByText(/2,5 GiB/)).toBeTruthy();
    expect(within(dialog).getByText(/download de mod em andamento e 3 job\(s\) na fila/i)).toBeTruthy();
    const confirmBtn = within(dialog).getByRole("button", { name: "Confirmar atualização" }) as HTMLButtonElement;
    expect(confirmBtn.disabled).toBe(false);
  });

  it("exibe RCon indisponível e bloqueia confirmação quando o servidor está rodando sem resposta RCon", async () => {
    const user = userEvent.setup();
    renderForPrecheck({
      precheck: {
        steamcmd_queue: { paused: false, busy: false, active_job_type: "", queued_count: 0 },
        rcon: { ok: false, detail: "sem resposta RCon (timeout)" },
        disk: { free_bytes: 30 * 1024 ** 3, sufficient: true, warning: "" },
        ready: false,
        warnings: ["RCon indisponivel: a parada graciosa falhara."],
      },
    });

    await user.click(await screen.findByRole("button", { name: "Aplicar atualização" }));
    const dialog = await screen.findByRole("dialog");

    expect(await within(dialog).findByText("Indisponível")).toBeTruthy();
    expect(within(dialog).getByText("sem resposta RCon (timeout)")).toBeTruthy();
    const confirmBtn = within(dialog).getByRole("button", { name: "Confirmar atualização" }) as HTMLButtonElement;
    expect(confirmBtn.disabled).toBe(true);
  });

  it("exibe pré-checagens antes de Reimplantar (instância parada), diferencia erros ADR-08 e respeita RBAC", async () => {
    const user = userEvent.setup();

    // 1. Moderator nao ve os botoes de atualizacao/reimplantacao.
    renderForPrecheck({ status: "running", role: "moderator" });
    await screen.findByRole("heading", { name: /ToxicLoopZ Chernarus/i });
    expect(screen.queryByRole("button", { name: "Aplicar atualização" })).toBeNull();
    cleanup();

    // 2. Erro 403 / 503 na pré-checagem separado via data-error-kind (ADR-08).
    let attempt = 0;
    renderForPrecheck({
      status: "stopped",
      role: "admin",
      precheck: () => {
        attempt += 1;
        if (attempt === 1) return jsonResp({ error: "permissao insuficiente: exige admin", exit_code: 5 }, 403);
        if (attempt === 2) return jsonResp({ error: "falha interna", exit_code: 1 }, 503);
        return jsonResp({
          steamcmd_queue: { paused: false, busy: false, active_job_type: "", queued_count: 0 },
          rcon: { ok: true, detail: "instancia parada (RCon nao necessario)" },
          disk: { free_bytes: 15 * 1024 ** 3, sufficient: true, warning: "" },
          ready: true,
          warnings: [],
        });
      },
    });

    await user.click(await screen.findByRole("button", { name: "Reimplantar" }));
    const dialog = await screen.findByRole("dialog", { name: /Reimplantar Chernarus 1/i });
    const alert403 = await within(dialog).findByRole("alert");
    expect(alert403.getAttribute("data-error-kind")).toBe("auth");

    await user.click(within(dialog).getByRole("button", { name: "Reverificar" }));
    await waitFor(() => {
      expect(within(dialog).getByRole("alert").getAttribute("data-error-kind")).toBe("network");
    });

    await user.click(within(dialog).getByRole("button", { name: "Reverificar" }));
    expect(await within(dialog).findByText("instancia parada (RCon nao necessario)")).toBeTruthy();
    await user.click(within(dialog).getByRole("button", { name: "Confirmar reimplantação" }));
    expect((await screen.findByRole("status")).textContent).toMatch(/Reimplantação enfileirada/i);
  });
});
