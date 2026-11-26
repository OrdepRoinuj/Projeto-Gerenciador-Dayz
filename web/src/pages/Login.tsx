import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router";
import { useAuth } from "../auth";
import { ApiError } from "../api";
import logo from "../assets/logo-die.jpg";

export function Login({ from }: { from: string }) {
  const { login } = useAuth();
  const navigate = useNavigate();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await login(username, password);
      navigate(from.startsWith("/login") ? "/ops/overview" : from, { replace: true });
    } catch (err) {
      setError(err instanceof ApiError ? err.message.replace(/^auth: nao autenticado: /, "") : "falha de rede");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="login-page">
      <form className="login-card" onSubmit={submit}>
        <img src={logo} alt="Logo do DIE" width={140} height={140} />
        <h1>
          TOXICLOOP<span>Z</span>
        </h1>
        <p className="brand-sub">DIE · DIVISÃO ADM</p>
        <label>
          Usuário
          <input autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required autoFocus />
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
      </form>
    </div>
  );
}