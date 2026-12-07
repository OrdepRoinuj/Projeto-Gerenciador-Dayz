import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Link } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  api,
  ApiError,
  checkAllMods,
  deleteDepotMod,
  importLocalMod,
  repairMod,
  updateMod,
  updatePendingMods,
  type DepotVersion,
  type Job,
  type ModUpdateResult,
} from "../api";
import { useAuth } from "../auth";
import { workshopItemUrl } from "../format";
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

const LOCAL_SLUG_RE = /^[a-z0-9_]{2,40}$/;

function validateLocalPathClient(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return "Informe o caminho absoluto da pasta do mod no host.";
  if (/^(\\\\[.?]\\|\/\/[.?]\/|\\\\|\/\/)/.test(trimmed)) {
    return "Caminhos de dispositivo ou rede UNC não são aceitos.";
  }
  const segs = trimmed.replaceAll("\\", "/").split("/").filter(Boolean);
  if (segs.includes("..")) {
    return "O caminho não pode conter '..'.";
  }
  if (!(/^[a-zA-Z]:[\\/]/.test(trimmed) || trimmed.startsWith("/"))) {
    return "Informe um caminho absoluto (ex.: D:\\ModsLocais\\MeuMod).";
  }
  return null;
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
  const [rowJobs, setRowJobs] = useState<Record<string, { job_id: string; label: string; repair: boolean }>>({});
  const [localModalOpen, setLocalModalOpen] = useState(false);
  const [localSlug, setLocalSlug] = useState("");
  const [localPath, setLocalPath] = useState("");
  const [localName, setLocalName] = useState("");
  const [localModalErr, setLocalModalErr] = useState<UiError | null>(null);

  const q = useQuery({ queryKey: ["depot"], queryFn: () => api<DepotVersion[]>("/v1/depot"), refetchInterval: 30_000 });
  const jobsQ = useQuery({
    queryKey: ["jobs", "steamcmd"],
    queryFn: () => api<Job[]>("/v1/jobs?queue=steamcmd&limit=50"),
    refetchInterval: 15_000,
  });
  const canAdmin = atLeast(me?.global_role, "admin");

  const { activeJobByMod, terminalJobIds } = useMemo(() => {
    const active = new Map<string, Job>();
    const terminal = new Set<string>();
    for (const j of jobsQ.data ?? []) {
      const isActive = j.status === "running" || j.status === "queued";
      if (!isActive) {
        terminal.add(j.id);
        continue;
      }
      if (j.type !== "download_mod" || !j.workshop_id) continue;
      const cur = active.get(j.workshop_id);
      if (!cur || (cur.status !== "running" && j.status === "running")) {
        active.set(j.workshop_id, j);
      }
    }
    return { activeJobByMod: active, terminalJobIds: terminal };
  }, [jobsQ.data]);

  // Limpa indicadores locais otimistas assim que o job correspondente atinge estado terminal.
  useEffect(() => {
    if (terminalJobIds.size === 0) return;
    setRowJobs((prev) => {
      let changed = false;
      const next: Record<string, { job_id: string; label: string; repair: boolean }> = {};
      for (const [wid, info] of Object.entries(prev)) {
        if (terminalJobIds.has(info.job_id)) {
          changed = true;
          continue;
        }
        next[wid] = info;
      }
      return changed ? next : prev;
    });
  }, [terminalJobIds]);

  const importLocalMut = useMutation({
    mutationFn: () =>
      importLocalMod({
        slug: localSlug.trim(),
        path: localPath.trim(),
        name: localName.trim() || undefined,
      }),
    onSuccess: (res) => {
      setLocalModalOpen(false);
      setLocalSlug("");
      setLocalPath("");
      setLocalName("");
      setLocalModalErr(null);
      setUiErr(null);
      setBanner({
        text: `Mod local ${res.workshop_id} importado no depósito (versão ${res.version}).`,
      });
      void qc.invalidateQueries({ queryKey: ["depot"] });
    },
    onError: (err) => {
      setLocalModalErr(classifyError(err));
    },
  });

  const openLocalModal = () => {
    setLocalModalErr(null);
    setLocalModalOpen(true);
  };

  const closeLocalModal = () => {
    if (importLocalMut.isPending) return;
    setLocalModalOpen(false);
    setLocalModalErr(null);
  };

  const submitLocalImport = (e: FormEvent) => {
    e.preventDefault();
    const slug = localSlug.trim();
    if (!LOCAL_SLUG_RE.test(slug)) {
      setLocalModalErr({
        kind: "validation",
        message: "Slug inválido: use de 2 a 40 caracteres (apenas letras minúsculas, números e _).",
      });
      return;
    }
    const pathErr = validateLocalPathClient(localPath);
    if (pathErr) {
      setLocalModalErr({ kind: "validation", message: pathErr });
      return;
    }
    setLocalModalErr(null);
    importLocalMut.mutate();
  };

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
      setRowJobs((prev) => ({
        ...prev,
        [res.workshop_id]: {
          job_id: res.job_id,
          label: res.deduplicated ? `já na fila (${res.job_id})` : `job ${res.job_id}`,
          repair: false,
        },
      }));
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

  const repairMut = useMutation({
    mutationFn: (workshopId: string) => repairMod(workshopId),
    onSuccess: (res) => {
      setUiErr(null);
      const rowLabel = res.promoted
        ? `reparo promovido (${res.job_id})`
        : res.deduplicated
          ? `reparo já na fila (${res.job_id})`
          : `reparo (${res.job_id})`;
      setRowJobs((prev) => ({
        ...prev,
        [res.workshop_id]: { job_id: res.job_id, label: rowLabel, repair: true },
      }));
      setBanner({
        text: res.promoted
          ? `${res.name || res.workshop_id}: download na fila promovido para reparo com validate (job ${res.job_id}).`
          : res.deduplicated
            ? `${res.name || res.workshop_id}: reparo já estava na fila (job ${res.job_id}).`
            : `${res.name || res.workshop_id}: reparo enfileirado (job ${res.job_id}). Instâncias paradas terão links recriados automaticamente; ativas não serão interrompidas.`,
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

  const deleteMut = useMutation({
    mutationFn: (workshopId: string) => deleteDepotMod(workshopId),
    onSuccess: (res) => {
      setUiErr(null);
      setBanner({
        text: `${res.name || res.workshop_id} excluído do depósito (${res.versions_removed} versão(ões), ${mb(res.freed_bytes)} liberados).`,
      });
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
      const next: Record<string, { job_id: string; label: string; repair: boolean }> = {};
      for (const item of [...res.enqueued, ...res.deduplicated] as ModUpdateResult[]) {
        next[item.workshop_id] = {
          job_id: item.job_id,
          label: item.deduplicated ? `já na fila (${item.job_id})` : `job ${item.job_id}`,
          repair: false,
        };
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

  const runRepair = async (g: Group) => {
    const ok = await confirm({
      title: `Reparar ${g.name || g.id}?`,
      message:
        "Força a revalidação/re-download (validate) pelo SteamCMD mesmo que a versão já exista no depósito e reconstrói as junctions NTFS apenas nas instâncias paradas vinculadas. Processos DayZServer_x64.exe em execução nunca são interrompidos ou reiniciados (aplicam no próximo boot).",
      confirmLabel: "Reparar mod",
    });
    if (ok) repairMut.mutate(g.id);
  };

  const runDelete = async (g: Group) => {
    const ok = await confirm({
      title: `Excluir ${g.name || g.id} do depósito?`,
      message: `Remove permanentemente todas as ${g.versions.length} versão(ões) (${mb(g.size)}) de @${g.id} do depósito. Permitido apenas porque nenhuma instância está vinculada. Nenhuma instância ativa ou missão será alterada.`,
      danger: true,
      confirmLabel: "Excluir mod",
    });
    if (ok) deleteMut.mutate(g.id);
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
              <button type="button" className="btn" onClick={openLocalModal}>
                Incluir mod local
              </button>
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
              const activeJob = activeJobByMod.get(g.id);
              const optimistic = rowJobs[g.id];
              const queued = optimistic && !terminalJobIds.has(optimistic.job_id) ? optimistic : undefined;
              const isUpdatingThis = updateOneMut.isPending && updateOneMut.variables === g.id;
              const isRepairingThis = repairMut.isPending && repairMut.variables === g.id;
              const isDeletingThis = deleteMut.isPending && deleteMut.variables === g.id;
              const usedBy = [...new Set(g.versions.flatMap((v) => v.used_by ?? []))];
              const unlinked = usedBy.length === 0;
              const steamUnavailable = g.remoteStatus === "removed" || g.remoteStatus === "private";
              const wsUrl = workshopItemUrl(g.id, g.source);
              const activeLabel = activeJob
                ? activeJob.repair
                  ? activeJob.status === "running"
                    ? `Reparando…${activeJob.progress_pct != null ? ` ${activeJob.progress_pct}%` : ""}`
                    : "Reparando… (na fila)"
                  : activeJob.status === "running"
                    ? `Atualizando…${activeJob.progress_pct != null ? ` ${activeJob.progress_pct}%` : ""}`
                    : "Atualizando… (na fila)"
                : null;
              const jobDisplay = activeJob ? `job ${activeJob.id}` : queued?.label;
              return (
                <tr key={g.id}>
                  <td>
                    {wsUrl ? (
                      <strong>
                        <a href={wsUrl} target="_blank" rel="noopener noreferrer" className="strong-link" title="Abrir no Steam Workshop">
                          {g.name || g.id}
                        </a>
                      </strong>
                    ) : (
                      <strong>{g.name || g.id}</strong>
                    )}
                    <div className="mono small muted">@{g.id}</div>
                  </td>
                  <td>{g.source}</td>
                  <td>
                    {activeLabel ? (
                      <span className="badge warn">{activeLabel}</span>
                    ) : g.source === "local" ? (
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
                  <td className="small">
                    {usedBy.length > 0 ? (
                      usedBy.join(", ")
                    ) : (
                      <span className="badge idle" title="Nenhuma instância vinculada — pode ser excluído do depósito">
                        Sem instâncias
                      </span>
                    )}
                  </td>
                  <td className="mono small">{mb(g.size)}</td>
                  {canAdmin && (
                    <td className="row-actions">
                      {g.source === "steam" && (
                        <>
                          <button
                            type="button"
                            className="btn"
                            disabled={isUpdatingThis || isRepairingThis || isDeletingThis || steamUnavailable || Boolean(activeJob)}
                            onClick={() => updateOneMut.mutate(g.id)}
                          >
                            {isUpdatingThis ? "Enfileirando…" : "Atualizar"}
                          </button>
                          <button
                            type="button"
                            className="btn"
                            disabled={isRepairingThis || isUpdatingThis || isDeletingThis || steamUnavailable || Boolean(activeJob?.repair)}
                            onClick={() => void runRepair(g)}
                          >
                            {isRepairingThis ? "Reparando…" : "Reparar"}
                          </button>
                        </>
                      )}
                      {unlinked && (
                        <button
                          type="button"
                          className="btn danger"
                          disabled={isDeletingThis || isUpdatingThis || isRepairingThis || Boolean(activeJob)}
                          onClick={() => void runDelete(g)}
                        >
                          {isDeletingThis ? "Excluindo…" : "Excluir"}
                        </button>
                      )}
                      {jobDisplay && <span className="small muted mono">{jobDisplay}</span>}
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
      {localModalOpen && (
        <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && closeLocalModal()}>
          <form
            className="dialog"
            role="dialog"
            aria-modal="true"
            aria-label="Incluir mod local"
            onSubmit={submitLocalImport}
            onKeyDown={(e) => e.key === "Escape" && closeLocalModal()}
          >
            <h2>Incluir mod local</h2>
            <p className="muted small">
              Copia uma pasta local do host para uma versão imutável <code className="mono">sha256-…</code> no depósito (nunca vincula a pasta de origem diretamente e não reinicia instâncias ativas).
            </p>
            <label>
              Slug (<code className="mono">local_&lt;slug&gt;</code>)
              <input
                value={localSlug}
                onChange={(e) => setLocalSlug(e.target.value)}
                placeholder="ex.: server_tweaks"
                autoComplete="off"
                disabled={importLocalMut.isPending}
                required
              />
            </label>
            <label>
              Caminho absoluto no host
              <input
                value={localPath}
                onChange={(e) => setLocalPath(e.target.value)}
                placeholder="ex.: D:\ModsLocais\ServerTweaks"
                autoComplete="off"
                disabled={importLocalMut.isPending}
                required
              />
            </label>
            <label>
              Nome de exibição (opcional)
              <input
                value={localName}
                onChange={(e) => setLocalName(e.target.value)}
                placeholder="ex.: Server Tweaks"
                autoComplete="off"
                disabled={importLocalMut.isPending}
              />
            </label>
            {localModalErr && (
              <p className="dialog-error" role="alert" data-error-kind={localModalErr.kind}>
                {localModalErr.message}
              </p>
            )}
            <div className="dialog-actions">
              <button type="button" className="btn" onClick={closeLocalModal} disabled={importLocalMut.isPending}>
                Cancelar
              </button>
              <button type="submit" className="btn primary-btn" disabled={importLocalMut.isPending}>
                {importLocalMut.isPending ? "Importando…" : "Importar para o depósito"}
              </button>
            </div>
          </form>
        </div>
      )}
    </>
  );
}
