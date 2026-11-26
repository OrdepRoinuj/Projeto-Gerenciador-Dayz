import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError, setAccessToken } from "./api";

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

afterEach(() => {
  vi.unstubAllGlobals();
  setAccessToken(null);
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

  it("propaga erro e exit code; 403 com TOTP pede MFA", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(403, { error: "auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)", exit_code: 5 })));
    const err = (await api("/v1/instances/x", { method: "DELETE" }).catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.exitCode).toBe(5);
    expect(err.needsOTP).toBe(true);
  });

  it("envia o codigo TOTP no cabecalho X-Ord-OTP", async () => {
    const f = vi.fn(async () => new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", f);
    await api("/v1/auth/keys", { method: "POST", body: { name: "ci" }, otp: "123456" });
    const init = (f.mock.calls[0] as unknown as [string, RequestInit])[1];
    expect((init.headers as Record<string, string>)["X-Ord-OTP"]).toBe("123456");
  });
});