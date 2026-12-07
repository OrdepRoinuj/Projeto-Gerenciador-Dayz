import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import { Depot } from "./Depot";
import type { DepotVersion, RoleName } from "../api";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

function makeVersions(): DepotVersion[] {
  return [
    {
      workshop_id: "1559212036",
      name: "CF",
      source: "steam",
      version: "1700000000",
      path: "C:\\ToxicLoopZ\\depot\\mods\\1559212036\\1700000000",
      size_bytes: 12 * 1024 * 1024,
      used_by: ["chernarus_1"],
      collect: false,
      remote_updated_at: 1800000000000,
      remote_status: "ok",
      last_checked_at: Date.now() - 60_000,
      update_available: true,
    },
    {
      workshop_id: "1564026768",
      name: "Community-Online-Tools",
      source: "steam",
      version: "1750000000",
      path: "C:\\ToxicLoopZ\\depot\\mods\\1564026768\\1750000000",
      size_bytes: 8 * 1024 * 1024,
      used_by: ["chernarus_1"],
      collect: false,
      remote_updated_at: 1750000000000,
      remote_status: "ok",
      last_checked_at: Date.now() - 60_000,
      update_available: false,
    },
    {
      workshop_id: "local_custom",
      name: "Custom Local",
      source: "local",
      version: "sha256-abcdef0123456789",
      path: "C:\\ToxicLoopZ\\depot\\mods\\local_custom\\sha256-abcdef0123456789",
      size_bytes: 2 * 1024 * 1024,
      used_by: [],
      collect: false,
      update_available: false,
    },
  ];
}

interface RenderOpts {
  globalRole?: RoleName;
  versions?: DepotVersion[];
  onCheck?: () => Promise<Response>;
  onUpdateOne?: (id: string) => Promise<Response>;
  onUpdatePending?: () => Promise<Response>;
}

function renderDepot(opts: RenderOpts = {}) {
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
    if (url.endsWith("/v1/depot") && (!init?.method || init.method === "GET")) {
      return jsonResp(opts.versions ?? makeVersions());
    }
    if (url.endsWith("/v1/mods/check") && init?.method === "POST") {
      return opts.onCheck
        ? opts.onCheck()
        : jsonResp([
            { workshop_id: "1559212036", name: "CF", remote_status: "ok", remote_updated: 1800000000, latest_local: "1700000000", download: true },
          ]);
    }
    const updOne = url.match(/\/v1\/mods\/([^/]+)\/update$/);
    if (updOne && init?.method === "POST") {
      return opts.onUpdateOne
        ? opts.onUpdateOne(updOne[1])
        : jsonResp({ workshop_id: updOne[1], name: "CF", job_id: "job_upd_1", deduplicated: false }, 202);
    }
    if (url.endsWith("/v1/mods/update-pending") && init?.method === "POST") {
      return opts.onUpdatePending
        ? opts.onUpdatePending()
        : jsonResp({
            enqueued: [{ workshop_id: "1559212036", name: "CF", job_id: "job_batch_1", deduplicated: false }],
            deduplicated: [],
            skipped: {},
          }, 202);
    }
    return jsonResp({ error: `unhandled ${url}` }, 404);
  });

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/ops/depot"]}>
        <AuthProvider>
          <DialogsProvider>
            <Routes>
              <Route path="/ops/depot" element={<Depot />} />
              <Route path="/ops/queue" element={<div data-testid="queue-page">Fila</div>} />
            </Routes>
          </DialogsProvider>
        </AuthProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("Depot — Atualizar Mod (individual e em lote)", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("oculta acoes de mutacao para papeis nao-admin", async () => {
    renderDepot({ globalRole: "moderator" });
    expect(await screen.findByText("CF")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Verificar Workshop" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Atualizar pendentes/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "Atualizar" })).toBeNull();
  });

  it("permite verificar Workshop, atualizar mod individual (com deduplicacao) e atualizar pendentes em lote", async () => {
    const user = userEvent.setup();
    let oneCalls = 0;
    renderDepot({
      globalRole: "admin",
      onUpdateOne: async (id) => {
        oneCalls += 1;
        return jsonResp({ workshop_id: id, name: "CF", job_id: "job_cf_1", deduplicated: oneCalls > 1 }, 202);
      },
    });

    expect(await screen.findByText("Atualização disponível")).toBeTruthy();

    // Verifica Workshop
    await user.click(screen.getByRole("button", { name: "Verificar Workshop" }));
    const checkStatus = await screen.findByRole("status");
    expect(checkStatus.textContent).toMatch(/1 com atualização disponível/);

    // Atualiza mod individual (CF) -> novo job e depois deduplicado
    const cfRow = screen.getByText("CF").closest("tr")!;
    await user.click(within(cfRow).getByRole("button", { name: "Atualizar" }));
    expect((await screen.findByRole("status")).textContent).toMatch(/job job_cf_1/);
    expect(screen.getByRole("link", { name: /Abrir Fila SteamCMD/ })).toBeTruthy();

    await user.click(within(cfRow).getByRole("button", { name: "Atualizar" }));
    expect((await screen.findByRole("status")).textContent).toMatch(/já estava na fila/);

    // Atualiza pendentes em lote
    await user.click(screen.getByRole("button", { name: "Atualizar pendentes (1)" }));
    expect((await screen.findByRole("status")).textContent).toMatch(/1 enfileirado\(s\)/);
  });

  it("diferencia 403 (acesso restrito), 409 (conflito) e 503 (servico indisponivel) conforme ADR-08", async () => {
    const user = userEvent.setup();
    let attempt = 0;
    renderDepot({
      globalRole: "admin",
      onUpdatePending: async () => {
        attempt += 1;
        if (attempt === 1) return jsonResp({ error: "permissao negada" }, 403);
        if (attempt === 2) return jsonResp({ error: "conflito de operacao" }, 409);
        return jsonResp({ error: "daemon indisponivel" }, 503);
      },
    });

    const btn = await screen.findByRole("button", { name: "Atualizar pendentes (1)" });

    await user.click(btn);
    const err403 = await screen.findByRole("alert");
    expect(err403.getAttribute("data-error-kind")).toBe("auth");
    expect(err403.textContent).toMatch(/Acesso restrito/);

    await user.click(btn);
    const err409 = await screen.findByRole("alert");
    expect(err409.getAttribute("data-error-kind")).toBe("conflict");
    expect(err409.textContent).toMatch(/Conflito/);

    await user.click(btn);
    const err503 = await screen.findByRole("alert");
    expect(err503.getAttribute("data-error-kind")).toBe("network");
    expect(err503.textContent).toMatch(/Serviço indisponível/);
  });
});
