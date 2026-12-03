# REPO_MAP — ToxicLoopZ

Mapa atualizado da estrutura de diretórios, binários, pacotes Go, migrações SQL, rotas da API e módulos do frontend do **ToxicLoopZ** (`main` após `v0.4.0-cr005` + entregas de `areaflags.map`, ciclo de vida de `ObjectURL` nos mapas e manuais oficiais).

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
| `HANDOFF.md` | Estado atual da `main`, entregas concluídas, diagnóstico `ordd doctor` e próximos passos. |
| `ordd.exe` / `ord.exe` | Binários Windows compilados localmente (daemon com `web/dist` embutido e CLI administrativa). |
| `docs/instalacao-windows.md` | Guia rápido de instalação inicial no Windows Server / Windows 10/11. |
| `docs/ADMIN_MANUAL.md` / `.pdf` | **Manual do Administrador** (RBAC/MFA, regras de ouro, PowerShell & Web, Central Economy, políticas operacionais e troubleshooting). |
| `docs/TECHNICAL_MANUAL.md` / `.pdf` | **Manual Técnico** (ADR-01..09, mapa de pacotes, invariantes internos, leitor binário `areaflags.map` e checklist de build/deploy). |
| `docs/CR-002-Economia-Avancada.pdf` | Documento de especificação da CR-002 (Economia Avançada). |
| `spikes/` | Scripts PowerShell de validação experimental (`spike-rcon-ready.ps1`, `spike-s5-workshop.ps1`). |

---

## 2. Pontos de Entrada (`cmd/`) e Embed Web (`web/embed.go`)

| Caminho | Responsabilidade |
| :--- | :--- |
| `cmd/ord/main.go` | Binário `ord.exe`: ponto de entrada enxuto que delega para `internal/cli/ordcmd`. |
| `cmd/ordd/main.go` | Binário `ordd.exe`: raiz Cobra (`run`, `migrate`, `service`, `doctor`, `firewall`, `auth`, `secrets`, `tls`). |
| `cmd/ordd/run.go` (`+ run_test.go`) | Inicialização do daemon, reconciliação de instâncias, revogação de refresh tokens no boot (`invalidateSessionsOnBoot`), derivação de chave JWT efêmera por boot (`newBootJWTSecret`), registro dos 5 subsistemas internos (`updates`, `steamcmd_worker`, `liveness`, `alerts`, `maintenance`) e helper oculto `restart-self`. |
| `cmd/ordd/auth.go` (`+ auth_test.go`) | Comandos locais offline `ordd auth` (`init-owner`, `user-add`, `user-list`, `role`, `reset-password`, `reset-totp`, `create-key`). |
| `cmd/ordd/doctor.go` | Subcomando `ordd doctor` (`--fix`, `--json`) com consulta opcional de subsistemas pausados no daemon ativo. |
| `cmd/ordd/secrets.go` (`+ _test.go`) | Gestão da chave mestra (`ordd secrets init`, `rotate-master-key`, `export`). |
| `cmd/ordd/serviceprep.go` (`+ _test.go`) | Restrição de ACLs em `ORD_DATA_DIR`, chave DPAPI e pastas `configs/` e `battleye/` das instâncias. |
| `cmd/ordd/firewall.go` | Subcomando `ordd firewall sync` (regras UDP por executável, bloqueio externo RCon e regra LAN da API). |
| `cmd/ordd/tls.go` | Subcomando `ordd tls self-signed` (geração de par TLS ECDSA P-256 local). |
| `web/embed.go` | Diretiva `//go:embed all:dist` que incorpora o frontend compilado no `ordd.exe`. |

---

## 3. Pacotes Internos Go (`internal/`)

### 3.1 API HTTP, Named Pipe e WebSockets (`internal/api/`)

| Arquivo | Responsabilidade |
| :--- | :--- |
| `server.go`, `pipe_windows.go`, `pipe_other.go` | Mux principal `/v1/*`, listener Named Pipe Windows (`\\.\pipe\ord` com DACL restrita) e helpers JSON/erro. |
| `remote.go` (`+ remote_test.go`) | `RemoteHandler`: endpoints de sessão (`/api/auth/login`, `refresh`, `logout`, `me`, `password`, `totp`), cookie de sessão `ord_refresh` (`HttpOnly`, `SameSite=Strict`, sem `Max-Age`/`Expires`), WebSockets e cabeçalhos de segurança. |
| `authz.go` (`+ authz_test.go`, `policy_test.go`) | Matriz declarativa completa de RBAC (`Viewer`, `Moderator`, `Admin`, `Owner` em escopos `any`, `global`, `instance`) + step-up MFA (`X-Ord-OTP`), garantida por `TestEveryRouteHasPolicy`. |
| `service.go` (`+ service_test.go`) | Controle do daemon e subsistemas (`GET /v1/service/status`, `POST /v1/service/restart`, `POST /v1/service/stop`, `POST /v1/service/subsystems/{name}/start|stop`) e **Políticas Operacionais** (`GET/PUT /v1/service/config`, validação estrita e auditoria `service.config.update`). |
| `updates.go` | Endpoints da Fila/Agendamento SteamCMD (`GET/PUT /v1/updates/schedule`, `POST /v1/updates/check`). |
| `steamcmd_console.go` (`+ _test.go`) | WebSocket somente leitura `/api/steamcmd/console/ws` (histórico do ring buffer + stream sanitizado do SteamCMD). |
| `console.go` (`+ console_test.go`) | Listagem `GET /v1/instances/{id}/logs/files` e WebSocket `/api/instances/{id}/console/ws` (RCon interativo para `Moderator+`, logs ao vivo e redação de IP/GUID para `Viewer`). |
| `events.go` (`+ events_test.go`) | Hub WebSocket `/api/events` (mudanças de status de instâncias e progresso de jobs a cada 1 s). |
| `settings.go` (`+ settings_mission_test.go`) | Configuração da instância (`GET/POST /v1/instances/{id}/config`, `history`, `diff`, `restore`) e seletor exclusivo de missão (`GET /v1/instances/{id}/missions`, `PUT /v1/instances/{id}/config/mission`). |
| `content.go` (`+ content_*_test.go`) | Todas as rotas da Central Economy (`/v1/instances/{id}/content/*` e `/v1/maps/{map}[/image]`). |
| `mods.go`, `backups.go`, `jobs.go`, `users.go`, `view.go`, `spa.go`, `client.go` | Rotas de mods/depot/Steam auth, backups/wipes/cleanup, fila de jobs, gestão de usuários/API keys, serialização de views, fallback SPA e cliente HTTP/Pipe usado pelo `ord.exe`. |

### 3.2 Motor da Central Economy (`internal/content/`)

| Arquivo / Subpacote | Responsabilidade |
| :--- | :--- |
| `areaflags.go` | **Leitor binário `areaflags.map` (Spike S-9):** validação estrita do cabeçalho little-endian (`24 + (W*H*(usage_bits+value_bits))/8`), decodificação sob demanda via `io.ReaderAt`, empacotamento sub-byte LSB-first (`1/2/4` bits) e `Lookup(x, z)` mascarado contra `cfglimitsdefinition.xml`. |
| `health.go` (`+ health_test.go`) | **Saúde da Economia:** streaming de `mapgrouppos.xml` (`streamMapGroupPos` em buckets `(name, hasArea, usageMask, valueMask)`) e `mapgroupproto.xml` (`streamMapGroupProto`), união `proto \| areaflags` em `containerEligible`, cobertura por eventos/anexos/presets, cálculo de raridade e orçamento `< 40 MB` (T-46). |
| `validate.go` (`+ validate_test.go`) | **Validador Interativo:** validação cruzada da missão, *deep links* (`ProblemTarget`), ações de remoção (`Remove`) e correção proposta (`Fix`), e aplicação atômica em lote no rascunho (`ApplyFixes` com `fixBatch` por nó). |
| `definitions.go` (`+ _test.go`) | Gestão de `cfglimitsdefinition.xml` e `cfglimitsdefinitionuser.xml`, busca global de usos (*Find usages*) e propagação atômica em 2 fases (`applyPatchBatch` + `saveBatch`). |
| `economy_core.go` (`+ _test.go`) | Leitura/edição de `cfgeconomycore.xml` (`<rootclasses>` e `<ce>`), resumo de duplicatas/overrides e **Type Splitter** (`move`/`copy` com registro automático). |
| `configs.go` (`+ _test.go`) | Editor validado de configs secundárias `.json`/`.xml` e classificador determinístico `ClassifyMissionConfig` (`ConfigBlockedError` redirecionando arquivos estruturados). |
| `territories.go` (`+ _test.go`) | Parser e editor estruturado de `cfgenvironment.xml` e zonas `env/*_territories.xml`. |
| `ce.go`, `types.go`, `xmlops.go`, `jsonops.go`, `maps.go`, `catalog.go`, `relpath.go` | Resolução da cadeia CE, tabela/patch de `types.xml`, operações em árvores XML/JSON (`cfgweather.xml`, `cfggameplay.json`, loadouts, spawns), metadados/imagens de mapas (`maps/`) e catálogo de classes. |
| `draft.go`, `publish.go`, `replace_windows.go` | Rascunho com concorrência otimista (`draft_rev`), diff three-way, publicação atômica (`MoveFileExW`), histórico de lotes e `Revert`. |
| `xmlpatch/`, `jsonpatch/`, `diff/` | Edição cirúrgica preservando comentários/formatação em XML, patch estruturado em JSON e geração de diffs unificados. |

### 3.3 Persistência, Supervisão, Segurança e Demais Subsistemas (`internal/*`)

| Pacote / Arquivo | Responsabilidade |
| :--- | :--- |
| `internal/store/store.go` | Abertura SQLite WAL (`Store.Write` 1 conn + `Store.Read`), `InTx`, migrações e revogação de refresh tokens no boot. |
| `internal/store/lock.go` (`+ _test.go`) | Coordenador `InstanceLocks` (`TryLockExclusive` para `SetMission` vs. `TryEnterMutation` para `settings`/`content`). |
| `internal/store/policies.go` (`+ _test.go`) | Provedor em memória + persistência transacional em `daemon_settings` das 5 políticas operacionais (`OperationalPolicies`). |
| `internal/store/migrations/` | `00001_init.sql` .. `00004_content.sql`, `00005_instance_auto_restart.sql`, `00006_daemon_settings.sql`. |
| `internal/store/queries/` & `dbq/` | Consultas SQL e código tipado gerado pelo `sqlc` (incluindo `daemon_settings.sql.go`). |
| `internal/settings/` | `settings.go`, `mission.go` (`ListMissions`, `SetMission`, `patchServerDZTemplate`), `diff.go` e `atomic_windows.go` (`MoveFileExW`). |
| `internal/supervisor/` (`+ bootdiag/`) | Ciclo de vida das instâncias, reconciliação de PID, liveness RCon/A2S, `auto_restart`, `mem_restart_mb` e diagnóstico heurístico de falha de boot. |
| `internal/steamcmd/` | `runner.go` (execução de `steamcmd.exe` com retentativas dinâmicas) e `stream.go` (ring buffer sanitizado do console SteamCMD). |
| `internal/updates/` | `updates.go` (checagem periódica Workshop/Server, rollout com `ClientUpdateMaxDelay` e `restart_cron`) e `schedule.go` (persistência de `mod_check_interval_sec` e `server_check_interval_sec` + checagem forçada). |
| `internal/service/` & `servicecontrol/` | Integração SCM Windows (`PRESHUTDOWN`, DACL mínima de `restart-self`) e controle de subsistemas pausáveis / restart próprio. |
| `internal/rcon/` (`+ rcontest/`) | Protocolo BattlEye UDP, cliente RCon, parser de jogadores e `Broker` (`500` eventos / `256 KB`) com redação para `Viewer`. |
| `internal/auth/`, `secrets/`, `audit/`, `acl/`, `tlsgen/`, `firewall/` | Argon2id/JWT/TOTP/API keys, cofre AES-256-GCM + DPAPI, cadeia SHA-256 `audit_logs`, DACLs Windows, TLS autoassinado e regras Windows Firewall. |
| `internal/depot/`, `mods/`, `workshop/`, `jobs/`, `backup/`, `doctor/` | Depósito de mods + *junctions* NTFS (`junction_windows.go`), GC e vínculo de mods, Workshop API, fila persistente de jobs, backups/wipes/cleanup e `doctor`. |
| `internal/cli/` & `cli/ordcmd/` | Códigos de saída e subcomandos CLI do `ord.exe` (`ordcmd.go`, `lifecycle.go`, `config.go`, `mods.go`, `modsync.go`, `steam.go`, `backups.go`, `content.go`). |
| `internal/gamecfg/`, `a2s/`, `keys/`, `logtail/`, `netcheck/`, `platform/`, `proc/`, `provision/`, `alerts/` | Geração de `serverDZ.cfg`/`BEServer_x64.cfg`/cmdline, query A2S, cópia de `.bikey`, tail de logs, portas livres, métricas de processo, provisionamento e alertas Discord. |
| `internal/testutil/` & `integration/` | Fakes de `DayZServer` e `SteamCMD`, fixtures de missões e testes de integração. |

---

## 4. Frontend (`web/src/`)

| Caminho | Responsabilidade |
| :--- | :--- |
| `main.tsx`, `App.tsx`, `styles.css` | Bootstrap React 19 (`StrictMode` + `QueryClient`), rotas `/login`, `/ops/*` e `/content/:slug/*` (com `React.lazy` para mapas Leaflet) e tema visual escuro. |
| `api.ts` (`+ api.test.ts`), `auth.tsx` (`+ auth.test.tsx`), `roles.ts` | Cliente HTTP autenticado em memória (`accessToken`), refresh deduplicado via cookie `ord_refresh`, `authEpoch`, semântica ADR-08 (`401`/`403` vs. `503`/rede) e helpers RBAC. |
| `hooks/useClockSecond.ts` | Store externo único de 1 s (`useSyncExternalStore`) isolando folhas de relógio sem re-renderizar `Layout`/menus (T-44/T-45). |
| `hooks/useMapImageUrl.ts` (`+ .test.tsx`) | Hook compartilhado para mapas Leaflet: cacheia apenas o `Blob` no React Query (`["map-image-blob", map]`, `structuralSharing: false`) e gerencia `URL.createObjectURL` / `URL.revokeObjectURL` por montagem. |
| `components/Layout.tsx`, `AreaSwitcher.tsx`, `InstancePicker.tsx`, `Dialogs.tsx`, `BrandLogo.tsx`, `ClockLeaves.tsx`, `DiffView.tsx`, `Enrollment.tsx`, `FileHead.tsx`, `ChanceBlock.tsx`, `Icon.tsx` | Shell lateral, seletor de área (**Operação** / **Conteúdo**), seletor de instância, modais de confirmação e step-up TOTP (`withOTP`), diff unificado e componentes visuais compartilhados. |
| `components/ServerConsole.tsx` (`+ .test.tsx`) | Console ao vivo da instância (RCon interativo com histórico/confirmação em `#lock`/`#shutdown` + tail e download de logs). |
| `components/SteamCmdConsole.tsx` | Console somente leitura em tempo real da fila SteamCMD com filtros e indicador de linhas descartadas (`dropped`). |
| `pages/Overview.tsx`, `Instances.tsx`, `InstanceDetail.tsx` (`+ .test.tsx`), `Services.tsx` (`+ .test.tsx`), `Queue.tsx` (`+ .test.tsx`), `Depot.tsx`, `Backups.tsx`, `Rcon.tsx`, `Audit.tsx`, `Settings.tsx`, `Account.tsx`, `Login.tsx` | Telas da área **Operação** (incluindo cartão isolado de missão, senha de entrada e `auto_restart` em `InstanceDetail`, políticas operacionais dos subsistemas em `Services` e agendamento + console ao vivo em `Queue`). |
| `pages/ContentLoot.tsx`, `ContentHealth.tsx` (`+ .test.tsx`), `ContentValidate.tsx` (`+ .test.tsx`), `ContentDefinitions.tsx` (`+ .test.tsx`), `ContentEconomyCore.tsx` (`+ .test.tsx`), `ContentConfigs.tsx` (`+ .test.tsx`), `ContentEvents.tsx`, `ContentAttachments.tsx`, `ContentPresets.tsx`, `ContentGlobals.tsx`, `ContentWeather.tsx` (`+ .test.tsx`), `ContentGameplay.tsx`, `ContentLoadout.tsx`, `ContentMap.tsx` (`+ .test.tsx`), `ContentTerritories.tsx` (`+ .test.tsx`), `ContentPublish.tsx` | Telas da área **Conteúdo** (Central Economy completa sobre rascunho, mapas Leaflet `CRS.Simple` com `useMapImageUrl` e publicação/reversão). |
| `xml.ts`, `json.ts`, `spawns.ts`, `chance.ts`, `loadout.ts`, `live.ts`, `rconCmd.ts`, `nav.ts`, `contentSlug.ts`, `format.ts` | Utilitários puros e hooks de edição estruturada, conversão de coordenadas DayZ ↔ Leaflet (`toLatLng`), formatação e navegação (+ suítes `.test.ts` e `zz-medicao.test.tsx`). |
