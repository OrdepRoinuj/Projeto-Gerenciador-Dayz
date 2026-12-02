import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import { ContentWeather } from "./ContentWeather";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

const sampleWeatherTree = {
  path: "cfgweather.xml",
  exists: true,
  in_draft: false,
  draft_rev: 0,
  root: {
    name: "weather",
    line: 2,
    attrs: [
      ["reset", "0"],
      ["enable", "1"],
    ],
    children: [
      {
        name: "overcast",
        line: 3,
        attrs: [],
        children: [
          {
            name: "current",
            line: 4,
            attrs: [
              ["actual", "0.45"],
              ["time", "120"],
              ["duration", "240"],
            ],
          },
          {
            name: "limits",
            line: 5,
            attrs: [
              ["min", "0.0"],
              ["max", "1.0"],
            ],
          },
        ],
      },
      {
        name: "rain",
        line: 8,
        attrs: [],
        children: [
          {
            name: "thresholds",
            line: 9,
            attrs: [
              ["min", "0.5"],
              ["max", "1.0"],
              ["end", "120"],
            ],
          },
        ],
      },
      {
        name: "windDirection",
        line: 12,
        attrs: [],
        children: [
          {
            name: "limits",
            line: 13,
            attrs: [
              ["min", "-3.14"],
              ["max", "3.14"],
            ],
          },
        ],
      },
    ],
  },
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("ContentWeather (descrições inline e preview XML ao vivo)", () => {
  it("renderiza descrições inline e atualiza o preview XML ao vivo imediatamente ao editar campos", async () => {
    const user = userEvent.setup();

    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) {
        return jsonResp({ kind: "user", id: "u-a", name: "adm", has_totp: false, global_role: "admin", max_role: "admin", instance_roles: {} });
      }
      if (url.includes("/content/xml")) return jsonResp(sampleWeatherTree);
      return jsonResp({});
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/content/chernarus_1/weather"]}>
            <Routes>
              <Route path="/content/:slug/weather" element={<ContentWeather />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>,
    );

    // Descricoes inline presentes
    expect(await screen.findByText(/Cobertura de nuvens/)).toBeTruthy();
    expect(screen.getByText(/Direção do vento em radianos/)).toBeTruthy();
    expect(screen.getByText(/Limiares de nuvens \(overcast\) para ativar/)).toBeTruthy();

    // Preview XML inicial
    const preview = screen.getByTestId("weather-xml-preview");
    expect(preview.textContent).toContain('<current actual="0.45" time="120" duration="240"/>');

    // Altera valor no formulario -> preview atualiza ao vivo imediatamente
    const actualInput = screen.getByLabelText("overcast current actual");
    await user.clear(actualInput);
    await user.type(actualInput, "0.92");
    expect(preview.textContent).toContain('<current actual="0.92" time="120" duration="240"/>');
  });
});
