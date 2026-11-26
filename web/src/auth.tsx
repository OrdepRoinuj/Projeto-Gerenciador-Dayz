import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { api, login as apiLogin, logout as apiLogout, refresh, setUnauthenticatedHandler, type Me } from "./api";

type Status = "loading" | "anon" | "authed";

interface AuthState {
  status: Status;
  me: Me | null;
  login: (username: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
  reloadMe: () => Promise<void>;
}

const Ctx = createContext<AuthState | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<Status>("loading");
  const [me, setMe] = useState<Me | null>(null);

  const loadMe = useCallback(async () => {
    const m = await api<Me>("/api/auth/me");
    setMe(m);
    setStatus("authed");
  }, []);

  // Ao abrir a pagina, tenta reaproveitar a sessao pelo cookie de refresh.
  useEffect(() => {
    let alive = true;
    (async () => {
      const ok = await refresh();
      if (!alive) return;
      if (!ok) {
        setStatus("anon");
        return;
      }
      try {
        await loadMe();
      } catch {
        if (alive) setStatus("anon");
      }
    })();
    return () => {
      alive = false;
    };
  }, [loadMe]);

  useEffect(() => {
    setUnauthenticatedHandler(() => {
      setMe(null);
      setStatus("anon");
    });
    return () => setUnauthenticatedHandler(null);
  }, []);

  const value = useMemo<AuthState>(
    () => ({
      status,
      me,
      login: async (username, password) => {
        await apiLogin(username, password);
        await loadMe();
      },
      logout: async () => {
        await apiLogout();
        setMe(null);
        setStatus("anon");
      },
      reloadMe: loadMe,
    }),
    [status, me, loadMe],
  );
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useAuth(): AuthState {
  const v = useContext(Ctx);
  if (!v) throw new Error("useAuth fora do AuthProvider");
  return v;
}