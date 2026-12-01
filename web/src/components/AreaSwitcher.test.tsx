import { Profiler } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { areas } from "../nav";
import { AuthProvider } from "../auth";
import { AreaSwitcher } from "./AreaSwitcher";
import { BrandLogo } from "./BrandLogo";
import { DaemonUptime, RestartCountdown } from "./ClockLeaves";
import { Layout, Sidebar } from "./Layout";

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
});

describe("AreaSwitcher, BrandLogo e Arquitetura Anti-Flicker (T-44 / T-45)", () => {
  it("T-44: mantem AreaSwitcher aberto por 10 s com relogios ativos e 0 re-renderizacoes em AreaSwitcher e Sidebar", () => {
    vi.useFakeTimers();
    const baseNow = new Date("2026-12-01T12:00:00Z").getTime();
    vi.setSystemTime(baseNow);

    let sidebarRenders = 0;
    let switcherRenders = 0;
    const onSelectArea = vi.fn();
    const onChangeSlug = vi.fn();
    const onLogout = vi.fn();
    const instanceIds = ["chernarus_1"];

    render(
      <MemoryRouter initialEntries={["/ops/overview"]}>
        <Profiler
          id="sidebar"
          onRender={() => {
            sidebarRenders++;
          }}
        >
          <Sidebar
            areas={areas}
            current={areas[0]}
            slug="chernarus_1"
            instanceIds={instanceIds}
            onSelectArea={onSelectArea}
            onChangeSlug={onChangeSlug}
            version="0.1.0"
            healthOk
            live
            isAdmin
            userName="dono"
            onLogout={onLogout}
          />
        </Profiler>

        <Profiler
          id="area-switcher-standalone"
          onRender={() => {
            switcherRenders++;
          }}
        >
          <AreaSwitcher areas={areas} currentArea="ops" onSelectArea={onSelectArea} />
        </Profiler>

        <div data-testid="countdown">
          <RestartCountdown targetMs={baseNow + 3600_000} format="clock" />
        </div>
        <div data-testid="uptime">
          <DaemonUptime startedAt={baseNow - 5_000} />
        </div>
      </MemoryRouter>,
    );

    // Abre o dropdown de AreaSwitcher (no primeiro botao dentro da sidebar e no standalone)
    const buttons = screen.getAllByRole("button", { name: /Infra & Operações/i });
    fireEvent.click(buttons[0]);
    fireEvent.click(buttons[1]);
    expect(screen.getAllByRole("menu", { name: "Selecionar área" })).toHaveLength(2);

    const beforeSidebar = sidebarRenders;
    const beforeSwitcher = switcherRenders;
    const initialCountdown = screen.getByTestId("countdown").textContent;
    const initialUptime = screen.getByTestId("uptime").textContent;
    expect(initialCountdown).toBe("01:00:00");
    expect(initialUptime).toBe("5s");

    // Avanca 10 segundos no relogio compartilhado de 1 s
    act(() => {
      vi.advanceTimersByTime(10_000);
    });

    // Folhas de relogio atualizaram com tabular-nums
    expect(screen.getByTestId("countdown").textContent).toBe("00:59:50");
    expect(screen.getByTestId("uptime").textContent).toBe("15s");

    // AreaSwitcher continua aberto e com 0 re-renderizacoes em Sidebar e AreaSwitcher
    expect(screen.getAllByRole("menu", { name: "Selecionar área" })).toHaveLength(2);
    expect(sidebarRenders - beforeSidebar).toBe(0);
    expect(switcherRenders - beforeSwitcher).toBe(0);
  });

  it("T-45: renderiza logo de assets/ e 4 linhas com ToxicLoopZ preservando maiusculas/minusculas exatas", () => {
    const { container } = render(<BrandLogo version="0.1.0" />);

    const img = screen.getByAltText("Logo ToxicLoopZ DIE") as HTMLImageElement;
    expect(img.getAttribute("src")).toContain("logo-die");

    const nameEl = container.querySelector(".brand-name");
    expect(nameEl?.textContent).toBe("ToxicLoopZ");
    expect(nameEl?.textContent).not.toBe("TOXICLOOPZ");

    expect(screen.getByText("DIE · Divisão ADM")).toBeTruthy();
    expect(screen.getByText("by OrdepRoinuj")).toBeTruthy();

    const verEl = screen.getByText("v0.1.0");
    expect(verEl.className).toContain("mono");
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

  it("T-45: preserva o slug da instancia selecionada ao alternar entre areas e respeita RBAC no rodape/banner", async () => {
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
});
