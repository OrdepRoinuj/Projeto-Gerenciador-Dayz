import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type DepotVersion } from "../api";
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
}

export function Depot() {
  const { me } = useAuth();
  const qc = useQueryClient();
  const { confirm } = useDialogs();
  const [filter, setFilter] = useState("");
  const q = useQuery({ queryKey: ["depot"], queryFn: () => api<DepotVersion[]>("/v1/depot"), refetchInterval: 30_000 });
  const gc = useMutation({
    mutationFn: (dryRun: boolean) => api<DepotVersion[] | null>("/v1/depot/gc", { method: "POST", body: { dry_run: dryRun } }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["depot"] }),
  });
  const canGC = atLeast(me?.global_role, "admin");

  const groups = useMemo(() => {
    const m = new Map<string, Group>();
    for (const v of q.data ?? []) {
      const g = m.get(v.workshop_id) ?? { id: v.workshop_id, name: v.name, source: v.source, versions: [], size: 0 };
      g.versions.push(v);
      g.size += v.size_bytes;
      m.set(v.workshop_id, g);
    }
    const f = filter.trim().toLowerCase();
    return [...m.values()].filter((g) => !f || g.name.toLowerCase().includes(f) || g.id.includes(f)).sort((a, b) => b.size - a.size);
  }, [q.data, filter]);
  const total = (q.data ?? []).reduce((n, v) => n + v.size_bytes, 0);
  const reclaim = (q.data ?? []).filter((v) => v.collect);

  const runGC = async () => {
    const ok = await confirm({
      title: "Coletar versões sem uso?",
      message: `${reclaim.length} versão(ões) sem nenhuma instância usando ou fixando, ${mb(reclaim.reduce((n, v) => n + v.size_bytes, 0))}. As mais recentes de cada mod são mantidas (ORD_DEPOT_KEEP_VERSIONS).`,
      danger: true,
      confirmLabel: "Coletar",
    });
    if (ok) gc.mutate(false);
  };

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
          {canGC && (
            <button type="button" className="btn" disabled={reclaim.length === 0 || gc.isPending} onClick={() => void runGC()}>
              Coletar sem uso ({reclaim.length})
            </button>
          )}
        </div>
      </header>
      {q.isError && <div className="card alert">{(q.error as Error).message}</div>}
      {gc.error && <div className="card alert">{gc.error instanceof ApiError ? gc.error.message : "falha"}</div>}
      <div className="card table-card">
        <table className="table">
          <thead>
            <tr>
              <th>Mod</th>
              <th>Origem</th>
              <th>Versões</th>
              <th>Usada por</th>
              <th>Tamanho</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((g) => (
              <tr key={g.id}>
                <td>
                  <strong>{g.name || g.id}</strong>
                  <div className="mono small muted">@{g.id}</div>
                </td>
                <td>{g.source}</td>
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
              </tr>
            ))}
            {q.isSuccess && groups.length === 0 && (
              <tr>
                <td colSpan={5} className="muted">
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