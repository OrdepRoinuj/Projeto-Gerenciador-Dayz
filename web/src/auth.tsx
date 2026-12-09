import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { QueryClientContext } from "@tanstack/react-query";
import { api, login as apiLogin, logout as apiLogout, refresh, setAccessToken, setUnauthenticatedHandler, type Me } from "./api";

type Status = "loading" | "anon" | "authed";

const PWA_SESSION_KEY = "ord_pwa_session";

/** Retorna true quando o app esta aberto em modo PWA instalado (iOS Safari ou Android/Desktop standalone). */
export function isStandalonePWA(): boolean {
  if (typeof window === "undefined") return false;
  const nav = window.navigator as Navigator & { standalone?: boolean };
  if (nav.standalone === true) return true;
  return Boolean(window.matchMedia?.("(display-mode: standalone)").matches);
}

function hasPWASessionFlag(): boolean {
  try {
    return sessionStorage.getItem(PWA_SESSION_KEY) === "1";
  } catch {
    return false;
  }
}

function setPWASessionFlag(): void {
  try {
    sessionStorage.setItem(PWA_SESSION_KEY, "1");
  } catch {
    // Storage indisponivel/restrito: segue operando somente em memoria.
  }
}

function clearPWASessionFlag(): void {
  try {
    sessionStorage.removeItem(PWA_SESSION_KEY);
  } catch {
    // Storage indisponivel/restrito.
  }
}

interface AuthState {
  status: Status;
  me: Me | null;
  sessionExpired: boolean;
  login: (username: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
  reloadMe: () => Promise<void>;
}

const Ctx = createContext<AuthState | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const qc = useContext(QueryClientContext);
  const [status, setStatus] = useState<Status>("loading");
  const [me, setMe] = useState<Me | null>(null);
  const [sessionExpired, setSessionExpired] = useState(false);

  const statusRef = useRef<Status>(status);
  statusRef.current = status;
  const sessionEpochRef = useRef(0);

  const loadMe = useCallback(async () => {
    const epoch = sessionEpochRef.current;
    const m = await api<Me>("/api/auth/me");
    if (epoch !== sessionEpochRef.current) return;
    setMe(m);
    setStatus("authed");
    setSessionExpired(false);
  }, []);

  // Ao abrir a pagina, valida apenas com o servidor pelo cookie HttpOnly de sessao
  // (sem restaurar tokens de localStorage/sessionStorage — CR-004).
  useEffect(() => {
    let alive = true;
    const epoch = sessionEpochRef.current;
    (async () => {
      // Em PWA standalone (iOS Safari / Android WebAPK), o cookie de sessao pode sobreviver
      // ao fechamento na multitarefa. Sem a flag efemera em sessionStorage, revoga o cookie
      // best-effort e exige novo login.
      if (isStandalonePWA() && !hasPWASessionFlag()) {
        setAccessToken(null);
        setMe(null);
        setStatus("anon");
        void apiLogout();
        return;
      }
      const ok = await refresh();
      if (!alive || epoch !== sessionEpochRef.current) return;
      if (!ok) {
        setAccessToken(null);
        setMe(null);
        setStatus("anon");
        return;
      }
      try {
        await loadMe();
      } catch {
        if (!alive || epoch !== sessionEpochRef.current) return;
        setAccessToken(null);
        setMe(null);
        setStatus("anon");
      }
    })();
    return () => {
      alive = false;
    };
  }, [loadMe]);

  useEffect(() => {
    setUnauthenticatedHandler(() => {
      const wasAuthed = statusRef.current === "authed";
      sessionEpochRef.current += 1;
      clearPWASessionFlag();
      setAccessToken(null);
      setMe(null);
      setStatus("anon");
      if (wasAuthed) setSessionExpired(true);
    });
    return () => setUnauthenticatedHandler(null);
  }, []);

  // Remove consultas inativas apos sair de uma sessao (quando App desmonta o Layout).
  useEffect(() => {
    if (status === "anon") {
      qc?.removeQueries({ type: "inactive" });
    }
  }, [status, qc]);

  const value = useMemo<AuthState>(
    () => ({
      status,
      me,
      sessionExpired,
      login: async (username, password) => {
        sessionEpochRef.current += 1;
        setSessionExpired(false);
        qc?.clear();
        try {
          await apiLogin(username, password);
          await loadMe();
          setPWASessionFlag();
        } catch (err) {
          clearPWASessionFlag();
          setAccessToken(null);
          setMe(null);
          setStatus("anon");
          throw err;
        }
      },
      logout: async () => {
        sessionEpochRef.current += 1;
        setSessionExpired(false);
        clearPWASessionFlag();
        setMe(null);
        setStatus("anon");
        qc?.clear();
        await apiLogout();
      },
      reloadMe: loadMe,
    }),
    [status, me, sessionExpired, loadMe, qc],
  );
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useAuth(): AuthState {
  const v = useContext(Ctx);
  if (!v) throw new Error("useAuth fora do AuthProvider");
  return v;
}
