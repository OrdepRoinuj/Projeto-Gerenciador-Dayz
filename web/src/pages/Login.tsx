import { useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router";
import { useAuth } from "../auth";
import { ApiError, fetchHealthVersionOptional } from "../api";
import { BrandLogo } from "../components/BrandLogo";
import { BRAND_SIGNATURE, getBuildVersion, resolveDisplayVersion } from "../version";

function formatLoginError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status >= 500) {
      return "Serviço indisponível no momento. Tente novamente em instantes.";
    }
    if (err.status === 401 || err.status === 403) {
      const cleaned = err.message.replace(/^auth:\s*nao autenticado:\s*/i, "").trim();
      return cleaned || "Credenciais inválidas.";
    }
    return err.message.trim() || "Falha ao autenticar.";
  }
  return "Serviço indisponível: falha de rede.";
}

export function Login({ from }: { from: string }) {
  const { login, sessionExpired } = useAuth();
  const navigate = useNavigate();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [version, setVersion] = useState<string>(() => getBuildVersion());

  useEffect(() => {
    const ac = new AbortController();
    void fetchHealthVersionOptional(ac.signal).then((v) => {
      if (!ac.signal.aborted && v) {
        setVersion(resolveDisplayVersion(v));
      }
    });
    return () => ac.abort();
  }, []);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await login(username, password);
      navigate(from.startsWith("/login") ? "/ops/overview" : from, { replace: true });
    } catch (err) {
      setError(formatLoginError(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="login-page">
      <form className="login-card" onSubmit={submit}>
        <BrandLogo />
        {sessionExpired && !error && (
          <p className="login-notice" role="status">
            Sessão encerrada ou expirada. Faça login novamente.
          </p>
        )}
        <label>
          Usuário
          <input
            autoComplete="username"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            required
            autoFocus
          />
        </label>
        <label>
          Senha
          <input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        </label>
        {error && (
          <p className="form-error" role="alert">
            {error}
          </p>
        )}
        <button type="submit" className="primary" disabled={busy}>
          {busy ? "Entrando…" : "Entrar"}
        </button>
        <footer className="login-footer" aria-label="Informações do sistema">
          <span className="login-version mono">{version}</span>
          <span className="login-signature">{BRAND_SIGNATURE}</span>
        </footer>
      </form>
    </div>
  );
}