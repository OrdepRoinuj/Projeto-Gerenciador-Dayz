import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { AuthProvider } from "../auth";
import { DialogsProvider } from "../components/Dialogs";
import { Depot } from "./Depot";
import type { DepotVersion, Job, RoleName } from "../api";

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
  versions?: DepotVersion[] | (() => DepotVersion[]);
  jobs?: Job[] | (() => Job[]);
  onCheck?: () => Promise<Response>;
  onUpdateOne?: (id: string) => Promise<Response>;
  onUpdatePending?: () => Promise<Response>;
  onRepair?: (id: string) => Promise<Response>;
  onDelete?: (id: string) => Promise<Response>;
  onImportLocal?: (body: { slug: string; path: string; name?: string }) => Promise<Response>;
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
      const list = typeof opts.versions === "function" ? opts.versions() : (opts.versions ?? makeVersions());
      return jsonResp(list);
    }
    if (url.includes("/v1/jobs") && (!init?.method || init.method === "GET")) {
      const list = typeof opts.jobs === "function" ? opts.jobs() : (opts.jobs ?? []);
      return jsonResp(list);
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
    const repOne = url.match(/\/v1\/mods\/([^/]+)\/repair$/);
    if (repOne && init?.method === "POST") {
      return opts.onRepair
        ? opts.onRepair(repOne[1])
        : jsonResp({ workshop_id: repOne[1], name: "CF", job_id: "job_rep_1", deduplicated: false, promoted: false }, 202);
    }
    const delOne = url.match(/\/v1\/mods\/([^/]+)$/);
    if (delOne && init?.method === "DELETE") {
      return opts.onDelete
        ? opts.onDelete(delOne[1])
        : jsonResp({ workshop_id: delOne[1], name: "Custom Local", source: "local", versions_removed: 1, freed_bytes: 2 * 1024 * 1024 }, 200);
    }
    if (url.endsWith("/v1/mods/local") && init?.method === "POST") {
      const parsed = init.body ? (JSON.parse(String(init.body)) as { slug: string; path: string; name?: string }) : { slug: "", path: "" };
      return opts.onImportLocal
        ? opts.onImportLocal(parsed)
        : jsonResp({ workshop_id: `local_${parsed.slug}`, version: "sha256-1234567890abcdef" }, 200);
    }
    return jsonResp({ error: `unhandled ${url}` }, 404);
  });

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(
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
  return { ...view, qc };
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
    expect(screen.queryByRole("button", { name: "Incluir mod local" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Atualizar pendentes/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "Atualizar" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Reparar" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Excluir" })).toBeNull();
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

  it("permite Reparar mod Steam com confirmacao explicita e trata conflito 409 (ADR-08)", async () => {
    const user = userEvent.setup();
    let calls = 0;
    renderDepot({
      globalRole: "admin",
      onRepair: async (id) => {
        calls += 1;
        if (calls === 1) {
          return jsonResp({ workshop_id: id, name: "CF", job_id: "job_rep_1", deduplicated: false }, 202);
        }
        return jsonResp({ error: "ja existe um download em andamento para o mod 1559212036" }, 409);
      },
    });

    const cfRow = (await screen.findByText("CF")).closest("tr")!;
    await user.click(within(cfRow).getByRole("button", { name: "Reparar" }));

    const dlg = await screen.findByRole("dialog", { name: "Reparar CF?" });
    expect(dlg.textContent).toMatch(/DayZServer_x64\.exe em execução nunca são interrompidos/);
    await user.click(within(dlg).getByRole("button", { name: "Reparar mod" }));

    const status = await screen.findByRole("status");
    expect(status.textContent).toMatch(/reparo enfileirado \(job job_rep_1\)/);

    // Segunda tentativa retorna 409 Conflict
    await user.click(within(cfRow).getByRole("button", { name: "Reparar" }));
    const dlg2 = await screen.findByRole("dialog", { name: "Reparar CF?" });
    await user.click(within(dlg2).getByRole("button", { name: "Reparar mod" }));
    const err409 = await screen.findByRole("alert");
    expect(err409.getAttribute("data-error-kind")).toBe("conflict");
    expect(err409.textContent).toMatch(/Conflito/);
  });

  it("permite incluir mod local pelo modal, valida slug/caminho, exibe versao sha256 e trata erros ADR-08", async () => {
    const user = userEvent.setup();
    let calls = 0;
    renderDepot({
      globalRole: "admin",
      onImportLocal: async (body) => {
        calls += 1;
        if (calls === 1) return jsonResp({ error: "permissao negada" }, 403);
        if (calls === 2) return jsonResp({ error: "conflito ao publicar" }, 409);
        if (calls === 3) return jsonResp({ error: "daemon indisponivel" }, 503);
        return jsonResp({ workshop_id: `local_${body.slug}`, version: "sha256-1234567890abcdef" }, 200);
      },
    });

    await user.click(await screen.findByRole("button", { name: "Incluir mod local" }));
    const dlg = await screen.findByRole("dialog", { name: "Incluir mod local" });

    const slugInput = within(dlg).getByPlaceholderText("ex.: server_tweaks");
    const pathInput = within(dlg).getByPlaceholderText("ex.: D:\\ModsLocais\\ServerTweaks");
    const nameInput = within(dlg).getByPlaceholderText("ex.: Server Tweaks");
    const submitBtn = within(dlg).getByRole("button", { name: "Importar para o depósito" });

    // 1. Validacao client-side: slug invalido nao chama API.
    await user.type(slugInput, "Slug-Invalido");
    await user.type(pathInput, "D:\\ModsLocais\\Tweaks");
    await user.click(submitBtn);
    expect(within(dlg).getByRole("alert").getAttribute("data-error-kind")).toBe("validation");
    expect(calls).toBe(0);

    // 2. Validacao client-side: traversal '..' nao chama API.
    await user.clear(slugInput);
    await user.type(slugInput, "server_tweaks");
    await user.clear(pathInput);
    await user.type(pathInput, "D:\\ModsLocais\\..\\segredo");
    await user.click(submitBtn);
    expect(within(dlg).getByRole("alert").getAttribute("data-error-kind")).toBe("validation");
    expect(calls).toBe(0);

    // 3. Caminho valido -> testa 403, 409, 503 e sucesso 200 (ADR-08).
    await user.clear(pathInput);
    await user.type(pathInput, "D:\\ModsLocais\\ServerTweaks");
    await user.type(nameInput, "Server Tweaks");

    await user.click(submitBtn);
    const e403 = await within(dlg).findByRole("alert");
    expect(e403.getAttribute("data-error-kind")).toBe("auth");
    expect(e403.textContent).toMatch(/Acesso restrito/);

    await user.click(submitBtn);
    const e409 = await within(dlg).findByRole("alert");
    expect(e409.getAttribute("data-error-kind")).toBe("conflict");
    expect(e409.textContent).toMatch(/Conflito/);

    await user.click(submitBtn);
    const e503 = await within(dlg).findByRole("alert");
    expect(e503.getAttribute("data-error-kind")).toBe("network");
    expect(e503.textContent).toMatch(/Serviço indisponível/);

    await user.click(submitBtn);
    const status = await screen.findByRole("status");
    expect(status.textContent).toContain("local_server_tweaks");
    expect(status.textContent).toContain("sha256-1234567890abcdef");
    expect(screen.queryByRole("dialog", { name: "Incluir mod local" })).toBeNull();
  });

  it("exibe link externo do Steam Workshop apenas para mods nao locais", async () => {
    renderDepot({ globalRole: "viewer" });
    const cfLink = (await screen.findByRole("link", { name: "CF" })) as HTMLAnchorElement;
    expect(cfLink.href).toBe("https://steamcommunity.com/sharedfiles/filedetails/?id=1559212036");
    expect(cfLink.target).toBe("_blank");
    expect(cfLink.rel).toContain("noopener");
    expect(cfLink.rel).toContain("noreferrer");

    // Mod local nao possui link para o Steam Workshop.
    expect(screen.getByText("Custom Local")).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Custom Local" })).toBeNull();
  });

  it("exibe status dinamico Atualizando/Reparando na linha e limpa o job ao concluir", async () => {
    let currentJobs: Job[] = [
      {
        id: "job_run_cf",
        queue: "steamcmd",
        instance_id: null,
        type: "download_mod",
        status: "running",
        progress_pct: 45,
        workshop_id: "1559212036",
        repair: false,
        error: null,
        requested_by: "admin",
        created_at: Date.now(),
        started_at: Date.now(),
        finished_at: null,
      },
      {
        id: "job_rep_cot",
        queue: "steamcmd",
        instance_id: null,
        type: "download_mod",
        status: "running",
        progress_pct: 70,
        workshop_id: "1564026768",
        repair: true,
        error: null,
        requested_by: "admin",
        created_at: Date.now(),
        started_at: Date.now(),
        finished_at: null,
      },
    ];

    const { qc } = renderDepot({
      globalRole: "admin",
      jobs: () => currentJobs,
    });

    const cfRow = (await screen.findByRole("link", { name: "CF" })).closest("tr")!;
    const cotRow = screen.getByRole("link", { name: "Community-Online-Tools" }).closest("tr")!;

    expect(await within(cfRow).findByText("Atualizando… 45%")).toBeTruthy();
    expect(within(cfRow).getByText("job job_run_cf")).toBeTruthy();
    expect((within(cfRow).getByRole("button", { name: "Atualizar" }) as HTMLButtonElement).disabled).toBe(true);
    expect((within(cfRow).getByRole("button", { name: "Reparar" }) as HTMLButtonElement).disabled).toBe(false);

    expect(within(cotRow).getByText("Reparando… 70%")).toBeTruthy();
    expect(within(cotRow).getByText("job job_rep_cot")).toBeTruthy();
    expect((within(cotRow).getByRole("button", { name: "Reparar" }) as HTMLButtonElement).disabled).toBe(true);

    // Simula conclusao dos jobs (como ocorre via /api/events -> invalidateQueries): display e badge voltam ao normal.
    currentJobs = currentJobs.map((j) => ({ ...j, status: "completed", progress_pct: 100, finished_at: Date.now() }));
    await qc.invalidateQueries({ queryKey: ["jobs"] });

    expect(await within(cfRow).findByText("Atualização disponível")).toBeTruthy();
    expect(within(cfRow).queryByText("job job_run_cf")).toBeNull();
    expect(within(cotRow).getByText("Atualizado")).toBeTruthy();
    expect(within(cotRow).queryByText("job job_rep_cot")).toBeNull();
  });

  it("identifica mod sem instancias, exibe Excluir apenas para Admin+ e exige confirmacao explicita", async () => {
    const user = userEvent.setup();
    let currentVersions = makeVersions();
    const deletedIds: string[] = [];

    renderDepot({
      globalRole: "admin",
      versions: () => currentVersions,
      onDelete: async (id) => {
        deletedIds.push(id);
        currentVersions = currentVersions.filter((v) => v.workshop_id !== id);
        return jsonResp({ workshop_id: id, name: "Custom Local", source: "local", versions_removed: 1, freed_bytes: 2 * 1024 * 1024 }, 200);
      },
    });

    const cfRow = (await screen.findByText("CF")).closest("tr")!;
    const localRow = screen.getByText("Custom Local").closest("tr")!;

    // Mod vinculado nao exibe badge "Sem instâncias" nem botao Excluir.
    expect(within(cfRow).queryByText("Sem instâncias")).toBeNull();
    expect(within(cfRow).queryByRole("button", { name: "Excluir" })).toBeNull();

    // Mod sem instancias exibe badge "Sem instâncias" e botao Excluir habilitado.
    expect(within(localRow).getByText("Sem instâncias")).toBeTruthy();
    const delBtn = within(localRow).getByRole("button", { name: "Excluir" }) as HTMLButtonElement;
    expect(delBtn.disabled).toBe(false);

    // Cancelar confirmacao nao chama a API.
    await user.click(delBtn);
    const dlgCancel = await screen.findByRole("dialog", { name: "Excluir Custom Local do depósito?" });
    await user.click(within(dlgCancel).getByRole("button", { name: "Cancelar" }));
    expect(deletedIds).toEqual([]);

    // Confirmar exclusao chama DELETE /v1/mods/local_custom, exibe status e remove o item da lista.
    await user.click(delBtn);
    const dlgConfirm = await screen.findByRole("dialog", { name: "Excluir Custom Local do depósito?" });
    await user.click(within(dlgConfirm).getByRole("button", { name: "Excluir mod" }));

    expect(deletedIds).toEqual(["local_custom"]);
    const status = await screen.findByRole("status");
    expect(status.textContent).toMatch(/Custom Local excluído do depósito/);
    expect(screen.queryByText("Custom Local")).toBeNull();
  });

  it("oculta Excluir para Viewer e trata erros 403, 409 e 503/rede na exclusao (ADR-08)", async () => {
    const user = userEvent.setup();

    // Viewer ve o badge "Sem instâncias" mas nao ve acao Excluir.
    renderDepot({ globalRole: "viewer" });
    expect(await screen.findByText("Sem instâncias")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Excluir" })).toBeNull();
    cleanup();

    // Admin recebe 403, 409 e 503 na exclusao.
    let attempt = 0;
    renderDepot({
      globalRole: "admin",
      onDelete: async () => {
        attempt += 1;
        if (attempt === 1) return jsonResp({ error: "permissao negada" }, 403);
        if (attempt === 2) return jsonResp({ error: "mod ainda vinculado a instancia" }, 409);
        return jsonResp({ error: "daemon indisponivel" }, 503);
      },
    });

    const localRow = (await screen.findByText("Custom Local")).closest("tr")!;
    const delBtn = within(localRow).getByRole("button", { name: "Excluir" });

    // 403 -> auth
    await user.click(delBtn);
    await user.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Excluir mod" }));
    const e403 = await screen.findByRole("alert");
    expect(e403.getAttribute("data-error-kind")).toBe("auth");
    expect(e403.textContent).toMatch(/Acesso restrito/);

    // 409 -> conflict
    await user.click(delBtn);
    await user.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Excluir mod" }));
    const e409 = await screen.findByRole("alert");
    expect(e409.getAttribute("data-error-kind")).toBe("conflict");
    expect(e409.textContent).toMatch(/Conflito/);

    // 503 -> network
    await user.click(delBtn);
    await user.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Excluir mod" }));
    const e503 = await screen.findByRole("alert");
    expect(e503.getAttribute("data-error-kind")).toBe("network");
    expect(e503.textContent).toMatch(/Serviço indisponível/);
  });
});
