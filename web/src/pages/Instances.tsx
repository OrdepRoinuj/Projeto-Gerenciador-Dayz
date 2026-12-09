import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  api,
  ApiError,
  deleteInstance,
  importOmegaMigration,
  previewOmegaMigration,
  relinkInstance,
  type DeleteInstanceResult,
  type Instance,
  type OmegaMod,
  type OmegaPreview,
  type RelinkResult,
} from "../api";
import { useAuth } from "../auth";
import { atLeast, roleFor } from "../roles";
import { playersText, statusLabel, statusTone } from "../format";
import { useLifecycle } from "../actions";
import { useDialogs } from "../components/Dialogs";
import { Icon } from "../components/Icon";

export function Instances() {
  const { me } = useAuth();
  const [creating, setCreating] = useState(false);
  const [migrating, setMigrating] = useState(false);
  const [deleting, setDeleting] = useState<Instance | null>(null);
  const [filter, setFilter] = useState("");
  const q = useQuery({ queryKey: ["instances"], queryFn: () => api<Instance[]>("/v1/instances"), refetchInterval: 15_000 });
  const list = (q.data ?? []).filter((i) => {
    const f = filter.trim().toLowerCase();
    return !f || [i.id, i.name, i.server_cfg.hostname, String(i.network.game_port)].some((v) => v.toLowerCase().includes(f));
  });
  const canMigrateOmega = atLeast(me?.global_role, "admin");
  const isOwner = atLeast(me?.global_role, "owner");

  return (
    <>
      <header className="page-head">
        <div>
          <h1>Instâncias</h1>
          <p className="muted">Ciclo de vida, portas e mods de cada servidor</p>
        </div>
        <div className="head-actions">
          <input type="search" placeholder="Buscar instância ou porta" aria-label="Buscar instância" value={filter} onChange={(e) => setFilter(e.target.value)} />
          {canMigrateOmega && (
            <button type="button" className="btn" onClick={() => setMigrating(true)}>
              Migrar do Omega Manager
            </button>
          )}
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
              <Row
                key={i.id}
                inst={i}
                canOperate={atLeast(roleFor(me, i.id), "moderator")}
                canAdmin={atLeast(roleFor(me, i.id), "admin")}
                canDelete={isOwner}
                onDelete={() => setDeleting(i)}
              />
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
      {migrating && <MigrateOmega onClose={() => setMigrating(false)} />}
      {deleting && <DeleteInstanceDialog inst={deleting} onClose={() => setDeleting(null)} />}
    </>
  );
}

function formatRelinkSummary(res: RelinkResult): string {
  const s = res.summary;
  const parts: string[] = [];
  if (s.created > 0) parts.push(`${s.created} criado(s)`);
  if (s.retargeted > 0) parts.push(`${s.retargeted} reconstruído(s)`);
  if (s.removed > 0) parts.push(`${s.removed} removido(s)`);
  if (s.kept > 0) parts.push(`${s.kept} mantido(s)`);
  if (s.pending > 0) parts.push(`${s.pending} pendente(s) no depósito`);
  return parts.length > 0 ? `Links: ${parts.join(", ")}.` : "Nenhum mod habilitado para vincular.";
}

function Row({
  inst,
  canOperate,
  canAdmin,
  canDelete,
  onDelete,
}: {
  inst: Instance;
  canOperate: boolean;
  canAdmin: boolean;
  canDelete: boolean;
  onDelete: () => void;
}) {
  const qc = useQueryClient();
  const act = useLifecycle(inst);
  const rt = inst.runtime;
  const tone = statusTone(rt.status);
  const stopped = ["stopped", "crashed", "crash_loop"].includes(rt.status);
  const [relinkNote, setRelinkNote] = useState<string | null>(null);
  const [relinkErr, setRelinkErr] = useState<UiError | null>(null);
  const relink = useMutation({
    mutationFn: () => relinkInstance(inst.id),
    onSuccess: (res) => {
      setRelinkErr(null);
      setRelinkNote(formatRelinkSummary(res));
      void qc.invalidateQueries({ queryKey: ["instances"] });
      void qc.invalidateQueries({ queryKey: ["instance", inst.id] });
    },
    onError: (err) => {
      setRelinkNote(null);
      setRelinkErr(classifyError(err));
    },
  });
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
      <td>{playersText(rt.live, inst.server_cfg.max_players)}</td>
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
        {canOperate && stopped && (
          <button type="button" className="btn icon" title="Iniciar" aria-label={`Iniciar ${inst.name}`} disabled={act.pending} onClick={() => void act.run("start")}>
            <Icon name="play" />
          </button>
        )}
        {canAdmin && (
          <button
            type="button"
            className="btn icon"
            title={stopped ? "Recriar Links de mods" : "Pare a instância para recriar as junctions de mods"}
            aria-label={`Recriar Links ${inst.name}`}
            disabled={!stopped || relink.isPending}
            onClick={() => relink.mutate()}
          >
            <Icon name="link" />
          </button>
        )}
        {canDelete && (
          <button
            type="button"
            className="btn icon danger"
            title={stopped ? "Excluir instância" : "Pare a instância para excluí-la"}
            aria-label={`Excluir ${inst.name}`}
            disabled={!stopped}
            onClick={onDelete}
          >
            <Icon name="trash" />
          </button>
        )}
        {act.notice && (
          <span className="ok small" role="status">
            {act.notice}
          </span>
        )}
        {act.error && <span className="bad small">{act.error}</span>}
        {relinkNote && (
          <span className="ok small" role="status">
            {relinkNote}
          </span>
        )}
        {relinkErr && (
          <span className="bad small" role="alert" data-error-kind={relinkErr.kind}>
            {relinkErr.message}
          </span>
        )}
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

function formatBytes(bytes: number): string {
  if (bytes >= 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024 * 1024)).toLocaleString("pt-BR", { maximumFractionDigits: 1 })} GB`;
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toLocaleString("pt-BR", { maximumFractionDigits: 1 })} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toLocaleString("pt-BR", { maximumFractionDigits: 0 })} KB`;
  return `${bytes} B`;
}

function modActionLabel(action: OmegaMod["action"]): { label: string; tone: "ok" | "warn" | "idle" } {
  switch (action) {
    case "link":
      return { label: "No depósito", tone: "ok" };
    case "download":
      return { label: "Download SteamCMD", tone: "warn" };
    case "import_local":
      return { label: "Importar local", tone: "warn" };
    default:
      return { label: "Ignorado", tone: "idle" };
  }
}

interface UiError {
  kind: "auth" | "network" | "conflict" | "validation";
  message: string;
}

function classifyError(err: unknown): UiError {
  if (err instanceof ApiError) {
    if (err.status === 401 || err.status === 403) {
      return { kind: "auth", message: `Acesso restrito: ${err.message}` };
    }
    if (err.status === 409 || err.status === 412) {
      return { kind: "conflict", message: `Conflito: ${err.message}` };
    }
    if (err.status === 0 || err.status >= 500) {
      return { kind: "network", message: `Serviço indisponível ou falha de rede: ${err.message}` };
    }
    return { kind: "validation", message: err.message };
  }
  return { kind: "network", message: "Serviço indisponível ou falha de rede ao comunicar com o daemon." };
}

function MigrateOmega({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { withOTP } = useDialogs();

  const [sourcePath, setSourcePath] = useState("");
  const [preview, setPreview] = useState<OmegaPreview | null>(null);
  const [slug, setSlug] = useState("");
  const [name, setName] = useState("");
  const [customPorts, setCustomPorts] = useState(false);
  const [gamePort, setGamePort] = useState("");
  const [queryPort, setQueryPort] = useState("");
  const [rconPort, setRconPort] = useState("");
  const [includeStorage, setIncludeStorage] = useState(true);
  const [includeProfiles, setIncludeProfiles] = useState(true);
  const [uiErr, setUiErr] = useState<UiError | null>(null);

  const inspectMut = useMutation({
    mutationFn: (vars: { path: string; slug?: string }) =>
      previewOmegaMigration({ source_path: vars.path.trim(), slug: vars.slug?.trim() || undefined }),
    onSuccess: (data) => {
      setUiErr(null);
      setPreview(data);
      setSourcePath(data.source_path);
      if (!data.needs_selection) {
        setSlug(data.slug || data.suggested_slug);
        setName(data.name);
        setCustomPorts(false);
        setGamePort(data.ports.suggested.game ? String(data.ports.suggested.game) : "");
        setQueryPort(data.ports.suggested.query ? String(data.ports.suggested.query) : "");
        setRconPort(data.ports.suggested.rcon ? String(data.ports.suggested.rcon) : "");
        setIncludeStorage(data.storage.found);
        setIncludeProfiles(data.profiles.found);
      }
    },
    onError: (err) => {
      setUiErr(classifyError(err));
    },
  });

  const importMut = useMutation({
    mutationFn: async () => {
      if (!preview || preview.needs_selection) throw new Error("Inspecione um servidor antes de migrar.");
      const payload = {
        source_path: preview.source_path,
        slug: slug.trim(),
        name: name.trim() || undefined,
        include_storage: includeStorage,
        include_profiles: includeProfiles,
        ...(customPorts
          ? {
              ports: {
                game: Number(gamePort),
                query: Number(queryPort),
                rcon: Number(rconPort),
              },
            }
          : {}),
      };
      return withOTP((otp) => importOmegaMigration(payload, otp));
    },
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ["instances"] });
      void qc.invalidateQueries({ queryKey: ["jobs"] });
      onClose();
      navigate(`/ops/instances/${res.id}`);
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 0 && err.message === "cancelado") return;
      setUiErr(classifyError(err));
    },
  });

  const handleInspect = (e?: FormEvent) => {
    e?.preventDefault();
    if (!sourcePath.trim() || inspectMut.isPending) return;
    inspectMut.mutate({ path: sourcePath });
  };

  const handleImport = (e: FormEvent) => {
    e.preventDefault();
    if (!preview || preview.needs_selection || importMut.isPending) return;
    setUiErr(null);
    importMut.mutate();
  };

  const canImport =
    Boolean(preview && !preview.needs_selection && slug.trim() && preview.mission_template && preview.map) &&
    !inspectMut.isPending &&
    !importMut.isPending;

  const modsInDepot = preview?.mods.filter((m) => m.action === "link").length ?? 0;
  const modsDownload = preview?.mods.filter((m) => m.action === "download").length ?? 0;
  const modsLocal = preview?.mods.filter((m) => m.action === "import_local").length ?? 0;

  return (
    <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && !importMut.isPending && onClose()}>
      <div
        className="dialog wide omega-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="Migrar do Omega Manager"
        onKeyDown={(e) => e.key === "Escape" && !importMut.isPending && onClose()}
      >
        <h2>Migrar do Omega Manager</h2>
        <p className="muted">
          Inspecione a pasta de um servidor do Omega Manager antes de importar. A instância nasce com início manual (auto-restart desativado) e nenhum processo ativo é interrompido.
        </p>

        <form className="omega-inspect-row" onSubmit={handleInspect}>
          <label>
            Caminho da pasta do Omega Manager
            <input
              value={sourcePath}
              onChange={(e) => setSourcePath(e.target.value)}
              placeholder="C:\Dayz\OmegaManager\servers\1"
              required
              autoFocus
              disabled={inspectMut.isPending || importMut.isPending}
            />
          </label>
          <button type="submit" className="btn" disabled={!sourcePath.trim() || inspectMut.isPending || importMut.isPending}>
            {inspectMut.isPending ? "Inspecionando…" : "Inspecionar"}
          </button>
        </form>

        {uiErr && (
          <p className="dialog-error" role="alert" data-error-kind={uiErr.kind}>
            {uiErr.message}
          </p>
        )}

        {preview?.needs_selection && preview.candidates && preview.candidates.length > 0 && (
          <div className="omega-candidates">
            <p className="small muted">Raiz do Omega Manager detectada. Selecione o servidor para pré-visualizar:</p>
            {preview.candidates.map((cand) => (
              <button
                key={cand}
                type="button"
                className="btn omega-candidate-btn mono small"
                disabled={inspectMut.isPending}
                onClick={() => inspectMut.mutate({ path: cand })}
              >
                {cand}
              </button>
            ))}
          </div>
        )}

        {preview && !preview.needs_selection && (
          <form className="stack" onSubmit={handleImport}>
            <div className="omega-summary">
              <div>
                <div className="muted small">Missão / Mapa</div>
                <div className="mono small">
                  {preview.mission_template || "—"} → {preview.mission_folder || "—"}
                </div>
                <div className="small muted">
                  {preview.mission_found
                    ? `${preview.mission_files} arquivos (${formatBytes(preview.mission_bytes)})`
                    : "Pasta da missão não encontrada"}
                </div>
              </div>
              <div>
                <div className="muted small">Segurança e Boot</div>
                <div className="small">
                  Início manual (<code>auto_restart = 0</code>)
                </div>
                <div className="small muted">
                  Senha entrada: {preview.has_join_password ? "presente (cifrada)" : "nenhuma"} · Admin:{" "}
                  {preview.has_admin_password ? "reaproveitada" : "gerada"}
                </div>
              </div>
            </div>

            <div className="form-grid">
              <label>
                Slug da instância
                <input
                  value={slug}
                  onChange={(e) => setSlug(e.target.value)}
                  pattern="[a-z0-9_]{3,40}"
                  title="3 a 40: letras minúsculas, números e _"
                  required
                  disabled={importMut.isPending}
                />
                {preview.slug_error && slug === preview.slug && <span className="bad small">{preview.slug_error}</span>}
              </label>
              <label>
                Nome de exibição
                <input value={name} onChange={(e) => setName(e.target.value)} maxLength={80} required disabled={importMut.isPending} />
              </label>
            </div>

            <div>
              <div className="omega-checks">
                <label className="omega-check">
                  <input
                    type="checkbox"
                    checked={includeStorage}
                    disabled={!preview.storage.found || importMut.isPending}
                    onChange={(e) => setIncludeStorage(e.target.checked)}
                  />
                  <span>
                    Incluir persistência ({preview.storage.found ? `${preview.storage.dir} · ${preview.storage.files} arq. · ${formatBytes(preview.storage.bytes)}` : "não encontrada"})
                  </span>
                </label>
                <label className="omega-check">
                  <input
                    type="checkbox"
                    checked={includeProfiles}
                    disabled={!preview.profiles.found || importMut.isPending}
                    onChange={(e) => setIncludeProfiles(e.target.checked)}
                  />
                  <span>
                    Incluir profiles ({preview.profiles.found ? `${preview.profiles.files} arq. · ${formatBytes(preview.profiles.bytes)}` : "não encontrada"})
                  </span>
                </label>
              </div>
            </div>

            <div>
              <div className="row" style={{ alignItems: "center", marginBottom: 8 }}>
                <span className="small muted">
                  Portas detectadas: game {preview.ports.detected.game || "—"} · query {preview.ports.detected.query || "—"} | Sugeridas:{" "}
                  <span className="mono">
                    {preview.ports.suggested.game} / {preview.ports.suggested.query} / rcon {preview.ports.suggested.rcon}
                  </span>
                </span>
                <label className="omega-check small">
                  <input
                    type="checkbox"
                    checked={customPorts}
                    disabled={importMut.isPending}
                    onChange={(e) => setCustomPorts(e.target.checked)}
                  />
                  <span>Personalizar portas</span>
                </label>
              </div>
              {preview.ports.conflicts.length > 0 && (
                <p className="small warn" style={{ marginBottom: 8 }}>
                  Conflito nas portas detectadas:{" "}
                  {preview.ports.conflicts.map((c) => `${c.port} (${c.role}, usada por ${c.instance})`).join(", ")}. O slot sugerido evita colisão.
                </p>
              )}
              {customPorts && (
                <div className="omega-ports-grid">
                  <label>
                    Game Port
                    <input type="number" min={1024} max={65531} value={gamePort} onChange={(e) => setGamePort(e.target.value)} required disabled={importMut.isPending} />
                  </label>
                  <label>
                    Query Port
                    <input type="number" min={1024} max={65535} value={queryPort} onChange={(e) => setQueryPort(e.target.value)} required disabled={importMut.isPending} />
                  </label>
                  <label>
                    RCon Port
                    <input type="number" min={1024} max={65535} value={rconPort} onChange={(e) => setRconPort(e.target.value)} required disabled={importMut.isPending} />
                  </label>
                </div>
              )}
            </div>

            <div>
              <div className="small muted" style={{ marginBottom: 6 }}>
                Mods detectados ({preview.mods.length}): {modsInDepot} no depósito · {modsDownload} download SteamCMD · {modsLocal} locais
              </div>
              {preview.mods.length > 0 && (
                <div className="omega-mods-box">
                  <table className="table">
                    <thead>
                      <tr>
                        <th>Pasta</th>
                        <th>ID</th>
                        <th>Tipo</th>
                        <th>Ação</th>
                      </tr>
                    </thead>
                    <tbody>
                      {preview.mods.map((m, idx) => {
                        const act = modActionLabel(m.action);
                        return (
                          <tr key={`${m.workshop_id}-${idx}`}>
                            <td className="mono small">{m.directory}</td>
                            <td className="mono small">{m.workshop_id}</td>
                            <td className="small">{m.type}</td>
                            <td>
                              <span className={`badge ${act.tone}`}>{act.label}</span>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>

            {preview.warnings.length > 0 && (
              <ul className="omega-warnings">
                {preview.warnings.map((w, i) => (
                  <li key={i}>{w}</li>
                ))}
              </ul>
            )}

            <div className="dialog-actions">
              <button type="button" className="btn" onClick={onClose} disabled={importMut.isPending}>
                Cancelar
              </button>
              <button type="submit" className="btn primary-btn" disabled={!canImport}>
                {importMut.isPending ? "Migrando…" : "Confirmar e migrar (TOTP)"}
              </button>
            </div>
          </form>
        )}

        {(!preview || preview.needs_selection) && (
          <div className="dialog-actions">
            <button type="button" className="btn" onClick={onClose} disabled={inspectMut.isPending}>
              Fechar
            </button>
          </div>
        )}
      </div>
    </div>
  );
}

export function DeleteInstanceDialog({
  inst,
  onClose,
  onDeleted,
}: {
  inst: Pick<Instance, "id" | "name">;
  onClose: () => void;
  onDeleted?: (res: DeleteInstanceResult) => void;
}) {
  const qc = useQueryClient();
  const { withOTP } = useDialogs();
  const [typed, setTyped] = useState("");
  const [purgeFiles, setPurgeFiles] = useState(false);
  const [uiErr, setUiErr] = useState<UiError | null>(null);

  const delMut = useMutation({
    mutationFn: () => withOTP((otp) => deleteInstance(inst.id, { purgeFiles, otp })),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ["instances"] });
      void qc.invalidateQueries({ queryKey: ["jobs"] });
      onDeleted?.(res);
      onClose();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 0 && err.message === "cancelado") return;
      setUiErr(classifyError(err));
    },
  });

  const valid = typed === inst.id;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!valid || delMut.isPending) return;
    setUiErr(null);
    delMut.mutate();
  };

  const cancel = () => {
    if (!delMut.isPending) onClose();
  };

  return (
    <div className="menu-backdrop" onMouseDown={(e) => e.target === e.currentTarget && cancel()}>
      <form
        className="dialog"
        role="dialog"
        aria-modal="true"
        aria-label={`Excluir ${inst.id}?`}
        onSubmit={submit}
        onKeyDown={(e) => e.key === "Escape" && cancel()}
      >
        <h2>Excluir {inst.id}?</h2>
        <p>Remove a instância do banco (configs, mods vinculados, backups e histórico). A auditoria é mantida.</p>
        <label className="omega-check">
          <input
            type="checkbox"
            checked={purgeFiles}
            disabled={delMut.isPending}
            onChange={(e) => setPurgeFiles(e.target.checked)}
          />
          <span>Apagar também os arquivos da instância no disco (mpmissions, persistência e logs; não afeta o depósito de mods)</span>
        </label>
        {purgeFiles ? (
          <p className="warn small">
            Atenção: a pasta desta instância será removida permanentemente do disco. O depósito de mods e outras instâncias não serão afetados.
          </p>
        ) : (
          <p className="muted small">Os arquivos da instância permanecem no disco.</p>
        )}
        <label>
          <span>
            Digite <code>{inst.id}</code> para confirmar
          </span>
          <input
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            autoComplete="off"
            autoFocus
            disabled={delMut.isPending}
          />
        </label>
        {uiErr && (
          <p className="dialog-error" role="alert" data-error-kind={uiErr.kind}>
            {uiErr.message}
          </p>
        )}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={cancel} disabled={delMut.isPending}>
            Cancelar
          </button>
          <button type="submit" className="btn danger" disabled={!valid || delMut.isPending}>
            {delMut.isPending ? "Excluindo…" : "Excluir instância"}
          </button>
        </div>
      </form>
    </div>
  );
}
