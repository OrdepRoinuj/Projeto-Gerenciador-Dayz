import { useState } from "react";
import { useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type Backup, type Wipe } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { hhmm } from "../format";
import { useDialogs } from "../components/Dialogs";
import { InstancePicker } from "../components/InstancePicker";

const mb = (n: number) => (n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(2)} GB` : `${(n / (1 << 20)).toFixed(1)} MB`);
const when = (ms: number) => `${new Date(ms).toLocaleDateString("pt-BR")} ${hhmm(ms)}`;
const err = (e: unknown) => (e instanceof ApiError ? e.message : e ? "falha de rede" : null);

interface CleanupResult {
  items: Array<{ path: string; size: number; category: string }>;
  freed_bytes: number;
  skipped: string[] | null;
}

export function Backups() {
  const { me } = useAuth();
  const [params, setParams] = useSearchParams();
  const id = params.get("i") ?? "";
  const setId = (v: string) => setParams({ i: v }, { replace: true });
  const qc = useQueryClient();
  const { confirm, withOTP } = useDialogs();
  const canAdmin = atLeast(roleFor(me, id), "admin");
  const backups = useQuery({ queryKey: ["instance", id, "backups"], queryFn: () => api<Backup[]>(`/v1/instances/${id}/backups`), enabled: !!id });
  const wipes = useQuery({ queryKey: ["instance", id, "wipes"], queryFn: () => api<Wipe[]>(`/v1/instances/${id}/wipes`), enabled: !!id });
  const [label, setLabel] = useState("");
  const [online, setOnline] = useState(false);
  const [msg, setMsg] = useState<string | null>(null);
  const [cats, setCats] = useState({ logs: true, dumps: true, wipes: true });
  const [preview, setPreview] = useState<CleanupResult | null>(null);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["instance", id] });
  };
  const run = useMutation({
    mutationFn: (fn: () => Promise<string>) => fn(),
    onSuccess: (m) => {
      setMsg(m);
      refresh();
    },
    onError: () => setMsg(null),
  });

  const create = () =>
    run.mutate(async () => {
      const b = await api<{ id: string; consistency: string; size_bytes: number }>(`/v1/instances/${id}/backups`, { method: "POST", body: { label, online } });
      setLabel("");
      return `Backup ${b.id} criado (${b.consistency}, ${mb(b.size_bytes)}).`;
    });

  const restore = async (b: Backup) => {
    const ok = await confirm({
      title: `Restaurar ${b.id}?`,
      message: "Sobrescreve a missão e a persistência com o backup. A instância precisa estar parada; antes é criado um backup pre_restore.",
      typed: id,
      danger: true,
      confirmLabel: "Restaurar",
    });
    if (!ok) return;
    run.mutate(async () => {
      const pre = await withOTP((otp) => api<{ id: string }>(`/v1/instances/${id}/backups/${b.id}/restore`, { method: "POST", otp }));
      return `Backup ${b.id} restaurado. O estado anterior ficou em ${pre.id} (pre_restore).`;
    });
  };

  const wipe = async (mode: "world" | "full") => {
    const ok = await confirm({
      title: `Wipe ${mode === "full" ? "completo" : "do mundo"}?`,
      message:
        mode === "full"
          ? "Move toda a persistência (mundo e personagens) para wipes/. Reversível até o próximo boot."
          : "Move a persistência do mundo para wipes/ e mantém os personagens (players.db). Reversível até o próximo boot.",
      typed: id,
      danger: true,
      confirmLabel: "Fazer wipe",
    });
    if (!ok) return;
    run.mutate(async () => {
      const w = await withOTP((otp) => api<Wipe>(`/v1/instances/${id}/wipe`, { method: "POST", body: { mode }, otp }));
      return `Wipe ${w.mode} feito (${mb(w.size_bytes)} movidos para ${w.path}). Dá para desfazer antes do próximo start.`;
    });
  };

  const undo = () =>
    run.mutate(async () => {
      const w = await withOTP((otp) => api<Wipe>(`/v1/instances/${id}/wipe-undo`, { method: "POST", otp }));
      return `Wipe ${w.id} desfeito; persistência de volta em ${w.storage_rel_path}.`;
    });

  const cleanup = (dryRun: boolean) =>
    run.mutate(async () => {
      const res = await api<CleanupResult>(`/v1/instances/${id}/cleanup`, { method: "POST", body: { ...cats, dry_run: dryRun } });
      if (dryRun) {
        setPreview(res);
        return `${res.items.length} item(ns) liberariam ${mb(res.freed_bytes)}.`;
      }
      setPreview(null);
      return `Limpeza feita: ${mb(res.freed_bytes)} liberados${res.skipped?.length ? `; ${res.skipped.length} arquivo(s) em uso ficaram` : ""}.`;
    });

  const failure = err(run.error);

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Backups e Wipes</h1>
          <p className="muted">Backups consistentes com a instância parada; wipes reversíveis até o próximo boot (spec §5.7, §5.8)</p>
        </div>
        <div className="head-actions">
          <InstancePicker value={id} onChange={setId} />
        </div>
      </header>
      {msg && (
        <div className="card notice" role="status">
          {msg}
        </div>
      )}
      {failure && failure !== "cancelado" && <div className="card alert">{failure}</div>}

      <div className="detail-grid backups-grid">
        <section className="card table-card">
          <h2>Backups</h2>
          <table className="table">
            <thead>
              <tr>
                <th>Quando</th>
                <th>Tipo</th>
                <th>Rótulo</th>
                <th>Consistência</th>
                <th>Tamanho</th>
                <th>Por</th>
                <th aria-label="Ações" />
              </tr>
            </thead>
            <tbody>
              {(backups.data ?? []).map((b) => (
                <tr key={b.id}>
                  <td className="small">{when(b.created_at)}</td>
                  <td>{b.kind}</td>
                  <td>{b.label ?? <span className="muted">—</span>}</td>
                  <td>
                    <span className={`badge ${b.consistency === "consistent" ? "ok" : "warn"}`}>{b.consistency === "consistent" ? "consistente" : "best effort"}</span>
                  </td>
                  <td className="mono small">{mb(b.size_bytes)}</td>
                  <td className="small">{b.created_by}</td>
                  <td className="row-actions">
                    {canAdmin && (
                      <button type="button" className="btn" disabled={run.isPending} onClick={() => void restore(b)}>
                        Restaurar
                      </button>
                    )}
                  </td>
                </tr>
              ))}
              {backups.isSuccess && backups.data.length === 0 && (
                <tr>
                  <td colSpan={7} className="muted">
                    Nenhum backup.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </section>

        <div className="stack">
          {canAdmin && (
            <section className="card stack">
              <h2>Novo backup</h2>
              <label>
                Rótulo
                <input value={label} onChange={(e) => setLabel(e.target.value)} placeholder="ex.: pre_wipe" />
              </label>
              <label className="check">
                <input type="checkbox" checked={online} onChange={(e) => setOnline(e.target.checked)} /> Com a instância rodando (best effort)
              </label>
              <button type="button" className="btn primary-btn" disabled={!id || run.isPending} onClick={create}>
                Criar backup
              </button>
            </section>
          )}
          {canAdmin && (
            <section className="card stack">
              <h2>Wipe</h2>
              <p className="small muted">Instância parada. Pede confirmação com o slug e o código TOTP.</p>
              <div className="inline-form">
                <button type="button" className="btn danger" disabled={run.isPending} onClick={() => void wipe("world")}>
                  Wipe do mundo
                </button>
                <button type="button" className="btn danger" disabled={run.isPending} onClick={() => void wipe("full")}>
                  Wipe completo
                </button>
              </div>
            </section>
          )}
        </div>

        <section className="card table-card">
          <h2>Wipes</h2>
          <table className="table">
            <thead>
              <tr>
                <th>Quando</th>
                <th>Modo</th>
                <th>Tamanho</th>
                <th>Boots depois</th>
                <th>Por</th>
                <th aria-label="Ações" />
              </tr>
            </thead>
            <tbody>
              {(wipes.data ?? []).map((w) => (
                <tr key={w.id}>
                  <td className="small">{when(w.created_at)}</td>
                  <td>{w.mode === "full" ? "completo" : "mundo"}</td>
                  <td className="mono small">{mb(w.size_bytes)}</td>
                  <td>{w.undone_at ? <span className="muted">desfeito</span> : w.boots_after}</td>
                  <td className="small">{w.created_by}</td>
                  <td className="row-actions">
                    {canAdmin && w.undoable && (
                      <button type="button" className="btn" disabled={run.isPending} onClick={undo}>
                        Desfazer
                      </button>
                    )}
                  </td>
                </tr>
              ))}
              {wipes.isSuccess && wipes.data.length === 0 && (
                <tr>
                  <td colSpan={6} className="muted">
                    Nenhum wipe.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </section>

        {canAdmin && (
          <section className="card stack">
            <h2>Limpeza de disco</h2>
            <p className="small muted">Mantém sempre o mais recente de cada tipo (spec §5.9).</p>
            {(["logs", "dumps", "wipes"] as const).map((c) => (
              <label key={c} className="check">
                <input type="checkbox" checked={cats[c]} onChange={(e) => setCats({ ...cats, [c]: e.target.checked })} />{" "}
                {c === "logs" ? "Logs antigos" : c === "dumps" ? "Crash dumps" : "Snapshots de wipe vencidos"}
              </label>
            ))}
            <div className="inline-form">
              <button type="button" className="btn" disabled={run.isPending} onClick={() => cleanup(true)}>
                Ver o que sai
              </button>
              {preview && preview.items.length > 0 && (
                <button type="button" className="btn danger" disabled={run.isPending} onClick={() => cleanup(false)}>
                  Apagar {preview.items.length}
                </button>
              )}
            </div>
            {preview && (
              <ul className="small mono cleanup-list">
                {preview.items.slice(0, 20).map((i) => (
                  <li key={i.path}>
                    {i.category} · {i.path} · {mb(i.size)}
                  </li>
                ))}
                {preview.items.length > 20 && <li className="muted">… e mais {preview.items.length - 20}</li>}
              </ul>
            )}
          </section>
        )}
      </div>
    </>
  );
}