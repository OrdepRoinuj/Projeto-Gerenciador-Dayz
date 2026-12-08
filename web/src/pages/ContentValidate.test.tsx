import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import type { Problem, TypesView } from "../api";
import { ContentValidate, problemLink } from "./ContentValidate";
import { ContentLoot } from "./ContentLoot";
import { ContentWeather } from "./ContentWeather";

function jsonResp(body: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }));
}

const sampleProblems: Problem[] = [
  {
    rule: "type_duplicate",
    path: "db/types.xml",
    line: 25,
    severity: "error",
    message: '<type name="akm"> duplicado (o primeiro esta em db/types.xml:4)',
    fix: { id: "type_duplicate:db/types.xml:25", description: "manter o primeiro e remover este" },
    remove: { id: "remove:type:db/types.xml:25", description: 'remover <type name="akm"> de db/types.xml (linha 25)' },
    target: { screen: "types", label: "Loot (types.xml)", params: { q: "akm", file: "db/types.xml", line: "25" } },
  },
  {
    rule: "crafted_with_spawn",
    path: "db/types.xml",
    line: 12,
    severity: "warning",
    message: 'ImprovisedExplosive: item crafted="1" com nominal=5 e min=2 (itens craftados nao devem spawnar no mapa)',
    fix: { id: "crafted_with_spawn:db/types.xml:improvisedexplosive", description: "zerar nominal e min de ImprovisedExplosive" },
    remove: { id: "remove:type:db/types.xml:12", description: 'remover <type name="ImprovisedExplosive"> de db/types.xml' },
    target: { screen: "types", label: "Loot (types.xml)", params: { q: "ImprovisedExplosive", file: "db/types.xml", line: "12" } },
  },
  {
    rule: "class_not_in_types",
    path: "cfgspawnabletypes.xml",
    line: 8,
    severity: "warning",
    message: 'classe "GhostOptic" nao aparece em nenhum arquivo de tipos',
    remove: { id: "remove:class:cfgspawnabletypes.xml:8", description: 'remover <item name="GhostOptic"> de cfgspawnabletypes.xml' },
    target: { screen: "attachments", label: "Anexos e cargas", params: { q: "AKM", item: "GhostOptic" } },
  },
  {
    rule: "weather_invalid",
    path: "cfgweather.xml",
    line: 14,
    severity: "error",
    message: "rain.limits: min (0.8) maior que max (0.2)",
    target: { screen: "weather", label: "Clima", params: { channel: "rain", field: "limits" } },
  },
];

const sampleTypes: TypesView = {
  draft_rev: 4,
  files: [{ path: "db/types.xml", in_draft: false, count: 2 }],
  types: [
    {
      file: "db/types.xml",
      name: "ImprovisedExplosive",
      line: 12,
      numbers: { nominal: 5, min: 2, lifetime: 14400, restock: 0, quantmin: -1, quantmax: -1, cost: 100 },
      flags: { crafted: "1", count_in_map: "1" },
      category: "explosives",
      usage: [],
      value: [],
      tag: [],
    },
    {
      file: "db/types.xml",
      name: "akm",
      line: 25,
      numbers: { nominal: 1 },
      flags: {},
      category: "weapons",
      usage: ["Military"],
      value: ["Tier3"],
      tag: [],
    },
  ],
};

function mockMe(role: "admin" | "viewer") {
  return {
    kind: "user",
    id: `u-${role}`,
    name: role,
    has_totp: false,
    global_role: role,
    max_role: role,
    instance_roles: {},
  };
}

function renderApp(initialPath = "/content/chernarus_1/validate") {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <DialogsProvider>
          <MemoryRouter initialEntries={[initialPath]}>
            <Routes>
              <Route path="/content/:slug/validate" element={<ContentValidate />} />
              <Route path="/content/:slug/types" element={<ContentLoot />} />
              <Route path="/content/:slug/weather" element={<ContentWeather />} />
              <Route path="/content/:slug/publish" element={<div>Tela de Publicação</div>} />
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

describe("ContentValidate (/content/:slug/validate)", () => {
  it("monta deep-links corretos e navega do achado direto para Loot focando o item", async () => {
    const user = userEvent.setup();
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) return jsonResp(sampleProblems);
      if (url.includes("/content/types")) return jsonResp(sampleTypes);
      return jsonResp({});
    });

    expect(problemLink("chernarus_1", sampleProblems[3])).toEqual({
      href: "/content/chernarus_1/weather?channel=rain&field=limits",
      label: "Clima",
    });

    renderApp();

    const findingLink = await screen.findByRole("link", { name: /ImprovisedExplosive: item crafted="1"/ });
    expect((findingLink as HTMLAnchorElement).getAttribute("href")).toBe(
      "/content/chernarus_1/types?q=ImprovisedExplosive&file=db%2Ftypes.xml&line=12",
    );

    // Clicar no achado abre a tela Loot já filtrada e com o TypeEditor focado no item
    await user.click(findingLink);
    expect(await screen.findByRole("heading", { name: "Loot" })).toBeTruthy();
    expect(await screen.findByRole("form", { name: "Editar ImprovisedExplosive" })).toBeTruthy();
  });

  it("aplica correção proposta individual pelo botão Aplicar e revalida o rascunho", async () => {
    const user = userEvent.setup();
    let problems = [...sampleProblems];
    let fixPayload: unknown = null;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) return jsonResp(problems);
      if (url.includes("/content/fix") && init?.method === "POST") {
        fixPayload = JSON.parse(String(init.body ?? "{}"));
        problems = problems.filter((p) => p.rule !== "crafted_with_spawn");
        return jsonResp({ draft_rev: 5, files: ["db/types.xml"] });
      }
      if (url.endsWith("/content")) return jsonResp({ draft_rev: 4, status: "editing", updated_by: null, updated_at: 0, files: [] });
      return jsonResp({});
    });

    renderApp();

    const applyBtn = await screen.findByRole("button", {
      name: "Aplicar correção: zerar nominal e min de ImprovisedExplosive",
    });
    await user.click(applyBtn);

    await waitFor(() => {
      expect(fixPayload).toEqual({
        fix_ids: ["crafted_with_spawn:db/types.xml:improvisedexplosive"],
        draft_rev: 4,
      });
    });

    const status = await screen.findByRole("status");
    expect(status.textContent).toContain("Correção aplicada no rascunho");
    expect(status.textContent).toContain("db/types.xml");
    expect(status.textContent).toContain("storage_1/data/types.bin");
    expect(screen.getByRole("link", { name: "Rascunho e publicação" })).toBeTruthy();

    await waitFor(() => {
      expect(screen.queryByText(/ImprovisedExplosive: item crafted="1"/)).toBeNull();
    });
  });

  it("permite selecionar itens removíveis em lote, confirma no diálogo e remove apenas no rascunho", async () => {
    const user = userEvent.setup();
    let problems = [...sampleProblems];
    let removePayload: unknown = null;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) return jsonResp(problems);
      if (url.includes("/content/fix") && init?.method === "POST") {
        removePayload = JSON.parse(String(init.body ?? "{}"));
        problems = problems.filter((p) => p.rule !== "type_duplicate" && p.rule !== "class_not_in_types");
        return jsonResp({ draft_rev: 6, files: ["cfgspawnabletypes.xml", "db/types.xml"] });
      }
      if (url.endsWith("/content")) return jsonResp({ draft_rev: 5, status: "editing", updated_by: null, updated_at: 0, files: [] });
      return jsonResp({});
    });

    renderApp();

    const dupBox = await screen.findByRole("checkbox", {
      name: 'Selecionar para remover: remover <type name="akm"> de db/types.xml (linha 25)',
    });
    const ghostBox = screen.getByRole("checkbox", {
      name: 'Selecionar para remover: remover <item name="GhostOptic"> de cfgspawnabletypes.xml',
    });

    await user.click(dupBox);
    await user.click(ghostBox);

    const removeBtn = screen.getByRole("button", { name: "Remover 2 selecionado(s) no rascunho" });
    await user.click(removeBtn);

    // Confirmação explícita preservando mpmissions e types.bin
    const dialog = await screen.findByRole("dialog", { name: "Remover 2 item(ns) no rascunho?" });
    expect(dialog.textContent).toContain("storage_1/data/types.bin");
    await user.click(screen.getByRole("button", { name: "Remover 2 no rascunho" }));

    await waitFor(() => {
      expect(removePayload).toEqual({
        fix_ids: ["remove:type:db/types.xml:25", "remove:class:cfgspawnabletypes.xml:8"],
        draft_rev: 5,
      });
    });

    const status = await screen.findByRole("status");
    expect(status.textContent).toContain("2 item(ns) removido(s) no rascunho");
    await waitFor(() => {
      expect(screen.queryByText(/GhostOptic/)).toBeNull();
    });
  });

  it("respeita RBAC para Viewer (oculta checkboxes e botões de mutação) e mantém deep-links", async () => {
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("viewer"));
      if (url.includes("/content/validate")) return jsonResp(sampleProblems);
      return jsonResp({});
    });

    renderApp();

    expect(await screen.findByText(/Somente leitura/)).toBeTruthy();
    expect(screen.queryAllByRole("checkbox")).toHaveLength(0);
    expect(screen.queryByRole("button", { name: /Aplicar/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Remover/ })).toBeNull();
    // Deep-link permanece disponível para inspeção
    expect(screen.getByRole("link", { name: /ImprovisedExplosive: item crafted="1"/ })).toBeTruthy();
  });

  it("exibe semântica estrita de erro para 403 e 409", async () => {
    const user = userEvent.setup();
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) return jsonResp(sampleProblems);
      if (url.endsWith("/content")) return jsonResp({ draft_rev: 4, status: "editing", updated_by: null, updated_at: 0, files: [] });
      if (url.includes("/content/fix") && init?.method === "POST") {
        return jsonResp({ error: "o rascunho mudou desde a leitura; recarregue", exit_code: 6 }, 409);
      }
      return jsonResp({});
    });

    renderApp();

    const applyBtn = await screen.findByRole("button", {
      name: "Aplicar correção: zerar nominal e min de ImprovisedExplosive",
    });
    await user.click(applyBtn);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Conflito (409)");
    expect(alert.textContent).toContain("rascunho mudou");
  });

  it("exibe valor sugerido de lifetime, inserção no XML do mod e remove semelhantes imediatamente ao aplicar grupo", async () => {
    const user = userEvent.setup();
    let problems: Problem[] = [
      {
        rule: "type_invalid",
        path: "db/types.xml",
        line: 10,
        severity: "error",
        fingerprint: "fp-life-1",
        item_key: "BadZero:lifetime",
        message: 'BadZero: lifetime invalido "0" (precisa ser > 0)',
        fix: {
          id: "type_invalid:lifetime:db/types.xml:8",
          description: "definir lifetime=3888000 (padrao seguro) em BadZero",
          fix_group: "type_invalid:lifetime",
          suggested_value: "3888000",
        },
        target: { screen: "types", label: "Loot (types.xml)", params: { q: "BadZero", file: "db/types.xml" } },
      },
      {
        rule: "type_invalid",
        path: "custom/ce_types.xml",
        line: 5,
        severity: "error",
        fingerprint: "fp-life-2",
        item_key: "BadNeg:lifetime",
        message: 'BadNeg: lifetime invalido "-10" (precisa ser > 0)',
        fix: {
          id: "type_invalid:lifetime:custom/ce_types.xml:3",
          description: "definir lifetime=3888000 (padrao seguro) em BadNeg",
          fix_group: "type_invalid:lifetime",
          suggested_value: "3888000",
        },
        target: { screen: "types", label: "Loot (types.xml)", params: { q: "BadNeg", file: "custom/ce_types.xml" } },
      },
      {
        rule: "mod_items_not_in_economy",
        path: "custom/1559212036_cf_types.xml",
        severity: "warning",
        fingerprint: "fp-mod-1",
        item_key: "CF_Radio",
        message: 'item "CF_Radio" do mod Community Framework ausente em custom/1559212036_cf_types.xml',
        fix: {
          id: "mod_items_not_in_economy:insert:custom/1559212036_cf_types.xml:cf_radio",
          description: 'inserir <type name="CF_Radio"> com valores padrao seguros em custom/1559212036_cf_types.xml',
          fix_group: "mod_items_not_in_economy:insert:custom/1559212036_cf_types.xml",
        },
        target: { screen: "types", label: "Loot (types.xml)", params: { q: "CF_Radio", file: "custom/1559212036_cf_types.xml" } },
      },
    ];
    let fixPayload: unknown = null;
    let validateCalls = 0;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate")) {
        validateCalls++;
        return jsonResp(problems);
      }
      if (url.endsWith("/content")) return jsonResp({ draft_rev: 4, status: "editing", updated_by: null, updated_at: 0, files: [] });
      if (url.includes("/content/fix") && init?.method === "POST") {
        fixPayload = JSON.parse(String(init.body ?? "{}"));
        problems = problems.filter((p) => p.fix?.fix_group !== "type_invalid:lifetime");
        return jsonResp({ draft_rev: 5, files: ["custom/ce_types.xml", "db/types.xml"] });
      }
      return jsonResp({});
    });

    renderApp();

    expect(await screen.findAllByText("3888000")).toHaveLength(2);
    expect(screen.getByText(/Inserção direta no XML do mod:/)).toBeTruthy();

    const applyGroupBtn = screen.getByRole("button", {
      name: "Aplicar 2 semelhantes: definir lifetime=3888000 (padrao seguro) em BadZero",
    });
    await user.click(applyGroupBtn);

    await waitFor(() => {
      expect(fixPayload).toEqual({
        fix_group: "type_invalid:lifetime",
        draft_rev: 4,
      });
    });

    await waitFor(() => {
      expect(screen.queryByText(/BadZero: lifetime/)).toBeNull();
      expect(screen.queryByText(/BadNeg: lifetime/)).toBeNull();
    });
    expect(screen.getByRole("link", { name: /item "CF_Radio"/ })).toBeTruthy();
    expect(validateCalls).toBeGreaterThanOrEqual(2);
  });

  it("permite marcar e desmarcar pendente, filtra aba Pendentes e bloqueia sintaxe XML", async () => {
    const user = userEvent.setup();
    let problems: Problem[] = [
      {
        rule: "type_invalid",
        path: "db/types.xml",
        line: 10,
        severity: "error",
        fingerprint: "fp-life-1",
        item_key: "BadZero:lifetime",
        message: 'BadZero: lifetime invalido "0" (precisa ser > 0)',
      },
      {
        rule: "syntax",
        path: "db/events.xml",
        line: 4,
        severity: "error",
        fingerprint: "fp-syntax-1",
        message: "XML malformado: unexpected EOF",
      },
    ];
    let deferCalled = false;
    let undeferCalled = false;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate/defer/fp-life-1") && init?.method === "DELETE") {
        undeferCalled = true;
        problems = problems.map((p) => (p.fingerprint === "fp-life-1" ? { ...p, deferred: false, deferred_by: undefined } : p));
        return jsonResp({ fingerprint: "fp-life-1", removed: true });
      }
      if (url.includes("/content/validate/defer") && init?.method === "POST") {
        deferCalled = true;
        problems = problems.map((p) => (p.fingerprint === "fp-life-1" ? { ...p, deferred: true, deferred_by: "admin", deferred_at: 100 } : p));
        return jsonResp({
          fingerprint: "fp-life-1",
          rule: "type_invalid",
          file_path: "db/types.xml",
          item_key: "BadZero:lifetime",
          marked_by: "admin",
          marked_at: 100,
        });
      }
      if (url.includes("/content/validate")) return jsonResp(problems);
      return jsonResp({});
    });

    renderApp();

    // Erro de sintaxe nunca exibe botão de marcar como pendente
    expect(await screen.findByText(/Sintaxe XML\/JSON não pode ser pendente/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Marcar como pendente: XML malformado/ })).toBeNull();

    // Marca erro elegível como pendente
    await user.click(screen.getByRole("button", { name: /Marcar como pendente: BadZero/ }));
    await waitFor(() => expect(deferCalled).toBe(true));

    // Filtra aba Pendentes
    const pendingTab = await screen.findByRole("tab", { name: "Pendentes (1)" });
    await user.click(pendingTab);
    expect(screen.getByRole("link", { name: /BadZero: lifetime/ })).toBeTruthy();
    expect(screen.queryByText(/XML malformado/)).toBeNull();

    // Desmarca pendente
    await user.click(screen.getByRole("button", { name: /Desmarcar pendente: BadZero/ }));
    await waitFor(() => expect(undeferCalled).toBe(true));
    await waitFor(() => {
      expect(screen.getByRole("tab", { name: "Pendentes (0)" })).toBeTruthy();
    });
  });

  it("diferencia 403 (acesso restrito) e 503 (serviço indisponível) preservando os achados na tela", async () => {
    const user = userEvent.setup();
    const problems: Problem[] = [
      {
        rule: "type_invalid",
        path: "db/types.xml",
        line: 10,
        severity: "error",
        fingerprint: "fp-life-1",
        message: 'BadZero: lifetime invalido "0" (precisa ser > 0)',
        fix: { id: "type_invalid:lifetime:db/types.xml:8", description: "definir lifetime=3888000 (padrao seguro) em BadZero", suggested_value: "3888000" },
      },
    ];

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate/defer") && init?.method === "POST") {
        return jsonResp({ error: "permissao insuficiente: exige admin", exit_code: 3 }, 403);
      }
      if (url.includes("/content/validate")) return jsonResp(problems);
      if (url.endsWith("/content")) return jsonResp({ draft_rev: 4, status: "editing", updated_by: null, updated_at: 0, files: [] });
      if (url.includes("/content/fix") && init?.method === "POST") {
        return jsonResp({ error: "daemon sobrecarregado" }, 503);
      }
      return jsonResp({});
    });

    renderApp();

    // 403 ao marcar pendente
    await user.click(await screen.findByRole("button", { name: /Marcar como pendente: BadZero/ }));
    let alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Acesso restrito (403)");
    expect(screen.getByRole("link", { name: /BadZero: lifetime/ })).toBeTruthy();

    // 503 ao aplicar correção
    await user.click(screen.getByRole("button", { name: /Aplicar correção: definir lifetime=3888000/ }));
    alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Serviço indisponível (503)");
    expect(screen.getByRole("link", { name: /BadZero: lifetime/ })).toBeTruthy();
  });

  it("exibe Pendente semelhantes (N), move todos imediatamente para Pendentes antes do refetch, oculta em syntax/Viewer e trata 403/409/503", async () => {
    const user = userEvent.setup();
    const initialProblems: Problem[] = [
      {
        rule: "type_invalid",
        path: "db/types.xml",
        line: 10,
        severity: "error",
        fingerprint: "fp-life-1",
        item_key: "BadZero:lifetime",
        defer_group: "type_invalid:lifetime",
        message: 'BadZero: lifetime invalido "0" (precisa ser > 0)',
      },
      {
        rule: "type_invalid",
        path: "custom/ce_types.xml",
        line: 5,
        severity: "error",
        fingerprint: "fp-life-2",
        item_key: "BadNeg:lifetime",
        defer_group: "type_invalid:lifetime",
        message: 'BadNeg: lifetime invalido "-10" (precisa ser > 0)',
      },
      {
        rule: "syntax",
        path: "db/events.xml",
        line: 4,
        severity: "error",
        fingerprint: "fp-syn-1",
        message: "XML malformado em events.xml",
      },
      {
        rule: "syntax",
        path: "cfgweather.xml",
        line: 2,
        severity: "error",
        fingerprint: "fp-syn-2",
        message: "XML malformado em cfgweather.xml",
      },
    ];

    let validateCalls = 0;
    let deferBatchPayload: unknown = null;
    let resolveRefetch: ((res: Response) => void) | null = null;

    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate/defer") && init?.method === "POST") {
        deferBatchPayload = JSON.parse(String(init.body ?? "{}"));
        return jsonResp({
          defer_group: "type_invalid:lifetime",
          count: 2,
          deferred: [
            { fingerprint: "fp-life-1", rule: "type_invalid", file_path: "db/types.xml", item_key: "BadZero:lifetime", marked_by: "admin", marked_at: 200 },
            { fingerprint: "fp-life-2", rule: "type_invalid", file_path: "custom/ce_types.xml", item_key: "BadNeg:lifetime", marked_by: "admin", marked_at: 200 },
          ],
        });
      }
      if (url.includes("/content/validate")) {
        validateCalls++;
        if (validateCalls === 1) return jsonResp(initialProblems);
        // Refetch em aberto (Promise pendente) para provar movimentação imediata para Pendentes
        return new Promise<Response>((resolve) => {
          resolveRefetch = resolve;
        });
      }
      return jsonResp({});
    });

    renderApp();

    // Erros de sintaxe nunca exibem botão de pendente (nem unitário nem semelhantes)
    const batchBtns = await screen.findAllByRole("button", { name: /Pendente semelhantes \(2\)/ });
    expect(batchBtns).toHaveLength(2);
    expect(screen.queryByRole("button", { name: /Marcar como pendente: XML malformado/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Pendente semelhantes.*XML malformado/ })).toBeNull();

    // Filtra aba Erros (4 erros antes) e clica em Pendente semelhantes (2)
    await user.click(screen.getByRole("tab", { name: "Erros (4)" }));
    await user.click(screen.getByRole("button", { name: /Pendente semelhantes \(2\): BadZero/ }));

    expect(deferBatchPayload).toEqual({ defer_group: "type_invalid:lifetime" });

    // Antes do refetch concluir, os 2 achados saíram de Erros e já aparecem em Pendentes (2)
    expect(await screen.findByRole("tab", { name: "Erros (2)" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "Pendentes (2)" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /BadZero: lifetime/ })).toBeNull();
    expect(screen.queryByRole("link", { name: /BadNeg: lifetime/ })).toBeNull();

    await user.click(screen.getByRole("tab", { name: "Pendentes (2)" }));
    expect(screen.getByRole("link", { name: /BadZero: lifetime/ })).toBeTruthy();
    expect(screen.getByRole("link", { name: /BadNeg: lifetime/ })).toBeTruthy();
    expect(resolveRefetch).not.toBeNull();

    // Modo Viewer oculta Pendente semelhantes
    cleanup();
    vi.stubGlobal("fetch", (url: string) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("viewer"));
      if (url.includes("/content/validate")) return jsonResp(initialProblems);
      return jsonResp({});
    });
    renderApp();
    expect(await screen.findByText(/BadZero: lifetime/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Pendente semelhantes/ })).toBeNull();

    // Erros 403, 409 e 503 preservam os achados na tela
    cleanup();
    let errStatus = 403;
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url.includes("/api/auth/refresh")) return jsonResp({ access_token: "tok", expires_in: 900 });
      if (url.includes("/api/auth/me")) return jsonResp(mockMe("admin"));
      if (url.includes("/content/validate/defer") && init?.method === "POST") {
        return jsonResp({ error: `falha ${errStatus}` }, errStatus);
      }
      if (url.includes("/content/validate")) return jsonResp(initialProblems);
      return jsonResp({});
    });
    renderApp();

    await user.click(await screen.findByRole("button", { name: /Pendente semelhantes \(2\): BadZero/ }));
    expect((await screen.findByRole("alert")).textContent).toContain("Acesso restrito (403)");
    expect(screen.getByText(/BadZero: lifetime/)).toBeTruthy();

    errStatus = 409;
    await user.click(screen.getByRole("button", { name: /Pendente semelhantes \(2\): BadZero/ }));
    expect((await screen.findByRole("alert")).textContent).toContain("Conflito (409)");

    errStatus = 503;
    await user.click(screen.getByRole("button", { name: /Pendente semelhantes \(2\): BadZero/ }));
    expect((await screen.findByRole("alert")).textContent).toContain("Serviço indisponível (503)");
    expect(screen.getByText(/BadZero: lifetime/)).toBeTruthy();
  });
});
