# REPO_MAP — ToxicLoopZ

* **Data:** 2026-12-09
* **Tag Base:** `v1.0.0-alpha.4` (`f06390f`, pós-auditoria completa C1–C11 e M1–M4)

Mapa atualizado da estrutura de diretórios, binários, pacotes Go, migrações SQL, rotas da API e módulos do frontend do **ToxicLoopZ**.

---

## 1. Raiz do Repositório e Documentação

| Caminho | Descrição |
| :--- | :--- |
| `go.mod` / `go.sum` | Módulo Go `github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz` (Go puro, `modernc.org/sqlite`, `CGO_ENABLED=0`). |
| `sqlc.yaml` | Configuração do gerador `sqlc` (`internal/store/queries` + `migrations` → `internal/store/dbq`). |
| `.golangci.yml` | Configuração dos linters estáticos Go (`gosec`, `staticcheck`, `errcheck`, `govet`, etc.). |
| `.goreleaser.yaml` | Pipeline de empacotamento Windows `amd64` (`npm ci` + `npm run build` em `web/` antes do `go build` de `ordd` e `ord`). |
| `ToxicLoopZ-SPEC.md` | Especificação normativa completa do sistema (arquitetura, segurança, RBAC, supervisão e Central Economy). |
| `REPO_MAP.md` | Este mapa estrutural do repositório (`v1.0.0-alpha.4`). |
| `HANDOFF.md` | Retrato consolidado pós-auditoria (`v1.0.0-alpha.4`), histórico SemVer, endurecimento C1–C11/M1–M4 e próximos passos. |
| `ordd.exe` / `ord.exe` | Binários Windows compilados localmente (não versionados; daemon com `web/dist` embutido e CLI administrativa). |
| `docs/instalacao-windows.md` | Guia rápido de instalação inicial no Windows Server / Windows 10/11. |
| `docs/ADMIN_MANUAL.md` / `.pdf` | **Manual do Administrador** (RBAC/MFA, regras de ouro, PowerShell & Web, PWA mobile, Depósito/SteamCMD, Central Economy, políticas operacionais e troubleshooting). |
| `docs/TECHNICAL_MANUAL.md` / `.pdf` | **Manual Técnico** (ADR-01..09, mapa de pacotes, PWA e ciclo de sessão, gestão avançada de mods, `areaflags.map` e checklist de build/SemVer). |
| `docs/ToxicLoopZ-SPEC-v3.5.pdf` | Versão PDF da especificação normativa gerada no padrão `ord-docs` (**ORD Modding**). |
| `spikes/` | Scripts PowerShell de validação experimental (`spike-rcon-ready.ps1`, `spike-s5-workshop.ps1`). |

---

## 2. Pontos de Entrada (`cmd/`) e Embed Web (`web/embed.go`)

| Caminho | Responsabilidade |
| :--- | :--- |
| `cmd/ord/main.go` | Binário `ord.exe`: ponto de entrada enxuto que delega para `internal/cli/ordcmd` (versão injetada via `-ldflags "-X main.version=..."`). |
| `cmd/ordd/main.go` | Binário `ordd.exe`: raiz Cobra (`run`, `migrate`, `service`, `doctor`, `firewall`, `auth`, `secrets`, `tls`), descrição **ORD Modding** e versão via `-ldflags`. |
| `cmd/ordd/run.go` (`+ run_test.go`) | Inicialização do daemon, reconciliação de instâncias (respeitando `stop_reason` após `PRESHUTDOWN`), revogação de refresh tokens no boot (`invalidateSessionsOnBoot`), derivação de chave JWT efêmera por boot (`newBootJWTSecret`), chave HMAC da auditoria via HKDF, `PRAGMA optimize` no shutdown, `wal_checkpoint(TRUNCATE)` na manutenção diária, registro dos 5 subsistemas internos (`updates`, `steamcmd_worker`, `liveness`, `alerts`, `maintenance`) e helper oculto `restart-self` (janela 120 s). |
| `cmd/ordd/auth.go` (`+ auth_test.go`) | Comandos locais offline `ordd auth` (`init-owner`, `user-add`, `user-list`, `role`, `reset-password`, `reset-totp`, `create-key`). |
| `cmd/ordd/doctor.go` | Subcomando `ordd doctor` (`--fix`, `--json`) com consulta opcional de subsistemas pausados no daemon ativo e verificação da cadeia híbrida SHA-256/`hmac-sha256:`. |
| `cmd/ordd/secrets.go` (`+ secrets_windows_test.go`) | Gestão da chave mestra (`ordd secrets init`, `rotate-master-key`, `export`). |
| `cmd/ordd/serviceprep.go` (`+ serviceprep_windows_test.go`) | Restrição de ACLs em `ORD_DATA_DIR`, chave DPAPI e pastas `configs/` e `battleye/` das instâncias. |
| `cmd/ordd/firewall.go` | Subcomando `ordd firewall sync` (regras UDP por executável, bloqueio externo RCon e regra LAN da API). |
| `cmd/ordd/tls.go` | Subcomando `ordd tls self-signed` (geração de par TLS ECDSA P-256 local). |
| `web/embed.go` | Diretiva `//go:embed all:dist` que incorpora o frontend compilado (`web/dist`, incluindo `manifest.webmanifest`, `sw.js` e `icons/`) no `ordd.exe`. |

---

## 3. Pacotes Internos Go (`internal/`)

### 3.1 API HTTP, Named Pipe e WebSockets (`internal/api/`)

| Arquivo | Responsabilidade |
| :--- | :--- |
| `server.go` (`+ api_test.go`, `server_timeout_test.go`, `instances_delete_test.go`) | Mux principal `/v1/*` (`/v1/health` com versão do build, operações assíncronas `202` + `job_id` em `start`/`stop`/`restart`, exclusão de instância com `purge_files`), `http.Server` com `ReadHeaderTimeout` (10 s) e `ReadTimeout` (30 s), limpeza de deadline em streams/WS e helpers JSON/erro. |
| `pipe_windows.go`, `pipe_other.go` | Listener Named Pipe Windows (`\\.\pipe\ord` com DACL restrita) e fallback multiplataforma. |
| `remote.go` (`+ remote_test.go`) | `RemoteHandler`: endpoints de sessão (`/api/auth/login`, `refresh`, `logout`, `me`, `password`, `totp`), resolução segura de IP via Cloudflare Tunnel (`ORD_TRUSTED_PROXY=cloudflare`), cookie de sessão `ord_refresh` (`HttpOnly`, `SameSite=Strict`, sem `Max-Age`/`Expires`), WebSockets e cabeçalhos de segurança. |
| `authz.go` (`+ authz_test.go`, `policy_test.go`) | Matriz declarativa completa de RBAC (`Viewer`, `Moderator`, `Admin`, `Owner` em escopos `any`, `global`, `instance`) + step-up MFA (`X-Ord-OTP`), garantida por `TestEveryRouteHasPolicy`. |
| `ws_limit.go` (`+ ws_limit_test.go`, `follow_limit_test.go`) | Limites concorrentes de WebSocket por principal e por instância, além de teto concorrente para streams REST `follow=1`. |
| `disk_windows.go`, `disk_other.go` | Consulta de espaço livre em disco (`GetDiskFreeSpaceExW` no Windows) utilizada nas pré-checagens de atualização. |
| `service.go` (`+ service_test.go`) | Controle do daemon e subsistemas (`GET /v1/service/status`, `POST /v1/service/restart`, `POST /v1/service/stop`, `POST /v1/service/subsystems/{name}/start|stop`) e **Políticas Operacionais** (`GET/PUT /v1/service/config`, validação estrita e auditoria `service.config.update`). |
| `updates.go` (`+ updates_precheck_test.go`) | Endpoints da Fila/Agendamento SteamCMD (`GET/PUT /v1/updates/schedule`, `POST /v1/updates/check`) e pré-checagem operacional `GET /v1/instances/{id}/updates/precheck` (fila SteamCMD, saúde RCon sanitizada e espaço livre em disco). |
| `steamcmd_console.go` (`+ steamcmd_console_test.go`) | WebSocket somente leitura `/api/steamcmd/console/ws` (histórico do ring buffer + stream sanitizado do SteamCMD sob `ws_limit`). |
| `console.go` (`+ console_test.go`) | Listagem `GET /v1/instances/{id}/logs/files`, leitura REST `GET /v1/instances/{id}/logs` com máscara linha a linha para papéis `< Moderator`, e WebSocket `/api/instances/{id}/console/ws` (RCon interativo para `Moderator+`, logs ao vivo e redação de IP/GUID para `Viewer`). |
| `events.go` (`+ events_test.go`) | Hub WebSocket `/api/events` (mudanças de status de instâncias e progresso de jobs a cada 1 s sob `ws_limit`). |
| `settings.go` (`+ settings_mission_test.go`) | Configuração da instância (`GET/POST /v1/instances/{id}/config`, `history`, `diff`, `restore`) e seletor exclusivo de missão (`GET /v1/instances/{id}/missions`, `PUT /v1/instances/{id}/config/mission`). |
| `content.go` (`+ content_configs_test.go`, `content_definitions_test.go`, `content_economy_core_test.go`, `content_health_test.go`, `content_territories_test.go`, `content_upload_test.go`, `content_validate_test.go`) | Rotas da Central Economy (`/v1/instances/{id}/content/*`, incluindo `defer_group`, consolidação de 1 XML por mod, `/v1/maps/{map}[/image]` e upload bruto `application/octet-stream` + `If-Match` sob `http.MaxBytesReader` 50 MiB e semáforo de concorrência `429`). |
| `mods.go` (`+ mods_delete_test.go`, `mods_local_test.go`, `mods_update_test.go`) | Rotas de mods/depósito/Steam auth, importação local restrita a `<ORD_DATA_DIR>\imports\`, exclusão individual (`DELETE /v1/mods/{mod}`), exclusão em massa (`POST /v1/mods/delete-batch`) e `POST /v1/instances/{id}/relink`. |
| `omega.go` (`+ omega_test.go`) | Endpoints de inspeção e importação do Omega Manager (`PreviewOmega` / `ImportOmega` com TOTP). |
| `jobs.go` (`+ jobs_scope_test.go`) | Fila de jobs (`GET /v1/jobs`, `GET /v1/jobs/{id}`) com filtro de escopo por instância para papéis restritos. |
| `backups.go`, `users.go`, `view.go`, `spa.go`, `client.go` | Backups/wipes/cleanup, gestão de usuários/API keys, projeções de estado da API, fallback SPA e cliente HTTP/Pipe do `ord.exe`. |

### 3.2 Motor da Central Economy (`internal/content/`)

| Arquivo / Subpacote | Responsabilidade |
| :--- | :--- |
| `areaflags.go` | **Leitor binário `areaflags.map` (Spike S-9):** validação estrita do cabeçalho little-endian (`24 + (W*H*(usage_bits+value_bits))/8`), decodificação sob demanda via `io.ReaderAt`, empacotamento sub-byte LSB-first (`1/2/4` bits) e `Lookup(x, z)` mascarado contra `cfglimitsdefinition.xml`. |
| `catalog.go` (`+ catalog_test.go`) | **Catálogo de classes de mods:** parser XML em streaming (`xml.NewDecoder`) para `*types*.xml`, cache em memória indexado por SHA-256 e `singleflight` por instância. |
| `health.go` (`+ health_test.go`) | **Saúde da Economia:** streaming de `mapgrouppos.xml` (`streamMapGroupPos`) e `mapgroupproto.xml` (`streamMapGroupProto`), união `proto \| areaflags` em `containerEligible`, cobertura por eventos/anexos/presets, cálculo de raridade e orçamento `< 40 MB` (T-46). |
| `validate.go` (`+ validate_test.go`) | **Validador Interativo:** validação cruzada da missão, *deep links* (`ProblemTarget`), remoção seletiva, correção proposta (`ApplyFixes`), marcação como **Pendente** individual e em lote (`defer_group`, bloqueando estritamente `syntax`). |
| `definitions.go` (`+ definitions_test.go`) | Gestão de `cfglimitsdefinition.xml` e `cfglimitsdefinitionuser.xml`, busca global de usos (*Find usages*) e propagação atômica em 2 fases (`applyPatchBatch` + `saveBatch`). |
| `economy_core.go` (`+ economy_core_test.go`) | Leitura/edição de `cfgeconomycore.xml` (`<rootclasses>` e `<ce>`), consolidação de 1 arquivo XML por mod com nome editável, resumo de duplicatas/overrides e **Type Splitter** (`move`/`copy`). |
| `configs.go` (`+ configs_test.go`) | Editor validado de configs secundárias `.json`/`.xml` e classificador determinístico `ClassifyMissionConfig` (`ConfigBlockedError` redirecionando arquivos estruturados). |
| `territories.go` (`+ territories_test.go`) | Parser e editor estruturado de `cfgenvironment.xml` e zonas `env/*_territories.xml`. |
| `maps.go` | Metadados de mapas (`WorldSize` para 40 mapas) e gravação em streaming de imagens de mapa (`CreateTemp` + `Sync` + rename atômico). |
| `ce.go`, `types.go`, `xmlops.go`, `jsonops.go`, `relpath.go` (`+ *_test.go`) | Resolução da cadeia CE, tabela/patch de `types.xml`, operações em árvores XML/JSON (`cfgweather.xml`, `cfggameplay.json`, loadouts, spawns) e blindagem de caminhos (`storage_*` e `profiles` bloqueados, allowlist de extensões e validação UTF-8). |
| `draft.go`, `publish.go`, `replace_windows.go`, `replace_other.go` (`+ *_test.go`) | Rascunho com concorrência otimista (`draft_rev`), diff three-way, publicação atômica (`MoveFileExW`), histórico de lotes e `Revert`. |
| `xmlpatch/`, `jsonpatch/`, `diff/` | Edição cirúrgica preservando comentários/formatação em XML, patch estruturado em JSON e geração de diffs unificados. |

### 3.3 Persistência, Supervisão, Segurança e Demais Subsistemas (`internal/*`)

| Pacote / Arquivo | Responsabilidade |
| :--- | :--- |
| `internal/store/store.go` (`+ store_test.go`) | Abertura SQLite WAL (`synchronous(FULL)`, `Store.Write` 1 conn + `Store.Read` fixo em 4 conns, `cache_size(-1024)`, `journal_size_limit(67108864)`), `InTx`, `Optimize`/`Checkpoint`, migrações Goose e revogação de refresh tokens no boot. |
| `internal/store/lock.go` (`+ lock_test.go`) | Coordenador `InstanceLocks` (`TryLockExclusive` para `SetMission` vs. `TryEnterMutation` para `settings`/`content`). |
| `internal/store/policies.go` (`+ policies_test.go`) | Provedor em memória + persistência transacional em `daemon_settings` das 5 políticas operacionais (`OperationalPolicies`). |
| `internal/store/migrations/` | 10 migrações versionadas: `00001_init.sql`, `00002_auth.sql`, `00003_content_base.sql`, `00004_map_settings.sql`, `00005_instance_auto_restart.sql`, `00006_daemon_settings.sql`, `00007_validator_pending_rules.sql`, `00008_wipes_status.sql`, `00009_pending_mission_folder.sql`, `00010_stop_reason.sql`. |
| `internal/store/queries/` & `dbq/` | Consultas SQL e código tipado gerado pelo `sqlc` (`audit`, `auth`, `backups`, `content`, `daemon_settings`, `instances`, `jobs`, `maps`, `mods`, `runtime`, `settings`). |
| `internal/depot/` | Depósito de mods, *junctions* NTFS sanitizadas `@<NomeDoMod>` (`junction_windows.go`, `IsJunction`), `RelinkPartial` e `RemoveModDir`. |
| `internal/mods/` | Vínculo/ordenação de mods, `ImportLocal` restrito a `<ORD_DATA_DIR>\imports\`, reparo de mods sob `Sup.WithStopped` (`RelinkLocked`) e `gc.go` (Garbage Collector e exclusão individual/em massa). |
| `internal/provision/` | Provisionamento de instâncias, `omega.go` (`PreviewOmega` e `ImportOmega`), `delete.go` (`purgeRoot` seguro com `os.Lstat` + `depot.IsJunction`) e escrita atômica. |
| `internal/settings/` | `settings.go`, `mission.go` (`ListMissions`, `SetMission`, `pending_mission_folder`, `patchServerDZTemplate`), `diff.go` e `atomic_windows.go` (`MoveFileExW`). |
| `internal/supervisor/` (`+ bootdiag/`) | Ciclo de vida das instâncias (`start.go`, `stop.go`, `reconcile.go`, `shutdown.go`, `watch.go`), preservação de `desired_state` via `stop_reason` em `PRESHUTDOWN`, `WithStopped`, reconciliação de PID, liveness RCon/A2S, `auto_restart`, `mem_restart_mb` e diagnóstico heurístico de boot. |
| `internal/steamcmd/` | `runner.go` (`RunLogin` enviando senha e Steam Guard exclusivamente via `stdin`, agrupamento em lote e retentativas dinâmicas), `job_windows.go` / `job_other.go` (Job Object Windows para `steamcmd.exe`) e `stream.go` (ring buffer sanitizado). |
| `internal/updates/` | `updates.go` (checagem periódica Workshop/Server, rollout com `ClientUpdateMaxDelay` e `restart_cron`), `sync.go` e `schedule.go` (persistência de `mod_check_interval_sec` e `server_check_interval_sec` + checagem forçada). |
| `internal/service/` | Integração SCM Windows (`service_windows.go`, `service_windows_test.go`, `dacl_windows_test.go`, `export_test.go`): `install` idempotente reaplicando `binPath`, conta de serviço, `PRESHUTDOWN` e DACL mínima, descrição **ORD Modding** e prazo duro de `20 s` no `Stop`. |
| `internal/servicecontrol/` | Controle de subsistemas pausáveis (`servicecontrol.go`) e `restart-self` (`restart_windows.go`, `restart_windows_test.go`) usando `windows.ComposeCommandLine` e janela de `120 s`. |
| `internal/alerts/` | Envio assíncrono de alertas Discord com retry em `429` e rodapé institucional `ToxicLoopZ · ORD Modding`. |
| `internal/rcon/` (`+ rcontest/`) | Protocolo BattlEye UDP, cliente RCon, parser de jogadores e `Broker` (`500` eventos / `256 KB`) com redação para `Viewer`. |
| `internal/audit/` | Cadeia de auditoria híbrida assinada com `hmac-sha256:` (chave derivada da `master_key` via HKDF), mantendo compatibilidade retroativa com registros históricos SHA-256 e `scrub` de segredos. |
| `internal/auth/` | Argon2id (`password.go`), rate limiting/lockout (`ratelimit.go`), JWT/TOTP/API keys (`service.go`) e RBAC (`rbac.go`). |
| `internal/backup/` | Backups com cálculo de SHA-256 em fluxo via `io.MultiWriter` + `f.Sync()` (`backup.go`), wipes com status persistente (`wipe.go`) e agendador (`scheduled.go`). |
| `internal/proc/` | Spawn/métricas de processos (`proc_windows.go`, `proc_linux.go`, `proc.go`) e filtragem de ambiente `proc.FilteredEnv` (`env_test.go`, `export_windows_test.go`) removendo variáveis `ORD_*` para `DayZServer_x64.exe` e `steamcmd.exe`. |
| `internal/secrets/`, `acl/`, `tlsgen/`, `firewall/`, `config/` | Cofre AES-256-GCM + DPAPI (`master.key.dpapi`), DACLs Windows, TLS autoassinado, regras Windows Firewall e carregamento de configuração (`ORD_TRUSTED_PROXY`, etc.). |
| `internal/workshop/`, `jobs/`, `doctor/` | Workshop API, fila persistente de jobs e diagnóstico `doctor` (`disk_windows.go` / `disk_other.go`). |
| `internal/cli/` & `cli/ordcmd/` | Códigos de saída e subcomandos CLI do `ord.exe` (`ordcmd.go`, `lifecycle.go`, `config.go`, `mods.go`, `modsync.go`, `steam.go`, `backups.go`, `content.go`). |
| `internal/gamecfg/`, `a2s/`, `keys/`, `logtail/`, `netcheck/`, `platform/` | Geração de `serverDZ.cfg`/`BEServer_x64.cfg`/cmdline, query A2S, cópia de `.bikey`, tail/listagem de logs, portas livres e abstrações de plataforma. |
| `internal/testutil/` & `integration/` | Fakes de `DayZServer` e `SteamCMD`, fixtures de missões e testes de integração (`cleanup`, `dayz`, `e2e`, `supervisor`). |

---

## 4. Frontend (`web/`)

| Caminho | Responsabilidade |
| :--- | :--- |
| `web/index.html`, `web/vite.config.ts` | Meta tags PWA (`viewport-fit=cover`, `apple-mobile-web-app-*`, `manifest.webmanifest?v=2` com `crossorigin="use-credentials"`, ícones `?v=2`) e plugin `ord-keep-dist-and-pwa-sw` que gera `dist/sw.js` estritamente estático (`NetworkOnly` para `/api/`, `/v1/`, `/cdn-cgi/`). |
| `web/public/manifest.webmanifest`, `web/public/icons/` | Manifesto PWA (`standalone`, `#0d0b0c`, ícones `?v=2`) e ícones PNG (`icon-192.png`, `icon-512.png`, `icon-maskable-512.png`, `apple-touch-icon-180.png`, `favicon-32.png`). |
| `web/src/assets/logo-ordmodding.png`, `logo-ordmodding-256.png` | Emblema circular **OrdModding Dev Lab** (`512×512` para UI e `256×256` para relatórios `ord-docs`). |
| `web/src/main.tsx`, `App.tsx`, `styles.css`, `version.ts` | Bootstrap React 19, rotas `/login`, `/ops/*`, `/content/:slug/*`, layout responsivo mobile (`< 768px`, `100dvh`, `safe-area-inset-*`, alvos `>= 44px`), resolução de versão (`/v1/health`) e assinatura `Powered by Gemi & Gravi`. |
| `web/src/api.ts`, `auth.tsx`, `pwa.ts`, `roles.ts`, `actions.ts` (+ `.test.*`) | Cliente HTTP em memória (`accessToken`), cookie `ord_refresh`, upload bruto em streaming (`application/octet-stream` + `If-Match`), chamada `updates/precheck`, tratamento de `202` + `job_id` e `429`, expiração de sessão ao fechar PWA standalone (`isStandalonePWA()` + flag `ord_pwa_session`), registro do SW (`autoUpdate`) e helpers RBAC. |
| `web/src/hooks/useClockSecond.ts`, `useMapImageUrl.ts` (`+ .test.tsx`) | Store único de 1 s anti-flicker (T-44/T-45) e gerenciamento seguro de `Blob`/`ObjectURL` para mapas Leaflet. |
| `web/src/components/` | `Layout.tsx` (sidebar + `MobileTopbar` + drawer auto-close), `AreaSwitcher.tsx`, `InstancePicker.tsx`, `Dialogs.tsx` (`withOTP` com TOTP numérico `inputMode="numeric"` / `one-time-code` / `pattern="[0-9]*"`), `BrandLogo.tsx`, `ServerConsole.tsx`, `SteamCmdConsole.tsx`, `ClockLeaves.tsx`, `DiffView.tsx`, `Enrollment.tsx`, `FileHead.tsx`, `ChanceBlock.tsx`, `Icon.tsx`. |
| `web/src/pages/` (Operação) | `Overview`, `Instances`, `InstanceDetail` (incluindo modal `UpdatePrecheckDialog` antes de confirmar atualizações), `Services`, `Queue`, `Depot`, `Backups`, `Rcon`, `Audit`, `Settings`, `Account`, `Login`. |
| `web/src/pages/` (Conteúdo) | `ContentLoot`, `ContentHealth`, `ContentValidate`, `ContentDefinitions`, `ContentEconomyCore`, `ContentConfigs`, `ContentEvents`, `ContentAttachments`, `ContentPresets`, `ContentGlobals`, `ContentWeather`, `ContentGameplay`, `ContentLoadout`, `ContentMap` (upload bruto em streaming de imagem do mapa com testes dedicados), `ContentTerritories`, `ContentPublish`. |
| `web/src/*.ts` | Utilitários puros (`xml.ts`, `json.ts`, `spawns.ts`, `chance.ts`, `loadout.ts`, `live.ts`, `rconCmd.ts`, `nav.ts`, `contentSlug.ts`, `format.ts`) e suítes Vitest (`31` arquivos / `161` testes). |
