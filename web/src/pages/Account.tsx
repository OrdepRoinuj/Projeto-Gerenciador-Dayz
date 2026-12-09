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
  const [totpPw, setTotpPw] = useState("");
  const [totpCode, setTotpCode] = useState("");
  const [totpActivated, setTotpActivated] = useState(false);
  const [enr, setEnr] = useState<Enrollment | null>(null);
  const change = useMutation({
    mutationFn: () => api("/api/auth/password", { method: "POST", body: { current_password: cur, password: pw } }),
    onSuccess: () => void logout(), // a troca derruba todas as sessoes, inclusive esta
  });
  const totpStart = useMutation({
    mutationFn: (currentPassword: string) =>
      withOTP((otp) => api<Enrollment>("/api/auth/totp", { method: "POST", body: { current_password: currentPassword }, otp })),
    onSuccess: (e) => {
      setEnr(e);
      setTotpPw("");
      setTotpCode("");
      setTotpActivated(false);
      totpConfirm.reset();
    },
  });
  const totpConfirm = useMutation({
    mutationFn: (code: string) => api("/api/auth/totp/confirm", { method: "POST", body: { code } }),
    onSuccess: () => {
      setEnr(null);
      setTotpCode("");
      setTotpActivated(true);
      void reloadMe();
    },
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (pw === pw2) change.mutate();
  };
  const startTotp = (e: FormEvent) => {
    e.preventDefault();
    if (!totpPw) return;
    totpStart.mutate(totpPw);
  };
  const confirmTotp = (e: FormEvent) => {
    e.preventDefault();
    if (!/^\d{6}$/.test(totpCode)) return;
    totpConfirm.mutate(totpCode);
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
          <p>{me?.has_totp ? "TOTP ativo. Gerar um novo exige sua senha atual, o código TOTP atual e confirmação com o novo código." : "TOTP não configurado: as ações com MFA (exclusão, restore, wipe) ficam bloqueadas."}</p>
          {totpActivated && (
            <p className="ok" role="status">
              TOTP ativado com sucesso.
            </p>
          )}
          {!enr ? (
            <form className="stack" onSubmit={startTotp}>
              <label>
                Senha atual para TOTP
                <input
                  type="password"
                  value={totpPw}
                  onChange={(e) => setTotpPw(e.target.value)}
                  autoComplete="current-password"
                  required
                />
              </label>
              <button type="submit" className="btn" disabled={totpStart.isPending || !totpPw}>
                {me?.has_totp ? "Gerar novo TOTP" : "Configurar TOTP"}
              </button>
              {err(totpStart.error) && <p className="form-error">{err(totpStart.error)}</p>}
            </form>
          ) : (
            <div className="stack">
              {me && <EnrollmentCard enr={enr} who={me.name} />}
              <form className="stack" onSubmit={confirmTotp}>
                <label>
                  Código TOTP de confirmação
                  <input
                    value={totpCode}
                    onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    pattern="[0-9]*"
                    maxLength={6}
                    required
                  />
                </label>
                {err(totpConfirm.error) && <p className="form-error">{err(totpConfirm.error)}</p>}
                <div className="inline-form">
                  <button type="submit" className="btn primary-btn" disabled={totpConfirm.isPending || !/^\d{6}$/.test(totpCode)}>
                    {totpConfirm.isPending ? "Confirmando..." : "Confirmar e ativar TOTP"}
                  </button>
                  <button
                    type="button"
                    className="btn"
                    disabled={totpConfirm.isPending}
                    onClick={() => {
                      setEnr(null);
                      setTotpCode("");
                      totpConfirm.reset();
                    }}
                  >
                    Cancelar
                  </button>
                </div>
              </form>
            </div>
          )}
        </section>
      </div>
    </>
  );
}