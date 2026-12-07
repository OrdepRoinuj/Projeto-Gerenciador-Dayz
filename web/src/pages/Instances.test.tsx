import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import { Instances } from "./Instances";
import type { Instance, OmegaPreview, RoleName } from "../api";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

function makePreview(overrides: Partial<OmegaPreview> = {}): OmegaPreview {
  return {
    source_path: "C:\\Dayz\\OmegaManager\\servers\\1",
    layout: "server",
    needs_selection: false,
    suggested_slug: "ordep_playground",
    slug: "ordep_playground",
    slug_ok: true,
    name: "Ordep Playground",
    map: "deerisle",
    mission_template: "empty.deerisle",
    mission_folder: "ord.deerisle",
    mission_found: true,
    mission_files: 12,
    mission_bytes: 20480,
    ports: {
      detected: { game: 2302, query: 27016, rcon: 0 },
      suggested: { game: 2402, query: 27026, rcon: 2410 },
      conflicts: [{ port: 2302, role: "game", instance: "chernarus_1" }],
    },
    storage: { found: true, dir: "storage_1", files: 5, bytes: 4096 },
    profiles: { found: true, dir: "profiles", files: 8, bytes: 8192 },
    max_players: 40,
    instance_id: 1,
    has_join_password: true,
    has_admin_password: true,
    extra_keys: 2,
    extra_flags: ["-dologs"],
    auto_restart: false,
    mods: [
      {
        directory: "@CF",
        workshop_id: "1559212036",
        kind: "steam",
        type: "mod",
        enabled: true,
        auto_update: true,
        dir_found: true,
        in_depot: true,
        version: "1700000000",
        action: "link",
      },
      {
        directory: "@Deerisle",
        workshop_id: "1602372402",
        kind: "steam",
        type: "mod",
        enabled: true,
        auto_update: true,
        dir_found: true,
        in_depot: false,
        action: "download",
      },
    ],
    warnings: ["pare o servidor no Omega Manager antes de importar"],
    ...overrides,
  };
}

interface RenderOpts {
  globalRole?: RoleName;
  instances?: Instance[];
  onRelink?: (id: string) => Promise<Response>;
  onPreview?: (body: unknown) => Promise<Response>;
  onImport?: (body: unknown, otp?: string) => Promise<Response>;
}

function renderInstances(opts: RenderOpts = {}) {
  const globalRole = opts.globalRole ?? "admin";
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
    if (url.includes("/api/auth/me")) {
      return jsonResp({
        kind: "user",
        id: `u-${globalRole}`,
        name: globalRole,
        has_totp: true,
        global_role: globalRole,
        max_role: globalRole,
        instance_roles: {},
      });
    }
    if (url.endsWith("/v1/instances") && (!init?.method || init.method === "GET")) {
      return jsonResp(opts.instances ?? []);
    }
    const relinkMatch = url.match(/\/v1\/instances\/([^/]+)\/relink$/);
    if (relinkMatch && init?.method === "POST") {
      return opts.onRelink
        ? opts.onRelink(relinkMatch[1])
        : jsonResp({
            changes: [{ link: "C:\\x\\server\\@1", action: "created", target: "C:\\depot\\mods\\1\\10" }],
            pending: [{ workshop_id: "2", reason: "not_downloaded" }],
            summary: { created: 1, retargeted: 0, removed: 0, kept: 0, pending: 1 },
          });
    }
    if (url.endsWith("/v1/instances/migrate/omega/preview") && init?.method === "POST") {
      const body = init.body ? JSON.parse(String(init.body)) : {};
      return opts.onPreview ? opts.onPreview(body) : jsonResp(makePreview());
    }
    if (url.endsWith("/v1/instances/migrate/omega") && init?.method === "POST") {
      const body = init.body ? JSON.parse(String(init.body)) : {};
      const headers = new Headers(init.headers);
      const otp = headers.get("X-Ord-OTP") ?? undefined;
      return opts.onImport
        ? opts.onImport(body, otp)
        : jsonResp({
            id: "ordep_playground",
            job_id: "job_1",
            ports: { game: 2402, query: 27026, rcon: 2410 },
            mods_linked: 2,
            local_imported: 0,
            download_jobs: ["job_dl_1"],
            storage_copied: true,
            profiles_copied: true,
            warnings: [],
          }, 202);
    }
    return jsonResp({ message: `unhandled ${url}` }, 404);
  });

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <DialogsProvider>
          <MemoryRouter initialEntries={["/ops/instances"]}>
            <Routes>
              <Route path="/ops/instances" element={<Instances />} />
              <Route path="/ops/instances/:id" element={<div data-testid="inst-detail">Detalhe da instância</div>} />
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

describe("Instances — Migrar do Omega Manager", () => {
  it("oculta o botão de migração para papéis abaixo de Admin", async () => {
    renderInstances({ globalRole: "moderator" });
    await screen.findByText("Nenhuma instância.");
    expect(screen.queryByRole("button", { name: "Migrar do Omega Manager" })).toBeNull();
  });

  it("permite pré-visualizar, manter modal OTP aberto em erro e concluir migração com TOTP válido", async () => {
    const user = userEvent.setup();
    const importCalls: Array<{ body: unknown; otp?: string }> = [];

    renderInstances({
      globalRole: "admin",
      onPreview: async (body) => {
        const req = body as { source_path: string };
        if (req.source_path === "C:\\Dayz\\OmegaManager") {
          return jsonResp(
            makePreview({
              source_path: "C:\\Dayz\\OmegaManager",
              layout: "manager_root",
              needs_selection: true,
              candidates: ["C:\\Dayz\\OmegaManager\\servers\\1"],
            }),
          );
        }
        return jsonResp(makePreview());
      },
      onImport: async (body, otp) => {
        importCalls.push({ body, otp });
        if (!otp) return jsonResp({ error: "acao exige codigo TOTP" }, 403);
        if (otp !== "654321") return jsonResp({ error: "codigo TOTP invalido" }, 403);
        return jsonResp(
          {
            id: "ordep_playground",
            job_id: "job_1",
            ports: { game: 2402, query: 27026, rcon: 2410 },
            mods_linked: 2,
            local_imported: 0,
            download_jobs: ["job_dl_1"],
            storage_copied: false,
            profiles_copied: true,
            warnings: [],
          },
          202,
        );
      },
    });

    const openBtn = await screen.findByRole("button", { name: "Migrar do Omega Manager" });
    await user.click(openBtn);

    const dialog = screen.getByRole("dialog", { name: "Migrar do Omega Manager" });
    const pathInput = within(dialog).getByLabelText("Caminho da pasta do Omega Manager");
    await user.type(pathInput, "C:\\Dayz\\OmegaManager");
    await user.click(within(dialog).getByRole("button", { name: "Inspecionar" }));

    // Seleciona o candidato listado da raiz do Omega Manager
    const candBtn = await within(dialog).findByRole("button", { name: "C:\\Dayz\\OmegaManager\\servers\\1" });
    await user.click(candBtn);

    // Verifica resumo de pré-visualização (missão, conflito de porta, mods)
    await within(dialog).findByText(/empty\.deerisle/);
    expect(within(dialog).getByText(/Conflito nas portas detectadas/)).toBeTruthy();
    expect(within(dialog).getByText("No depósito")).toBeTruthy();
    expect(within(dialog).getByText("Download SteamCMD")).toBeTruthy();

    // Desmarca persistência para validar envio de include_storage=false
    const storageCheck = within(dialog).getByLabelText(/Incluir persistência/);
    await user.click(storageCheck);

    await user.click(within(dialog).getByRole("button", { name: "Confirmar e migrar (TOTP)" }));

    // Modal de MFA abre e permanece aberto em TOTP inválido (ADR-08)
    const mfaDialog = await screen.findByRole("dialog", { name: "Confirme com MFA" });
    const otpInput = within(mfaDialog).getByLabelText("Código TOTP");
    await user.type(otpInput, "111111");
    await user.click(within(mfaDialog).getByRole("button", { name: "Confirmar" }));

    const otpAlert = await within(mfaDialog).findByRole("alert");
    expect(otpAlert.textContent).toMatch(/Código TOTP inválido/);

    // TOTP válido conclui e navega para a instância criada
    await user.type(otpInput, "654321");
    await user.click(within(mfaDialog).getByRole("button", { name: "Confirmar" }));

    await screen.findByTestId("inst-detail");
    expect(importCalls).toHaveLength(3);
    expect((importCalls[2].body as { include_storage: boolean }).include_storage).toBe(false);
    expect(importCalls[2].otp).toBe("654321");
  });

  it("diferencia erro 403 (acesso restrito) de falha 503 (indisponível) na pré-visualização (ADR-08)", async () => {
    const user = userEvent.setup();
    let attempt = 0;

    renderInstances({
      globalRole: "admin",
      onPreview: async () => {
        attempt += 1;
        if (attempt === 1) return jsonResp({ error: "permissao negada" }, 403);
        return jsonResp({ error: "daemon indisponivel" }, 503);
      },
    });

    await user.click(await screen.findByRole("button", { name: "Migrar do Omega Manager" }));
    const dialog = screen.getByRole("dialog", { name: "Migrar do Omega Manager" });
    await user.type(within(dialog).getByLabelText("Caminho da pasta do Omega Manager"), "C:\\Dayz\\OmegaManager\\servers\\1");

    await user.click(within(dialog).getByRole("button", { name: "Inspecionar" }));
    const err403 = await within(dialog).findByRole("alert");
    expect(err403.getAttribute("data-error-kind")).toBe("auth");
    expect(err403.textContent).toMatch(/Acesso restrito/);

    await user.click(within(dialog).getByRole("button", { name: "Inspecionar" }));
    await waitFor(() => {
      const err503 = within(dialog).getByRole("alert");
      expect(err503.getAttribute("data-error-kind")).toBe("network");
      expect(err503.textContent).toMatch(/Serviço indisponível/);
    });
  });

  it("expoe Recriar Links apenas para admin+, desabilita quando rodando e exibe resumo quando parada", async () => {
    const user = userEvent.setup();
    const makeRowInst = (id: string, name: string, status: string): Instance => ({
      id,
      name,
      runtime: {
        status,
        desired_state: status,
        auto_restart: false,
        restart_paused: false,
        crash_count: 0,
        config_pending_restart: false,
        last_boot_failure: null,
        pid: status === "running" ? 100 : null,
        pid_started_at: null,
        last_ready_ms: null,
        server_branch: "stable",
        server_build_id: "1",
        live: null,
        next_restart_at: null,
      },
      network: { port_slot: 0, game_port: 2302, query_port: 27016, rcon_port: 2310, rcon_bind_ip: "127.0.0.1" },
      server_cfg: { hostname: name, has_password: false, max_players: 60 },
      resources: { cpu_count: 4, limit_fps: 60 },
      mods: [],
    });

    // Moderator nao ve o botao de Recriar Links
    renderInstances({ globalRole: "moderator", instances: [makeRowInst("srv_stop", "Srv Parado", "stopped")] });
    expect(await screen.findByText("Srv Parado")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Recriar Links/ })).toBeNull();
    cleanup();

    // Admin ve desabilitado quando rodando e ativo quando parada
    const relinkCalls: string[] = [];
    renderInstances({
      globalRole: "admin",
      instances: [makeRowInst("srv_run", "Srv Rodando", "running"), makeRowInst("srv_stop", "Srv Parado", "stopped")],
      onRelink: async (id) => {
        relinkCalls.push(id);
        return jsonResp({
          changes: [{ link: "C:\\x\\server\\@1", action: "created", target: "C:\\depot\\mods\\1\\10" }],
          pending: [{ workshop_id: "2", reason: "not_downloaded" }],
          summary: { created: 1, retargeted: 0, removed: 0, kept: 0, pending: 1 },
        });
      },
    });

    const btnRun = (await screen.findByRole("button", { name: "Recriar Links Srv Rodando" })) as HTMLButtonElement;
    expect(btnRun.disabled).toBe(true);

    const btnStop = screen.getByRole("button", { name: "Recriar Links Srv Parado" }) as HTMLButtonElement;
    expect(btnStop.disabled).toBe(false);
    await user.click(btnStop);

    const status = await screen.findByRole("status");
    expect(status.textContent).toMatch(/1 criado\(s\)/);
    expect(status.textContent).toMatch(/1 pendente\(s\) no depósito/);
    expect(relinkCalls).toEqual(["srv_stop"]);
  });
});
