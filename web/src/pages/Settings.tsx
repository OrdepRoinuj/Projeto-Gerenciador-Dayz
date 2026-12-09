import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type Enrollment, type Instance, type KeyView, type RoleName, type UserView } from "../api";
import { useAuth } from "../auth";
import { hhmm } from "../format";
import { useDialogs } from "../components/Dialogs";
import { EnrollmentCard } from "../components/Enrollment";

const err = (e: unknown) => {
  const m = e instanceof ApiError ? e.message : e ? "falha de rede" : null;
  return m === "cancelado" ? null : m;
};
const date = (ms: number | null) => (ms ? `${new Date(ms).toLocaleDateString("pt-BR")} ${hhmm(ms)}` : "—");
const roles: RoleName[] = ["owner", "admin", "moderator", "viewer"];
const roleText: Record<string, string> = { owner: "Owner", admin: "Admin", moderator: "Moderator", viewer: "Viewer" };

export function Settings() {
  return (
    <>
      <header className="page-head">
        <div>
          <h1>Configurações</h1>
          <p className="muted">Usuários, papéis por instância e API keys (spec §3.4, §3.5). Só Owner.</p>
        </div>
      </header>
      <div className="stack">
        <Users />
        <Keys />
      </div>
    </>
  );
}

function Users() {
  const qc = useQueryClient();
  const { me } = useAuth();
  const { withOTP, confirm } = useDialogs();
  const users = useQuery({ queryKey: ["users"], queryFn: () => api<UserView[]>("/v1/auth/users") });
  const insts = useQuery({ queryKey: ["instances"], queryFn: () => api<Instance[]>("/v1/instances") });
  const [enr, setEnr] = useState<{ who: string; e: Enrollment } | null>(null);
  const [form, setForm] = useState({ username: "", password: "", totp: true });
  const [edit, setEdit] = useState<string | null>(null);
  const [scope, setScope] = useState("");
  const [role, setRole] = useState<RoleName | "none">("viewer");
  const done = () => void qc.invalidateQueries({ queryKey: ["users"] });
  const op = useMutation({ mutationFn: (fn: () => Promise<unknown>) => fn(), onSuccess: done });

  const create = (e: FormEvent) => {
    e.preventDefault();
    op.mutate(async () => {
      const res = await withOTP((otp) => api<{ user: UserView; totp?: Enrollment }>("/v1/auth/users", { method: "POST", body: form, otp }));
      if (res.totp) setEnr({ who: res.user.username, e: res.totp });
      setForm({ username: "", password: "", totp: true });
      setEdit(res.user.id);
    });
  };
  const setRoleFor = (u: UserView) =>
    op.mutate(() => withOTP((otp) => api(`/v1/auth/users/${u.id}/roles`, { method: "POST", body: { instance_id: scope, role }, otp })));
  const toggle = (u: UserView) => op.mutate(() => api(`/v1/auth/users/${u.id}/disabled`, { method: "POST", body: { disabled: !u.disabled } }));
  const resetPw = async (u: UserView) => {
    const pw = await confirm({ title: `Nova senha de ${u.username}`, message: "Nova senha (mínimo 12 caracteres). As sessões abertas dele caem.", input: "", confirmLabel: "Trocar" });
    if (!pw) return;
    op.mutate(() => withOTP((otp) => api(`/v1/auth/users/${u.id}/password`, { method: "POST", body: { password: pw }, otp })));
  };
  const resetTotp = (u: UserView) =>
    op.mutate(async () => {
      const e = await withOTP((otp) => api<Enrollment>(`/v1/auth/users/${u.id}/totp`, { method: "POST", otp }));
      setEnr({ who: u.username, e });
    });

  return (
    <section className="card table-card">
      <h2>Usuários</h2>
      {enr && (
        <div className="pad">
          <EnrollmentCard enr={enr.e} who={enr.who} />
          <button type="button" className="btn" onClick={() => setEnr(null)}>
            Já cadastrei
          </button>
        </div>
      )}
      <table className="table">
        <thead>
          <tr>
            <th>Usuário</th>
            <th>Papéis</th>
            <th>TOTP</th>
            <th>Último login</th>
            <th aria-label="Ações" />
          </tr>
        </thead>
        <tbody>
          {(users.data ?? []).map((u) => (
            <tr key={u.id} className={u.disabled ? "dim" : undefined}>
              <td>
                <strong>{u.username}</strong>
                {u.id === me?.id && <span className="chip">você</span>}
                {u.disabled && <span className="chip">desabilitado</span>}
              </td>
              <td>
                <div className="chips">
                  {u.roles.length === 0 && <span className="muted small">sem papel</span>}
                  {u.roles.map((r) => (
                    <span key={r.instance_id ?? "*"} className="chip">
                      {roleText[r.role]} · {r.instance_id ?? "global"}
                    </span>
                  ))}
                </div>
                {edit === u.id && (
                  <div className="inline-form role-editor">
                    <select value={scope} onChange={(e) => setScope(e.target.value)} aria-label="Escopo">
                      <option value="">global</option>
                      {(insts.data ?? []).map((i) => (
                        <option key={i.id} value={i.id}>
                          {i.id}
                        </option>
                      ))}
                    </select>
                    <select value={role} onChange={(e) => setRole(e.target.value as RoleName | "none")} aria-label="Papel">
                      {roles.filter((r) => scope === "" || r !== "owner").map((r) => (
                        <option key={r} value={r}>
                          {roleText[r]}
                        </option>
                      ))}
                      <option value="none">remover</option>
                    </select>
                    <button type="button" className="btn primary-btn" disabled={op.isPending} onClick={() => setRoleFor(u)}>
                      Aplicar
                    </button>
                  </div>
                )}
              </td>
              <td>{u.has_totp ? <span className="ok">ativo</span> : <span className="warn">não</span>}</td>
              <td className="small">{date(u.last_login_at)}</td>
              <td className="row-actions">
                <button type="button" className="btn" onClick={() => setEdit(edit === u.id ? null : u.id)}>
                  Papéis
                </button>
                <button type="button" className="btn" disabled={op.isPending} onClick={() => void resetPw(u)}>
                  Senha
                </button>
                <button type="button" className="btn" disabled={op.isPending} onClick={() => resetTotp(u)}>
                  TOTP
                </button>
                {u.id !== me?.id && (
                  <button type="button" className="btn" disabled={op.isPending} onClick={() => toggle(u)}>
                    {u.disabled ? "Reabilitar" : "Desabilitar"}
                  </button>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {err(op.error) && <p className="form-error">{err(op.error)}</p>}
      <form className="inline-form pad" onSubmit={create}>
        <input value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} placeholder="novo usuário" aria-label="Novo usuário" required />
        <input type="password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} placeholder="senha (12+)" aria-label="Senha do novo usuário" minLength={12} required autoComplete="new-password" />
        <label className="check">
          <input type="checkbox" checked={form.totp} onChange={(e) => setForm({ ...form, totp: e.target.checked })} /> gerar TOTP
        </label>
        <button type="submit" className="btn primary-btn" disabled={op.isPending}>
          Criar usuário
        </button>
      </form>
    </section>
  );
}

function Keys() {
  const qc = useQueryClient();
  const { withOTP } = useDialogs();
  const keys = useQuery({ queryKey: ["keys"], queryFn: () => api<KeyView[]>("/v1/auth/keys") });
  const insts = useQuery({ queryKey: ["instances"], queryFn: () => api<Instance[]>("/v1/instances") });
  const [form, setForm] = useState({ name: "", role: "viewer", instance_id: "", expires_in: "90d" });
  const [plain, setPlain] = useState<{ name: string; key: string } | null>(null);
  const op = useMutation({ mutationFn: (fn: () => Promise<unknown>) => fn(), onSuccess: () => void qc.invalidateQueries({ queryKey: ["keys"] }) });
  const create = (e: FormEvent) => {
    e.preventDefault();
    op.mutate(async () => {
      const k = await withOTP((otp) => api<{ key: string }>("/v1/auth/keys", { method: "POST", body: form, otp }));
      setPlain({ name: form.name, key: k.key });
      setForm({ ...form, name: "" });
    });
  };
  const now = Date.now();
  return (
    <section className="card table-card">
      <h2>API keys</h2>
      {plain && (
        <div className="pad">
          <div className="card enroll" role="status">
            <h2>Key {plain.name}</h2>
            <p>Copie agora; ela não é mostrada de novo.</p>
            <code className="secret">{plain.key}</code>
          </div>
          <button type="button" className="btn" onClick={() => setPlain(null)}>
            Já copiei
          </button>
        </div>
      )}
      <table className="table">
        <thead>
          <tr>
            <th>Nome</th>
            <th>Prefixo</th>
            <th>Papel</th>
            <th>Validade</th>
            <th>Último uso</th>
            <th aria-label="Ações" />
          </tr>
        </thead>
        <tbody>
          {(keys.data ?? []).map((k) => {
            const dead = k.revoked_at || (k.expires_at && k.expires_at < now);
            return (
              <tr key={k.id} className={dead ? "dim" : undefined}>
                <td>{k.name}</td>
                <td className="mono small">{k.prefix}</td>
                <td>
                  {roleText[k.role]} · {k.instance_id ?? "global"}
                </td>
                <td className="small">{k.revoked_at ? "revogada" : k.expires_at ? date(k.expires_at) : "sem validade"}</td>
                <td className="small">{date(k.last_used_at)}</td>
                <td className="row-actions">
                  {!k.revoked_at && (
                    <button type="button" className="btn" disabled={op.isPending} onClick={() => op.mutate(() => api(`/v1/auth/keys/${k.id}`, { method: "DELETE" }))}>
                      Revogar
                    </button>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {err(op.error) && <p className="form-error">{err(op.error)}</p>}
      <form className="inline-form pad" onSubmit={create}>
        <input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="nome (ex.: ci)" aria-label="Nome da key" required />
        <select value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value })} aria-label="Papel da key">
          <option value="viewer">Viewer</option>
          <option value="moderator">Moderator</option>
          <option value="admin">Admin</option>
        </select>
        <select value={form.instance_id} onChange={(e) => setForm({ ...form, instance_id: e.target.value })} aria-label="Escopo da key">
          <option value="">global</option>
          {(insts.data ?? []).map((i) => (
            <option key={i.id} value={i.id}>
              {i.id}
            </option>
          ))}
        </select>
        <select value={form.expires_in} onChange={(e) => setForm({ ...form, expires_in: e.target.value })} aria-label="Validade">
          <option value="30d">30 dias</option>
          <option value="90d">90 dias</option>
          <option value="365d">1 ano</option>
          <option value="">sem validade</option>
        </select>
        <button type="submit" className="btn primary-btn" disabled={op.isPending}>
          Criar key
        </button>
        <p className="small muted full">Criar key pede o código TOTP. Keys nunca executam ações que exigem MFA (exclusão, restore, wipe).</p>
      </form>
    </section>
  );
}