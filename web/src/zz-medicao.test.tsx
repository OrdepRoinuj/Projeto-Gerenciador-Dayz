// Medicao descartavel (CR-001, §16.4): quantas vezes a barra lateral re-renderiza hoje.
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

let sidebarRenders = 0;
vi.mock("./components/Icon", () => ({
  Icon: ({ name }: { name: string }) => {
    if (name === "logout") sidebarRenders++; // o icone "Sair" so existe no rodape da barra lateral
    return <span data-icon={name} />;
  },
}));

import { AuthProvider } from "./auth";
import { Layout } from "./components/Layout";
import { Overview } from "./pages/Overview";
import { DialogsProvider } from "./components/Dialogs";

const inst = {
  id: "chernarus_1", name: "DIE", mods: [],
  runtime: { status: "running", desired_state: "running", restart_paused: false, crash_count: 0, config_pending_restart: false, last_boot_failure: null,
    pid: 1, pid_started_at: Date.now() - 60_000, last_ready_ms: 80_000, server_branch: "stable", server_build_id: "1", live: null, next_restart_at: Date.now() + 3_600_000 },
  network: { port_slot: 0, game_port: 2302, query_port: 27016, rcon_port: 2310, rcon_bind_ip: "127.0.0.1" },
  server_cfg: { hostname: "DIE", max_players: 60 }, resources: { cpu_count: 4, limit_fps: 200 },
};

function json(body: unknown) {
  return Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }));
}

afterEach(() => vi.unstubAllGlobals());

describe("medicao antes da CR-3", () => {
  it("conta renders da barra lateral", async () => {
    vi.stubGlobal("WebSocket", class { send() {} close() {} });
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return json({ access_token: "t", expires_in: 900 });
      if (url.includes("/api/auth/me")) return json({ kind: "user", id: "u", name: "dono", has_totp: true, global_role: "owner", max_role: "owner", instance_roles: {} });
      if (url.includes("/v1/health")) return json({ version: "0.1.0" });
      if (url.includes("/v1/instances")) return json([inst]);
      return json([]);
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <DialogsProvider>
          <MemoryRouter initialEntries={["/ops/overview"]}>
            <Routes>
              <Route element={<Layout />}>
                <Route path="/ops/overview" element={<Overview />} />
              </Route>
            </Routes>
          </MemoryRouter>
          </DialogsProvider>
        </AuthProvider>
      </QueryClientProvider>,
    );
    await screen.findByText("Visão geral");
    await new Promise((r) => setTimeout(r, 500));
    const base = sidebarRenders;
    await act(async () => {
      await new Promise((r) => setTimeout(r, 3100)); // 3 ticks do relogio da Visao geral
    });
    const duringTicks = sidebarRenders - base;
    const before = sidebarRenders;
    await act(async () => {
      await qc.invalidateQueries({ queryKey: ["instances"] }); // o que um evento de instancia do WebSocket faz
      await new Promise((r) => setTimeout(r, 200));
    });
    const onEvent = sidebarRenders - before;
    const before2 = sidebarRenders;
    inst.runtime.status = "stopping";
    await act(async () => {
      await qc.invalidateQueries({ queryKey: ["instances"] }); // evento que muda o status
      await new Promise((r) => setTimeout(r, 200));
    });
    console.log(`MEDICAO total=${sidebarRenders}, evento que muda dados=${sidebarRenders - before2}`);
    console.log(`MEDICAO renders da barra lateral: durante 3 ticks=${duringTicks}, por evento de instancia=${onEvent}`);
    expect(duringTicks).toBe(0);
    expect(onEvent).toBe(0);
  }, 15000);
});
