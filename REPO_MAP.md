# REPO_MAP — ToxicLoopZ

Mapa atualizado da estrutura de diretórios, binários, pacotes Go, migrações SQL, rotas da API e módulos do frontend do **ToxicLoopZ** (`main` pré-`v1.0.0-beta`, após `v1.0.0-alpha.3`, identidade visual **OrdModding Dev Lab / ORD Modding** e cache-busting `?v=2`).

---

## 1. Raiz do Repositório e Documentação

| Caminho | Descrição |
| :--- | :--- |
| `go.mod` / `go.sum` | Módulo Go `github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz` (Go puro, `modernc.org/sqlite`, `CGO_ENABLED=0`). |
| `sqlc.yaml` | Configuração do gerador `sqlc` (`internal/store/queries` + `migrations` → `internal/store/dbq`). |
| `.golangci.yml` | Configuração dos linters estáticos Go (`gosec`, `staticcheck`, `errcheck`, `govet`, etc.). |
| `.goreleaser.yaml` | Pipeline de empacotamento Windows `amd64` (`npm ci` + `npm run build` em `web/` antes do `go build` de `ordd` e `ord`). |
| `ToxicLoopZ-SPEC.md` | Especificação normativa completa do sistema (arquitetura, segurança, RBAC, supervisão e Central Economy). |
| `REPO_MAP.md` | Este mapa estrutural do repositório. |
| `HANDOFF.md` | Retrato consolidado pré-`v1.0.0-beta`, histórico SemVer, status validado em campo e próximos passos. |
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
| `cmd/ordd/run.go` (`+ run_test.go`) | Inicialização do daemon, reconciliação de instâncias, revogação de refresh tokens no boot (`invalidateSessionsOnBoot`), derivação de chave JWT efêmera por boot (`newBootJWTSecret`), registro dos 5 subsistemas internos (`updates`, `steamcmd_worker`, `liveness`, `alerts`, `maintenance`) e helper oculto `restart-self`. |
| `cmd/ordd/auth.go` (`+ auth_test.go`) | Comandos locais offline `ordd auth` (`init-owner`, `user-add`, `user-list`, `role`, `reset-password`, `reset-totp`, `create-key`). |
| `cmd/ordd/doctor.go` | Subcomando `ordd doctor` (`--fix`, `--json`) com consulta opcional de subsistemas pausados no daemon ativo. |
| `cmd/ordd/secrets.go` (`+ _test.go`) | Gestão da chave mestra (`ordd secrets init`, `rotate-master-key`, `export`). |
| `cmd/ordd/serviceprep.go` (`+ _test.go`) | Restrição de ACLs em `ORD_DATA_DIR`, chave DPAPI e pastas `configs/` e `battleye/` das instâncias. |
| `cmd/ordd/firewall.go` | Subcomando `ordd firewall sync` (regras UDP por executável, bloqueio externo RCon e regra LAN da API). |
| `cmd/ordd/tls.go` | Subcomando `ordd tls self-signed` (geração de par TLS ECDSA P-256 local). |
| `web/embed.go` | Diretiva `//go:embed all:dist` que incorpora o frontend compilado (`web/dist`, incluindo `manifest.webmanifest`, `sw.js` e `icons/`) no `ordd.exe`. |

---

## 3. Pacotes Internos Go (`internal/`)

### 3.1 API HTTP, Named Pipe e WebSockets (`internal/api/`)

| Arquivo | Responsabilidade |
| :--- | :--- |
| `server.go`, `pipe_windows.go`, `pipe_other.go` | Mux principal `/v1/*` (incluindo `/v1/health` com versão do build), listener Named Pipe Windows (`\\.\pipe\ord` com DACL restrita) e helpers JSON/erro. |
| `remote.go` (`+ remote_test.go`) | `RemoteHandler`: endpoints de sessão (`/api/auth/login`, `refresh`, `logout`, `me`, `password`, `totp`), cookie de sessão `ord_refresh` (`HttpOnly`, `SameSite=Strict`, sem `Max-Age`/`Expires`), WebSockets e cabeçalhos de segurança. |
| `authz.go` (`+ authz_test.go`, `policy_test.go`) | Matriz declarativa completa de RBAC (`Viewer`, `Moderator`, `Admin`, `Owner` em escopos `any`, `global`, `instance`) + step-up MFA (`X-Ord-OTP`), garantida por `TestEveryRouteHasPolicy`. |
| `service.go` (`+ service_test.go`) | Controle do daemon e subsistemas (`GET /v1/service/status`, `POST /v1/service/restart`, `POST /v1/service/stop`, `POST /v1/service/subsystems/{name}/start|stop`) e **Políticas Operacionais** (`GET/PUT /v1/service/config`, validação estrita e auditoria `service.config.update`). |
| `updates.go` | Endpoints da Fila/Agendamento SteamCMD (`GET/PUT /v1/updates/schedule`, `POST /v1/updates/check`). |
| `steamcmd_console.go` (`+ _test.go`) | WebSocket somente leitura `/api/steamcmd/console/ws` (histórico do ring buffer + stream sanitizado do SteamCMD). |
| `console.go` (`+ console_test.go`) | Listagem `GET /v1/instances/{id}/logs/files` e WebSocket `/api/instances/{id}/console/ws` (RCon interativo para `Moderator+`, logs ao vivo e redação de IP/GUID para `Viewer`). |
| `events.go` (`+ events_test.go`) | Hub WebSocket `/api/events` (mudanças de status de instâncias e progresso de jobs a cada 1 s). |
| `settings.go` (`+ settings_mission_test.go`) | Configuração da instância (`GET/POST /v1/instances/{id}/config`, `history`, `diff`, `restore`) e seletor exclusivo de missão (`GET /v1/instances/{id}/missions`, `PUT /v1/instances/{id}/config/mission`). |
| `content.go` (`+ content_*_test.go`) | Todas as rotas da Central Economy (`/v1/instances/{id}/content/*`, incluindo `defer_group` no Validador, consolidação de 1 XML por mod no Economy Core e `/v1/maps/{map}[/image]`). |
| `mods.go` (`+ _test.go`) | Rotas de mods/depósito/Steam auth, exclusão individual (`DELETE /v1/mods/{mod}`), exclusão em massa (`POST /v1/mods/delete-batch` com desvinculação condicional) e `POST /v1/instances/{id}/relink`. |
| `backups.go`, `jobs.go`, `users.go`, `view.go`, `spa.go`, `client.go` | Backups/wipes/cleanup, fila de jobs, gestão de usuários/API keys, migração Omega Manager, exclusão de instância com `purge_files`, fallback SPA e cliente HTTP/Pipe do `ord.exe`. |

### 3.2 Motor da Central Economy (`internal/content/`)

| Arquivo / Subpacote | Responsabilidade |
| :--- | :--- |
| `areaflags.go` | **Leitor binário `areaflags.map` (Spike S-9):** validação estrita do cabeçalho little-endian (`24 + (W*H*(usage_bits+value_bits))/8`), decodificação sob demanda via `io.ReaderAt`, empacotamento sub-byte LSB-first (`1/2/4` bits) e `Lookup(x, z)` mascarado contra `cfglimitsdefinition.xml`. |
| `health.go` (`+ health_test.go`) | **Saúde da Economia:** streaming de `mapgrouppos.xml` (`streamMapGroupPos`) e `mapgroupproto.xml` (`streamMapGroupProto`), união `proto \| areaflags` em `containerEligible`, cobertura por eventos/anexos/presets, cálculo de raridade e orçamento `< 40 MB` (T-46). |
| `validate.go` (`+ validate_test.go`) | **Validador Interativo:** validação cruzada da missão, *deep links* (`ProblemTarget`), remoção seletiva, correção proposta (`ApplyFixes`), marcação como **Pendente** individual e em lote (`defer_group`, bloqueando estritamente `syntax`). |
| `definitions.go` (`+ _test.go`) | Gestão de `cfglimitsdefinition.xml` e `cfglimitsdefinitionuser.xml`, busca global de usos (*Find usages*) e propagação atômica em 2 fases (`applyPatchBatch` + `saveBatch`). |
| `economy_core.go` (`+ _test.go`) | Leitura/edição de `cfgeconomycore.xml` (`<rootclasses>` e `<ce>`), consolidação de 1 arquivo XML por mod com nome editável, resumo de duplicatas/overrides e **Type Splitter** (`move`/`copy`). |
| `configs.go` (`+ _test.go`) | Editor validado de configs secundárias `.json`/`.xml` e classificador determinístico `ClassifyMissionConfig` (`ConfigBlockedError` redirecionando arquivos estruturados). |
| `territories.go` (`+ _test.go`) | Parser e editor estruturado de `cfgenvironment.xml` e zonas `env/*_territories.xml`. |
| `ce.go`, `types.go`, `xmlops.go`, `jsonops.go`, `maps.go`, `catalog.go`, `relpath.go` | Resolução da cadeia CE, tabela/patch de `types.xml`, operações em árvores XML/JSON (`cfgweather.xml`, `cfggameplay.json`, loadouts, spawns), metadados/imagens de mapas (`maps/`) e catálogo de classes. |
| `draft.go`, `publish.go`, `replace_windows.go` | Rascunho com concorrência otimista (`draft_rev`), diff three-way, publicação atômica (`MoveFileExW`), histórico de lotes e `Revert`. |
| `xmlpatch/`, `jsonpatch/`, `diff/` | Edição cirúrgica preservando comentários/formatação em XML, patch estruturado em JSON e geração de diffs unificados. |

### 3.3 Persistência, Supervisão, Segurança e Demais Subsistemas (`internal/*`)

| Pacote / Arquivo | Responsabilidade |
| :--- | :--- |
| `internal/store/store.go` | Abertura SQLite WAL (`Store.Write` 1 conn + `Store.Read`), `InTx`, migrações Goose e revogação de refresh tokens no boot. |
| `internal/store/lock.go` (`+ _test.go`) | Coordenador `InstanceLocks` (`TryLockExclusive` para `SetMission` vs. `TryEnterMutation` para `settings`/`content`). |
| `internal/store/policies.go` (`+ _test.go`) | Provedor em memória + persistência transacional em `daemon_settings` das 5 políticas operacionais (`OperationalPolicies`). |
| `internal/store/migrations/` | `00001_init.sql`, `00002_auth.sql`, `00003_content_base.sql`, `00004_map_settings.sql`, `00005_instance_auto_restart.sql`, `00006_daemon_settings.sql`, `00007_validator_pending_rules.sql`. |
| `internal/store/queries/` & `dbq/` | Consultas SQL e código tipado gerado pelo `sqlc` (`daemon_settings.sql.go`, `validator_pending_rules.sql.go`, etc.). |
| `internal/depot/` | Depósito de mods, *junctions* NTFS sanitizadas `@<NomeDoMod>` (`junction_windows.go`, `IsJunction`), `RelinkPartial` e `RemoveModDir`. |
| `internal/mods/` | Vínculo/ordenação de mods, `gc.go` (Garbage Collector e exclusão individual/em massa com checagem de vínculos, jobs e junctions). |
| `internal/provision/` | Provisionamento de instâncias, `omega.go` (inspeção `PreviewOmega` e importação `ImportOmega` do Omega Manager) e `purgeRoot` seguro (`os.Lstat` + `depot.IsJunction`). |
| `internal/settings/` | `settings.go`, `mission.go` (`ListMissions`, `SetMission`, `patchServerDZTemplate`), `diff.go` e `atomic_windows.go` (`MoveFileExW`). |
| `internal/supervisor/` (`+ bootdiag/`) | Ciclo de vida das instâncias, reconciliação de PID, liveness RCon/A2S, `auto_restart`, `mem_restart_mb` e diagnóstico heurístico de falha de boot. |
| `internal/steamcmd/` | `runner.go` (execução de `steamcmd.exe` com agrupamento em lote e retentativas dinâmicas) e `stream.go` (ring buffer sanitizado do console SteamCMD). |
| `internal/updates/` | `updates.go` (checagem periódica Workshop/Server, rollout com `ClientUpdateMaxDelay` e `restart_cron`) e `schedule.go` (persistência de `mod_check_interval_sec` e `server_check_interval_sec` + checagem forçada). |
| `internal/service/` & `servicecontrol/` | Integração SCM Windows (`PRESHUTDOWN`, descrição **ORD Modding**, DACL mínima de `restart-self`) e controle de subsistemas pausáveis / restart próprio. |
| `internal/alerts/` | Envio assíncrono de alertas Discord com retry em `429` e rodapé institucional `ToxicLoopZ · ORD Modding`. |
| `internal/rcon/` (`+ rcontest/`) | Protocolo BattlEye UDP, cliente RCon, parser de jogadores e `Broker` (`500` eventos / `256 KB`) com redação para `Viewer`. |
| `internal/auth/`, `secrets/`, `audit/`, `acl/`, `tlsgen/`, `firewall/` | Argon2id/JWT/TOTP/API keys, cofre AES-256-GCM + DPAPI, cadeia SHA-256 `audit_logs`, DACLs Windows, TLS autoassinado e regras Windows Firewall. |
| `internal/workshop/`, `jobs/`, `backup/`, `doctor/` | Workshop API, fila persistente de jobs, backups/wipes/cleanup e `doctor`. |
| `internal/cli/` & `cli/ordcmd/` | Códigos de saída e subcomandos CLI do `ord.exe` (`ordcmd.go`, `lifecycle.go`, `config.go`, `mods.go`, `modsync.go`, `steam.go`, `backups.go`, `content.go`). |
| `internal/gamecfg/`, `a2s/`, `keys/`, `logtail/`, `netcheck/`, `platform/`, `proc/` | Geração de `serverDZ.cfg`/`BEServer_x64.cfg`/cmdline, query A2S, cópia de `.bikey`, tail de logs, portas livres e métricas de processo. |
| `internal/testutil/` & `integration/` | Fakes de `DayZServer` e `SteamCMD`, fixtures de missões e testes de integração. |

---

## 4. Frontend (`web/`)

| Caminho | Responsabilidade |
| :--- | :--- |
| `web/index.html`, `web/vite.config.ts` | Meta tags PWA (`viewport-fit=cover`, `apple-mobile-web-app-*`, `manifest.webmanifest?v=2` com `crossorigin="use-credentials"`, ícones `?v=2`) e plugin `ord-keep-dist-and-pwa-sw` que gera `dist/sw.js` estritamente estático (`NetworkOnly` para `/api/`, `/v1/`, `/cdn-cgi/`). |
| `web/public/manifest.webmanifest`, `web/public/icons/` | Manifesto PWA (`standalone`, `#0d0b0c`, ícones `?v=2`) e ícones PNG (`icon-192.png`, `icon-512.png`, `icon-maskable-512.png`, `apple-touch-icon-180.png`, `favicon-32.png`). |
| `web/src/assets/logo-ordmodding.png`, `logo-ordmodding-256.png` | Emblema circular **OrdModding Dev Lab** (`512×512` para UI e `256×256` para relatórios `ord-docs`). |
| `web/src/main.tsx`, `App.tsx`, `styles.css`, `version.ts` | Bootstrap React 19, rotas `/login`, `/ops/*`, `/content/:slug/*`, layout responsivo mobile (`< 768px`, `100dvh`, `safe-area-inset-*`, alvos `>= 44px`), resolução de versão (`/v1/health`) e assinatura `Powered by Gemi & Gravi`. |
| `web/src/api.ts`, `auth.tsx`, `pwa.ts`, `roles.ts` (+ `.test.*`) | Cliente HTTP em memória (`accessToken`), cookie `ord_refresh`, expiração de sessão ao fechar PWA standalone (`isStandalonePWA()` + flag `ord_pwa_session` em `sessionStorage` + `POST /api/auth/logout`), registro do SW (`autoUpdate`) e helpers RBAC. |
| `web/src/hooks/useClockSecond.ts`, `useMapImageUrl.ts` | Store único de 1 s anti-flicker (T-44/T-45) e gerenciamento seguro de `Blob`/`ObjectURL` para mapas Leaflet. |
| `web/src/components/` | `Layout.tsx` (sidebar + `MobileTopbar` + drawer auto-close), `AreaSwitcher.tsx`, `InstancePicker.tsx`, `Dialogs.tsx` (`withOTP` com TOTP numérico `inputMode="numeric"` / `one-time-code` / `pattern="[0-9]*"`), `BrandLogo.tsx`, `ServerConsole.tsx`, `SteamCmdConsole.tsx`, `ClockLeaves.tsx`, `DiffView.tsx`, `Enrollment.tsx`, `FileHead.tsx`, `ChanceBlock.tsx`, `Icon.tsx`. |
| `web/src/pages/` | Área **Operação** (`Overview`, `Instances`, `InstanceDetail`, `Services`, `Queue`, `Depot`, `Backups`, `Rcon`, `Audit`, `Settings`, `Account`, `Login`) e área **Conteúdo** (`ContentLoot`, `ContentHealth`, `ContentValidate`, `ContentDefinitions`, `ContentEconomyCore`, `ContentConfigs`, `ContentEvents`, `ContentAttachments`, `ContentPresets`, `ContentGlobals`, `ContentWeather`, `ContentGameplay`, `ContentLoadout`, `ContentMap`, `ContentTerritories`, `ContentPublish`). |
| `web/src/*.ts` | Utilitários puros (`xml.ts`, `json.ts`, `spawns.ts`, `chance.ts`, `loadout.ts`, `live.ts`, `rconCmd.ts`, `nav.ts`, `contentSlug.ts`, `format.ts`) e suítes Vitest (`29` arquivos / `149` testes). |
