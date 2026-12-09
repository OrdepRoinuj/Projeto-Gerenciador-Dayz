# Manual Técnico — ToxicLoopZ (`v1.0.0-alpha.4`)

Referência arquitetural pós-auditoria (ondas C1–C11 e M1–M4), mapa de pacotes (alinhado ao `REPO_MAP.md`), invariantes internos, identidade **ORD Modding** (`internal/alerts/alerts.go`, `internal/service/service_windows.go`, `cmd/ordd/main.go`) e procedimentos de build/SemVer do **ToxicLoopZ** (`ordd.exe`, `ord.exe` e `ord-web`).

---

## Sumário

1. [Arquitetura e Decisões Estruturais (ADR-01 a ADR-09)](#1-arquitetura-e-decisões-estruturais-adr-01-a-adr-09)
2. [Mapa Completo de Pacotes Backend e Frontend](#2-mapa-completo-de-pacotes-backend-e-frontend)
3. [Subsistemas Críticos e Invariantes Internos](#3-subsistemas-críticos-e-invariantes-internos)
4. [Checklist de Build, Testes e Deploy](#4-checklist-de-build-testes-e-deploy)

---

## 1. Arquitetura e Decisões Estruturais (ADR-01 a ADR-09)

| ADR | Decisão Arquitetural | Implementação e Garantias no Código |
| :--- | :--- | :--- |
| **ADR-01** | **Binário único em Go puro com SPA embutida** | Compilação com `CGO_ENABLED=0` (`modernc.org/sqlite`). `web/embed.go` embarca `web/dist` via `//go:embed all:dist` servido por `internal/api/spa.go`. Dois binários independentes: `ordd.exe` (daemon/serviço Windows + comandos offline administrativos) e `ord.exe` (CLI operacional via Named Pipe `\\.\pipe\ord` ou HTTPS). |
| **ADR-02** | **SQLite em modo WAL com pools separados e `sqlc`** | `internal/store` abre `ord.db` em `journal_mode=WAL`, `foreign_keys=ON` e `busy_timeout(5000)`, separando `Store.Write` (`MaxOpenConns=1`, `synchronous(FULL)`, `journal_size_limit(67108864)`, transações `BEGIN IMMEDIATE` via `Store.InTx`) e `Store.Read` (pool fixo em `4` conexões com `query_only(1)` e `cache_size(-1024)`). Executa `PRAGMA optimize` no shutdown e `PRAGMA wal_checkpoint(TRUNCATE)` na manutenção diária. Queries tipadas em `internal/store/dbq` e 10 migrações SQL versionadas (`00001_init.sql` a `00010_stop_reason.sql`). |
| **ADR-03** | **Isolamento estrito de processos e privilégio mínimo** | `ToxicLoopZDaemon` roda sob a conta virtual `NT SERVICE\ToxicLoopZDaemon` (nunca `LocalSystem`). Processos `DayZServer_x64.exe` são desacoplados do ciclo de vida do daemon: parar, atualizar ou reiniciar `ordd.exe` (via `restart-self` com janela `120 s` e prazo duro `DefaultStopTimeout = 20 s` no `Stop`) não encerra partidas ativas; no boot, o supervisor reconcilia instâncias por `PID` + `pid_started_at` e respeita `stop_reason` (`host_preshutdown` preserva `desired_state`). Processos filhos recebem ambiente filtrado (`proc.FilteredEnv` sem `ORD_*`). O desligamento limpo do SO é tratado via `SERVICE_ACCEPT_PRESHUTDOWN`. |
| **ADR-04** | **Identidade Argon2id, cofre DPAPI/AES-256-GCM e Step-Up TOTP** | Senhas de usuários com hash **Argon2id** (`internal/auth`), rate-limit/lockout em `ratelimit.go` e suporte a `ORD_TRUSTED_PROXY=cloudflare`. Segredos operacionais (`rcon_password`, `admin_password`, `password`, `totp_secret`) são cifrados com **AES-256-GCM** (`secrets.Box`), cuja chave mestra de 32 bytes reside em `config\master.key.dpapi` protegida pela **DPAPI do Windows** e ACL restrita (`internal/secrets`, `internal/acl`). Rotas destrutivas/sensíveis exigem TOTP no cabeçalho `X-Ord-OTP` (`authz.go` → `stepUp`); API keys (`ord_sk_...`, salvas apenas por hash) nunca satisfazem MFA. |
| **ADR-05** | **Zero vazamento de segredos e cadeia de auditoria híbrida HMAC** | Segredos nunca retornam na API, logs, `argv` ou diffs. `internal/audit` grava `audit_logs` append-only assinando novos registros com `hmac-sha256:<hex>` usando subchave de 32 bytes derivada da `master_key` via **HKDF-SHA256** (`DeriveKey`), mantendo verificação retrocompatível para registros históricos SHA-256 e bloqueando downgrade pós-primeiro registro HMAC (`audit.Verify`). Políticas não sensíveis vivem em `daemon_settings` (`ord.db`), nunca reescrevendo `ord.toml`. |
| **ADR-06** | **Broker BattlEye RCon, WebSockets com redação RBAC e limites** | `internal/rcon.Broker` mantém ring buffer limitado por instância (`MaxBrokerEvents = 500`, `MaxBrokerBytes = 256 KB`) com publicação não bloqueante e sinalização de `dropped`. WebSockets (`/api/events`, `/api/instances/{id}/console/ws`, `/api/steamcmd/console/ws`) autenticam pelo primeiro frame JSON `{type:"auth", token}`, aplicam limites por principal e por instância (`ws_limit.go`) e redigem IPs/GUIDs para `Viewer` (assim como logs REST `GET /v1/instances/{id}/logs`). |
| **ADR-07** | **Escrita atômica em disco e rascunhos com concorrência otimista** | Arquivos críticos (`configs\serverDZ.cfg`, imagens de mapa e publicações em `mpmissions/`) são gravados em temporário no mesmo diretório, sincronizados (`f.Sync()`) e promovidos via `MoveFileExW` (`MOVEFILE_REPLACE_EXISTING \| MOVEFILE_WRITE_THROUGH`). Edições da Central Economy operam sobre rascunhos em `ord.db` controlados por `draft_rev` (`If-Match` / `ETag` → `412`), diff three-way e upload bruto em streaming sob `http.MaxBytesReader` + semáforo de concorrência (`429`). |
| **ADR-08** | **Semântica estrita de erros HTTP e proteção de estado na UI** | O cliente frontend (`web/src/api.ts`) diferencia falhas reais de autenticação (`401`/`403` no refresh → limpa token e redireciona ao login; `403` com `TOTP` → abre modal `withOTP` preservando o formulário), conflitos/precondições (`409 Conflict`, `412 Precondition Failed`), excesso de carga/concorrência (`413 Payload Too Large`, `429 Too Many Requests`), operações assíncronas (`202 Accepted` + `job_id`) e falhas transitórias (`5xx`/rede → `"unavailable"` sem derrubar a sessão ativa). |
| **ADR-09** | **Portões de qualidade estritos e orçamento de memória (`< 40 MB`)** | Todo código passa por `gofmt`, `golangci-lint`, `go test -race ./...`, `tsc -b`, `Vitest` e `vite build`. Arquivos grandes de missão (`mapgrouppos.xml` > 10 MB, `areaflags.map` de 75–84 MiB) são processados por streaming (`xml.Decoder.RawToken`) e acesso aleatório (`io.ReaderAt`), mantendo o heap privado de `ordd.exe` dentro do orçamento de `MemoryBudgetMB = 40`. |

---

## 2. Mapa Completo de Pacotes Backend e Frontend

### 2.1 Pacotes Go (`cmd/` e `internal/`)

| Pacote | Caminho | Responsabilidade Principal |
| :--- | :--- | :--- |
| `main` (`ord`) | `cmd/ord` | Ponto de entrada enxuto da CLI administrativa `ord.exe`; delega a árvore de comandos para `internal/cli/ordcmd`. |
| `main` (`ordd`) | `cmd/ordd` | Ponto de entrada do daemon `ordd.exe`: subcomandos `run`, `migrate`, `service` (incluindo `restart-self`), `doctor`, `firewall`, `auth`, `secrets` e `tls`, preparação de ACLs (`serviceprep.go`), rotação efêmera de segredo JWT e invalidação de sessões no boot. |
| `api` | `internal/api` | Servidor HTTP/Named Pipe (`ReadHeaderTimeout` 10 s, `ReadTimeout` 30 s, `clearReadDeadline`), tabela declarativa de políticas RBAC+MFA (`authz.go`, validada por `TestEveryRouteHasPolicy`), limites de streams/WS (`ws_limit.go`), checagem de disco (`disk_windows.go`/`disk_other.go`), handlers `/api/auth/*` e `/v1/*` (incluindo upload bruto `application/octet-stream`, `updates/precheck`, filtro `canSeeJob` em `jobs.go` e redação de logs REST em `settings.go`), WebSockets, controle de serviço/políticas (`service.go`), cliente HTTP/Pipe da CLI (`client.go`) e SPA (`spa.go`). |
| `audit` | `internal/audit` | Log de auditoria append-only com cadeia híbrida assinada via HMAC-SHA256 (`DeriveKey` HKDF-SHA256 a partir de `master_key`, formato `hmac-sha256:<hex>`), retrocompatibilidade para registros históricos SHA-256, `scrub` de metadados sensíveis e verificação com proteção anti-downgrade em `Verify`. |
| `auth` | `internal/auth` | Hashing de senhas com Argon2id, emissão/validação de JWT (`HS256` estrito), famílias rotativas de refresh tokens com detecção de reuso, API keys (`ord_sk_...`), matrícula/validação TOTP e rate-limit/lockout progressivo (`ratelimit.go`). |
| `backup` | `internal/backup` | Criação de backups consistentes (instância parada) ou `best_effort` (`--online`) com SHA-256 em fluxo via `io.MultiWriter` + `f.Sync()` + rename atômico, agendador `backup_cron`, restauração com snapshot `pre_restore`, `wipe` (`full`/`world` com status persistido em `00008_wipes_status.sql`), `wipe-undo` e `cleanup`. |
| `cli` / `ordcmd` | `internal/cli`, `internal/cli/ordcmd` | Códigos de saída padronizados (`ExitUsage`, `ExitConfig`, `ExitAuth`, `ExitConflict`, `ExitPrecondition`, `ExitSteamCMD`, `ExitError`), leitura segura de segredos no terminal e árvore Cobra completa do `ord.exe` (`instance`, `steam`, `mod`, `depot`, `backup`, `rcon`, `content`). |
| `config` | `internal/config` | Carregamento unificado de flags, variáveis `ORD_*` e `ord.toml`, validação de limites e resolução dos diretórios padrão (`DataDir`, `DBPath`, `DepotDir`, `InstancesDir`, `SteamCMDPath`). |
| `content` | `internal/content` | Motor completo da Central Economy [F3]: conjunto virtual rascunho+disco (`fileSet`), resolução da cadeia `cfgeconomycore.xml` (`ce.go`), `types.xml` (`types.go`), validador interativo e autofixes (`validate.go`), Saúde da Economia (`health.go`), leitor binário `areaflags.map` (`areaflags.go`), Definições e *Find usages* (`definitions.go`), Economy Core e *Type Splitter* (`economy_core.go`), Configs secundárias (`configs.go`), Territórios (`territories.go`), Mapas/imagens (`maps.go`), operações XML/JSON (`xmlops.go`, `jsonops.go`) e publicação/histórico/revert (`publish.go`, `draft.go`). |
| `content/xmlpatch` | `internal/content/xmlpatch` | Parser XML com offsets exatos de bytes/linhas e `Editor` cirúrgico (`SetAttr`, `RemoveAttr`, `SetText`, `Remove`, `AppendChild`, `InsertAfter`) que preserva comentários, indentação e formatação fora dos nós alterados, detectando sobreposições (`ErrOverlap`). |
| `content/jsonpatch` | `internal/content/jsonpatch` | Leitura e aplicação de mutações estruturadas por caminho sobre arquivos JSON da missão (`cfggameplay.json`, loadouts/player gear). |
| `content/diff` | `internal/content/diff` | Geração de diffs unificados legíveis para comparação three-way (`base_to_disk` e `disk_to_draft`) e revisões de configuração. |
| `depot` | `internal/depot` | Depósito imutável versionado de mods (`<depot_dir>/<workshop_id>/<version>`), importação de mods locais (`local_<slug>`), Garbage Collector respeitando versões em uso + `DepotKeepVersions`, e manipulação nativa de *junctions* NTFS (`junction_windows.go`, `Relink`, `ReadJunction`, `IsJunction`). |
| `doctor` | `internal/doctor` | Diagnóstico offline/online da instalação (`master_key`, `migrations`, `audit_chain`, `steamcmd`, `data_dir_acl`, `disk`, `subsystems_paused`, binários DayZ/BattlEye, `junctions` com opção `--fix`, `other_manager`, `messages_xml`, portas livres, `ready_timeout`, `config_pending`, `crash_loop` e regras `firewall_generic`). |
| `firewall` | `internal/firewall` | Sincronização idempotente de regras do Windows Firewall (`ordd firewall sync`): libera UDP de jogo/query amarrado ao caminho exato do `DayZServer_x64.exe`, bloqueia a porta RCon externamente e restringe a porta da API HTTP a `localsubnet` quando exposta na LAN. |
| `gamecfg` | `internal/gamecfg` | Renderização determinística e segura contra injeção de `serverDZ.cfg` (`serverdz.go`), `BEServer_x64.cfg` (`battleye.go`) e montagem da linha de comando do `DayZServer_x64.exe` (`cmdline.go`). |
| `settings` | `internal/settings` | Versionamento transacional de configurações da instância, histórico/diff/restore, descoberta segura de missões (`ListMissions`), troca exclusiva de missão (`SetMission` + `patchServerDZTemplate`) e escrita atômica (`atomic_windows.go`). |
| `store` / `dbq` | `internal/store`, `internal/store/dbq` | Gerenciamento do SQLite (`store.go`: `synchronous(FULL)`, pool leitura 4 conns, `cache_size(-1024)`, `journal_size_limit(67108864)`, `PRAGMA optimize`, `CheckpointTruncate`), 10 migrações SQL (`00001_init.sql` a `00010_stop_reason.sql`), código gerado pelo `sqlc` (`dbq/`), coordenador de locks (`InstanceLocks` em `lock.go`) e `OperationalPolicies` (`policies.go`). |
| `supervisor` / `bootdiag` | `internal/supervisor`, `internal/supervisor/bootdiag` | Máquina de estados das instâncias (`stopped`, `starting`, `running`, `stopping`, `updating`, `crashed`, `crash_loop`), reconciliação pós-`PRESHUTDOWN` (`stop_reason`), `WithStopped`/`RelinkLocked`, sondas RCon + A2S, `mem_restart_mb`, avisos progressivos de `#shutdown`, broker de console e `bootdiag`. |
| `updates` | `internal/updates` | Agendador periódico de checagem de atualizações de mods (Workshop API) e DayZ Server, persistência de `mod_check_interval_sec`/`server_check_interval_sec`, coordenação de downloads + janela `ClientUpdateMaxDelay` e execução de `restart_cron`. |
| `jobs` / `steamcmd` / `mods` / `workshop` | `internal/jobs`, `internal/steamcmd`, `internal/mods`, `internal/workshop` | Fila persistente SQLite com prioridades e cancelamento (`jobs`); wrapper SteamCMD com `RunLogin` via `stdin`, Job Object Windows (`job_windows.go`) e stream sanitizado (`steamcmd`); vínculo/ordem/reparo sob `Sup.WithStopped` e `ImportLocal` restrito a `<ORD_DATA_DIR>\imports\` (`mods`); cliente Workshop API (`workshop`). |
| `service` / `servicecontrol` | `internal/service`, `internal/servicecontrol` | Integração Windows SCM (`Install` idempotente, `PRESHUTDOWN`, `DefaultStopTimeout = 20 s`, `RestartSelfTimeout = 120 s`, DACL mínima) e controlador de subsistemas + `restart-self` via `windows.ComposeCommandLine` (`servicecontrol`). |
| `secrets` / `acl` / `tlsgen` | `internal/secrets`, `internal/acl`, `internal/tlsgen` | Cofre AES-256-GCM, proteção DPAPI e rotação transacional de chave mestra (`secrets`); aplicação/inspeção de DACLs Windows (`acl`); geração de certificados TLS autoassinados ECDSA P-256 com SANs locais (`tlsgen`). |
| `a2s` / `keys` / `logtail` / `netcheck` / `platform` / `proc` / `provision` / `alerts` | `internal/...` | Consultas UDP Source A2S (`a2s`), sincronização de `.bikey` (`keys`), leitura/streaming de logs `.rpt`/`.adm`/`.log` atravesando rotações (`logtail`), checagem de portas livres (`netcheck`), constantes de SO (`platform`), inspeção de processos/memória privada (`proc`), provisionamento inicial de instância e clone de missão (`provision`), webhooks Discord e âncora diária da auditoria (`alerts`). |
| `testutil` / `integration` | `internal/testutil/...`, `internal/integration` | Fakes determinísticos de `DayZServer` (`fakedayz`), `SteamCMD` (`fakesteamcmd`), servidor RCon (`rcon/rcontest`), fixtures de missões (`missions`) e suíte de integração ponta a ponta (`integration`). |
| `web` | `web/embed.go` | Empacotamento `embed.FS` do diretório `web/dist` dentro do binário `ordd.exe`. |

---

### 2.2 Estrutura do Frontend (`web/src/`)

| Módulo / Diretório | Arquivos Principais | Responsabilidade |
| :--- | :--- | :--- |
| **Cliente API e Sessão** | `api.ts`, `auth.tsx`, `roles.ts` | Cliente HTTP/fetch com `accessToken` apenas em memória, refresh deduplicado via cookie `ord_refresh`, controle de época `authEpoch`, helpers `api`, `apiText`, `apiBlob`, `apiUpload`, `follow` e matriz RBAC no cliente (`roleFor`, `atLeast`). |
| **Roteamento e Shell** | `main.tsx`, `App.tsx`, `nav.ts`, `contentSlug.ts`, `components/Layout.tsx`, `AreaSwitcher.tsx`, `InstancePicker.tsx`, `Dialogs.tsx` | Configuração do `QueryClient`, rotas protegidas separadas em **Operação** (`/ops/*`) e **Conteúdo** (`/content/:slug/*`), carregamento sob demanda (`React.lazy`) do Leaflet nas rotas de mapa/territórios, assinatura do WebSocket `/api/events` e diálogos modais reutilizáveis de confirmação e TOTP (`withOTP`). |
| **Operação (`/ops/*`)** | `pages/Overview.tsx`, `Instances.tsx`, `InstanceDetail.tsx`, `Services.tsx`, `Queue.tsx`, `Depot.tsx`, `Backups.tsx`, `Rcon.tsx`, `Audit.tsx`, `Settings.tsx`, `Account.tsx`, `Login.tsx` | Painéis operacionais: visão geral e métricas ao vivo, detalhe/configuração/troca exclusiva de missão e console da instância (`ServerConsole.tsx`), controle do daemon/subsistemas/políticas operacionais (`Services.tsx`), fila/agendamento e console SteamCMD ao vivo (`Queue.tsx` + `SteamCmdConsole.tsx`), depósito de mods, backups/wipes, RCon, auditoria, usuários/API keys e conta/TOTP. |
| **Conteúdo (`/content/:slug/*`)** | `pages/ContentLoot.tsx`, `ContentHealth.tsx`, `ContentValidate.tsx`, `ContentDefinitions.tsx`, `ContentEconomyCore.tsx`, `ContentConfigs.tsx`, `ContentEvents.tsx`, `ContentAttachments.tsx`, `ContentPresets.tsx`, `ContentGlobals.tsx`, `ContentWeather.tsx`, `ContentGameplay.tsx`, `ContentLoadout.tsx`, `ContentMap.tsx`, `ContentTerritories.tsx`, `ContentPublish.tsx` | Editores estruturados e diagnósticos da Central Economy sobre o rascunho da instância, incluindo preview XML ao vivo em Clima, *deep links* e ações em lote no Validador, *Find usages* em Definições, *Type Splitter* em Economy Core e revisão/diff three-way/publicação em `ContentPublish.tsx`. |
| **Hooks e Utilitários** | `hooks/useClockSecond.ts`, `hooks/useMapImageUrl.ts`, `xml.ts`, `json.ts`, `spawns.ts`, `chance.ts`, `loadout.ts`, `live.ts`, `rconCmd.ts`, `format.ts` | Store externo único de relógio de 1 s anti-flicker (`useClockSecond`), gestão segura de `Blob` e `ObjectURL` para imagens de mapas em Leaflet `CRS.Simple` (`useMapImageUrl`), e transformadores puros de árvores XML/JSON, spawns, probabilidades e loadouts. |

#### Ciclo de Vida de `ObjectURL` nos Mapas Leaflet (`useMapImageUrl.ts`)
Como `<img src="...">` do `L.imageOverlay` não envia cabeçalho `Authorization: Bearer`, as telas `ContentMap.tsx` (`/content/:slug/map`) e `ContentTerritories.tsx` (`/content/:slug/territories`) baixam a imagem autenticada via `apiBlob("/v1/maps/<map>/image")`:
- O React Query (`queryKey: ["map-image-blob", map]`, `staleTime: Infinity`, `structuralSharing: false`) armazena **exclusivamente a instância viva de `Blob`**, nunca uma string `blob:...`.
- Dentro de `useMapImageUrl`, um `useEffect` vinculado a `[normalizedMap, enabled, blob]` cria `const url = URL.createObjectURL(blob)` para aquela montagem específica, guarda `{ map, blob, url }` no estado local (só expondo `url` quando `entry.map === normalizedMap && entry.blob === blob`) e revoga **apenas** a URL criada por aquele efeito na desmontagem ou troca de `Blob`.
- Ao enviar/trocar a imagem do mapa em `ContentMap.tsx`, `mapImageBlobQueryKey(map)`, `["content", slug, "map"]` e `["content-territories"]` são invalidados, gerando um novo `Blob` → novo `ObjectURL` vivo e revogando o anterior sem `net::ERR_FILE_NOT_FOUND`.
- Em `ContentMap.tsx` e `ContentTerritories.tsx`, `map.fitBounds(bounds)` é executado na inicialização do `L.map` (garantindo `map._loaded === true` antes de adicionar camadas) e o ciclo de vida do `overlay` (`L.imageOverlay` / `L.rectangle`) é isolado das camadas de marcadores/zonas.

---

## 3. Subsistemas Críticos e Invariantes Internos

### 3.1 Sessão Não Persistente (`ord_refresh`), Rotação por Boot e `authEpoch`

1. **Invalidação de sessões no boot (`cmd/ordd/run.go`):**
   - Antes de abrir o Named Pipe ou o socket TCP, `d.invalidateSessionsOnBoot(ctx)` chama `d.st.RevokeActiveRefreshTokens(ctx, time.Now())` e registra `auth.sessions_revoked_on_boot` em `audit_logs` (sem tocar em processos `DayZServer_x64.exe`).
   - Em seguida, `newBootJWTSecret(cfg.JWTSecret)` gera 32 bytes de entropia criptográfica (`crypto/rand`) e deriva uma chave HMAC-SHA256 exclusiva daquela execução para assinar e verificar JWTs. Qualquer JWT emitido antes do reinício do daemon falha imediatamente com `401 Unauthorized`, enquanto `api_keys` (autenticadas por hash no `ord.db`) continuam válidas.
2. **Cookie `ord_refresh` e rotação de família (`internal/api/remote.go`, `internal/auth`):**
   - O refresh token é emitido no cookie `ord_refresh` com `HttpOnly: true`, `SameSite: http.SameSiteStrictMode`, `Path: "/api/auth"`, `Secure: isHTTPS(r)` (verdadeiro em TLS direto ou quando a conexão vem de loopback com `X-Forwarded-Proto: https`) e **sem `Max-Age` nem `Expires`** (cookie estritamente de sessão).
   - Cada `POST /api/auth/refresh` rotaciona o token na família; a reapresentação de um refresh token já consumido revoga toda a família imediatamente.
3. **Controle `authEpoch` no Frontend (`web/src/api.ts`, `web/src/auth.tsx`):**
   - `accessToken` vive apenas em memória de módulo. Chamadas concorrentes que recebem `401` compartilham a mesma `Promise` `refreshing`.
   - Ao realizar `logout` ou trocar credenciais, `authEpoch` é incrementado: qualquer resposta tardia de `/api/auth/refresh` iniciada numa época anterior (`epoch !== authEpoch`) é descartada como `"unauthenticated"`, impedindo ressuscitação acidental de sessão.

---

### 3.2 Coordenador de Locks por Instância (`store.InstanceLocks`) e Escrita Atômica de `serverDZ.cfg`

`store.InstanceLocks` (`internal/store/lock.go`) coordena em memória o acesso concorrente por `instanceID`:

- **`TryLockExclusive(instanceID)`:** adquirido exclusivamente por `settings.SetMission`. Só sucede quando `exclusive == false && mutations == 0`; caso contrário retorna imediatamente `cli.ExitConflict` (`HTTP 409`).
- **`TryEnterMutation(instanceID)`:** adquirido por mutações normais de `settings` e de rascunho/publicação em `content` (`enterMutation`). Incrementa `mutations` quando `exclusive == false`; falha com `409 Conflict` se uma troca de missão estiver em andamento. O destravamento é protegido por `sync.Once`.

**Fluxo transacional e atômico de `settings.SetMission` (`internal/settings/mission.go` + `atomic_windows.go`):**
1. Adquire `TryLockExclusive(instanceID)`.
2. Valida o nome da pasta (`validateMissionName`: proíbe separadores, `..`, volumes e caracteres de controle) e resolve o caminho real em `<root>\server\mpmissions\<name>` (`resolveMissionDir` + `evalRealPath` + `isStrictSubdir`), bloqueando escapes por symlink/junction para fora de `mpmissions/`.
3. Verifica ausência de rascunho CE, `pending_publish` ou lote em aplicação (`checkNoPendingContent` → `409 Conflict`).
4. Aplica patch léxico cirúrgico (`patchServerDZTemplate`) sobre `configs\serverDZ.cfg`, alterando apenas o literal de `template = "<mission>";` dentro de `class Missions { class DayZ { ... } }` e preservando comentários (`//`, `/* */`), demais parâmetros e estilo de EOL (`\r\n` ou `\n`).
5. Dentro de `Store.InTx`: revalida `checkNoPendingContent`, atualiza `instances.mission_folder`, marca `config_pending_restart = 1`, grava a revisão no histórico e executa `writeFileAtomic(cfgPath, newCfg)`:
   - Cria `.serverDZ.cfg.*.tmp` no mesmo diretório, escreve os bytes, executa `f.Sync()` + `f.Close()` e chama `windows.MoveFileEx(from, to, MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH)`.
   - Se a transação SQLite falhar após a troca do arquivo, restaura compensatoriamente o `existingCfg` anterior.

---

### 3.3 Cadeia CE (`cfgeconomycore.xml`), Edição em 2 Fases, Validador Interativo e `ClassifyMissionConfig`

1. **Cadeia `CEChain` (`internal/content/ce.go`):**
   - `fs.resolveCE()` lê `cfgeconomycore.xml` a partir do `fileSet` (rascunho sobreposto ao disco), resolvendo na ordem exata de carregamento do motor DayZ os arquivos base (`db/types.xml`, `db/events.xml`, `db/globals.xml`, `db/messages.xml`, `cfgspawnabletypes.xml`) seguidos de cada bloco `<ce folder="..."><file name="..." type="..."/></ce>`, rastreando duplicatas intra-arquivo e *overrides* entre arquivos (onde a última definição vence para atributos efetivos).
2. **Mutação Multi-Arquivo em 2 Fases (`applyPatchBatch` + `saveBatch`):**
   - Operações que alteram múltiplos XMLs simultaneamente (renomear/remover em `definitions.go`, editar `<ce>` / `<rootclasses>` e *Type Splitter* em `economy_core.go`) constroem instâncias de `*xmlpatch.Editor` por arquivo.
   - **Fase 1 (`applyPatchBatch`):** ordena as chaves e executa `editor.Apply()` integralmente em memória. Se qualquer arquivo falhar ou houver sobreposição de spans (`xmlpatch.ErrOverlap`), aborta sem tocar no banco.
   - **Fase 2 (`saveBatch` em `draft.go`):** entra em `enterMutation(id)`, abre uma única transação `Store.InTx`, valida `expectRev == draft.rev` (concorrência otimista → `409 Conflict` se obsoleto), persiste `base_sha256` do disco na primeira entrada de cada arquivo no rascunho e incrementa `draft_rev` uma única vez para todo o lote.
3. **Validador Interativo com Buffer por Nó (`ApplyFixes` em `validate.go`):**
   - `Validate` retorna problemas enriquecidos com `Target` (*deep link* de tela e query params), `Fix` (correção proposta) e `Remove` (remoção segura do elemento).
   - `ApplyFixes` reexecuta `s.validate(ctx, fs)` para obter o mapa determinístico `fixes[fixID]`. Caso qualquer `fixID` solicitado não exista mais no estado atual, retorna `cli.ExitConflict` (`HTTP 409`).
   - Para permitir combinar múltiplas correções e remoções no mesmo arquivo numa única chamada sem colisão de offsets em `xmlpatch.Editor`, `fixBatch` acumula em buffers separados:
     - `b.removals` e `b.removedSet`: em `flushNodeEdits()`, descarta edições ou remoções redundantes cujos nós ancestrais já estejam em `removedSet` (`hasRemovedAncestor`);
     - `b.textEdits` e `b.textOrder`: consolida múltiplas alterações textuais sobre o mesmo `*xmlpatch.Node` numa única operação `e.SetText`;
     - `b.regs`: consolida registros pendentes em `cfgeconomycore.xml` por pasta (`flushRegs()`), reutilizando `<ce folder="...">` existente ou anexando um novo bloco.
   - Ao final, aplica todos os editores e grava atomicamente no rascunho via `saveBatch`.
4. **Bloqueio de Arquivos Estruturados (`ClassifyMissionConfig` em `configs.go`):**
   - Antes de listar, ler ou salvar no editor bruto de Configs da Missão (`/content/:slug/configs`), `ClassifyMissionConfig(relPath, ceChain)` higieniza o caminho (`CleanRelPath`) e aplica 3 barreiras:
     1. Rejeita caminhos em `profiles/`, `storage_*` e os arquivos especiais `mapgroupproto.xml`, `mapgrouppos.xml`, `areaflags.map` e `init.c`.
     2. Bloqueia com `ConfigBlockedError` (contendo `Editor`, `EditorLabel` e `RedirectPath`) todos os arquivos estáticos estruturados (`db/types.xml`, `db/events.xml`, `db/globals.xml`, `cfgspawnabletypes.xml`, `cfgrandompresets.xml`, `cfggameplay.json`, `cfgweather.xml`, `cfglimitsdefinition.xml`, `cfglimitsdefinitionuser.xml`, `cfgeconomycore.xml`, `cfgeventspawns.xml`, `cfgeventgroups.xml`, `cfgenvironment.xml`), qualquer `env/*_territories.xml` e qualquer arquivo dinamicamente registrado na `CEChain` (`types`, `events`, `globals`, `spawnabletypes`).
     3. Permite apenas extensões `.json` e `.xml` secundárias, validando sintaticamente todo o documento antes de chamar `saveBatch`.

---

### 3.4 Saúde da Economia (`health.go`) e Leitor Binário `areaflags.map` (`areaflags.go`, Spike S-9)

O relatório `Service.EconomyHealth` (`GET /v1/instances/{id}/content/health`) cruza todos os `<type>` efetivos da missão com a geometria real de spawns do mapa sem estourar o orçamento de `< 40 MB` de RAM (T-46).

#### Layout Binário Exato de `areaflags.map` (`newAreaFlagsReader`)
O arquivo `areaflags.map` (tipicamente `75–84 MiB` em mapas 4096×4096) é validado estritamente em **little-endian**:

| Offset (bytes) | Tamanho | Campo | Regra de Validação |
| :--- | :---: | :--- | :--- |
| `0..15` | `16 B` | `layerW`, `layerH`, `worldW`, `worldH` (`4 × uint32`) | Cabeçalho de dimensões: `1 <= layerW, layerH <= 16384` e `worldW, worldH > 0`. |
| `16..19` | `4 B` | `usage_bits` (`uint32`) | Bits por célula da camada `usage` ∈ `{1, 2, 4, 8, 16, 32}`; `(W * H * usage_bits) % 8 == 0`. |
| `20 .. 20+usageBytes-1` | `usageBytes` | Camada `usage` | `usageBytes = (W * H * usage_bits) / 8`. |
| `20+usageBytes .. +3` | `4 B` | `value_bits` (`uint32`) | Bits por célula da camada `value` ∈ `{1, 2, 4, 8, 16, 32}`; `(W * H * value_bits) % 8 == 0`. |
| `24+usageBytes .. fim` | `valueBytes` | Camada `value` | `valueBytes = (W * H * value_bits) / 8`. |

Tamanho total exato exigido do arquivo (`areaFlagsHeaderBytes = 24`):

$$\text{size} = 24 + \frac{W \times H \times (\text{usage\_bits} + \text{value\_bits})}{8}$$

Qualquer divergência de tamanho, truncamento ou `bits` inválido descarta o arquivo com segurança e registra aviso em `rep.Warnings`.

#### Empacotamento Sub-Byte LSB-First e Mapeamento Espacial `(x, z)`
- **Ordem dos bits de definição (`loadOrderedLimits`):** a posição $i \in [0, 31]$ de cada `<usage name="..."/>` e `<value name="..."/>` em `cfglimitsdefinition.xml` define a máscara `1 << i`. Bits acima do número de entradas declaradas são descartados via `usageValidMask` e `valueValidMask`.
- **Mapeamento de coordenadas (`Lookup`):** dada a posição DayZ `(x, z)` de uma instância em `mapgrouppos.xml`:
  - $\text{col} = \text{clamp}(\lfloor x \cdot \text{layerW} / \text{worldW} \rfloor, 0, \text{layerW}-1)$
  - $\text{row} = \text{clamp}(\lfloor z \cdot \text{layerH} / \text{worldH} \rfloor, 0, \text{layerH}-1)$
  - Índice linear: $\text{idx} = \text{row} \cdot \text{layerW} + \text{col}$
- **Decodificação de célula (`readCell`):**
  - Para `8`, `16` ou `32` bits: leitura pontual de `1`, `2` ou `4` bytes little-endian em `layerOffset + idx * (bits/8)`.
  - Para empacotamento sub-byte (`1`, `2` ou `4` bits), confirmado em **LSB-first** no Spike S-9:
    - `bitPos = idx * int64(bits)`
    - `byteOff = layerOffset + (bitPos >> 3)`
    - `shift = uint(bitPos & 7)`
    - `mask = (uint32(1) << bits) - 1`
    - Valor extraído: `(uint32(buf[0]) >> shift) & mask`.

#### União Semântica `proto | areaflags`, Degradação Graciosa e Controle de Heap (`< 40 MB`)
- **Leitura sob demanda (`io.ReaderAt`) + Streaming + Buckets:**
  - `fs.openReaderAt("areaflags.map")` usa `*os.File` diretamente no disco (ou `bytes.Reader` se em rascunho) sem alocar os `75–84 MiB` na memória.
  - `streamMapGroupPos` percorre `mapgrouppos.xml` em streaming (`xml.NewDecoder` + `RawToken` com `bufio.Reader` de `64 KiB`), extrai `(x, z)` sem alocar fatias (`parsePosXZ`), consulta `af.Lookup(x, z)` e agrega contagens diretamente em buckets `posBucketKey{name, hasArea, usageMask, valueMask}`.
  - `streamMapGroupProto` também percorre `mapgroupproto.xml` em streaming, herdando flags do `<group>` para cada `<container>` e calculando a capacidade efetiva `cap = min(points, lootmax)` (quando `lootmax > 0`).
- **Regra de elegibilidade (`containerEligible`):**
  - `<category>` e `<tag>` exigem interseção com as declarações do container em `mapgroupproto.xml`.
  - `<usage>` exige união **`protoMatch || areaMatch`**, onde `protoMatch` é interseção com `c.usages` e `areaMatch` é `b.hasArea && (b.usageMask & itemUsageMask) != 0`.
  - `<value>` (tiers): quando `b.hasArea` é verdadeiro, exige **`protoMatch || areaMatch`** (`(b.valueMask & itemValueMask) != 0`); quando `areaflags.map` não está disponível (degradação graciosa), só restringe por `<value>` se o próprio container/grupo declarar `<value>` em `mapgroupproto.xml`, registrando o aviso correspondente em `rep.Warnings`.

---

### 3.5 Políticas Operacionais Dinâmicas em `daemon_settings` (`store.OperationalPolicies`)

- **Isolamento de chaves (`internal/store/policies.go`):** gerencia exclusivamente a lista fechada de 5 políticas não sensíveis (`client_update_max_delay_sec`, `depot_keep_versions`, `log_retention_days`, `wipe_retention_days`, `steamcmd_retries`), ignorando no `Load` e preservando intactas no `Reset` as chaves de agendamento (`mod_check_interval_sec`, `server_check_interval_sec`) pertencentes a `internal/updates`.
- **Concorrência e atomicidade:** leituras de subsistemas (`ClientUpdateMaxDelay()`, `DepotKeepVersions()`, `LogRetentionDays()`, `WipeRetentionDays()`, `SteamCMDRetries()`, `Snapshot()`, `Entries()`) usam `sync.RWMutex` em memória com custo O(1); atualizações (`Update`) e restaurações (`Reset`) serializam por `writeMu`, gravam em `daemon_settings` dentro de `Store.InTx` (`UpsertDaemonSetting` / `DeleteDaemonSetting`) e atualizam o mapa em memória sem reiniciar `ordd`.
- **API e auditoria (`internal/api/service.go`):**
  - `GET /v1/service/config` (`global(auth.RoleAdmin)`): retorna valores efetivos, padrões (`default_value`), fonte (`default` | `override`), limites (`min`, `max`, `allow_zero`) e metadados `updated_by` / `updated_at`.
  - `PUT /v1/service/config` (`global(auth.RoleOwner)`): usa `decodeStrict` (rejeita campos desconhecidos), impede combinação ambígua de `reset_all` com updates/reset seletivo ou update+reset da mesma chave, e registra auditoria `service.config.update` com o diff completo (`prev`, `next`, `prev_source`, `next_source`, `reset`, `reset_all`).

---

### 3.6 Diagnóstico e Reparo de *Junctions* NTFS (`internal/depot` e `internal/doctor`)

- No Windows, `internal/depot/junction_windows.go` cria e lê *reparse points* NTFS (`IO_REPARSE_TAG_MOUNT_POINT`) que vinculam `<instance_root>\server\@<workshop_id>` ao diretório imutável `<depot_dir>\<workshop_id>\<active_version>`.
- **Por que *junctions*:** funcionam nativamente para diretórios no Windows sem exigir `SeCreateSymbolicLinkPrivilege` em contas de serviço restritas e são transparentes para `DayZServer_x64.exe`, permitindo que múltiplas instâncias compartilhem gigabytes de mods (inclusive em versões fixadas distintas por instância).
- **Verificação e autorrecuperação:**
  - Antes de cada boot de instância, o supervisor chama `depot.Relink` para garantir que todas as `@<workshop_id>` reflitam exatamente os `active_version` habilitados no banco e que as chaves `.bikey` estejam sincronizadas.
  - `doctor.Run` (`checkInstance` em `internal/doctor/doctor.go`) compara `depot.ReadJunction(link)` com `depot.VersionDir(cfg.DepotDir, m.WorkshopID, *m.ActiveVersion)` e confere a existência física do alvo no depósito. Se houver divergência:
    - Com instância **parada** e `opt.Fix == true` (`ordd doctor --fix`), chama `depot.Relink` e reporta nível `fixed`; sem `--fix`, reporta `error` orientando `ord instance relink <slug>`.
    - Com instância **rodando**, reporta `warn` informando que as *junctions* serão recriadas no próximo boot.

---

### 3.7 PWA, Cache Estático e Expiração de Sessão Standalone (`CR-004` + `v1.0.0-alpha.2`/`alpha.3`)

- **Manifesto e Cache-Busting:** `web/index.html` referencia `<link rel="manifest" href="/manifest.webmanifest?v=2" crossorigin="use-credentials" />` (obrigatório para envio de cookies do Cloudflare Access) e ícones PNG versionados (`?v=2`) em `web/public/icons/`.
- **Service Worker estritamente estático (`web/vite.config.ts` → `web/dist/sw.js`):**
  - Faz precache exclusivamente de assets estáticos do SPA (`js`, `css`, `html`, `svg`, `png`, `woff2`) com hash SHA-256 por build e `registerType: "autoUpdate"`.
  - Aplica `NetworkOnly` explícito e `navigateFallbackDenylist` para `/v1/*`, `/api/*` (REST, WebSockets e SSE `/api/events`) e `/cdn-cgi/*`, jamais armazenando respostas de API, cookies ou tokens no Cache Storage.
- **Expiração ao fechar PWA standalone (`web/src/auth.tsx`):**
  - Detecta modo instalado via `isStandalonePWA()` (`window.matchMedia("(display-mode: standalone)").matches` ou `navigator.standalone === true` no iOS Safari).
  - Usa apenas a flag booleana não sensível `ord_pwa_session = "1"` em `sessionStorage` (zero tokens/segredos — ADR-05). Ao reabrir o PWA após fechamento na multitarefa, o `sessionStorage` vem vazio: o `AuthProvider` pula `refresh()`, limpa o estado em memória, dispara `POST /api/auth/logout` silenciosamente e redireciona para `Login.tsx`.

---

### 3.8 Gestão Avançada de Mods, Depósito e `purgeRoot`

- **Agrupamento em lote SteamCMD (`internal/steamcmd/runner.go`):** downloads consecutivos na fila são agrupados em lote respeitando retentativas dinâmicas (`steamcmd_retries`) e stream sanitizado (`/api/steamcmd/console/ws`).
- **Junctions sanitizadas `@<NomeDoMod>` (`internal/depot/`):** substitui espaços por `_`, suporta `RelinkPartial` (`POST /v1/instances/{id}/relink`) e `RemoveModDir`.
- **Exclusão individual e em massa (`internal/mods/gc.go`, `internal/api/mods.go`):** valida vínculos de instância, jobs ativos e junctions antes de remover (`DELETE /v1/mods/{mod}` e `POST /v1/mods/delete-batch`), exigindo `force_unlink=true` para instâncias paradas e retornando `409 Conflict` se houver instância rodando.
- **Proteção `purgeRoot` (`internal/provision/`):** ao excluir instância com `purge_files=true`, inspeciona entradas com `os.Lstat` + `depot.IsJunction` para remover apenas a árvore da instância sem seguir ou apagar diretórios do depósito compartilhado.

---

### 3.9 Blindagem de Segurança e RBAC (Onda M1 + C1–C11)

1. **Auditoria HMAC híbrida (`internal/audit/audit.go`):**
   - `DeriveKey(masterKey)` deriva uma subchave dedicada de 32 bytes via **HKDF-SHA256** (`info = "toxicloopz-audit-chain-hmac-v1"`) a partir da chave mestra DPAPI.
   - Novos registros gravam `hash = "hmac-sha256:" || hex(HMAC-SHA256(key, prev_hash || canonical_json))`.
   - `audit.Verify` valida de forma híbrida: aceita registros históricos legados em SHA-256 puro até encontrar o primeiro registro `hmac-sha256:` e, a partir daí, **rejeita qualquer retorno ao formato legado** (proteção contra ataque de downgrade), mantendo `scrub` de chaves sensíveis em `metadata_json`.
2. **Ambiente filtrado no spawn (`internal/proc`):**
   - `proc.FilteredEnv` remove de forma *case-insensitive* todas as variáveis com prefixo `ORD_*` antes de lançar processos filhos (`DayZServer_x64.exe` e `steamcmd.exe`).
   - No Windows, `createEnvBlock` monta explicitamente o bloco de ambiente UTF-16 ordenado exigido pelo `CreateProcessW`.
3. **Autenticação SteamCMD via `stdin` (`internal/steamcmd/runner.go`):**
   - `LoginArgs(user)` nunca coloca senha ou código Steam Guard em `argv`.
   - `Runner.RunLogin` intercepta os prompts `password:` e `Steam Guard code:` e envia as credenciais exclusivamente via `stdin`, mantendo o envio silencioso fora do `StreamBroker`. No Windows, `steamcmd.exe` é vinculado a um Job Object (`internal/steamcmd/job_windows.go`) para limpeza garantida em cancelamentos.
4. **Escopo estrito de importação local (`internal/mods/mods.go`):**
   - `ImportLocal` valida o diretório de origem contra `<ORD_DATA_DIR>\imports\` usando `isStrictlyWithinPath` + `filepath.EvalSymlinks`, rejeitando caminhos externos ou escapes por symlink/junction com `HTTP 400`.
   - `ImportLocalFromRoot` permanece restrito ao fluxo interno de migração do Omega Manager (`ImportOmega`), protegido por `Owner` + step-up MFA.
5. **Redação REST, teto de streams, escopo de jobs e proxy confiável (`internal/api`):**
   - `settings.go` aplica `redactLogBytes` e `redactingLogWriter` em `GET /v1/instances/{id}/logs` (leitura e `follow=1`), mascarando IPv4, IPv6 e GUIDs para papéis inferiores a `Moderator`.
   - `ws_limit.go` (`streamLimiter`) impõe tetos concorrentes por principal e por instância: WebSockets (`DefaultMaxWSPerPrincipal = 8`, `DefaultMaxWSPerInstance = 16`) e streams REST `follow=1` (`DefaultMaxLogFollowPerPrincipal = 4`, `DefaultMaxLogFollowPerInstance = 8`), respondendo `429 Too Many Requests` ao exceder.
   - `jobs.go` filtra `GET /v1/jobs` via `canSeeJob`, exibindo apenas jobs de instâncias acessíveis ao papel do principal.
   - `remote.go` / `config.go` tratam `ORD_TRUSTED_PROXY=cloudflare` para confiar em `CF-Connecting-IP` apenas quando explicitamente habilitado e vindo de loopback/proxy autorizado.

---

### 3.10 Performance SQLite, Streaming XML, Backup e Timeouts HTTP (Onda M3 + C6)

1. **SQLite (`internal/store/store.go` + `cmd/ordd/run.go`):**
   - Pool de escrita (`Store.Write`, `MaxOpenConns=1`): aplica `synchronous(FULL)`, `journal_mode(WAL)`, `journal_size_limit(67108864)` (64 MiB) e `_txlock=immediate`.
   - Pool de leitura (`Store.Read`): fixado em **`4` conexões** (`MaxOpenConns(4)` / `MaxIdleConns(4)`) com `query_only(1)`, `synchronous(NORMAL)` e `cache_size(-1024)` (~1 MiB por conexão).
   - `Store.Close()` executa `PRAGMA optimize` antes de fechar os pools; a rotina diária de manutenção executa `Store.CheckpointTruncate` (`PRAGMA wal_checkpoint(TRUNCATE)`).
2. **Catálogo de mods em streaming (`internal/content/catalog.go`):**
   - Substitui parsing DOM por `parseModTypesStream` (`xml.NewDecoder`) e extração sob demanda de fragmentos (`extractModTypeFragments`).
   - `modTypesCache` armazena resultados indexados por SHA-256 do arquivo XML com teto fixo de **256 entradas** (evição FIFO).
   - `flightGroup[T]` implementa `singleflight` por instância com `context.WithoutCancel`, evitando varreduras duplicadas simultâneas de `*types*.xml` de mods.
3. **Backup em fluxo (`internal/backup/backup.go`):**
   - Calcula o SHA-256 em passagem única via `io.MultiWriter` enquanto escreve o arquivo `.zip` temporário, seguindo a sequência durável `zw.Close()` → `f.Sync()` → `f.Close()` → `os.Rename`.
4. **Timeouts HTTP (`internal/api/server.go`):**
   - `http.Server` configurado com `ReadHeaderTimeout = 10 s` e `ReadTimeout = 30 s`.
   - `clearReadDeadline` (via `http.ResponseController`) remove o prazo de leitura antes do upgrade nos 3 WebSockets (`/api/events`, `/api/instances/{id}/console/ws`, `/api/steamcmd/console/ws`) e antes de iniciar `logtail.Follow`.

---

### 3.11 Ciclo de Vida do Serviço Windows e Concorrência (Onda M2 + C1–C2)

1. **Reconciliação pós-`PRESHUTDOWN` (`internal/supervisor`, migração `00010_stop_reason.sql`):**
   - A coluna `instances.stop_reason` diferencia paradas originadas pelo desligamento do host (`host_preshutdown`, que **preserva** `desired_state = running` para subir no próximo boot do host) de paradas operacionais (`manual`, que zera `desired_state`).
2. **SCM e `restart-self` (`internal/service`, `internal/servicecontrol`):**
   - `BuildRestartSelfCommandLine` usa `windows.ComposeCommandLine` (imune a caminhos terminados em `\`).
   - `RestartSelfTimeout = 120 s` define a janela de espera/retentativa para parar e reiniciar o serviço; `DefaultStopTimeout = 20 s` impõe prazo duro no `Stop`/`Shutdown` do daemon com fechamento limitado de `ord.db`, evitando `STOP_PENDING` sem jamais interferir em `DayZServer_x64.exe`.
   - `service.Install` é idempotente: quando `ToxicLoopZDaemon` já existe, reaplica `BinaryPathName`, `ServiceStartName` (`NT SERVICE\ToxicLoopZDaemon`), `PRESHUTDOWN`, política de recuperação e DACL mínima.
3. **Reparo de mod sob trava (`internal/mods` + `internal/supervisor`):**
   - `applyRepairToInstance` encapsula a operação em `Sup.WithStopped`, executando `Supervisor.RelinkLocked` sob a trava já adquirida (evitando deadlock na trava não reentrante).
4. **Ciclo de vida assíncrono (`internal/api/server.go`):**
   - `POST /v1/instances/{id}/start`, `stop` e `restart` retornam `202 Accepted` com `job_id`, desacoplando operações demoradas de boot/shutdown do ciclo HTTP.

---

### 3.12 Upload Bruto, Streaming de Mapa e Pré-Checagem (Onda M4 + C3/C10)

1. **Upload bruto de conteúdo (`PUT /v1/instances/{id}/content/file` em `internal/api/content.go`):**
   - Aceita `Content-Type: application/octet-stream` com cabeçalho obrigatório `If-Match` (contendo o `draft_rev` / `ETag` atual; divergência retorna `412 Precondition Failed`).
   - Aplica `http.MaxBytesReader` (respeitando `content_max_file_mb`, padrão 50 MiB → `413 Payload Too Large`) e semáforo de concorrência (`DefaultMaxConcurrentUploads = 4` → `429 Too Many Requests`).
   - Mantém todas as proteções C3: bloqueio de `storage_*` e `profiles`, *allowlist* de extensões (`.xml`, `.json`, `.c`, `.txt`) e validação UTF-8 estrita.
2. **Streaming de imagem do mapa (`PUT /v1/maps/{map}/image` em `internal/content/maps.go`):**
   - `SaveMapImage` lê em streaming via `io.Copy`, valida *magic bytes* (PNG, JPEG ou WebP), impõe limite de **32 MiB** (`MapImageMaxMB`) e grava atomicamente via `os.CreateTemp` → `f.Sync()` → `replaceFile`.
   - No frontend (`web/src/pages/ContentMap.tsx`), o envio usa `apiUpload` e invalida a query de `Blob` para renovar o `ObjectURL` sem vazamento de memória.
3. **Pré-checagem de atualização (`GET /v1/instances/{id}/updates/precheck` em `internal/api/updates.go`):**
   - Política declarada em `internal/api/authz.go` como `inst(auth.RoleAdmin)`.
   - Avalia e retorna de forma consolidada: estado da fila SteamCMD (`paused`, `busy`, `active_job_type`, `queued_count`), saúde RCon sanitizada (`ok`, `detail` sem credenciais) e espaço livre no volume da instância (`disk_windows.go` / `disk_other.go`, com aviso abaixo de `MinUpdateDiskFreeBytes = 5 GiB`).
   - Consumida pelo modal `UpdatePrecheckDialog` em `web/src/pages/InstanceDetail.tsx` antes de confirmar atualizações ou reimplantações.

---

## 4. Checklist de Build, Testes e Deploy

> **Regra de segurança:** nenhum comando de teste, build ou lint abaixo interage com `C:\ToxicLoopZ\instances\` nem encerra `DayZServer_x64.exe` ou `ToxicLoopZDaemon`.

### 4.1 Portões de Qualidade Frontend (`web/`)

```powershell
# 1. Verificacao estrita de tipos TypeScript (tsc -b)
npm --prefix web run typecheck

# 2. Suite completa de testes unitarios e de componentes (Vitest: 31 arquivos / 161 testes)
npm --prefix web run test

# 3. Build de producao em web/dist (necessario antes do go build do ordd.exe)
npm --prefix web run build
```

### 4.2 Portões de Qualidade Backend Go (`cmd/` e `internal/`)

```powershell
# 0. Regenerar queries SQL tipadas sempre que alterar internal/store/queries/ ou migrations/
sqlc generate

# 1. Conferir formatacao padrao (saida deve ser vazia)
gofmt -s -l .

# 2. Analise estatica padrao do toolchain Go
go vet ./...

# 3. Linter estatico configurado em .golangci.yml (deve retornar 0 issues)
golangci-lint run ./...

# 4. Suite completa de testes Go com detector de condicoes de corrida (-race)
go test -race -count=1 ./...
```

*(Nota: caso o ambiente Windows não possua toolchain C/GCC instalada para o `-race`, instale MinGW-w64/TDM-GCC para habilitar o detector de corrida localmente tal como executado no CI; a compilação final dos binários usa sempre `CGO_ENABLED=0`.)*

### 4.3 Versionamento SemVer e Compilação dos Binários (`ordd.exe` e `ord.exe`)

A versão de release é injetada via `-ldflags "-X main.version=..."`, exposta pelo daemon em `/v1/health` e exibida no Login e na sidebar (`web/src/version.ts`). Execute sempre **após** `npm --prefix web run build` para que `web/embed.go` incorpore o `web/dist` atualizado:

```powershell
$env:CGO_ENABLED = "0"
$commit = (git rev-parse --short HEAD)
$version = "v1.0.0-alpha.4"

go build -trimpath -ldflags "-s -w -X main.version=$version -X main.commit=$commit" -o .\ordd.exe .\cmd\ordd
go build -trimpath -ldflags "-s -w -X main.version=$version -X main.commit=$commit" -o .\ord.exe  .\cmd\ord
Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
```

### 4.4 Deploy Seguro no Host Windows 🛡

Execute em PowerShell elevado **somente na janela aprovada pelo administrador** (as instâncias `DayZServer_x64.exe` permanecem ativas durante toda a operação):

```powershell
# 1. Parar apenas o servico do daemon
Stop-Service ToxicLoopZDaemon

# 2. Copiar os novos binarios para o diretorio de instalacao
Copy-Item -Force .\ordd.exe 'C:\Program Files\ToxicLoopZ\ordd.exe'
Copy-Item -Force .\ord.exe  'C:\Program Files\ToxicLoopZ\ord.exe'

# 3. Aplicar migracoes pendentes do banco ord.db
& 'C:\Program Files\ToxicLoopZ\ordd.exe' migrate up

# 4. Subir novamente o servico e validar integridade ponta a ponta
Start-Service ToxicLoopZDaemon
& 'C:\Program Files\ToxicLoopZ\ordd.exe' service status
& 'C:\Program Files\ToxicLoopZ\ordd.exe' doctor
```
