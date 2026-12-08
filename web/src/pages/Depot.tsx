import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Link } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  api,
  ApiError,
  checkAllMods,
  deleteDepotMod,
  deleteDepotModsBatch,
  importLocalMod,
  repairMod,
  updateMod,
  updatePendingMods,
  type AffectedInstance,
  type DepotVersion,
  type Instance,
  type Job,
  type ModDeleteBatchItem,
  type ModDeleteBatchRequest,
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
  usedBy: string[];
  size: number;
  remoteStatus: string;
  remoteUpdatedAt: number;
  lastCheckedAt: number | null;
  updateAvailable: boolean;
}

interface BatchConfirmItem {
  workshopId: string;
  name: string;
  affectedInstances: AffectedInstance[];
}

interface BatchConfirmState {
  workshopIds: string[];
  linkedItems: BatchConfirmItem[];
  unlinkedCount: number;
}

function isStoppedStatus(status: string): boolean {
  return status === "stopped" || status === "crashed" || status === "crash_loop";
}

function formatBlockedItem(item: ModDeleteBatchItem): string {
  const label = item.name ? `${item.name} (@${item.workshop_id})` : `@${item.workshop_id}`;
  if (item.status === "instance_running") {
    const active = item.active_instances ?? [];
    if (active.length > 0) {
      const insts = active.map((i) => `${i.name || i.id} (${i.status})`).join(", ");
      return `${label}: instância(s) em execução (${insts})`;
    }
    return `${label}: instância vinculada em execução`;
  }
  if (item.status === "job_active") {
    return item.job_id ? `${label}: job ativo (${item.job_id})` : `${label}: job ativo na fila`;
  }
  return item.error ? `${label}: ${item.error}` : label;
}

function classifyBatchError(err: unknown): UiError {
  const base = classifyError(err);
  if (err instanceof ApiError && err.status === 409 && err.body && Array.isArray(err.body.items)) {
    const items = err.body.items as ModDeleteBatchItem[];
    const blocked = items.filter((it) => it.status === "instance_running" || it.status === "job_active");
    if (blocked.length > 0) {
      return {
        kind: "conflict",
        message: `Conflito: ${blocked.map(formatBlockedItem).join("; ")}.`,
      };
    }
  }
  return base;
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
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [batchConfirm, setBatchConfirm] = useState<BatchConfirmState | null>(null);

  const q = useQuery({ queryKey: ["depot"], queryFn: () => api<DepotVersion[]>("/v1/depot"), refetchInterval: 30_000 });
  const jobsQ = useQuery({
    queryKey: ["jobs", "steamcmd"],
    queryFn: () => api<Job[]>("/v1/jobs?queue=steamcmd&limit=50"),
    refetchInterval: 15_000,
  });
  const canAdmin = atLeast(me?.global_role, "admin");
  const instancesQ = useQuery({
    queryKey: ["instances"],
    queryFn: () => api<Instance[]>("/v1/instances"),
    enabled: canAdmin,
    retry: false,
  });

  const instanceById = useMemo(() => {
    const map = new Map<string, Instance>();
    for (const inst of instancesQ.data ?? []) {
      map.set(inst.id, inst);
    }
    return map;
  }, [instancesQ.data]);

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
      setSelectedIds((prev) => {
        if (!prev.has(res.workshop_id)) return prev;
        const next = new Set(prev);
        next.delete(res.workshop_id);
        return next;
      });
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

  const deleteBatchMut = useMutation({
    mutationFn: (req: ModDeleteBatchRequest) => deleteDepotModsBatch(req),
    onSuccess: (res) => {
      const deletedSet = new Set(res.items.filter((it) => it.status === "deleted").map((it) => it.workshop_id));
      if (deletedSet.size > 0) {
        setSelectedIds((prev) => {
          let changed = false;
          const next = new Set<string>();
          for (const id of prev) {
            if (deletedSet.has(id)) {
              changed = true;
              continue;
            }
            next.add(id);
          }
          return changed ? next : prev;
        });
      }

      const blockedItems = res.items.filter((it) => it.status === "instance_running" || it.status === "job_active");
      const errorItems = res.items.filter((it) => it.status === "error");
      const confirmItems = res.items.filter((it) => it.status === "requires_confirmation");

      if (res.summary.deleted > 0) {
        const parts: string[] = [
          `${res.summary.deleted} mod(s) excluído(s) (${res.summary.versions_removed} versão(ões), ${mb(res.summary.freed_bytes)} liberados)`,
        ];
        if (res.summary.unlinked_links > 0) {
          parts.push(`${res.summary.unlinked_links} vínculo(s) removido(s)`);
        }
        if (res.summary.junctions_removed > 0) {
          parts.push(`${res.summary.junctions_removed} junction(s) removida(s)`);
        }
        if (res.summary.not_found > 0) {
          parts.push(`${res.summary.not_found} não encontrado(s)`);
        }
        setBanner({ text: `Exclusão em lote: ${parts.join(" · ")}.` });
      } else if (confirmItems.length > 0 && blockedItems.length === 0 && errorItems.length === 0) {
        setBanner({
          text: `${confirmItems.length} mod(s) possuem vínculo ou junction residual e exigem confirmação antes da exclusão.`,
        });
      } else if (res.summary.not_found > 0 && blockedItems.length === 0 && errorItems.length === 0) {
        setBanner({ text: `${res.summary.not_found} mod(s) não encontrado(s) no depósito.` });
      } else {
        setBanner(null);
      }

      if (blockedItems.length > 0) {
        setUiErr({
          kind: "conflict",
          message: `Conflito: ${blockedItems.length} mod(s) bloqueado(s) — ${blockedItems.map(formatBlockedItem).join("; ")}.`,
        });
      } else if (errorItems.length > 0) {
        setUiErr({
          kind: "validation",
          message: `Falha em ${errorItems.length} mod(s): ${errorItems.map(formatBlockedItem).join("; ")}.`,
        });
      } else {
        setUiErr(null);
      }

      // Caso o backend detecte vinculo ou junction residual em um envio com force_unlink=false,
      // abre o dialogo de confirmacao com as instancias afetadas retornadas pela API.
      if (confirmItems.length > 0) {
        setBatchConfirm({
          workshopIds: confirmItems.map((it) => it.workshop_id),
          linkedItems: confirmItems.map((it) => ({
            workshopId: it.workshop_id,
            name: it.name || it.workshop_id,
            affectedInstances: it.affected_instances ?? [],
          })),
          unlinkedCount: 0,
        });
      }

      void qc.invalidateQueries({ queryKey: ["depot"] });
    },
    onError: (err) => {
      setBanner(null);
      setUiErr(classifyBatchError(err));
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

  const allGroups = useMemo(() => {
    const m = new Map<string, Group>();
    for (const v of q.data ?? []) {
      const g = m.get(v.workshop_id) ?? {
        id: v.workshop_id,
        name: v.name,
        source: v.source,
        versions: [],
        usedBy: [],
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
    for (const g of m.values()) {
      g.usedBy = [...new Set(g.versions.flatMap((v) => v.used_by ?? []))];
    }
    return [...m.values()].sort((a, b) => Number(b.updateAvailable) - Number(a.updateAvailable) || b.size - a.size);
  }, [q.data]);

  const groups = useMemo(() => {
    const f = filter.trim().toLowerCase();
    return allGroups.filter((g) => !f || g.name.toLowerCase().includes(f) || g.id.includes(f));
  }, [allGroups, filter]);

  // Remove da selecao mods que sairam do deposito ou entraram em job ativo na fila.
  useEffect(() => {
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      const validIds = new Set(allGroups.filter((g) => !activeJobByMod.has(g.id)).map((g) => g.id));
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (validIds.has(id)) {
          next.add(id);
        } else {
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [allGroups, activeJobByMod]);

  const total = (q.data ?? []).reduce((n, v) => n + v.size_bytes, 0);
  const reclaim = (q.data ?? []).filter((v) => v.collect);
  const pendingGroups = groups.filter((g) => g.source === "steam" && g.updateAvailable);
  const selectableUnlinkedGroups = groups.filter((g) => g.usedBy.length === 0 && !activeJobByMod.has(g.id));
  const selectedGroups = allGroups.filter((g) => selectedIds.has(g.id) && !activeJobByMod.has(g.id));
  const selectedCount = selectedGroups.length;

  const toggleSelectMod = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  };

  const selectAllUnlinked = () => {
    setSelectedIds(new Set(selectableUnlinkedGroups.map((g) => g.id)));
  };

  const clearSelection = () => {
    setSelectedIds(new Set());
  };

  const runBulkDelete = () => {
    if (selectedGroups.length === 0 || deleteBatchMut.isPending) return;
    const workshopIds = selectedGroups.map((g) => g.id);
    const linked = selectedGroups.filter((g) => g.usedBy.length > 0);
    // Caminho A: nenhum mod selecionado possui vinculo -> exclusao direta sem modal de confirmacao.
    if (linked.length === 0) {
      deleteBatchMut.mutate({ workshop_ids: workshopIds, force_unlink: false });
      return;
    }
    // Caminho B: pelo menos 1 mod selecionado possui vinculo -> exige confirmacao listando instancias afetadas.
    setBatchConfirm({
      workshopIds,
      linkedItems: linked.map((g) => ({
        workshopId: g.id,
        name: g.name || g.id,
        affectedInstances: g.usedBy.map((instId) => {
          const inst = instanceById.get(instId);
          return {
            id: instId,
            name: inst?.name ?? instId,
            status: inst?.runtime.status ?? "",
          };
        }),
      })),
      unlinkedCount: selectedGroups.length - linked.length,
    });
  };

  const closeBatchConfirm = () => {
    if (deleteBatchMut.isPending) return;
    setBatchConfirm(null);
  };

  const confirmBulkDeleteWithUnlink = () => {
    if (!batchConfirm || deleteBatchMut.isPending) return;
    const ids = batchConfirm.workshopIds;
    setBatchConfirm(null);
    deleteBatchMut.mutate({ workshop_ids: ids, force_unlink: true });
  };

  const batchConfirmActiveInstances = useMemo(() => {
    if (!batchConfirm) return [];
    const map = new Map<string, AffectedInstance>();
    for (const item of batchConfirm.linkedItems) {
      for (const inst of item.affectedInstances) {
        if (inst.status && !isStoppedStatus(inst.status) && !map.has(inst.id)) {
          map.set(inst.id, inst);
        }
      }
    }
    return [...map.values()];
  }, [batchConfirm]);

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
      {canAdmin && (
        <div className="card depot-bulk-bar" role="region" aria-label="Ações em lote do depósito">
          <div className="depot-bulk-actions">
            <button
              type="button"
              className="btn"
              disabled={selectableUnlinkedGroups.length === 0 || deleteBatchMut.isPending}
              onClick={selectAllUnlinked}
            >
              Selecionar todos sem vínculo
            </button>
            <button
              type="button"
              className="btn"
              disabled={selectedCount === 0 || deleteBatchMut.isPending}
              onClick={clearSelection}
            >
              Limpar seleção
            </button>
            <button
              type="button"
              className="btn danger"
              disabled={selectedCount === 0 || deleteBatchMut.isPending}
              onClick={runBulkDelete}
            >
              {deleteBatchMut.isPending ? "Excluindo…" : `Excluir selecionados (${selectedCount})`}
            </button>
          </div>
          {selectedCount > 0 && (
            <span className="small muted">
              {selectedCount} mod(s) selecionado(s)
              {selectedGroups.some((g) => g.usedBy.length > 0)
                ? " · contém mod(s) vinculado(s) (exigirá confirmação)"
                : " · sem vínculos (exclusão direta)"}
            </span>
          )}
        </div>
      )}
      <div className="card table-card">
        <table className="table">
          <thead>
            <tr>
              {canAdmin && <th aria-label="Selecionar" className="select-col" />}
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
              const usedBy = g.usedBy;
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
                  {canAdmin && (
                    <td className="select-col">
                      <input
                        type="checkbox"
                        className="validate-checkbox"
                        aria-label={`Selecionar ${g.name || g.id}`}
                        checked={selectedIds.has(g.id)}
                        disabled={Boolean(activeJob) || deleteBatchMut.isPending || isDeletingThis}
                        title={activeJob ? "Mod com job ativo na fila SteamCMD" : "Selecionar mod para exclusão em lote"}
                        onChange={() => toggleSelectMod(g.id)}
                      />
                    </td>
                  )}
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
                <td colSpan={canAdmin ? 8 : 6} className="muted">
                  Depósito vazio. Adicione mods pela aba Mods de uma instância.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {batchConfirm && (
        <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && closeBatchConfirm()}>
          <div
            className="dialog wide"
            role="dialog"
            aria-modal="true"
            aria-label="Confirmar exclusão em lote de mods vinculados"
            onKeyDown={(e) => e.key === "Escape" && closeBatchConfirm()}
          >
            <h2>Confirmar exclusão em lote de mods vinculados</h2>
            <p className="muted small">
              Os mods abaixo possuem vínculo ou junction NTFS em uma ou mais instâncias. Ao confirmar, os vínculos em{" "}
              <code className="mono">instance_mods</code> e as junctions físicas (<code className="mono">server\@&lt;Mod&gt;</code>) serão removidos nas
              instâncias paradas, junto com os arquivos do depósito. Nenhuma missão (<code className="mono">mpmissions/</code>) será alterada e processos{" "}
              <code className="mono">DayZServer_x64.exe</code> em execução nunca são interrompidos.
            </p>
            {batchConfirmActiveInstances.length > 0 ? (
              <p className="dialog-error" role="alert">
                Atenção: instância(s) em execução detectada(s) —{" "}
                {batchConfirmActiveInstances.map((i) => `${i.name || i.id} (${i.status})`).join(", ")}. Mods vinculados a instâncias ativas serão
                bloqueados pelo daemon até que a instância seja parada.
              </p>
            ) : (
              <p className="small muted">
                Caso alguma instância afetada esteja em execução no momento da exclusão, o mod correspondente será bloqueado sem interromper o servidor.
              </p>
            )}
            <ul className="bulk-confirm-list">
              {batchConfirm.linkedItems.map((item) => (
                <li key={item.workshopId}>
                  <div>
                    <strong>{item.name}</strong> <span className="mono small muted">@{item.workshopId}</span>
                  </div>
                  <div className="bulk-confirm-instances">
                    {item.affectedInstances.map((inst) => (
                      <span
                        key={inst.id}
                        className={inst.status && !isStoppedStatus(inst.status) ? "badge bad" : "badge idle"}
                      >
                        {inst.name !== inst.id ? `${inst.name} (${inst.id})` : inst.id}
                        {inst.status ? ` · ${inst.status}` : ""}
                      </span>
                    ))}
                  </div>
                </li>
              ))}
            </ul>
            {batchConfirm.unlinkedCount > 0 && (
              <p className="small muted">
                Além dos mods acima, {batchConfirm.unlinkedCount} mod(s) sem vínculo selecionado(s) também serão excluído(s).
              </p>
            )}
            <div className="dialog-actions">
              <button type="button" className="btn" onClick={closeBatchConfirm} disabled={deleteBatchMut.isPending}>
                Cancelar
              </button>
              <button type="button" className="btn danger" onClick={confirmBulkDeleteWithUnlink} disabled={deleteBatchMut.isPending}>
                Confirmar exclusão
              </button>
            </div>
          </div>
        </div>
      )}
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
