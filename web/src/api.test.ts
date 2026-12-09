import { afterEach, describe, expect, it, vi } from "vitest";
import {
  api,
  ApiError,
  apiText,
  getAccessToken,
  getInstanceUpdatePrecheck,
  login,
  logout,
  refresh,
  saveContentFile,
  setAccessToken,
  setUnauthenticatedHandler,
} from "./api";

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

afterEach(() => {
  vi.unstubAllGlobals();
  setUnauthenticatedHandler(null);
  setAccessToken(null);
  localStorage.clear();
  sessionStorage.clear();
});

describe("cliente da API", () => {
  it("num 401 faz refresh pelo cookie e repete com o token novo", async () => {
    setAccessToken("velho");
    const calls: Array<{ url: string; auth?: string }> = [];
    vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
      const auth = (init?.headers as Record<string, string> | undefined)?.Authorization;
      calls.push({ url, auth });
      if (url === "/api/auth/refresh") return json(200, { access_token: "novo" });
      return auth === "Bearer novo" ? json(200, [{ id: "chernarus_1" }]) : json(401, { error: "auth: nao autenticado", exit_code: 5 });
    }));
    const out = await api<Array<{ id: string }>>("/v1/instances");
    expect(out[0].id).toBe("chernarus_1");
    expect(calls.map((c) => c.url)).toEqual(["/v1/instances", "/api/auth/refresh", "/v1/instances"]);
  });

  it("propaga erro e exit code; 403 com TOTP pede MFA sem derrubar a sessao", async () => {
    setAccessToken("tok-ativo");
    const onUnauth = vi.fn();
    setUnauthenticatedHandler(onUnauth);
    vi.stubGlobal("fetch", vi.fn(async () => json(403, { error: "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", exit_code: 5 })));
    const err = (await api("/v1/instances/x", { method: "DELETE" }).catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.exitCode).toBe(5);
    expect(err.needsOTP).toBe(true);
    expect(onUnauth).not.toHaveBeenCalled();
    expect(getAccessToken()).toBe("tok-ativo");
  });

  it("envia o codigo TOTP no cabecalho X-Ord-OTP", async () => {
    const f = vi.fn(async () => new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", f);
    await api("/v1/auth/keys", { method: "POST", body: { name: "ci" }, otp: "123456" });
    const init = (f.mock.calls[0] as unknown as [string, RequestInit])[1];
    expect((init.headers as Record<string, string>)["X-Ord-OTP"]).toBe("123456");
  });

  it("em 401 com refresh rejeitado (401) limpa token em memoria e aciona onUnauthenticated", async () => {
    setAccessToken("expirado");
    const onUnauth = vi.fn();
    setUnauthenticatedHandler(onUnauth);
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (url === "/api/auth/refresh") return json(401, { error: "auth: sessao revogada", exit_code: 5 });
      return json(401, { error: "auth: nao autenticado", exit_code: 5 });
    }));

    const err = (await api("/v1/health").catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(401);
    expect(getAccessToken()).toBeNull();
    expect(onUnauth).toHaveBeenCalledTimes(1);
    expect(localStorage.length).toBe(0);
    expect(sessionStorage.length).toBe(0);
  });

  it("em 401 cujo refresh falha por 503 ou rede trata como indisponivel sem disparar onUnauthenticated", async () => {
    setAccessToken("tok-velho");
    const onUnauth = vi.fn();
    setUnauthenticatedHandler(onUnauth);
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (url === "/api/auth/refresh") return json(503, { error: "service unavailable" });
      return json(401, { error: "auth: nao autenticado", exit_code: 5 });
    }));

    const err = (await api("/v1/health").catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(503);
    expect(onUnauth).not.toHaveBeenCalled();
  });

  it("apiText tambem limpa sessao e aciona onUnauthenticated em 401 sem refresh valido", async () => {
    setAccessToken("expirado");
    const onUnauth = vi.fn();
    setUnauthenticatedHandler(onUnauth);
    vi.stubGlobal("fetch", vi.fn(async () => json(401, { error: "auth: nao autenticado", exit_code: 5 })));

    const err = (await apiText("/v1/instances/x/logs").catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(401);
    expect(getAccessToken()).toBeNull();
    expect(onUnauth).toHaveBeenCalledTimes(1);
  });

  it("login mantem access_token apenas em memoria sem gravar em localStorage/sessionStorage", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(200, {
      access_token: "jwt-memoria",
      expires_at: "2026-12-02T20:00:00Z",
      user_id: "u1",
      username: "dono",
    })));

    await login("dono", "segredo-super-forte");
    expect(getAccessToken()).toBe("jwt-memoria");
    expect(localStorage.length).toBe(0);
    expect(sessionStorage.length).toBe(0);
  });

  it("logout limpa token em memoria, chama /api/auth/logout e impede refresh em voo de restaurar token", async () => {
    setAccessToken("ativo");
    let resolveRefresh!: (r: Response) => void;
    const refreshPending = new Promise<Response>((resolve) => {
      resolveRefresh = resolve;
    });
    const calls: string[] = [];
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      calls.push(url);
      if (url === "/api/auth/refresh") return refreshPending;
      if (url === "/api/auth/logout") return new Response(null, { status: 204 });
      return json(200, {});
    }));

    const inflight = refresh();
    await logout();
    resolveRefresh(json(200, { access_token: "zumbi" }));
    const ok = await inflight;

    expect(ok).toBe(false);
    expect(getAccessToken()).toBeNull();
    expect(calls).toContain("/api/auth/logout");
  });

  it("refresh com notifyOnAuthFailure aciona onUnauthenticated em 401 e preserva sessao em falha de rede", async () => {
    const onUnauth = vi.fn();
    setUnauthenticatedHandler(onUnauth);

    vi.stubGlobal("fetch", vi.fn(async () => Promise.reject(new TypeError("Failed to fetch"))));
    expect(await refresh({ notifyOnAuthFailure: true })).toBe(false);
    expect(onUnauth).not.toHaveBeenCalled();

    vi.stubGlobal("fetch", vi.fn(async () => json(401, { error: "auth: sessao encerrada", exit_code: 5 })));
    expect(await refresh({ notifyOnAuthFailure: true })).toBe(false);
    expect(onUnauth).toHaveBeenCalledTimes(1);
  });

  it("saveContentFile envia corpo bruto application/octet-stream com If-Match e preserva erros 412/413/429", async () => {
    setAccessToken("tok-adm");
    const f = vi.fn(async () => json(200, { draft_rev: 4 }));
    vi.stubGlobal("fetch", f);

    const res = await saveContentFile("chernarus_1", "db/types.xml", "<types/>\n", 3);
    expect(res.draft_rev).toBe(4);
    const [url, init] = f.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/v1/instances/chernarus_1/content/file?path=db%2Ftypes.xml");
    expect(init.method).toBe("PUT");
    const hdrs = init.headers as Record<string, string>;
    expect(hdrs["Content-Type"]).toBe("application/octet-stream");
    expect(hdrs["If-Match"]).toBe("3");
    expect(hdrs.Authorization).toBe("Bearer tok-adm");
    expect(new TextDecoder().decode(init.body as Uint8Array)).toBe("<types/>\n");

    vi.stubGlobal("fetch", vi.fn(async () => json(412, { error: "rascunho mudou", exit_code: 9 })));
    const err412 = (await saveContentFile("chernarus_1", "db/types.xml", "<x/>", 1).catch((e: unknown) => e)) as ApiError;
    expect(err412).toBeInstanceOf(ApiError);
    expect(err412.status).toBe(412);

    vi.stubGlobal("fetch", vi.fn(async () => json(429, { error: "limite de uploads", exit_code: 6 })));
    const err429 = (await saveContentFile("chernarus_1", "db/types.xml", "<x/>", 1).catch((e: unknown) => e)) as ApiError;
    expect(err429.status).toBe(429);
  });

  it("getInstanceUpdatePrecheck consulta GET /v1/instances/{id}/updates/precheck", async () => {
    setAccessToken("tok-adm");
    const f = vi.fn(async () =>
      json(200, {
        steamcmd_queue: { paused: false, busy: false, active_job_type: "", queued_count: 0 },
        rcon: { ok: true, detail: "conectado" },
        disk: { free_bytes: 20 * 1024 ** 3, sufficient: true, warning: "" },
        ready: true,
        warnings: [],
      }),
    );
    vi.stubGlobal("fetch", f);
    const pc = await getInstanceUpdatePrecheck("chernarus_1");
    expect(pc.ready).toBe(true);
    expect(pc.rcon.ok).toBe(true);
    expect((f.mock.calls[0] as unknown as [string])[0]).toBe("/v1/instances/chernarus_1/updates/precheck");
  });
});