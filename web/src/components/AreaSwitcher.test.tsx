import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

let sidebarRenders = 0;
let switcherRenders = 0;
vi.mock("./Icon", () => ({
  Icon: ({ name }: { name: string }) => {
    if (name === "logout") sidebarRenders++;
    if (name === "menu") switcherRenders++;
    return <span data-icon={name} />;
  },
}));

import { areas } from "../nav";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "./Dialogs";
import { AreaSwitcher } from "./AreaSwitcher";
import { BrandLogo } from "./BrandLogo";
import { DaemonUptime, RestartCountdown } from "./ClockLeaves";
import { Layout } from "./Layout";
import { Overview } from "../pages/Overview";

function jsonResp(body: unknown) {
  return Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }));
}

function LocationProbe() {
  const loc = useLocation();
  return <output data-testid="loc">{loc.pathname}</output>;
}

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
  sidebarRenders = 0;
  switcherRenders = 0;
});

describe("AreaSwitcher, BrandLogo e Arquitetura Anti-Flicker (T-44 / T-45)", () => {
  it("T-44: monta Layout + Overview reais, mantem AreaSwitcher aberto por 10 s com 0 re-renders e preserva foco", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    const baseNow = new Date("2026-12-01T12:00:00Z").getTime();
    vi.setSystemTime(baseNow);

    const inst = {
      id: "chernarus_1",
      name: "DIE",
      mods: [],
      runtime: {
        status: "running",
        desired_state: "running",
        restart_paused: false,
        crash_count: 0,
        config_pending_restart: false,
        last_boot_failure: null,
        pid: 100,
        pid_started_at: baseNow - 5_000,
        last_ready_ms: 80_000,
        server_branch: "stable",
        server_build_id: "1",
        live: null,
        next_restart_at: baseNow + 3_600_000,
      },
      network: { port_slot: 0, game_port: 2302, query_port: 27016, rcon_port: 2310, rcon_bind_ip: "127.0.0.1" },
      server_cfg: { hostname: "DIE", max_players: 60 },
      resources: { cpu_count: 4, limit_fps: 200 },
    };

    vi.stubGlobal("WebSocket", class { send() {} close() {} });
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "t", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({ kind: "user", id: "u", name: "dono", has_totp: true, global_role: "owner", max_role: "owner", instance_roles: {} });
      }
      if (url.includes("/v1/health")) return jsonResp({ version: "0.1.0" });
      if (url.includes("/v1/service/status")) return jsonResp({ subsystems: [] });
      if (url.includes("/v1/instances")) return jsonResp([inst]);
      return jsonResp([]);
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

    // Aguarda Overview e contadores reais aparecerem no DOM
    await screen.findByText("Visão geral");
    await screen.findByText("01:00:00");
    await screen.findByText("5s");

    // Abre o dropdown do AreaSwitcher dentro do Layout real
    const trigger = screen.getByRole("button", { name: /Infra & Operações/i });
    fireEvent.click(trigger);
    expect(screen.getByRole("menu", { name: "Selecionar área" })).toBeTruthy();

    const activeBefore = document.activeElement;
    expect(activeBefore?.getAttribute("role")).toBe("menuitemradio");

    const beforeSidebar = sidebarRenders;
    const beforeSwitcher = switcherRenders;

    // Avanca 10 passos de 1 s cada
    for (let i = 0; i < 10; i++) {
      act(() => {
        vi.advanceTimersByTime(1000);
      });
    }

    // (a) Atualizacao real do DOM nos contadores de Overview
    expect(screen.getByText("00:59:50")).toBeTruthy();
    expect(screen.getByText("15s")).toBeTruthy();

    // (b) 0 re-renderizacoes extras em Sidebar e AreaSwitcher
    expect(sidebarRenders - beforeSidebar).toBe(0);
    expect(switcherRenders - beforeSwitcher).toBe(0);

    // (c) Dropdown continua aberto e document.activeElement preservado
    expect(screen.getByRole("menu", { name: "Selecionar área" })).toBeTruthy();
    expect(document.activeElement).toBe(activeBefore);
  });

  it("useClockSecond limpa o setInterval ao desmontar o ultimo assinante e nao agenda timer para valores nulos", () => {
    vi.useFakeTimers();
    const baseNow = new Date("2026-12-01T12:00:00Z").getTime();
    vi.setSystemTime(baseNow);

    // Valores nulos nao assinam o relogio -> 0 timers ativos
    const nullView = render(
      <>
        <RestartCountdown targetMs={null} />
        <DaemonUptime startedAt={null} />
      </>,
    );
    expect(vi.getTimerCount()).toBe(0);
    nullView.unmount();

    // Dois assinantes compartilham 1 unico setInterval
    const view = render(
      <>
        <RestartCountdown targetMs={baseNow + 60_000} />
        <DaemonUptime startedAt={baseNow - 10_000} />
      </>,
    );
    expect(vi.getTimerCount()).toBe(1);

    // Remove o primeiro assinante: timer permanece ativo para o segundo
    view.rerender(<DaemonUptime startedAt={baseNow - 10_000} />);
    expect(vi.getTimerCount()).toBe(1);

    // Desmonta o ultimo assinante: timer e limpo
    view.unmount();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("T-45: renderiza logo oficial ORD Modding e preserva ToxicLoopZ sem 'DIE · Divisão ADM' (omite versao quando ausente)", () => {
    const { container, rerender } = render(<BrandLogo version="0.1.0" />);

    const img = screen.getByAltText("ToxicLoopZ — ORD Modding") as HTMLImageElement;
    expect(img.getAttribute("src")).toContain("logo-ordmodding-256");
    expect(img.getAttribute("width")).toBe("112");
    expect(img.getAttribute("height")).toBe("112");

    const nameEl = container.querySelector(".brand-name");
    expect(nameEl?.textContent).toBe("ToxicLoopZ");
    expect(nameEl?.textContent).not.toBe("TOXICLOOPZ");

    expect(screen.queryByText(/Divisão ADM/i)).toBeNull();
    expect(screen.getByText("by OrdepRoinuj")).toBeTruthy();

    const verEl = screen.getByText("v0.1.0");
    expect(verEl.className).toContain("mono");

    // Sem versao (ex.: tela de login): omite o badge de versao
    rerender(<BrandLogo />);
    expect(container.querySelector(".brand-version")).toBeNull();
  });

  it("renderiza variante compacta do BrandLogo com asset ORD Modding e dimensoes 44x44", () => {
    const { container } = render(<BrandLogo version="1.0.0-alpha.1" compact />);
    expect(container.querySelector(".brand.brand-compact")).not.toBeNull();

    const img = screen.getByAltText("ToxicLoopZ — ORD Modding") as HTMLImageElement;
    expect(img.getAttribute("src")).toContain("logo-ordmodding-256");
    expect(img.getAttribute("width")).toBe("44");
    expect(img.getAttribute("height")).toBe("44");
    expect(screen.getByText("v1.0.0-alpha.1")).toBeTruthy();
  });

  it("T-45: dropdown exibe apenas as 2 areas, fecha com Esc (devolvendo foco) e clique fora", async () => {
    const user = userEvent.setup();
    const onSelectArea = vi.fn();
    render(
      <div>
        <AreaSwitcher areas={areas} currentArea="ops" onSelectArea={onSelectArea} />
        <button type="button">fora</button>
      </div>,
    );

    const trigger = screen.getByRole("button", { name: /Infra & Operações/i });
    await user.click(trigger);

    const menu = screen.getByRole("menu", { name: "Selecionar área" });
    const items = screen.getAllByRole("menuitemradio");
    expect(items).toHaveLength(2);
    expect(items.map((el) => el.textContent?.replace("atual", "").trim())).toEqual([
      "Infra & Operações",
      "Editor de Conteúdo",
    ]);
    // Nao lista subtelas nem cria overlay de tela cheia
    expect(menu.textContent).not.toContain("Fila SteamCMD");
    expect(menu.textContent).not.toContain("Loot (types.xml)");
    expect(document.querySelector(".menu-backdrop")).toBeNull();

    // Esc fecha e devolve o foco ao botao
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(trigger);

    // Clique fora tambem fecha
    await user.click(trigger);
    expect(screen.getByRole("menu")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "fora" }));
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("T-45: preserva o slug da instancia ao alternar entre areas e aplica RBAC para Moderator", async () => {
    const user = userEvent.setup();
    const fetchedUrls: string[] = [];

    vi.stubGlobal("WebSocket", class { send() {} close() {} });
    vi.stubGlobal("fetch", (url: string) => {
      fetchedUrls.push(url);
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "t", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-mod",
          name: "mod1",
          has_totp: false,
          global_role: "moderator",
          max_role: "moderator",
          instance_roles: { livonia_2: "moderator" },
        });
      }
      if (url.includes("/v1/health")) return jsonResp({ version: "0.2.0" });
      if (url.includes("/v1/instances")) {
        return jsonResp([
          { id: "chernarus_1", name: "Chernarus" },
          { id: "livonia_2", name: "Livonia" },
        ]);
      }
      return jsonResp([]);
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/content/livonia_2/types"]}>
            <Routes>
              <Route element={<Layout />}>
                <Route path="/ops/overview" element={<LocationProbe />} />
                <Route path="/content/:slug/types" element={<LocationProbe />} />
              </Route>
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>,
    );

    await waitFor(() => expect(screen.getByTestId("loc").textContent).toBe("/content/livonia_2/types"));

    // Alterna para Infra & Operacoes
    await user.click(screen.getByRole("button", { name: /Editor de Conteúdo/i }));
    await user.click(screen.getByRole("menuitemradio", { name: /Infra & Operações/i }));
    await waitFor(() => expect(screen.getByTestId("loc").textContent).toBe("/ops/overview"));

    // Volta para Editor de Conteudo e preserva o slug livonia_2
    await user.click(screen.getByRole("button", { name: /Infra & Operações/i }));
    await user.click(screen.getByRole("menuitemradio", { name: /Editor de Conteúdo/i }));
    await waitFor(() => expect(screen.getByTestId("loc").textContent).toBe("/content/livonia_2/types"));

    // Moderator nao dispara GET /v1/service/status nem tem link clicavel para /ops/services no rodape
    expect(fetchedUrls.some((u) => u.includes("/v1/service/status"))).toBe(false);
    expect(screen.queryByRole("link", { name: /ordd/i })).toBeNull();
  });

  it("RBAC: Viewer nao chama /v1/service/status e tem rodape estatico", async () => {
    const fetchedUrls: string[] = [];

    vi.stubGlobal("WebSocket", class { send() {} close() {} });
    vi.stubGlobal("fetch", (url: string) => {
      fetchedUrls.push(url);
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "t", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-view",
          name: "view1",
          has_totp: false,
          global_role: "viewer",
          max_role: "viewer",
          instance_roles: { chernarus_1: "viewer" },
        });
      }
      if (url.includes("/v1/health")) return jsonResp({ version: "0.2.0" });
      if (url.includes("/v1/instances")) return jsonResp([{ id: "chernarus_1", name: "Chernarus" }]);
      return jsonResp([]);
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/ops/overview"]}>
            <Routes>
              <Route element={<Layout />}>
                <Route path="/ops/overview" element={<LocationProbe />} />
              </Route>
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>,
    );

    await screen.findByText(/ordd · /i);
    expect(fetchedUrls.some((u) => u.includes("/v1/service/status"))).toBe(false);
    expect(screen.queryByRole("link", { name: /ordd/i })).toBeNull();
    expect(screen.queryByText(/Subsistemas pausados:/i)).toBeNull();
  });

  it("RBAC: Admin+ tem rodape clicavel para /ops/services e exibe banner de subsistemas pausados fora de /ops/services", async () => {
    const user = userEvent.setup();
    const fetchedUrls: string[] = [];

    vi.stubGlobal("WebSocket", class { send() {} close() {} });
    vi.stubGlobal("fetch", (url: string) => {
      fetchedUrls.push(url);
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "t", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-admin",
          name: "admin1",
          has_totp: true,
          global_role: "admin",
          max_role: "admin",
          instance_roles: {},
        });
      }
      if (url.includes("/v1/health")) return jsonResp({ version: "0.2.0" });
      if (url.includes("/v1/service/status")) {
        return jsonResp({
          subsystems: [
            { id: "scheduler", name: "Scheduler", status: "stopped" },
            { id: "metrics", name: "Metrics", status: "running" },
          ],
        });
      }
      if (url.includes("/v1/instances")) return jsonResp([{ id: "chernarus_1", name: "Chernarus" }]);
      return jsonResp([]);
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/ops/overview"]}>
            <Routes>
              <Route element={<Layout />}>
                <Route path="/ops/overview" element={<LocationProbe />} />
                <Route path="/ops/services" element={<LocationProbe />} />
              </Route>
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>,
    );

    // Banner global aparece em /ops/overview listando o subsistema pausado
    const banner = await screen.findByRole("alert");
    expect(banner.textContent).toContain("Subsistemas pausados:");
    expect(banner.textContent).toContain("scheduler");
    expect(fetchedUrls.some((u) => u.includes("/v1/service/status"))).toBe(true);

    // Rodape e link clicavel para /ops/services
    const footerLink = screen.getByRole("link", { name: /ordd · /i });
    expect(footerLink.getAttribute("href")).toBe("/ops/services");

    // Ao navegar para /ops/services, banner global nao duplica o alerta interno da tela
    await user.click(footerLink);
    await waitFor(() => expect(screen.getByTestId("loc").textContent).toBe("/ops/services"));
    expect(screen.queryByText(/Subsistemas pausados:/i)).toBeNull();
  });
});
