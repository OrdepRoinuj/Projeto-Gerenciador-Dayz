import { StrictMode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { mapImageBlobQueryKey, useMapImageUrl } from "./useMapImageUrl";

function Probe({ map, hasImage, label = "url" }: { map: string; hasImage: boolean; label?: string }) {
  const url = useMapImageUrl(map, hasImage);
  return <div data-testid={label}>{url ?? "none"}</div>;
}

function makeObjectUrlTracker() {
  let seq = 0;
  const active = new Set<string>();
  const created: string[] = [];
  const revoked: string[] = [];

  const createSpy = vi.spyOn(URL, "createObjectURL").mockImplementation(() => {
    seq += 1;
    const url = `blob:https://panel.local/mock-${seq}`;
    active.add(url);
    created.push(url);
    return url;
  });

  const revokeSpy = vi.spyOn(URL, "revokeObjectURL").mockImplementation((url: string) => {
    active.delete(url);
    revoked.push(url);
  });

  return { active, created, revoked, createSpy, revokeSpy };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("useMapImageUrl", () => {
  it("recria ObjectURL valido ao remontar com Blob em cache e revoga apenas na desmontagem", async () => {
    const tracker = makeObjectUrlTracker();
    let imageFetches = 0;

    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/v1/maps/chernarusplus/image")) {
        imageFetches += 1;
        return Promise.resolve(new Response(new Blob([`png-v${imageFetches}`], { type: "image/png" }), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    const first = render(
      <QueryClientProvider client={qc}>
        <Probe map="chernarusplus" hasImage />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("url").textContent).toBe("blob:https://panel.local/mock-1");
    });
    expect(imageFetches).toBe(1);
    expect(tracker.active.has("blob:https://panel.local/mock-1")).toBe(true);

    // Desmonta: revoga a URL da 1a montagem
    first.unmount();
    expect(tracker.revoked).toEqual(["blob:https://panel.local/mock-1"]);
    expect(tracker.active.size).toBe(0);

    // Remonta com o mesmo QueryClient: reutiliza o Blob em cache, mas cria um NOVO ObjectURL vivo
    const second = render(
      <QueryClientProvider client={qc}>
        <Probe map="chernarusplus" hasImage />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("url").textContent).toBe("blob:https://panel.local/mock-2");
    });
    expect(imageFetches).toBe(1);
    expect(tracker.active.has("blob:https://panel.local/mock-2")).toBe(true);
    expect(tracker.revoked).not.toContain("blob:https://panel.local/mock-2");

    second.unmount();
    expect(tracker.revoked).toEqual([
      "blob:https://panel.local/mock-1",
      "blob:https://panel.local/mock-2",
    ]);
    expect(tracker.active.size).toBe(0);
  });

  it("isola ObjectURLs entre montagens simultaneas do mesmo mapa", async () => {
    const tracker = makeObjectUrlTracker();

    vi.stubGlobal("fetch", () =>
      Promise.resolve(new Response(new Blob(["shared-png"], { type: "image/png" }), { status: 200 })),
    );

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    function Pair({ showFirst }: { showFirst: boolean }) {
      return (
        <>
          {showFirst && <Probe map="livonia" hasImage label="a" />}
          <Probe map="livonia" hasImage label="b" />
        </>
      );
    }

    const view = render(
      <QueryClientProvider client={qc}>
        <Pair showFirst />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("a").textContent).toMatch(/^blob:/);
      expect(screen.getByTestId("b").textContent).toMatch(/^blob:/);
    });

    const urlA = screen.getByTestId("a").textContent!;
    const urlB = screen.getByTestId("b").textContent!;
    expect(urlA).not.toBe(urlB);
    expect(tracker.active.has(urlA)).toBe(true);
    expect(tracker.active.has(urlB)).toBe(true);

    // Desmonta apenas a primeira montagem: somente urlA e revogada
    view.rerender(
      <QueryClientProvider client={qc}>
        <Pair showFirst={false} />
      </QueryClientProvider>,
    );

    expect(tracker.revoked).toEqual([urlA]);
    expect(tracker.active.has(urlA)).toBe(false);
    expect(tracker.active.has(urlB)).toBe(true);
    expect(screen.getByTestId("b").textContent).toBe(urlB);

    view.unmount();
    expect(tracker.active.size).toBe(0);
  });

  it("revoga o ObjectURL anterior e cria um novo ao trocar o Blob ou desabilitar imagem", async () => {
    const tracker = makeObjectUrlTracker();
    let version = 1;

    vi.stubGlobal("fetch", () =>
      Promise.resolve(new Response(new Blob([`image-v${version}`], { type: "image/png" }), { status: 200 })),
    );

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    const view = render(
      <QueryClientProvider client={qc}>
        <Probe map="chernarusplus" hasImage />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("url").textContent).toBe("blob:https://panel.local/mock-1");
    });

    // Invalida a query simulando novo upload -> novo Blob -> novo ObjectURL e revogacao do anterior
    version = 2;
    await act(async () => {
      await qc.invalidateQueries({ queryKey: mapImageBlobQueryKey("chernarusplus") });
    });

    await waitFor(() => {
      expect(screen.getByTestId("url").textContent).toBe("blob:https://panel.local/mock-2");
    });
    expect(tracker.revoked).toEqual(["blob:https://panel.local/mock-1"]);
    expect(tracker.active.has("blob:https://panel.local/mock-2")).toBe(true);

    // Quando hasImage vira false, revoga o ObjectURL atual e retorna null
    view.rerender(
      <QueryClientProvider client={qc}>
        <Probe map="chernarusplus" hasImage={false} />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("url").textContent).toBe("none");
    });
    expect(tracker.revoked).toEqual([
      "blob:https://panel.local/mock-1",
      "blob:https://panel.local/mock-2",
    ]);
    expect(tracker.active.size).toBe(0);
  });

  it("mantem ObjectURL ativo sob React.StrictMode ao montar e remontar com Blob em cache", async () => {
    const tracker = makeObjectUrlTracker();

    vi.stubGlobal("fetch", () =>
      Promise.resolve(new Response(new Blob(["strict-png"], { type: "image/png" }), { status: 200 })),
    );

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    const first = render(
      <StrictMode>
        <QueryClientProvider client={qc}>
          <Probe map="chernarusplus" hasImage />
        </QueryClientProvider>
      </StrictMode>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("url").textContent).toMatch(/^blob:/);
    });
    const firstUrl = screen.getByTestId("url").textContent!;
    expect(tracker.active.has(firstUrl)).toBe(true);
    expect(tracker.revoked).not.toContain(firstUrl);

    first.unmount();
    expect(tracker.active.size).toBe(0);

    // Remonta em StrictMode com Blob ja presente no cache do QueryClient
    const second = render(
      <StrictMode>
        <QueryClientProvider client={qc}>
          <Probe map="chernarusplus" hasImage />
        </QueryClientProvider>
      </StrictMode>,
    );

    await waitFor(() => {
      const text = screen.getByTestId("url").textContent!;
      expect(text).toMatch(/^blob:/);
      expect(text).not.toBe(firstUrl);
    });
    const secondUrl = screen.getByTestId("url").textContent!;
    expect(tracker.active.has(secondUrl)).toBe(true);
    expect(tracker.revoked).not.toContain(secondUrl);

    second.unmount();
    expect(tracker.active.size).toBe(0);
  });
});
