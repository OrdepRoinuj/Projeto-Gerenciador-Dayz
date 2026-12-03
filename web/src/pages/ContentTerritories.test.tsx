import { StrictMode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Link, MemoryRouter, Route, Routes } from "react-router";
import L from "leaflet";
import { AuthProvider } from "../auth";
import type { TerritoriesView } from "../api";
import { ContentTerritories } from "./ContentTerritories";

vi.mock("leaflet", () => {
  const makeLayer = () => ({
    addTo: vi.fn().mockReturnThis(),
    bringToBack: vi.fn().mockReturnThis(),
    clearLayers: vi.fn(),
    bindTooltip: vi.fn().mockReturnThis(),
    on: vi.fn().mockReturnThis(),
    remove: vi.fn(),
  });
  const mapObj = {
    fitBounds: vi.fn().mockReturnThis(),
    on: vi.fn().mockReturnThis(),
    panTo: vi.fn().mockReturnThis(),
    remove: vi.fn(),
  };
  return {
    default: {
      CRS: { Simple: {} },
      map: vi.fn(() => mapObj),
      latLngBounds: vi.fn(() => ({})),
      imageOverlay: vi.fn(() => makeLayer()),
      rectangle: vi.fn(() => makeLayer()),
      canvas: vi.fn(() => ({})),
      layerGroup: vi.fn(() => makeLayer()),
      circle: vi.fn(() => makeLayer()),
      DomEvent: { stopPropagation: vi.fn() },
    },
  };
});

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(
    new Response(JSON.stringify(body), {
      status,
      headers: { "Content-Type": "application/json" },
    }),
  );
}

const sampleTerritories: TerritoriesView = {
  draft_rev: 2,
  world: "chernarusplus",
  world_size: 15360,
  world_size_source: "builtin",
  has_map_image: false,
  has_env_config: true,
  env_config_in_draft: false,
  definitions: [
    { type: "Ambient", name: "Zombie", behavior: "DZZombieBeh", usables: ["zombie_territories"], category: "infected" },
    { type: "Herd", name: "Wolf", behavior: "DZGroupBeh", usables: ["wolf_territories"], category: "wolves" },
  ],
  files: [
    {
      path: "env/zombie_territories.xml",
      name: "Zombie",
      category: "infected",
      registered: true,
      in_draft: false,
      color_hex: "#ff0000",
      zone_count: 1,
      groups: [
        {
          index: 0,
          color_raw: "4294901760",
          color_hex: "#ff0000",
          zones: [
            {
              group_index: 0,
              zone_index: 0,
              name: "InfectedCity",
              smin: 0,
              smax: 0,
              dmin: 3,
              dmax: 5,
              x: 6500,
              z: 2500,
              r: 90,
            },
          ],
        },
      ],
    },
    {
      path: "env/wolf_territories.xml",
      name: "Wolf",
      category: "wolves",
      registered: true,
      in_draft: false,
      color_hex: "#f59e0b",
      zone_count: 1,
      groups: [
        {
          index: 0,
          color_raw: "4294944000",
          color_hex: "#f59e0b",
          zones: [
            {
              group_index: 0,
              zone_index: 0,
              name: "WolfWest",
              smin: 0,
              smax: 0,
              dmin: 3,
              dmax: 6,
              x: 2200,
              z: 8100,
              r: 300,
            },
          ],
        },
      ],
    },
  ],
  warnings: [],
};

function renderAt(initialUrl: string, qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <MemoryRouter initialEntries={[initialUrl]}>
          <Routes>
            <Route path="/content/:slug/territories" element={<ContentTerritories />} />
            <Route path="/content/:slug/publish" element={<div>Tela de Publicação</div>} />
          </Routes>
        </MemoryRouter>
      </AuthProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("ContentTerritories (/content/:slug/territories)", () => {
  it("renderiza camadas, alterna visibilidade, seleciona zona e salva edicao no rascunho com atalho para publicar", async () => {
    const user = userEvent.setup();
    let savedReq: Record<string, unknown> | null = null;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-adm",
          name: "adm",
          has_totp: false,
          global_role: "admin",
          max_role: "admin",
          instance_roles: {},
        });
      }
      if (url.includes("/content/territories/zone") && init?.method === "POST") {
        savedReq = JSON.parse(String(init.body));
        return jsonResp({
          draft_rev: 3,
          files: ["env/zombie_territories.xml"],
          file: "env/zombie_territories.xml",
          action: "update",
          group_index: 0,
          zone_index: 0,
        });
      }
      if (url.includes("/content/territories")) return jsonResp(sampleTerritories);
      return jsonResp({});
    });

    renderAt("/content/chernarus_1/territories");

    expect(await screen.findByText("InfectedCity")).toBeTruthy();
    expect(screen.getByText("WolfWest")).toBeTruthy();

    // Alterna camada de Lobos -> WolfWest some da lista visivel
    const wolfLayerBtn = screen.getByRole("button", { name: /Wolf.*Lobos/ });
    await user.click(wolfLayerBtn);
    expect(screen.queryByText("WolfWest")).toBeNull();
    expect(screen.getByText("InfectedCity")).toBeTruthy();

    // Seleciona InfectedCity -> preenche formulario lateral
    await user.click(screen.getByRole("button", { name: /InfectedCity/ }));
    const radiusInput = screen.getByLabelText("Raio r (m)") as HTMLInputElement;
    expect(radiusInput.value).toBe("90");

    // Validacao inline: r <= 0 bloqueia envio
    fireEvent.change(radiusInput, { target: { value: "0" } });
    expect(screen.getByText(/Raio \(r\) deve ser maior que 0/)).toBeTruthy();
    expect((screen.getByRole("button", { name: "Salvar zona no rascunho" }) as HTMLButtonElement).disabled).toBe(true);

    // Corrige raio e salva no rascunho
    fireEvent.change(radiusInput, { target: { value: "145" } });
    await user.click(screen.getByRole("button", { name: "Salvar zona no rascunho" }));

    expect(await screen.findByText(/Zona atualizada no rascunho/)).toBeTruthy();
    expect(savedReq).toMatchObject({
      action: "update",
      file: "env/zombie_territories.xml",
      group_index: 0,
      zone_index: 0,
      r: 145,
      draft_rev: 2,
    });

    const publishLink = screen.getByRole("link", { name: /Abrir Rascunho e publicação/ });
    expect(publishLink.getAttribute("href")).toBe("/content/chernarus_1/publish");
  });

  it("permite Admin adicionar nova zona no rascunho", async () => {
    const user = userEvent.setup();
    let savedReq: Record<string, unknown> | null = null;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-adm",
          name: "adm",
          has_totp: false,
          global_role: "admin",
          max_role: "admin",
          instance_roles: {},
        });
      }
      if (url.includes("/content/territories/zone") && init?.method === "POST") {
        savedReq = JSON.parse(String(init.body));
        return jsonResp({
          draft_rev: 3,
          files: ["env/zombie_territories.xml"],
          file: "env/zombie_territories.xml",
          action: "add",
          group_index: 0,
          zone_index: 1,
        });
      }
      if (url.includes("/content/territories")) return jsonResp(sampleTerritories);
      return jsonResp({});
    });

    renderAt("/content/chernarus_1/territories");
    await screen.findByText("InfectedCity");

    await user.click(screen.getByRole("button", { name: "+ Nova zona" }));
    fireEvent.change(screen.getByLabelText("Nome da zona"), { target: { value: "InfectedHarbor" } });
    fireEvent.change(screen.getByLabelText("X (m)"), { target: { value: "7100" } });
    fireEvent.change(screen.getByLabelText("Z (m)"), { target: { value: "2900" } });
    fireEvent.change(screen.getByLabelText("Raio r (m)"), { target: { value: "130" } });

    await user.click(screen.getByRole("button", { name: "Adicionar zona no rascunho" }));

    expect(await screen.findByText(/Zona adicionada ao rascunho/)).toBeTruthy();
    expect(savedReq).toMatchObject({
      action: "add",
      file: "env/zombie_territories.xml",
      name: "InfectedHarbor",
      x: 7100,
      z: 2900,
      r: 130,
    });
  });

  it("exibe modo somente leitura para Viewer e trata erro 403 claramente", async () => {
    const user = userEvent.setup();

    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-v",
          name: "viewer",
          has_totp: false,
          global_role: "viewer",
          max_role: "viewer",
          instance_roles: {},
        });
      }
      if (url.includes("/content/territories")) return jsonResp(sampleTerritories);
      return jsonResp({});
    });

    renderAt("/content/chernarus_1/territories");
    await screen.findByText("InfectedCity");

    expect(screen.queryByRole("button", { name: "+ Nova zona" })).toBeNull();
    expect(screen.getByText(/Modo somente leitura \(perfil Viewer\)/)).toBeTruthy();

    await user.click(screen.getByRole("button", { name: /InfectedCity/ }));
    expect((screen.getByLabelText("Nome da zona") as HTMLInputElement).disabled).toBe(true);
    expect(screen.queryByRole("button", { name: "Salvar zona no rascunho" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Remover zona" })).toBeNull();

    cleanup();

    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-v",
          name: "viewer",
          has_totp: false,
          global_role: "viewer",
          max_role: "viewer",
          instance_roles: {},
        });
      }
      if (url.includes("/content/territories")) return jsonResp({ error: "sem permissao" }, 403);
      return jsonResp({});
    });

    renderAt("/content/chernarus_1/territories");
    expect(await screen.findByText(/Acesso negado \(403\)/)).toBeTruthy();
  });

  it("gerencia ObjectURL da imagem do mapa com seguranca ao montar, desmontar e remontar", async () => {
    let seq = 0;
    const active = new Set<string>();
    const revoked: string[] = [];
    let imageDownloads = 0;

    vi.spyOn(URL, "createObjectURL").mockImplementation(() => {
      seq += 1;
      const url = `blob:https://panel.local/terr-${seq}`;
      active.add(url);
      return url;
    });
    vi.spyOn(URL, "revokeObjectURL").mockImplementation((url: string) => {
      active.delete(url);
      revoked.push(url);
    });

    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-adm",
          name: "adm",
          has_totp: false,
          global_role: "admin",
          max_role: "admin",
          instance_roles: {},
        });
      }
      if (url.includes("/content/territories")) {
        return jsonResp({ ...sampleTerritories, has_map_image: true });
      }
      if (url.includes("/v1/maps/chernarusplus/image")) {
        imageDownloads += 1;
        return Promise.resolve(new Response(new Blob(["terr-map-png"], { type: "image/png" }), { status: 200 }));
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const imageOverlayMock = vi.mocked(L.imageOverlay);

    const first = renderAt("/content/chernarus_1/territories", qc);
    expect(await screen.findByText("InfectedCity")).toBeTruthy();

    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalledWith("blob:https://panel.local/terr-1", expect.anything());
    });
    expect(active.has("blob:https://panel.local/terr-1")).toBe(true);
    expect(imageDownloads).toBe(1);

    first.unmount();
    expect(revoked).toEqual(["blob:https://panel.local/terr-1"]);

    imageOverlayMock.mockClear();

    const second = renderAt("/content/chernarus_1/territories", qc);
    expect(await screen.findByText("InfectedCity")).toBeTruthy();

    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalledWith("blob:https://panel.local/terr-2", expect.anything());
    });
    for (const [passedUrl] of imageOverlayMock.mock.calls) {
      expect(revoked).not.toContain(passedUrl);
    }
    expect(active.has("blob:https://panel.local/terr-2")).toBe(true);
    expect(imageDownloads).toBe(1);

    second.unmount();
    expect(revoked).toEqual([
      "blob:https://panel.local/terr-1",
      "blob:https://panel.local/terr-2",
    ]);
    expect(active.size).toBe(0);
  });

  it("mantem imagem valida ao sair e voltar da rota de territorios em StrictMode sem F5", async () => {
    const user = userEvent.setup();
    let seq = 0;
    const active = new Set<string>();
    const revoked: string[] = [];

    vi.spyOn(URL, "createObjectURL").mockImplementation(() => {
      seq += 1;
      const url = `blob:https://panel.local/terr-strict-${seq}`;
      active.add(url);
      return url;
    });
    vi.spyOn(URL, "revokeObjectURL").mockImplementation((url: string) => {
      active.delete(url);
      revoked.push(url);
    });

    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({
          kind: "user",
          id: "u-adm",
          name: "adm",
          has_totp: false,
          global_role: "admin",
          max_role: "admin",
          instance_roles: {},
        });
      }
      if (url.includes("/content/territories")) {
        return jsonResp({ ...sampleTerritories, has_map_image: true });
      }
      if (url.includes("/v1/maps/chernarusplus/image")) {
        return Promise.resolve(new Response(new Blob(["terr-map-png"], { type: "image/png" }), { status: 200 }));
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const imageOverlayMock = vi.mocked(L.imageOverlay);

    const view = render(
      <StrictMode>
        <QueryClientProvider client={qc}>
          <AuthProvider>
            <MemoryRouter initialEntries={["/content/chernarus_1/territories"]}>
              <nav>
                <Link to="/content/chernarus_1/territories">Ir para Territórios</Link>
                <Link to="/content/chernarus_1/other">Ir para Outra Tela</Link>
              </nav>
              <Routes>
                <Route path="/content/:slug/territories" element={<ContentTerritories />} />
                <Route path="/content/:slug/other" element={<div>Outra Tela</div>} />
              </Routes>
            </MemoryRouter>
          </AuthProvider>
        </QueryClientProvider>
      </StrictMode>,
    );

    expect(await screen.findByText("InfectedCity")).toBeTruthy();
    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalled();
    });
    const firstUrl = imageOverlayMock.mock.calls.at(-1)![0];
    expect(active.has(firstUrl)).toBe(true);

    await user.click(screen.getByRole("link", { name: "Ir para Outra Tela" }));
    expect(await screen.findByText("Outra Tela")).toBeTruthy();
    expect(revoked).toContain(firstUrl);
    expect(active.size).toBe(0);

    imageOverlayMock.mockClear();

    await user.click(screen.getByRole("link", { name: "Ir para Territórios" }));
    expect(await screen.findByText("InfectedCity")).toBeTruthy();
    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalled();
    });
    for (const [passedUrl] of imageOverlayMock.mock.calls) {
      expect(revoked).not.toContain(passedUrl);
    }
    const secondUrl = imageOverlayMock.mock.calls.at(-1)![0];
    expect(secondUrl).not.toBe(firstUrl);
    expect(active.has(secondUrl)).toBe(true);

    view.unmount();
    expect(active.size).toBe(0);
  });
});
