import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import type { EconomyHealthReport } from "../api";
import { ContentHealth } from "./ContentHealth";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

const sampleReport: EconomyHealthReport = {
  instance_id: "chernarus_1",
  has_map_data: true,
  warnings: ["cfgrandompresets.xml nao encontrado: cobertura por presets aleatorios indisponivel"],
  summary: {
    total_types: 4,
    active_types: 3,
    dead_loot: 1,
    overloaded_loot: 1,
    dynamic_events: 1,
    attachment_preset: 1,
    crafted: 0,
    inactive: 0,
    map_groups_proto: 12,
    map_group_instances: 1500,
    unique_pos_groups: 10,
    by_source: { map_spawn: 1, dynamic_event: 1, attachment_preset: 1, crafted: 0, inactive: 0 },
    by_rarity: { muito_raro: 1, raro: 1, incomum: 0, comum: 0, abundante: 0, sem_spawn: 2 },
  },
  items: [
    {
      name: "DeadItem",
      source_file: "custom/mod_types.xml",
      category: "tools",
      nominal: 6,
      min: 2,
      lifetime: 3600,
      restock: 0,
      cost: 100,
      crafted: false,
      deloot: false,
      eligible_groups: 0,
      eligible_points: 0,
      load_ratio: 0,
      deficit: 0,
      status: "dead",
      sources: [],
      rarity_score: 0,
      rarity: "sem_spawn",
    },
    {
      name: "AKM",
      source_file: "db/types.xml",
      category: "weapons",
      nominal: 20,
      min: 10,
      lifetime: 14400,
      restock: 1800,
      cost: 100,
      crafted: false,
      deloot: false,
      eligible_groups: 2,
      eligible_points: 12,
      load_ratio: 1.67,
      deficit: 8,
      status: "overloaded",
      sources: ["map_spawn"],
      rarity_score: 54.2,
      rarity: "raro",
    },
    {
      name: "M4A1",
      source_file: "db/types.xml",
      category: "weapons",
      nominal: 2,
      min: 1,
      lifetime: 28800,
      restock: 3600,
      cost: 100,
      crafted: false,
      deloot: true,
      eligible_groups: 0,
      eligible_points: 0,
      load_ratio: 0,
      deficit: 0,
      status: "dynamic_event",
      sources: ["dynamic_event"],
      rarity_score: 74.5,
      rarity: "muito_raro",
    },
    {
      name: "AK_WoodBttstck",
      source_file: "db/types.xml",
      category: "weapons",
      nominal: 0,
      min: 0,
      lifetime: 14400,
      restock: 0,
      cost: 100,
      crafted: false,
      deloot: false,
      eligible_groups: 0,
      eligible_points: 0,
      load_ratio: 0,
      deficit: 0,
      status: "attachment_preset",
      sources: ["attachment_preset"],
      rarity_score: 0,
      rarity: "sem_spawn",
    },
  ],
};

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/content/chernarus_1/health"]}>
        <Routes>
          <Route path="/content/:slug/health" element={<ContentHealth />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("ContentHealth (/content/:slug/health)", () => {
  it("renderiza cards de resumo, avisos, filtros e links para Loot", async () => {
    const user = userEvent.setup();
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/v1/instances/chernarus_1/content/health")) return jsonResp(sampleReport);
      return jsonResp({});
    });

    renderPage();

    expect(await screen.findByText("Saúde da Economia")).toBeTruthy();
    expect(await screen.findByText(/cfgrandompresets\.xml nao encontrado/)).toBeTruthy();

    // Link direto do item para a tela Loot (/content/:slug/types?q=...&file=...)
    const deadLink = (await screen.findByRole("link", { name: "DeadItem" })) as HTMLAnchorElement;
    expect(deadLink.getAttribute("href")).toBe("/content/chernarus_1/types?q=DeadItem&file=custom%2Fmod_types.xml");
    expect(screen.getByRole("link", { name: "AKM" })).toBeTruthy();

    // Filtro de status: Loot Morto
    await user.click(screen.getByRole("tab", { name: /Loot Morto/ }));
    expect(screen.getByRole("link", { name: "DeadItem" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "AKM" })).toBeNull();

    // Volta para Todos e filtra por busca de arquivo fonte
    await user.click(screen.getByRole("tab", { name: /Todos/ }));
    const searchInput = screen.getByLabelText("Buscar classname ou arquivo fonte");
    await user.type(searchInput, "M4A1");
    expect(screen.getByRole("link", { name: "M4A1" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "AKM" })).toBeNull();
  });

  it("exibe erro de acesso restrito em resposta 403", async () => {
    vi.stubGlobal("fetch", () => jsonResp({ error: "permissao insuficiente: exige viewer", exit_code: 5 }, 403));
    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("403");
    expect(alert.textContent).toContain("permissao insuficiente");
  });
});
