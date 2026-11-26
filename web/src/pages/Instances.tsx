import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type Instance } from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { statusLabel, statusTone } from "../format";
import { useLifecycle } from "../actions";
import { Icon } from "../components/Icon";

export function Instances() {
  const { me } = useAuth();
  const [creating, setCreating] = useState(false);
  const [filter, setFilter] = useState("");
  const q = useQuery({ queryKey: ["instances"], queryFn: () => api<Instance[]>("/v1/instances"), refetchInterval: 15_000 });
  const list = (q.data ?? []).filter((i) => {
    const f = filter.trim().toLowerCase();
    return !f || [i.id, i.name, i.server_cfg.hostname, String(i.network.game_port)].some((v) => v.toLowerCase().includes(f));
  });

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Instâncias</h1>
          <p className="muted">Ciclo de vida, portas e mods de cada servidor</p>
        </div>
        <div className="head-actions">
          <input type="search" placeholder="Buscar instância ou porta" aria-label="Buscar instância" value={filter} onChange={(e) => setFilter(e.target.value)} />
          {atLeast(me?.global_role, "owner") && (
            <button type="button" className="primary" onClick={() => setCreating(true)}>
              + Nova instância
            </button>
          )}
        </div>
      </header>
      {q.isError && <div className="card alert">{(q.error as Error).message}</div>}
      <div className="card table-card">
        <table className="table">
          <thead>
            <tr>
              <th>Instância</th>
              <th>Status</th>
              <th>Jogadores</th>
              <th>Portas</th>
              <th>Mods</th>
              <th>Branch</th>
              <th aria-label="Ações" />
            </tr>
          </thead>
          <tbody>
            {list.map((i) => (
              <Row key={i.id} inst={i} canOperate={atLeast(roleFor(me, i.id), "moderator")} />
            ))}
            {q.isSuccess && list.length === 0 && (
              <tr>
                <td colSpan={7} className="muted">
                  Nenhuma instância.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {creating && <CreateInstance onClose={() => setCreating(false)} />}
    </>
  );
}

function Row({ inst, canOperate }: { inst: Instance; canOperate: boolean }) {
  const act = useLifecycle(inst);
  const rt = inst.runtime;
  const tone = statusTone(rt.status);
  return (
    <tr>
      <td>
        <Link to={`/ops/instances/${inst.id}`} className="strong-link">
          {inst.server_cfg.hostname || inst.name}
        </Link>
        <div className="mono small muted">{inst.id}</div>
      </td>
      <td>
        <span className={`badge ${tone}`}>
          <span className="dot" /> {statusLabel[rt.status] ?? rt.status}
        </span>
      </td>
      <td>{rt.live ? `${rt.live.players} / ${rt.live.max_players}` : `— / ${inst.server_cfg.max_players}`}</td>
      <td className="mono small">
        {inst.network.game_port} · {inst.network.query_port} · rcon {inst.network.rcon_port}
      </td>
      <td>{inst.mods.length}</td>
      <td>{rt.server_branch}</td>
      <td className="row-actions">
        {canOperate && rt.status === "running" && (
          <button type="button" className="btn icon" title="Reiniciar" aria-label={`Reiniciar ${inst.name}`} disabled={act.pending} onClick={() => void act.run("restart")}>
            <Icon name="restart" />
          </button>
        )}
        {canOperate && ["stopped", "crashed", "crash_loop"].includes(rt.status) && (
          <button type="button" className="btn icon" title="Iniciar" aria-label={`Iniciar ${inst.name}`} disabled={act.pending} onClick={() => void act.run("start")}>
            <Icon name="play" />
          </button>
        )}
        {act.error && <span className="bad small">{act.error}</span>}
      </td>
    </tr>
  );
}

const maps = [
  { id: "chernarusplus", label: "Chernarus" },
  { id: "enoch", label: "Livonia" },
  { id: "sakhal", label: "Sakhal" },
];

function CreateInstance({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [form, setForm] = useState({ id: "", name: "", map: "chernarusplus", branch: "stable", max_players: 60, admin_password: "" });
  const m = useMutation({
    mutationFn: () => api<{ instance_id: string; job_id: string }>("/v1/instances", { method: "POST", body: { ...form, max_players: Number(form.max_players) } }),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ["instances"] });
      void qc.invalidateQueries({ queryKey: ["jobs"] });
      onClose();
      navigate(`/ops/instances/${res.instance_id}`);
    },
  });
  const set = (k: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [k]: e.target.value });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    m.mutate();
  };
  return (
    <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <form className="dialog wide" role="dialog" aria-modal="true" aria-label="Nova instância" onSubmit={submit} onKeyDown={(e) => e.key === "Escape" && onClose()}>
        <h2>Nova instância</h2>
        <p className="muted">O deploy baixa o servidor pelo SteamCMD (~3 GB na primeira vez) e acompanha na Fila SteamCMD.</p>
        <div className="form-grid">
          <label>
            Slug
            <input value={form.id} onChange={set("id")} placeholder="chernarus_1" pattern="[a-z0-9_]{3,40}" title="3 a 40: letras minúsculas, números e _" required autoFocus />
          </label>
          <label>
            Nome
            <input value={form.name} onChange={set("name")} placeholder="DIE Chernarus #1" required />
          </label>
          <label>
            Mapa
            <select value={form.map} onChange={set("map")}>
              {maps.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.label}
                </option>
              ))}
            </select>
          </label>
          <label>
            Branch
            <select value={form.branch} onChange={set("branch")}>
              <option value="stable">stable</option>
              <option value="experimental">experimental</option>
            </select>
          </label>
          <label>
            Máximo de jogadores
            <input type="number" min={1} max={127} value={form.max_players} onChange={set("max_players")} />
          </label>
          <label>
            Senha de admin (opcional)
            <input type="password" value={form.admin_password} onChange={set("admin_password")} autoComplete="new-password" placeholder="gerada se vazia" />
          </label>
        </div>
        {m.error && <p className="form-error">{m.error instanceof ApiError ? m.error.message : "falha"}</p>}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={onClose}>
            Cancelar
          </button>
          <button type="submit" className="btn primary-btn" disabled={m.isPending}>
            {m.isPending ? "Criando…" : "Criar e implantar"}
          </button>
        </div>
      </form>
    </div>
  );
}