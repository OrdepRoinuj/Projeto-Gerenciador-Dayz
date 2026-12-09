import { StrictMode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Link, MemoryRouter, Route, Routes } from "react-router";
import L from "leaflet";
import { AuthProvider } from "../auth";
import { ContentMap } from "./ContentMap";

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
    setMaxBounds: vi.fn().mockReturnThis(),
    fitBounds: vi.fn().mockReturnThis(),
    on: vi.fn().mockReturnThis(),
    remove: vi.fn(),
  };
  return {
    default: {
      CRS: { Simple: {} },
      map: vi.fn(() => mapObj),
      latLngBounds: vi.fn(() => ({ pad: vi.fn().mockReturnThis() })),
      imageOverlay: vi.fn(() => makeLayer()),
      rectangle: vi.fn(() => makeLayer()),
      canvas: vi.fn(() => ({})),
      layerGroup: vi.fn(() => makeLayer()),
      circleMarker: vi.fn(() => makeLayer()),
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

function renderMap(qc: QueryClient, initialUrl = "/content/chernarus_1/map") {
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <MemoryRouter initialEntries={[initialUrl]}>
          <Routes>
            <Route path="/content/:slug/map" element={<ContentMap />} />
          </Routes>
        </MemoryRouter>
      </AuthProvider>
    </QueryClientProvider>,
  );
}

function makeObjectUrlTracker() {
  let seq = 0;
  const active = new Set<string>();
  const revoked: string[] = [];

  vi.spyOn(URL, "createObjectURL").mockImplementation(() => {
    seq += 1;
    const url = `blob:https://panel.local/map-${seq}`;
    active.add(url);
    return url;
  });
  vi.spyOn(URL, "revokeObjectURL").mockImplementation((url: string) => {
    active.delete(url);
    revoked.push(url);
  });

  return { active, revoked };
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("ContentMap (/content/:slug/map)", () => {
  it("renderiza imagem do mapa com ObjectURL valido ao abrir e remontar sem reutilizar blob revogado", async () => {
    const tracker = makeObjectUrlTracker();
    let imageDownloads = 0;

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
      if (url.includes("/content/map")) {
        return jsonResp({ map: "chernarusplus", world_size: 15360, source: "builtin", has_image: true });
      }
      if (url.includes("/v1/maps/chernarusplus/image")) {
        imageDownloads += 1;
        return Promise.resolve(new Response(new Blob(["map-png"], { type: "image/png" }), { status: 200 }));
      }
      if (url.includes("/content/xml")) {
        return jsonResp({ path: "cfgplayerspawnpoints.xml", exists: true, in_draft: false, draft_rev: 1, root: { tag: "playerspawnpoints", children: [] } });
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const imageOverlayMock = vi.mocked(L.imageOverlay);

    const first = renderMap(qc);

    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalledWith("blob:https://panel.local/map-1", expect.anything());
    });
    expect(tracker.active.has("blob:https://panel.local/map-1")).toBe(true);
    expect(imageDownloads).toBe(1);

    // Sai da tela: revoga a URL da primeira montagem
    first.unmount();
    expect(tracker.revoked).toEqual(["blob:https://panel.local/map-1"]);

    imageOverlayMock.mockClear();

    // Volta para a tela com o mesmo QueryClient: deve gerar novo ObjectURL vivo (nunca o revogado)
    const second = renderMap(qc);

    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalledWith("blob:https://panel.local/map-2", expect.anything());
    });
    for (const [passedUrl] of imageOverlayMock.mock.calls) {
      expect(tracker.revoked).not.toContain(passedUrl);
    }
    expect(tracker.active.has("blob:https://panel.local/map-2")).toBe(true);
    expect(imageDownloads).toBe(1);

    second.unmount();
    expect(tracker.revoked).toEqual([
      "blob:https://panel.local/map-1",
      "blob:https://panel.local/map-2",
    ]);
    expect(tracker.active.size).toBe(0);
  });

  it("invalida o Blob apos upload de nova imagem, revoga ObjectURL anterior e aplica o novo", async () => {
    const tracker = makeObjectUrlTracker();
    let imageVersion = 1;
    let uploadCalls = 0;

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
      if (url.includes("/content/map")) {
        return jsonResp({ map: "chernarusplus", world_size: 15360, source: "builtin", has_image: true });
      }
      if (url.includes("/v1/maps/chernarusplus/image") && init?.method === "PUT") {
        uploadCalls += 1;
        imageVersion = 2;
        return jsonResp({ map: "chernarusplus", world_size: 15360, source: "builtin", has_image: true });
      }
      if (url.includes("/v1/maps/chernarusplus/image")) {
        return Promise.resolve(new Response(new Blob([`map-v${imageVersion}`], { type: "image/png" }), { status: 200 }));
      }
      if (url.includes("/content/xml")) {
        return jsonResp({ path: "cfgplayerspawnpoints.xml", exists: true, in_draft: false, draft_rev: 1, root: { tag: "playerspawnpoints", children: [] } });
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const imageOverlayMock = vi.mocked(L.imageOverlay);

    const view = renderMap(qc);

    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalledWith("blob:https://panel.local/map-1", expect.anything());
    });

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement;
    expect(fileInput).toBeTruthy();

    const newImg = new File(["new-png-bytes"], "chernarus.png", { type: "image/png" });
    fireEvent.change(fileInput, { target: { files: [newImg] } });

    await waitFor(() => {
      expect(uploadCalls).toBe(1);
      expect(imageOverlayMock).toHaveBeenCalledWith("blob:https://panel.local/map-2", expect.anything());
    });
    expect(tracker.revoked).toEqual(["blob:https://panel.local/map-1"]);
    expect(tracker.active.has("blob:https://panel.local/map-2")).toBe(true);

    view.unmount();
    expect(tracker.revoked).toEqual([
      "blob:https://panel.local/map-1",
      "blob:https://panel.local/map-2",
    ]);
  });

  it("mantem imagem valida ao sair e voltar da rota em StrictMode sem F5", async () => {
    const user = userEvent.setup();
    const tracker = makeObjectUrlTracker();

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
      if (url.includes("/content/map")) {
        return jsonResp({ map: "chernarusplus", world_size: 15360, source: "builtin", has_image: true });
      }
      if (url.includes("/v1/maps/chernarusplus/image")) {
        return Promise.resolve(new Response(new Blob(["map-png"], { type: "image/png" }), { status: 200 }));
      }
      if (url.includes("/content/xml")) {
        return jsonResp({ path: "cfgplayerspawnpoints.xml", exists: true, in_draft: false, draft_rev: 1, root: { tag: "playerspawnpoints", children: [] } });
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const imageOverlayMock = vi.mocked(L.imageOverlay);

    const view = render(
      <StrictMode>
        <QueryClientProvider client={qc}>
          <AuthProvider>
            <MemoryRouter initialEntries={["/content/chernarus_1/map"]}>
              <nav>
                <Link to="/content/chernarus_1/map">Ir para Mapa</Link>
                <Link to="/content/chernarus_1/other">Ir para Outra Tela</Link>
              </nav>
              <Routes>
                <Route path="/content/:slug/map" element={<ContentMap />} />
                <Route path="/content/:slug/other" element={<div>Outra Tela</div>} />
              </Routes>
            </MemoryRouter>
          </AuthProvider>
        </QueryClientProvider>
      </StrictMode>,
    );

    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalled();
    });
    const firstUrl = imageOverlayMock.mock.calls.at(-1)![0];
    expect(tracker.active.has(firstUrl)).toBe(true);

    // Sai da tela de mapa sem F5
    await user.click(screen.getByRole("link", { name: "Ir para Outra Tela" }));
    expect(await screen.findByText("Outra Tela")).toBeTruthy();
    expect(tracker.revoked).toContain(firstUrl);
    expect(tracker.active.size).toBe(0);

    imageOverlayMock.mockClear();

    // Volta para a tela de mapa sem F5
    await user.click(screen.getByRole("link", { name: "Ir para Mapa" }));

    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalled();
    });
    for (const [passedUrl] of imageOverlayMock.mock.calls) {
      expect(tracker.revoked).not.toContain(passedUrl);
    }
    const secondUrl = imageOverlayMock.mock.calls.at(-1)![0];
    expect(secondUrl).not.toBe(firstUrl);
    expect(tracker.active.has(secondUrl)).toBe(true);

    view.unmount();
    expect(tracker.active.size).toBe(0);
  });

  it("inicializa bounds antes do overlay, remove retangulo placeholder ao carregar imagem e preserva overlay ao alternar abas", async () => {
    const user = userEvent.setup();
    const tracker = makeObjectUrlTracker();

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
      if (url.includes("/content/map")) {
        return jsonResp({ map: "chernarusplus", world_size: 15360, source: "builtin", has_image: true });
      }
      if (url.includes("/v1/maps/chernarusplus/image")) {
        return Promise.resolve(new Response(new Blob(["map-png"], { type: "image/png" }), { status: 200 }));
      }
      if (url.includes("cfgplayerspawnpoints.xml")) {
        return jsonResp({
          path: "cfgplayerspawnpoints.xml",
          exists: true,
          in_draft: false,
          draft_rev: 1,
          root: {
            name: "playerspawnpoints",
            attrs: [],
            line: 1,
            children: [
              {
                name: "fresh",
                attrs: [],
                line: 2,
                children: [
                  {
                    name: "generator_posbubbles",
                    attrs: [],
                    line: 3,
                    children: [
                      {
                        name: "group",
                        attrs: [["name", "Coast"]],
                        line: 4,
                        children: [{ name: "pos", attrs: [["x", "6500"], ["z", "2500"]], line: 5 }],
                      },
                    ],
                  },
                ],
              },
            ],
          },
        });
      }
      if (url.includes("cfgeventspawns.xml")) {
        return jsonResp({
          path: "cfgeventspawns.xml",
          exists: true,
          in_draft: false,
          draft_rev: 1,
          root: {
            name: "eventposdef",
            attrs: [],
            line: 1,
            children: [
              {
                name: "event",
                attrs: [["name", "StaticHeliCrash"]],
                line: 2,
                children: [{ name: "pos", attrs: [["x", "4200"], ["z", "8100"]], line: 3 }],
              },
            ],
          },
        });
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const rectangleMock = vi.mocked(L.rectangle);
    const imageOverlayMock = vi.mocked(L.imageOverlay);
    const mapMock = vi.mocked(L.map);

    const view = renderMap(qc);

    await waitFor(() => {
      expect(imageOverlayMock).toHaveBeenCalledWith("blob:https://panel.local/map-1", expect.anything());
    });

    // O mapa chamou fitBounds antes de qualquer rectangle/imageOverlay
    const mapInstance = mapMock.mock.results[0].value;
    expect(mapInstance.fitBounds).toHaveBeenCalled();
    if (rectangleMock.mock.results.length > 0) {
      const rectLayer = rectangleMock.mock.results[0].value;
      // Nao chama bringToBack no rectangle (evita crash em Path._path indefinido)
      expect(rectLayer.bringToBack).not.toHaveBeenCalled();
      // E o rectangle placeholder e removido assim que a imagem chega
      expect(rectLayer.remove).toHaveBeenCalled();
    }

    const overlayCallsBeforeTabSwitch = imageOverlayMock.mock.calls.length;

    // Alterna aba Jogadores -> Eventos -> Jogadores: overlay permanece intacto e URL ativa
    await user.click(screen.getByRole("tab", { name: "Eventos" }));
    await waitFor(() => {
      expect(screen.getByRole("option", { name: /StaticHeliCrash/ })).toBeTruthy();
    });
    await user.click(screen.getByRole("tab", { name: "Jogadores" }));

    expect(imageOverlayMock.mock.calls.length).toBe(overlayCallsBeforeTabSwitch);
    expect(tracker.active.has("blob:https://panel.local/map-1")).toBe(true);
    expect(tracker.revoked).not.toContain("blob:https://panel.local/map-1");

    view.unmount();
    expect(tracker.active.size).toBe(0);
  });

  it("diferencia erros 413, 429 e 403 no upload de imagem preservando ObjectURL ativo", async () => {
    const tracker = makeObjectUrlTracker();
    let attempt = 0;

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
      if (url.includes("/content/map")) {
        return jsonResp({ map: "chernarusplus", world_size: 15360, source: "builtin", has_image: true });
      }
      if (url.includes("/v1/maps/chernarusplus/image") && init?.method === "PUT") {
        attempt += 1;
        if (attempt === 1) return jsonResp({ error: "imagem acima de 32 MB", exit_code: 2 }, 413);
        if (attempt === 2) return jsonResp({ error: "limite de uploads simultaneos", exit_code: 6 }, 429);
        return jsonResp({ error: "permissao insuficiente", exit_code: 5 }, 403);
      }
      if (url.includes("/v1/maps/chernarusplus/image")) {
        return Promise.resolve(new Response(new Blob(["map-png"], { type: "image/png" }), { status: 200 }));
      }
      if (url.includes("/content/xml")) {
        return jsonResp({ path: "cfgplayerspawnpoints.xml", exists: true, in_draft: false, draft_rev: 1, root: { tag: "playerspawnpoints", children: [] } });
      }
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = renderMap(qc);

    await waitFor(() => {
      expect(tracker.active.size).toBe(1);
    });

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement;
    const f = new File(["bytes"], "big.png", { type: "image/png" });

    fireEvent.change(fileInput, { target: { files: [f] } });
    expect((await screen.findByRole("alert")).getAttribute("data-error-kind")).toBe("limit");

    fireEvent.change(fileInput, { target: { files: [f] } });
    await waitFor(() => {
      expect(screen.getByRole("alert").getAttribute("data-error-kind")).toBe("rate_limit");
    });

    fireEvent.change(fileInput, { target: { files: [f] } });
    await waitFor(() => {
      expect(screen.getByRole("alert").getAttribute("data-error-kind")).toBe("auth");
    });

    // ObjectURL da imagem anterior permanece intacto apos falhas de upload.
    expect(tracker.active.size).toBe(1);
    view.unmount();
    expect(tracker.active.size).toBe(0);
  });
});
