// Cliente da API do ordd. O access token fica apenas em memoria (nunca em localStorage/sessionStorage);
// o refresh token vive em cookie HttpOnly de sessao (Path=/api/auth, sem persistencia apos fechar
// o navegador e revogado no boot do ordd — CR-004 / spec §3.4).

export class ApiError extends Error {
  status: number;
  exitCode: number;
  body?: Record<string, unknown>;
  constructor(status: number, message: string, exitCode: number, body?: Record<string, unknown>) {
    super(message);
    this.status = status;
    this.exitCode = exitCode;
    this.body = body;
  }
  /** A acao pede o codigo TOTP (cabecalho X-Ord-OTP). */
  get needsOTP(): boolean {
    return this.status === 403 && this.message.includes("TOTP");
  }
}

export interface Session {
  access_token: string;
  expires_at: string;
  user_id: string;
  username: string;
}

export interface Health {
  version: string;
}

export function getHealth(): Promise<Health> {
  return api<Health>("/v1/health");
}

/** Consulta opcional de /v1/health (ex.: tela de Login) sem acionar refresh nem erros de sessao. */
export async function fetchHealthVersionOptional(signal?: AbortSignal): Promise<string | null> {
  try {
    const resp = await fetch("/v1/health", {
      credentials: "same-origin",
      cache: "no-store",
      signal,
    });
    if (!resp.ok) return null;
    const body = (await resp.json()) as Partial<Health> | null;
    return typeof body?.version === "string" ? body.version : null;
  } catch {
    return null;
  }
}

export type RoleName = "none" | "viewer" | "moderator" | "admin" | "owner";

export interface Me {
  kind: "user" | "api_key" | "local";
  id: string;
  name: string;
  has_totp: boolean;
  global_role: RoleName;
  max_role: RoleName;
  instance_roles: Record<string, RoleName>;
}

export interface Live {
  players: number;
  max_players: number;
  /** 0 = sem A2S recente: jogadores desconhecidos. */
  at: number;
  cpu_percent: number;
  private_mb: number;
  /** 0 = sem metricas recentes. */
  metrics_at: number;
}

export interface Mod {
  workshop_id: string;
  name: string;
  type: "mod" | "servermod";
  enabled: boolean;
  active_version: string | null;
  latest_version: string | null;
  sync_status: string;
}

export interface Instance {
  id: string;
  name: string;
  runtime: {
    status: string;
    desired_state: string;
    auto_restart?: boolean;
    restart_paused: boolean;
    crash_count: number;
    config_pending_restart: boolean;
    last_boot_failure: { code?: string; message?: string } | null;
    pid: number | null;
    pid_started_at: number | null;
    last_ready_ms: number | null;
    server_branch: string;
    server_build_id: string | null;
    live: Live | null;
    next_restart_at: number | null;
  };
  network: { port_slot: number; game_port: number; query_port: number; rcon_port: number; rcon_bind_ip: string };
  server_cfg: { hostname: string; has_password?: boolean; max_players: number };
  resources: { cpu_count: number; limit_fps: number };
  mods: Mod[];
}

export interface ModFull extends Mod {
  source: string;
  load_order: number;
  copy_keys: boolean;
  auto_update: boolean;
  pinned_version: string | null;
}

export interface Job {
  id: string;
  queue: string;
  instance_id: string | null;
  type: string;
  status: string;
  progress_pct: number | null;
  workshop_id?: string;
  repair?: boolean;
  error: string | null;
  exit_code?: number;
  requested_by: string;
  created_at: number;
  started_at: number | null;
  finished_at: number | null;
}

export interface JobRef {
  instance_id: string;
  job_id: string;
}

export interface AuditEvent {
  id: number;
  created_at: number;
  actor_type: string;
  actor_id: string;
  actor_ip: string;
  instance_id: string | null;
  action: string;
  result: "success" | "failure" | "denied";
  metadata: Record<string, unknown>;
}

export interface ServiceSubsystem {
  id: string;
  name: string;
  description: string;
  status: "running" | "stopped";
  paused_since: number | null;
  paused_by: string | null;
  requires_mfa_stop: boolean;
}

export interface DoctorSummary {
  ok: number;
  warn: number;
  error: number;
  checked_at: number;
}

export interface LogFileInfo {
  name: string;
  kind: string;
  size: number;
  modified_at: number;
}

export interface ServiceStatus {
  service: {
    name: string;
    installed: boolean;
    state: string;
    start_type: string;
    account: string;
    binary: string;
    mode: "service" | "console";
  };
  process: {
    pid: number;
    started_at: number;
    version: string;
    commit: string;
    private_mb: number;
    memory_budget_mb: number;
  };
  listeners: {
    named_pipe: string;
    http_bind: string;
    tls_enabled: boolean;
    ws_clients: number;
    discord_configured: boolean;
  };
  subsystems: ServiceSubsystem[];
  doctor_summary: DoctorSummary | null;
}

type RefreshOutcome = "ok" | "unauthenticated" | "unavailable";

export interface RefreshOptions {
  /** Aciona onUnauthenticated apenas quando o servidor rejeitar a sessao (401/403), nunca em 5xx/rede. */
  notifyOnAuthFailure?: boolean;
}

let accessToken: string | null = null;
let refreshing: Promise<RefreshOutcome> | null = null;
let authEpoch = 0;

export function setAccessToken(t: string | null) {
  accessToken = t;
}

export function getAccessToken(): string | null {
  return accessToken;
}

async function parseError(resp: Response): Promise<ApiError> {
  let message = resp.statusText;
  let exitCode = 1;
  let parsed: Record<string, unknown> | undefined;
  try {
    const body = (await resp.json()) as Record<string, unknown>;
    parsed = body;
    if (typeof body?.error === "string") message = body.error;
    if (typeof body?.exit_code === "number") exitCode = body.exit_code;
  } catch {
    /* corpo sem JSON */
  }
  return new ApiError(resp.status, message, exitCode, parsed);
}

function refreshWithOutcome(): Promise<RefreshOutcome> {
  if (!refreshing) {
    const epoch = authEpoch;
    let p: Promise<RefreshOutcome> | null = null;
    p = (async (): Promise<RefreshOutcome> => {
      try {
        const resp = await fetch("/api/auth/refresh", {
          method: "POST",
          credentials: "same-origin",
          cache: "no-store",
        });
        if (epoch !== authEpoch) return "unauthenticated";
        if (resp.status === 401 || resp.status === 403) {
          accessToken = null;
          return "unauthenticated";
        }
        if (!resp.ok) {
          return "unavailable";
        }
        const s = (await resp.json()) as Partial<Session> | null;
        if (epoch !== authEpoch) return "unauthenticated";
        if (!s || typeof s.access_token !== "string" || !s.access_token) {
          accessToken = null;
          return "unauthenticated";
        }
        accessToken = s.access_token;
        return "ok";
      } catch {
        return "unavailable";
      } finally {
        if (refreshing === p) refreshing = null;
      }
    })();
    refreshing = p;
  }
  return refreshing;
}

/** Troca o refresh token (cookie de sessao) por um access token novo. Chamadas simultaneas compartilham a troca. */
export async function refresh(opt?: RefreshOptions): Promise<boolean> {
  const outcome = await refreshWithOutcome();
  if (outcome === "ok") return true;
  if (outcome === "unauthenticated" && opt?.notifyOnAuthFailure) {
    accessToken = null;
    onUnauthenticated?.();
  }
  return false;
}

export interface CallOptions {
  method?: string;
  body?: unknown;
  otp?: string;
}

async function sendWithAuth(send: () => Promise<Response>): Promise<Response> {
  let resp = await send();
  if (resp.status === 401) {
    const outcome = await refreshWithOutcome();
    if (outcome === "ok") {
      resp = await send();
    } else if (outcome === "unauthenticated") {
      accessToken = null;
      onUnauthenticated?.();
      return resp;
    } else {
      throw new ApiError(503, "serviço indisponível", 1);
    }
  }
  if (resp.status === 401) {
    accessToken = null;
    onUnauthenticated?.();
  }
  return resp;
}

/** Chama a API com o Bearer atual; num 401 tenta um refresh e repete uma vez. */
export async function api<T>(path: string, opt: CallOptions = {}): Promise<T> {
  const send = () => {
    const headers: Record<string, string> = {};
    if (accessToken) headers.Authorization = `Bearer ${accessToken}`;
    if (opt.body !== undefined) headers["Content-Type"] = "application/json";
    if (opt.otp) headers["X-Ord-OTP"] = opt.otp;
    return fetch(path, {
      method: opt.method ?? "GET",
      headers,
      body: opt.body === undefined ? undefined : JSON.stringify(opt.body),
      credentials: "same-origin",
      cache: "no-store",
    });
  };
  const resp = await sendWithAuth(send);
  if (!resp.ok) {
    throw await parseError(resp);
  }
  if (resp.status === 204) return undefined as T;
  return (await resp.json()) as T;
}

let onUnauthenticated: (() => void) | null = null;

/** Registra o que fazer quando a sessao acabou de vez (volta para o login). */
export function setUnauthenticatedHandler(fn: (() => void) | null) {
  onUnauthenticated = fn;
}

/**
 * Segue um log (GET ...?follow=1, resposta em streaming) e entrega cada pedaco de texto.
 * Termina quando o servidor fecha ou o signal e abortado.
 */
export async function follow(path: string, onChunk: (text: string) => void, signal: AbortSignal): Promise<void> {
  const send = () =>
    fetch(path, {
      headers: accessToken ? { Authorization: `Bearer ${accessToken}` } : {},
      credentials: "same-origin",
      cache: "no-store",
      signal,
    });
  const resp = await sendWithAuth(send);
  if (!resp.ok || !resp.body) throw await parseError(resp);
  const reader = resp.body.pipeThrough(new TextDecoderStream()).getReader();
  for (;;) {
    const { value, done } = await reader.read();
    if (done) return;
    onChunk(value);
  }
}

/** Como api(), mas devolve texto (logs). */
export async function apiText(path: string): Promise<string> {
  const send = () =>
    fetch(path, {
      headers: accessToken ? { Authorization: `Bearer ${accessToken}` } : {},
      credentials: "same-origin",
      cache: "no-store",
    });
  const resp = await sendWithAuth(send);
  if (!resp.ok) throw await parseError(resp);
  return resp.text();
}

/** Baixa um binario autenticado (ex.: imagem do mapa, que um img nao pediria com o token). */
export async function apiBlob(path: string): Promise<Blob> {
  const send = () =>
    fetch(path, {
      headers: accessToken ? { Authorization: `Bearer ${accessToken}` } : {},
      credentials: "same-origin",
      cache: "no-store",
    });
  const resp = await sendWithAuth(send);
  if (!resp.ok) throw await parseError(resp);
  return resp.blob();
}

/** Envia um arquivo como corpo bruto (PUT). */
export async function apiUpload<T>(path: string, file: Blob): Promise<T> {
  const send = () =>
    fetch(path, {
      method: "PUT",
      headers: { ...(accessToken ? { Authorization: `Bearer ${accessToken}` } : {}), "Content-Type": file.type || "application/octet-stream" },
      body: file,
      credentials: "same-origin",
      cache: "no-store",
    });
  const resp = await sendWithAuth(send);
  if (!resp.ok) throw await parseError(resp);
  return (await resp.json()) as T;
}

/** Grava um arquivo de conteudo do rascunho em corpo bruto (application/octet-stream) com controle de revisao via If-Match. */
export async function saveContentFile(slug: string, path: string, content: string, draftRev: number): Promise<{ draft_rev: number }> {
  const url = `/v1/instances/${encodeURIComponent(slug)}/content/file?path=${encodeURIComponent(path)}`;
  const payload = new TextEncoder().encode(content);
  const send = () =>
    fetch(url, {
      method: "PUT",
      headers: {
        ...(accessToken ? { Authorization: `Bearer ${accessToken}` } : {}),
        "Content-Type": "application/octet-stream",
        "If-Match": String(draftRev),
      },
      body: payload,
      credentials: "same-origin",
      cache: "no-store",
    });
  const resp = await sendWithAuth(send);
  if (!resp.ok) throw await parseError(resp);
  return (await resp.json()) as { draft_rev: number };
}

export interface Settings {
  snapshot: {
    instance: Record<string, unknown>;
    server_cfg: Record<string, unknown>;
    secrets: { has_password: boolean; password_ver: number; admin_password_ver: number; rcon_password_ver: number };
  };
  pending_restart: boolean;
  keys: string[];
}

export interface InstanceMission {
  name: string;
  has_init: boolean;
  has_economy_core: boolean;
  has_types: boolean;
  has_storage: boolean;
}

export interface InstanceMissionsResponse {
  current: string;
  pending_mission?: string;
  has_content_draft: boolean;
  missions: InstanceMission[];
}

export interface SetInstanceMissionResponse {
  rev: number;
  changed: boolean;
  previous_mission: string;
  mission: string;
  pending_restart: boolean;
}

export function getInstanceMissions(slug: string): Promise<InstanceMissionsResponse> {
  return api<InstanceMissionsResponse>(`/v1/instances/${encodeURIComponent(slug)}/missions`);
}

export function setInstanceMission(slug: string, mission: string, otp?: string): Promise<SetInstanceMissionResponse> {
  return api<SetInstanceMissionResponse>(`/v1/instances/${encodeURIComponent(slug)}/config/mission`, {
    method: "PUT",
    body: { mission },
    otp,
  });
}

export interface Revision {
  rev: number;
  reason: string | null;
  restored_from_rev: number | null;
  created_by: string;
  created_at: number;
}

export interface Backup {
  id: string;
  kind: string;
  consistency: string;
  label: string | null;
  path: string;
  size_bytes: number;
  sha256: string;
  created_by: string;
  created_at: number;
}

export interface Wipe {
  id: string;
  mode: string;
  storage_rel_path: string;
  path: string;
  size_bytes: number;
  boots_after: number;
  undone_at: number | null;
  undoable: boolean;
  created_by: string;
  created_at: number;
}

export interface Player {
  number: number;
  ip: string;
  port: number;
  ping: number;
  guid: string;
  verified: boolean;
  name: string;
  lobby: boolean;
}

export interface Enrollment {
  secret: string;
  otpauth_url: string;
  qr_png?: string;
}

export interface UserView {
  id: string;
  username: string;
  disabled: boolean;
  has_totp: boolean;
  created_at: number;
  last_login_at: number | null;
  roles: Array<{ instance_id?: string; role: RoleName }>;
}

export interface KeyView {
  id: string;
  name: string;
  prefix: string;
  role: RoleName;
  instance_id: string | null;
  created_by: string;
  created_at: number;
  expires_at: number | null;
  revoked_at: number | null;
  last_used_at: number | null;
}

// ---------- Editor de Conteudo [F3] ----------

export interface TypeRow {
  file: string;
  name: string;
  line: number;
  numbers: Record<string, number | null | undefined>;
  flags: Record<string, string>;
  category: string;
  usage: string[];
  value: string[];
  tag: string[];
}

export interface TypesView {
  draft_rev: number;
  files: Array<{ path: string; in_draft: boolean; count: number; error?: string }>;
  types: TypeRow[];
}

export interface TypeChange {
  file: string;
  name: string;
  delete?: boolean;
  numbers?: Record<string, number | null>;
  flags?: Record<string, string>;
  category?: string;
  usage?: string[];
  value?: string[];
  tag?: string[];
}

export interface ProblemTarget {
  screen: string;
  label: string;
  params?: Record<string, string>;
}

export interface ProblemFix {
  id: string;
  description: string;
  fix_group?: string;
  suggested_value?: string;
}

export interface Problem {
  rule: string;
  path: string;
  line?: number;
  severity: "error" | "warning";
  message: string;
  fingerprint?: string;
  item_key?: string;
  defer_group?: string;
  deferred?: boolean;
  deferred_by?: string;
  deferred_at?: number;
  defer_reason?: string;
  fix?: ProblemFix;
  remove?: ProblemFix;
  target?: ProblemTarget;
}

export interface ValidatorPendingRule {
  fingerprint: string;
  rule: string;
  file_path: string;
  item_key?: string;
  reason?: string;
  marked_by: string;
  marked_at: number;
}

export interface DeferProblemItem {
  fingerprint?: string;
  rule?: string;
  file_path?: string;
  item_key?: string;
  reason?: string;
}

export interface DeferProblemsRequest {
  defer_group?: string;
  fingerprints?: string[];
  items?: DeferProblemItem[];
  reason?: string;
}

export interface DeferProblemsResult {
  defer_group?: string;
  count: number;
  deferred: ValidatorPendingRule[];
}

export interface UndeferProblemsRequest {
  fingerprint?: string;
  defer_group?: string;
  fingerprints?: string[];
}

export interface UndeferProblemsResult {
  defer_group?: string;
  removed_count: number;
  removed_fingerprints: string[];
}

export interface ValidatorUndeferResponse {
  fingerprint: string;
  removed: boolean;
}

export function deferValidatorProblem(
  slug: string,
  body: { fingerprint: string; rule?: string; reason?: string },
): Promise<ValidatorPendingRule> {
  return api<ValidatorPendingRule>(`/v1/instances/${encodeURIComponent(slug)}/content/validate/defer`, {
    method: "POST",
    body,
  });
}

export function deferValidatorProblems(slug: string, body: DeferProblemsRequest): Promise<DeferProblemsResult> {
  return api<DeferProblemsResult>(`/v1/instances/${encodeURIComponent(slug)}/content/validate/defer`, {
    method: "POST",
    body,
  });
}

export function undeferValidatorProblem(slug: string, fingerprint: string): Promise<ValidatorUndeferResponse> {
  return api<ValidatorUndeferResponse>(
    `/v1/instances/${encodeURIComponent(slug)}/content/validate/defer/${encodeURIComponent(fingerprint)}`,
    { method: "DELETE" },
  );
}

export function undeferValidatorProblems(slug: string, body: UndeferProblemsRequest): Promise<UndeferProblemsResult> {
  return api<UndeferProblemsResult>(`/v1/instances/${encodeURIComponent(slug)}/content/validate/undefer`, {
    method: "POST",
    body,
  });
}

export interface DraftStatus {
  draft_rev: number;
  status: "editing" | "pending_publish" | "conflict";
  updated_by: string | null;
  updated_at: number;
  files: Array<{ path: string; base_sha256: string | null; size: number; updated_by: string; updated_at: number }>;
}

export interface ThreeWay {
  path: string;
  base: string;
  disk: string;
  draft: string;
  base_to_disk: string;
  disk_to_draft: string;
  conflict: boolean;
}

export interface PublishResult {
  batch_id?: string;
  files: string[];
  pending: boolean;
  restarted: boolean;
  conflicts?: string[];
  problems?: Problem[];
  deferred_errors?: number;
}

export interface ContentRevision {
  id: string;
  batch_id: string;
  path: string;
  removed: boolean;
  published_by: string;
  published_at: number;
  status: string;
  trigger: string;
}

export type EconomyHealthStatus = "ok" | "dead" | "overloaded" | "dynamic_event" | "attachment_preset" | "crafted" | "inactive";
export type EconomyHealthSource = "map_spawn" | "dynamic_event" | "attachment_preset" | "crafted" | "inactive";
export type EconomyHealthRarity = "muito_raro" | "raro" | "incomum" | "comum" | "abundante" | "sem_spawn";

export interface EconomyHealthItem {
  name: string;
  source_file: string;
  category?: string;
  nominal: number;
  min: number;
  lifetime: number;
  restock: number;
  cost: number;
  crafted: boolean;
  deloot: boolean;
  eligible_groups: number;
  eligible_points: number;
  load_ratio: number;
  deficit: number;
  status: EconomyHealthStatus;
  sources: EconomyHealthSource[];
  rarity_score: number;
  rarity: EconomyHealthRarity;
  usage?: string[];
  value?: string[];
  tag?: string[];
}

export interface EconomyHealthSummary {
  total_types: number;
  active_types: number;
  dead_loot: number;
  overloaded_loot: number;
  dynamic_events: number;
  attachment_preset: number;
  crafted: number;
  inactive: number;
  map_groups_proto: number;
  map_group_instances: number;
  unique_pos_groups: number;
  by_source: Record<string, number>;
  by_rarity: Record<string, number>;
}

export interface EconomyHealthReport {
  instance_id: string;
  has_map_data: boolean;
  warnings: string[];
  summary: EconomyHealthSummary;
  items: EconomyHealthItem[];
}

export function getEconomyHealth(slug: string): Promise<EconomyHealthReport> {
  return api<EconomyHealthReport>(`/v1/instances/${encodeURIComponent(slug)}/content/health`);
}

export type DefinitionKind = "category" | "usage" | "value" | "tag" | "user_usage" | "user_value";

export interface UserDefGroup {
  name: string;
  members: string[];
  line?: number;
}

export interface DefinitionsView {
  draft_rev: number;
  has_limits_file: boolean;
  has_user_file: boolean;
  limits_in_draft: boolean;
  user_in_draft: boolean;
  categories: string[];
  usages: string[];
  values: string[];
  tags: string[];
  user_usages: UserDefGroup[];
  user_values: UserDefGroup[];
  warnings: string[];
}

export interface DefinitionUsage {
  file: string;
  context: string;
  line?: number;
  kind: "type" | "user_group" | "mapgroupproto";
}

export interface DefinitionUsages {
  kind: DefinitionKind;
  name: string;
  total: number;
  by_file: Record<string, number>;
  usages: DefinitionUsage[];
}

export interface DefinitionMutationResult {
  draft_rev: number;
  files: string[];
  updated_usages?: number;
  removed_usages?: number;
}

export interface AddDefinitionRequest {
  kind: DefinitionKind;
  name: string;
  members?: string[];
  draft_rev: number;
}

export interface RenameDefinitionRequest {
  kind: DefinitionKind;
  old_name: string;
  new_name: string;
  update_usages: boolean;
  draft_rev: number;
}

export interface DeleteDefinitionRequest {
  kind: DefinitionKind;
  name: string;
  force?: boolean;
  remove_usages?: boolean;
  draft_rev: number;
}

export function getDefinitions(slug: string): Promise<DefinitionsView> {
  return api<DefinitionsView>(`/v1/instances/${encodeURIComponent(slug)}/content/definitions`);
}

export function findDefinitionUsages(slug: string, kind: DefinitionKind, name: string): Promise<DefinitionUsages> {
  const qs = new URLSearchParams({ kind, name }).toString();
  return api<DefinitionUsages>(`/v1/instances/${encodeURIComponent(slug)}/content/definitions/usages?${qs}`);
}

export function addDefinition(slug: string, req: AddDefinitionRequest): Promise<DefinitionMutationResult> {
  return api<DefinitionMutationResult>(`/v1/instances/${encodeURIComponent(slug)}/content/definitions/add`, { method: "POST", body: req });
}

export function renameDefinition(slug: string, req: RenameDefinitionRequest): Promise<DefinitionMutationResult> {
  return api<DefinitionMutationResult>(`/v1/instances/${encodeURIComponent(slug)}/content/definitions/rename`, { method: "POST", body: req });
}

export function deleteDefinition(slug: string, req: DeleteDefinitionRequest): Promise<DefinitionMutationResult> {
  return api<DefinitionMutationResult>(`/v1/instances/${encodeURIComponent(slug)}/content/definitions/delete`, { method: "POST", body: req });
}

export type CEFileType = "types" | "spawnabletypes" | "globals" | "economy" | "events" | "messages";

export interface RootClassEntry {
  name: string;
  reportMemoryLOD?: string;
  act?: string;
  line?: number;
}

export interface EconomyCoreFileEntry {
  name: string;
  type: string;
  path: string;
  exists: boolean;
  in_draft: boolean;
  item_count?: number;
  line?: number;
}

export interface EconomyCoreFolder {
  folder: string;
  line?: number;
  files: EconomyCoreFileEntry[];
}

export interface EconomyCoreChainSummary {
  total_types: number;
  types_files: Array<{ path: string; type: string; source: string; folder?: string; exists: boolean }>;
  duplicate_count: number;
  override_count: number;
  duplicates: Array<{ name: string; file: string; first_line: number; line: number }>;
  overrides: Array<{ name: string; previous_file: string; previous_line: number; file: string; line: number }>;
}

export interface EconomyCoreModPendingProblem {
  fingerprint: string;
  rule: string;
  file_path: string;
  item_key?: string;
  defer_group?: string;
  deferred: boolean;
  deferred_by?: string;
  deferred_at?: number;
  defer_reason?: string;
}

export interface EconomyCoreModCandidate {
  mod_id: string;
  mod_name: string;
  source_files: string[];
  total_items: number;
  missing_items: number;
  target_folder: string;
  suggested_file: string;
  registered_path?: string;
  deferred?: boolean;
  deferred_count?: number;
  deferred_by?: string;
  deferred_at?: number;
  defer_reason?: string;
  defer_group?: string;
  fingerprints?: string[];
  pending_problems?: EconomyCoreModPendingProblem[];
}

export interface EconomyCoreView {
  draft_rev: number;
  exists: boolean;
  in_draft: boolean;
  rootclasses: RootClassEntry[];
  ce_folders: EconomyCoreFolder[];
  chain: EconomyCoreChainSummary;
  mod_candidates?: EconomyCoreModCandidate[];
  warnings: string[];
}

export interface EconomyCoreCERequest {
  action: "add" | "remove";
  folder: string;
  name: string;
  type?: CEFileType;
  draft_rev: number;
}

export interface RootClassRequest {
  action: "add" | "update" | "delete";
  name: string;
  reportMemoryLOD?: string;
  act?: string;
  draft_rev: number;
}

export interface EconomyCoreMutationResult {
  draft_rev: number;
  files: string[];
}

export interface SplitTypesRequest {
  source_file: string;
  classnames: string[];
  target_folder: string;
  target_file: string;
  mode: "move" | "copy";
  draft_rev: number;
}

export interface SplitTypesResult {
  draft_rev: number;
  files: string[];
  target_path: string;
  mode: "move" | "copy";
  count: number;
}

export interface ImportModTypesRequest {
  mod_id: string;
  target_folder: string;
  target_file: string;
  draft_rev: number;
}

export interface ImportModTypesResult {
  draft_rev: number;
  files: string[];
  target_path: string;
  added_count: number;
  skipped_count: number;
  merged: boolean;
}

export function getEconomyCore(slug: string): Promise<EconomyCoreView> {
  return api<EconomyCoreView>(`/v1/instances/${encodeURIComponent(slug)}/content/economy-core`);
}

export function saveEconomyCoreCE(slug: string, req: EconomyCoreCERequest): Promise<EconomyCoreMutationResult> {
  return api<EconomyCoreMutationResult>(`/v1/instances/${encodeURIComponent(slug)}/content/economy-core/ce`, { method: "POST", body: req });
}

export function saveRootClass(slug: string, req: RootClassRequest): Promise<EconomyCoreMutationResult> {
  return api<EconomyCoreMutationResult>(`/v1/instances/${encodeURIComponent(slug)}/content/economy-core/rootclasses`, { method: "POST", body: req });
}

export function splitTypes(slug: string, req: SplitTypesRequest): Promise<SplitTypesResult> {
  return api<SplitTypesResult>(`/v1/instances/${encodeURIComponent(slug)}/content/economy-core/split`, { method: "POST", body: req });
}

export function importModTypes(slug: string, req: ImportModTypesRequest): Promise<ImportModTypesResult> {
  return api<ImportModTypesResult>(`/v1/instances/${encodeURIComponent(slug)}/content/economy-core/mod-types`, { method: "POST", body: req });
}

export interface MissionConfigEntry {
  path: string;
  display_name: string;
  format: "json" | "xml";
  in_draft: boolean;
  size_bytes: number;
}

export interface BlockedConfigRule {
  path: string;
  editor: string;
  editor_label: string;
  redirect_path: string;
}

export interface MissionConfigsList {
  draft_rev: number;
  files: MissionConfigEntry[];
  blocked: BlockedConfigRule[];
}

export interface MissionConfigFile {
  path: string;
  display_name: string;
  format: "json" | "xml";
  exists: boolean;
  in_draft: boolean;
  draft_rev: number;
  content: string;
}

export interface SaveMissionConfigRequest {
  path: string;
  content: string;
  draft_rev: number;
}

export interface SaveMissionConfigResult {
  path: string;
  format: "json" | "xml";
  draft_rev: number;
}

export function listMissionConfigs(slug: string): Promise<MissionConfigsList> {
  return api<MissionConfigsList>(`/v1/instances/${encodeURIComponent(slug)}/content/configs`);
}

export function readMissionConfig(slug: string, path: string): Promise<MissionConfigFile> {
  const qs = new URLSearchParams({ path }).toString();
  return api<MissionConfigFile>(`/v1/instances/${encodeURIComponent(slug)}/content/configs/file?${qs}`);
}

export function saveMissionConfig(slug: string, req: SaveMissionConfigRequest): Promise<SaveMissionConfigResult> {
  return api<SaveMissionConfigResult>(`/v1/instances/${encodeURIComponent(slug)}/content/configs/file`, { method: "PUT", body: req });
}

export type TerritoryCategory = "infected" | "wolves" | "bears" | "fauna";

export interface TerritoryZone {
  group_index: number;
  zone_index: number;
  name: string;
  smin: number;
  smax: number;
  dmin: number;
  dmax: number;
  x: number;
  z: number;
  r: number;
  line?: number;
}

export interface TerritoryGroup {
  index: number;
  color_raw?: string;
  color_hex: string;
  line?: number;
  zones: TerritoryZone[];
}

export interface EnvTerritoryDef {
  type: string;
  name: string;
  behavior?: string;
  usables: string[];
  category: TerritoryCategory;
}

export interface TerritoryFile {
  path: string;
  name: string;
  category: TerritoryCategory;
  registered: boolean;
  in_draft: boolean;
  color_hex: string;
  zone_count: number;
  groups: TerritoryGroup[];
  warnings?: string[];
}

export interface TerritoriesView {
  draft_rev: number;
  world: string;
  world_size: number;
  world_size_source: string;
  has_map_image: boolean;
  has_env_config: boolean;
  env_config_in_draft: boolean;
  definitions: EnvTerritoryDef[];
  files: TerritoryFile[];
  warnings: string[];
}

export interface SaveTerritoryZoneRequest {
  action: "add" | "update" | "delete";
  file: string;
  group_index: number;
  zone_index: number;
  name: string;
  smin: number;
  smax: number;
  dmin: number;
  dmax: number;
  x: number;
  z: number;
  r: number;
  draft_rev: number;
}

export interface TerritoryMutationResult {
  draft_rev: number;
  files: string[];
  file: string;
  action: "add" | "update" | "delete";
  group_index: number;
  zone_index: number;
}

export function getTerritories(slug: string): Promise<TerritoriesView> {
  return api<TerritoriesView>(`/v1/instances/${encodeURIComponent(slug)}/content/territories`);
}

export function saveTerritoryZone(slug: string, req: SaveTerritoryZoneRequest): Promise<TerritoryMutationResult> {
  return api<TerritoryMutationResult>(`/v1/instances/${encodeURIComponent(slug)}/content/territories/zone`, { method: "POST", body: req });
}

export interface DepotVersion {
  workshop_id: string;
  name: string;
  source: string;
  version: string;
  path: string;
  size_bytes: number;
  used_by: string[] | null;
  collect: boolean;
  remote_updated_at?: number;
  remote_status?: string;
  last_checked_at?: number | null;
  update_available?: boolean;
}

export interface ModCheck {
  workshop_id: string;
  name: string;
  remote_status: string;
  remote_updated: number;
  latest_local?: string;
  download: boolean;
}

export interface ModUpdateResult {
  workshop_id: string;
  name?: string;
  job_id: string;
  deduplicated: boolean;
}

export interface PendingModUpdatesResult {
  enqueued: ModUpdateResult[];
  deduplicated: ModUpdateResult[];
  skipped: Record<string, string>;
}

export function checkAllMods(): Promise<ModCheck[]> {
  return api<ModCheck[]>("/v1/mods/check", { method: "POST" });
}

export function updateMod(workshopId: string): Promise<ModUpdateResult> {
  return api<ModUpdateResult>(`/v1/mods/${encodeURIComponent(workshopId)}/update`, { method: "POST" });
}

export interface ModRepairResult {
  workshop_id: string;
  name?: string;
  job_id: string;
  deduplicated: boolean;
  promoted?: boolean;
}

export function updatePendingMods(): Promise<PendingModUpdatesResult> {
  return api<PendingModUpdatesResult>("/v1/mods/update-pending", { method: "POST" });
}

export function repairMod(workshopId: string): Promise<ModRepairResult> {
  return api<ModRepairResult>(`/v1/mods/${encodeURIComponent(workshopId)}/repair`, { method: "POST" });
}

export interface ModDeleteResult {
  workshop_id: string;
  name?: string;
  source?: string;
  versions_removed: number;
  freed_bytes: number;
}

export function deleteDepotMod(workshopId: string): Promise<ModDeleteResult> {
  return api<ModDeleteResult>(`/v1/mods/${encodeURIComponent(workshopId)}`, { method: "DELETE" });
}

export type ModDeleteBatchItemStatus =
  | "deleted"
  | "requires_confirmation"
  | "instance_running"
  | "job_active"
  | "not_found"
  | "error";

export interface AffectedInstance {
  id: string;
  name: string;
  status: string;
}

export interface ModDeleteBatchItem {
  workshop_id: string;
  name?: string;
  source?: string;
  status: ModDeleteBatchItemStatus;
  versions_removed?: number;
  freed_bytes?: number;
  unlinked_instances?: string[];
  junctions_removed?: number;
  affected_instances?: AffectedInstance[];
  active_instances?: AffectedInstance[];
  job_id?: string;
  error?: string;
}

export interface ModDeleteBatchSummary {
  requested: number;
  deleted: number;
  requires_confirmation: number;
  blocked: number;
  not_found: number;
  errors: number;
  versions_removed: number;
  freed_bytes: number;
  unlinked_links: number;
  junctions_removed: number;
}

export interface ModDeleteBatchResult {
  force_unlink: boolean;
  items: ModDeleteBatchItem[];
  summary: ModDeleteBatchSummary;
}

export interface ModDeleteBatchRequest {
  workshop_ids: string[];
  force_unlink: boolean;
}

export function deleteDepotModsBatch(req: ModDeleteBatchRequest): Promise<ModDeleteBatchResult> {
  return api<ModDeleteBatchResult>("/v1/mods/delete-batch", { method: "POST", body: req });
}

export interface LocalModImportRequest {
  slug: string;
  path: string;
  name?: string;
}

export interface LocalModImported {
  workshop_id: string;
  version: string;
}

export function importLocalMod(req: LocalModImportRequest): Promise<LocalModImported> {
  return api<LocalModImported>("/v1/mods/local", { method: "POST", body: req });
}

export type UpdateCheckScope = "all" | "mods" | "server";

export interface CheckSummary {
  status: "ok" | "error";
  at: number;
  requested_by?: string;
  checked: number;
  enqueued?: number;
  error?: string;
}

export interface UpdatesSchedule {
  mod_check_interval_sec: number;
  server_check_interval_sec: number;
  paused: boolean;
  checking_mods: boolean;
  checking_server: boolean;
  last_mod_check_at: number | null;
  next_mod_check_at: number | null;
  last_server_check_at: number | null;
  next_server_check_at: number | null;
  last_mod_result: CheckSummary | null;
  last_server_result: CheckSummary | null;
  updated_by?: string;
  updated_at: number | null;
}

export interface UpdateSchedulePayload {
  mod_check_interval_sec: number;
  server_check_interval_sec: number;
}

export interface ForceCheckResponse {
  accepted: boolean;
  scope: UpdateCheckScope;
  triggered_mods: boolean;
  triggered_server: boolean;
  requested_by: string;
  schedule: UpdatesSchedule;
}

export interface UpdatePrecheckQueue {
  paused: boolean;
  busy: boolean;
  active_job_type: string;
  queued_count: number;
}

export interface UpdatePrecheckRCon {
  ok: boolean;
  detail: string;
}

export interface UpdatePrecheckDisk {
  free_bytes: number;
  sufficient: boolean;
  warning: string;
}

export interface UpdatePrecheck {
  steamcmd_queue: UpdatePrecheckQueue;
  rcon: UpdatePrecheckRCon;
  disk: UpdatePrecheckDisk;
  ready: boolean;
  warnings: string[];
}

export interface InstanceSyncResult {
  downloads: Record<string, string>;
  apply: string[];
  skipped: Record<string, string>;
  restart: boolean;
  message: string;
  immediate: boolean;
}

export interface SteamCmdStreamMsg {
  type: "hello" | "event" | "dropped" | "error";
  read_only?: boolean;
  seq?: number;
  at?: number;
  kind?: "cmd" | "stdout" | "status" | "error" | "dropped";
  job_id?: string;
  operation?: string;
  text?: string;
  progress?: number;
  count?: number;
  error?: string;
}

export type ServicePolicyKey =
  | "client_update_max_delay_sec"
  | "depot_keep_versions"
  | "log_retention_days"
  | "wipe_retention_days"
  | "steamcmd_retries";

export interface ServicePolicyView {
  key: ServicePolicyKey;
  subsystem: string;
  value: number;
  default_value: number;
  override_value: number | null;
  source: "default" | "override";
  min: number;
  max: number;
  allow_zero?: boolean;
  updated_by?: string;
  updated_at: number | null;
}

export interface ServiceConfigResponse {
  policies: ServicePolicyView[];
}

export interface ServiceConfigUpdatePayload {
  client_update_max_delay_sec?: number;
  depot_keep_versions?: number;
  log_retention_days?: number;
  wipe_retention_days?: number;
  steamcmd_retries?: number;
  reset?: ServicePolicyKey[];
  reset_all?: boolean;
}

export function getServiceConfig(): Promise<ServiceConfigResponse> {
  return api<ServiceConfigResponse>("/v1/service/config");
}

export function updateServiceConfig(req: ServiceConfigUpdatePayload): Promise<ServiceConfigResponse> {
  return api<ServiceConfigResponse>("/v1/service/config", { method: "PUT", body: req });
}

export function getUpdatesSchedule(): Promise<UpdatesSchedule> {
  return api<UpdatesSchedule>("/v1/updates/schedule");
}

export function updateUpdatesSchedule(req: UpdateSchedulePayload): Promise<UpdatesSchedule> {
  return api<UpdatesSchedule>("/v1/updates/schedule", { method: "PUT", body: req });
}

export function triggerUpdatesCheck(scope: UpdateCheckScope = "all"): Promise<ForceCheckResponse> {
  return api<ForceCheckResponse>("/v1/updates/check", { method: "POST", body: { scope } });
}

export function getInstanceUpdatePrecheck(id: string): Promise<UpdatePrecheck> {
  return api<UpdatePrecheck>(`/v1/instances/${encodeURIComponent(id)}/updates/precheck`);
}

export function syncInstanceMods(id: string, immediate = false): Promise<InstanceSyncResult> {
  return api<InstanceSyncResult>(`/v1/instances/${encodeURIComponent(id)}/mods/sync`, {
    method: "POST",
    body: { immediate },
  });
}

export function steamcmdConsoleWsUrl(): string {
  const proto = location.protocol === "https:" ? "wss" : "ws";
  return `${proto}://${location.host}/api/steamcmd/console/ws`;
}

export interface OmegaPortSet {
  game: number;
  query: number;
  rcon: number;
}

export interface OmegaPortConflict {
  port: number;
  role: "game" | "query" | "rcon" | string;
  instance: string;
}

export interface OmegaPart {
  found: boolean;
  dir?: string;
  files: number;
  bytes: number;
  others?: string[];
}

export interface OmegaMod {
  directory: string;
  workshop_id: string;
  kind: "steam" | "local";
  type: "mod" | "servermod";
  enabled: boolean;
  auto_update: boolean;
  dir_found: boolean;
  in_depot: boolean;
  version?: string;
  action: "link" | "download" | "import_local" | "skip";
  note?: string;
}

export interface OmegaPreview {
  source_path: string;
  layout: "server" | "manager_root";
  needs_selection: boolean;
  candidates?: string[];
  suggested_slug: string;
  slug: string;
  slug_ok: boolean;
  slug_error?: string;
  name: string;
  map: string;
  mission_template: string;
  mission_folder: string;
  mission_found: boolean;
  mission_files: number;
  mission_bytes: number;
  ports: {
    detected: OmegaPortSet;
    suggested: OmegaPortSet;
    conflicts: OmegaPortConflict[];
  };
  storage: OmegaPart;
  profiles: OmegaPart;
  max_players: number;
  instance_id: number;
  has_join_password: boolean;
  has_admin_password: boolean;
  extra_keys: number;
  extra_flags: string[];
  auto_restart: boolean;
  mods: OmegaMod[];
  warnings: string[];
}

export interface OmegaPreviewRequest {
  source_path: string;
  slug?: string;
}

export interface OmegaImportRequest {
  source_path: string;
  slug: string;
  name?: string;
  ports?: OmegaPortSet;
  include_storage?: boolean;
  include_profiles?: boolean;
}

export interface OmegaImported {
  id: string;
  job_id: string;
  ports: OmegaPortSet;
  mods_linked: number;
  local_imported: number;
  download_jobs: string[];
  storage_copied: boolean;
  profiles_copied: boolean;
  warnings: string[];
}

export interface LinkChange {
  link: string;
  action: "created" | "retargeted" | "removed" | "kept" | string;
  target: string;
}

export interface PendingLink {
  workshop_id: string;
  version?: string;
  reason: "not_downloaded" | "missing_in_depot" | string;
}

export interface RelinkSummary {
  created: number;
  retargeted: number;
  removed: number;
  kept: number;
  pending: number;
}

export interface RelinkResult {
  changes: LinkChange[];
  pending: PendingLink[];
  summary: RelinkSummary;
}

export function relinkInstance(id: string): Promise<RelinkResult> {
  return api<RelinkResult>(`/v1/instances/${encodeURIComponent(id)}/relink`, { method: "POST" });
}

export interface DeleteInstanceResult {
  id: string;
  root: string;
  purged: boolean;
  cancelled_jobs: number;
}

export interface DeleteInstanceOptions {
  purgeFiles?: boolean;
  otp?: string;
}

export function deleteInstance(id: string, opt: DeleteInstanceOptions = {}): Promise<DeleteInstanceResult> {
  const qs = opt.purgeFiles ? "?purge_files=true" : "";
  return api<DeleteInstanceResult>(`/v1/instances/${encodeURIComponent(id)}${qs}`, {
    method: "DELETE",
    otp: opt.otp,
  });
}

export interface InstanceModInput {
  ref: string;
  type: "mod" | "servermod";
  enabled?: boolean;
  keys?: boolean;
  pinned_version?: string | null;
}

export interface ApplyInstanceModsDownload {
  workshop_id: string;
  job_id: string;
  deduplicated: boolean;
}

export interface ApplyInstanceModsResult {
  added: number;
  removed: number;
  updated: number;
  downloads: ApplyInstanceModsDownload[];
  config_pending_restart: boolean;
}

export function applyInstanceMods(id: string, mods: InstanceModInput[]): Promise<ApplyInstanceModsResult> {
  return api<ApplyInstanceModsResult>(`/v1/instances/${encodeURIComponent(id)}/mods`, {
    method: "PUT",
    body: { mods },
  });
}

export function previewOmegaMigration(req: OmegaPreviewRequest): Promise<OmegaPreview> {
  return api<OmegaPreview>("/v1/instances/migrate/omega/preview", { method: "POST", body: req });
}

export function importOmegaMigration(req: OmegaImportRequest, otp?: string): Promise<OmegaImported> {
  return api<OmegaImported>("/v1/instances/migrate/omega", { method: "POST", body: req, otp });
}

export async function login(username: string, password: string): Promise<Session> {
  const resp = await fetch("/api/auth/login", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username, password }),
    credentials: "same-origin",
    cache: "no-store",
  });
  if (!resp.ok) throw await parseError(resp);
  const s: Session = await resp.json();
  authEpoch += 1;
  refreshing = null;
  accessToken = s.access_token;
  return s;
}

export async function logout(): Promise<void> {
  authEpoch += 1;
  accessToken = null;
  refreshing = null;
  await fetch("/api/auth/logout", {
    method: "POST",
    credentials: "same-origin",
    cache: "no-store",
  }).catch(() => undefined);
}