import { useMemo, useState } from "react";
import { Link } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  api,
  ApiError,
  checkAllMods,
  updateMod,
  updatePendingMods,
  type DepotVersion,
  type ModUpdateResult,
} from "../api";
import { useAuth } from "../auth";
import { atLeast } from "../roles";
import { useDialogs } from "../components/Dialogs";

const mb = (n: number) => (n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(1)} GB` : `${(n / (1 << 20)).toFixed(1)} MB`);

interface Group {
  id: string;
  name: string;
  source: string;
  versions: DepotVersion[];
  size: number;
  remoteStatus: string;
  remoteUpdatedAt: number;
  lastCheckedAt: number | null;
  updateAvailable: boolean;
}

interface UiError {
  kind: "auth" | "conflict" | "network" | "validation";
  message: string;
}

function classifyError(err: unknown): UiError {
  if (err instanceof ApiError) {
    if (err.status === 401 || err.status === 403) {
      return { kind: "auth", message: `Acesso restrito: ${err.message}` };
    }
    if (err.status === 409) {
      return { kind: "conflict", message: `Conflito: ${err.message}` };
    }
    if (err.status === 0 || err.status >= 500) {
      return { kind: "network", message: `Serviço indisponível ou falha de rede: ${err.message}` };
    }
    return { kind: "validation", message: err.message };
  }
  return { kind: "network", message: "Serviço indisponível ou falha de rede ao comunicar com o daemon." };
}

function formatCheckedAt(ms: number | null): string {
  if (!ms) return "nunca verificado";
  return new Date(ms).toLocaleString("pt-BR", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" });
}

export function Depot() {
  const { me } = useAuth();
  const qc = useQueryClient();
  const { confirm } = useDialogs();
  const [filter, setFilter] = useState("");
  const [banner, setBanner] = useState<{ text: string; showQueue?: boolean } | null>(null);
  const [uiErr, setUiErr] = useState<UiError | null>(null);
  const [rowJobs, setRowJobs] = useState<Record<string, ModUpdateResult>>({});

  const q = useQuery({ queryKey: ["depot"], queryFn: () => api<DepotVersion[]>("/v1/depot"), refetchInterval: 30_000 });
  const canAdmin = atLeast(me?.global_role, "admin");

  const gc = useMutation({
    mutationFn: (dryRun: boolean) => api<DepotVersion[] | null>("/v1/depot/gc", { method: "POST", body: { dry_run: dryRun } }),
    onSuccess: (removed) => {
      setUiErr(null);
      setBanner({ text: `Coleta concluída: ${(removed ?? []).length} versão(ões) removida(s).` });
      void qc.invalidateQueries({ queryKey: ["depot"] });
    },
    onError: (err) => {
      setBanner(null);
      setUiErr(classifyError(err));
    },
  });

  const checkMut = useMutation({
    mutationFn: () => checkAllMods(),
    onSuccess: (items) => {
      setUiErr(null);
      const pending = items.filter((i) => i.download).length;
      setBanner({
        text:
          pending > 0
            ? `Workshop verificado (${items.length} mod(s)): ${pending} com atualização disponível.`
            : `Workshop verificado (${items.length} mod(s)): todos atualizados.`,
      });
      void qc.invalidateQueries({ queryKey: ["depot"] });
    },
    onError: (err) => {
      setBanner(null);
      setUiErr(classifyError(err));
    },
  });

  const updateOneMut = useMutation({
    mutationFn: (workshopId: string) => updateMod(workshopId),
    onSuccess: (res) => {
      setUiErr(null);
      setRowJobs((prev) => ({ ...prev, [res.workshop_id]: res }));
      setBanner({
        text: res.deduplicated
          ? `${res.name || res.workshop_id}: download já estava na fila (job ${res.job_id}).`
          : `${res.name || res.workshop_id}: atualização enfileirada (job ${res.job_id}).`,
        showQueue: true,
      });
      void qc.invalidateQueries({ queryKey: ["jobs"] });
      void qc.invalidateQueries({ queryKey: ["depot"] });
    },
    onError: (err) => {
      setBanner(null);
      setUiErr(classifyError(err));
    },
  });

  const updatePendingMut = useMutation({
    mutationFn: () => updatePendingMods(),
    onSuccess: (res) => {
      setUiErr(null);
      const next: Record<string, ModUpdateResult> = {};
      for (const item of [...res.enqueued, ...res.deduplicated]) {
        next[item.workshop_id] = item;
      }
      if (Object.keys(next).length > 0) {
        setRowJobs((prev) => ({ ...prev, ...next }));
      }
      const totalJobs = res.enqueued.length + res.deduplicated.length;
      const skippedCount = Object.keys(res.skipped).length;
      if (totalJobs === 0) {
        setBanner({
          text:
            skippedCount > 0
              ? `Nenhum mod enfileirado (${skippedCount} ignorado(s) por indisponibilidade no Workshop).`
              : "Nenhuma atualização pendente para enfileirar.",
        });
      } else {
        const parts: string[] = [];
        if (res.enqueued.length > 0) parts.push(`${res.enqueued.length} enfileirado(s)`);
        if (res.deduplicated.length > 0) parts.push(`${res.deduplicated.length} já na fila`);
        if (skippedCount > 0) parts.push(`${skippedCount} ignorado(s)`);
        setBanner({ text: `Atualização em lote: ${parts.join(", ")}.`, showQueue: true });
      }
      void qc.invalidateQueries({ queryKey: ["jobs"] });
      void qc.invalidateQueries({ queryKey: ["depot"] });
    },
    onError: (err) => {
      setBanner(null);
      setUiErr(classifyError(err));
    },
  });

  const groups = useMemo(() => {
    const m = new Map<string, Group>();
    for (const v of q.data ?? []) {
      const g = m.get(v.workshop_id) ?? {
        id: v.workshop_id,
        name: v.name,
        source: v.source,
        versions: [],
        size: 0,
        remoteStatus: v.remote_status ?? "ok",
        remoteUpdatedAt: v.remote_updated_at ?? 0,
        lastCheckedAt: v.last_checked_at ?? null,
        updateAvailable: Boolean(v.update_available),
      };
      g.versions.push(v);
      g.size += v.size_bytes;
      if (v.update_available) g.updateAvailable = true;
      if ((v.last_checked_at ?? 0) > (g.lastCheckedAt ?? 0)) g.lastCheckedAt = v.last_checked_at ?? null;
      m.set(v.workshop_id, g);
    }
    const f = filter.trim().toLowerCase();
    return [...m.values()]
      .filter((g) => !f || g.name.toLowerCase().includes(f) || g.id.includes(f))
      .sort((a, b) => Number(b.updateAvailable) - Number(a.updateAvailable) || b.size - a.size);
  }, [q.data, filter]);

  const total = (q.data ?? []).reduce((n, v) => n + v.size_bytes, 0);
  const reclaim = (q.data ?? []).filter((v) => v.collect);
  const pendingGroups = groups.filter((g) => g.source === "steam" && g.updateAvailable);

  const runGC = async () => {
    const ok = await confirm({
      title: "Coletar versões sem uso?",
      message: `${reclaim.length} versão(ões) sem nenhuma instância usando ou fixando, ${mb(reclaim.reduce((n, v) => n + v.size_bytes, 0))}. As mais recentes de cada mod são mantidas (ORD_DEPOT_KEEP_VERSIONS).`,
      danger: true,
      confirmLabel: "Coletar",
    });
    if (ok) gc.mutate(false);
  };

  const queryErr = q.isError ? classifyError(q.error) : null;

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Mods e Depósito</h1>
          <p className="muted">
            Versões imutáveis em depot/mods, ligadas às instâncias por junction (spec §4.3) · {mb(total)} no total
          </p>
        </div>
        <div className="head-actions">
          <input type="search" placeholder="Buscar mod" aria-label="Buscar mod" value={filter} onChange={(e) => setFilter(e.target.value)} />
          {canAdmin && (
            <>
              <button type="button" className="btn" disabled={checkMut.isPending} onClick={() => checkMut.mutate()}>
                {checkMut.isPending ? "Verificando…" : "Verificar Workshop"}
              </button>
              <button
                type="button"
                className="btn primary-btn"
                disabled={pendingGroups.length === 0 || updatePendingMut.isPending}
                onClick={() => updatePendingMut.mutate()}
              >
                {updatePendingMut.isPending ? "Enfileirando…" : `Atualizar pendentes (${pendingGroups.length})`}
              </button>
              <button type="button" className="btn" disabled={reclaim.length === 0 || gc.isPending} onClick={() => void runGC()}>
                Coletar sem uso ({reclaim.length})
              </button>
            </>
          )}
        </div>
      </header>
      {queryErr && (
        <div className="card alert" role="alert" data-error-kind={queryErr.kind}>
          {queryErr.message}
        </div>
      )}
      {uiErr && (
        <div className="card alert" role="alert" data-error-kind={uiErr.kind}>
          {uiErr.message}
        </div>
      )}
      {banner && (
        <div className="card" role="status">
          <span>{banner.text}</span>
          {banner.showQueue && (
            <>
              {" "}
              <Link to="/ops/queue" className="strong-link">
                Abrir Fila SteamCMD →
              </Link>
            </>
          )}
        </div>
      )}
      <div className="card table-card">
        <table className="table">
          <thead>
            <tr>
              <th>Mod</th>
              <th>Origem</th>
              <th>Situação</th>
              <th>Versões</th>
              <th>Usada por</th>
              <th>Tamanho</th>
              {canAdmin && <th aria-label="Ações" />}
            </tr>
          </thead>
          <tbody>
            {groups.map((g) => {
              const queued = rowJobs[g.id];
              const isUpdatingThis = updateOneMut.isPending && updateOneMut.variables === g.id;
              return (
                <tr key={g.id}>
                  <td>
                    <strong>{g.name || g.id}</strong>
                    <div className="mono small muted">@{g.id}</div>
                  </td>
                  <td>{g.source}</td>
                  <td>
                    {g.source === "local" ? (
                      <span className="badge idle">Local</span>
                    ) : g.remoteStatus !== "ok" ? (
                      <span className="badge bad">Workshop: {g.remoteStatus}</span>
                    ) : g.updateAvailable ? (
                      <span className="badge warn">Atualização disponível</span>
                    ) : (
                      <span className="badge ok">Atualizado</span>
                    )}
                    {g.source === "steam" && <div className="small muted">{formatCheckedAt(g.lastCheckedAt)}</div>}
                  </td>
                  <td>
                    <div className="chips">
                      {g.versions.map((v) => (
                        <span key={v.version} className={v.collect ? "chip muted-chip" : "chip"} title={v.collect ? "seria coletada pelo GC" : "em uso ou mantida"}>
                          {v.version}
                        </span>
                      ))}
                    </div>
                  </td>
                  <td className="small">{[...new Set(g.versions.flatMap((v) => v.used_by ?? []))].join(", ") || <span className="muted">nenhuma</span>}</td>
                  <td className="mono small">{mb(g.size)}</td>
                  {canAdmin && (
                    <td className="row-actions">
                      {g.source === "steam" && (
                        <button
                          type="button"
                          className="btn"
                          disabled={isUpdatingThis || g.remoteStatus === "removed" || g.remoteStatus === "private"}
                          onClick={() => updateOneMut.mutate(g.id)}
                        >
                          {isUpdatingThis ? "Enfileirando…" : "Atualizar"}
                        </button>
                      )}
                      {queued && (
                        <span className="small muted mono">
                          {queued.deduplicated ? `já na fila (${queued.job_id})` : `job ${queued.job_id}`}
                        </span>
                      )}
                    </td>
                  )}
                </tr>
              );
            })}
            {q.isSuccess && groups.length === 0 && (
              <tr>
                <td colSpan={canAdmin ? 7 : 6} className="muted">
                  Depósito vazio. Adicione mods pela aba Mods de uma instância.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </>
  );
}
