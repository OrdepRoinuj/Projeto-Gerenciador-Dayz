import { useState, type FormEvent } from "react";
import { useMutation } from "@tanstack/react-query";
import { api, ApiError, type Enrollment } from "../api";
import { useAuth } from "../auth";
import { useDialogs } from "../components/Dialogs";
import { EnrollmentCard } from "../components/Enrollment";

const err = (e: unknown) => {
  const m = e instanceof ApiError ? e.message : e ? "falha de rede" : null;
  return m === "cancelado" ? null : m;
};

export function Account() {
  const { me, logout, reloadMe } = useAuth();
  const { withOTP } = useDialogs();
  const [cur, setCur] = useState("");
  const [pw, setPw] = useState("");
  const [pw2, setPw2] = useState("");
  const [enr, setEnr] = useState<Enrollment | null>(null);
  const change = useMutation({
    mutationFn: () => api("/api/auth/password", { method: "POST", body: { current_password: cur, password: pw } }),
    onSuccess: () => void logout(), // a troca derruba todas as sessoes, inclusive esta
  });
  const totp = useMutation({
    mutationFn: () => withOTP((otp) => api<Enrollment>("/api/auth/totp", { method: "POST", otp })),
    onSuccess: (e) => {
      setEnr(e);
      void reloadMe();
    },
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (pw === pw2) change.mutate();
  };
  return (
    <>
      <header className="page-head">
        <div>
          <h1>Minha conta</h1>
          <p className="muted">
            {me?.name} · papel global {me?.global_role}
          </p>
        </div>
      </header>
      <div className="detail-grid">
        <form className="card stack" onSubmit={submit}>
          <h2>Trocar senha</h2>
          <label>
            Senha atual
            <input type="password" value={cur} onChange={(e) => setCur(e.target.value)} autoComplete="current-password" required />
          </label>
          <label>
            Nova senha (12+)
            <input type="password" value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="new-password" minLength={12} required />
          </label>
          <label>
            Repita a nova senha
            <input type="password" value={pw2} onChange={(e) => setPw2(e.target.value)} autoComplete="new-password" required />
          </label>
          {pw2 && pw !== pw2 && <p className="form-error">As senhas não conferem.</p>}
          {err(change.error) && <p className="form-error">{err(change.error)}</p>}
          <button type="submit" className="btn primary-btn" disabled={change.isPending || pw !== pw2}>
            Trocar e sair
          </button>
          <p className="small muted">Todas as sessões abertas são encerradas; entre de novo com a senha nova.</p>
        </form>
        <section className="card stack">
          <h2>Autenticação em dois fatores</h2>
          <p>{me?.has_totp ? "TOTP ativo. Gerar um novo invalida o atual e pede o código dele." : "TOTP não configurado: as ações com MFA (exclusão, restore, wipe) ficam bloqueadas."}</p>
          <button type="button" className="btn" disabled={totp.isPending} onClick={() => totp.mutate()}>
            {me?.has_totp ? "Gerar novo TOTP" : "Configurar TOTP"}
          </button>
          {err(totp.error) && <p className="form-error">{err(totp.error)}</p>}
          {enr && me && <EnrollmentCard enr={enr} who={me.name} />}
        </section>
      </div>
    </>
  );
}