# ToxicLoopZ — Especificação Arquitetural (SPEC.md) · v3.5

> **Propósito deste documento:** Fonte de verdade técnica (*Source of Truth*) para planejamento, implementação e auditoria assistida por agentes de IA do **ToxicLoopZ**, um gerenciador local e remoto de múltiplas instâncias de servidores dedicados DayZ (SteamCMD).
>
> **Convenção normativa:** As palavras **MUST**, **MUST NOT**, **SHOULD** e **MAY** seguem a RFC 2119. Itens marcados com **⚠ Spike S-n** dependem de validação empírica listada na §11 antes de serem implementados como definitivos.
>
> O histórico de mudanças em relação à v1 está no Apêndice A; as referências externas e restrições de licença estão no Apêndice B.

---

## 1. Identidade do Projeto e Convenções de Nomenclatura

**ToxicLoopZ** é a ferramenta de administração de servidores da **Divisão ADM** do **DIE (Deer Isle Explorers)**, criada por **OrdepRoinuj**.

* **Toxic + Loop:** o *loop* é o ciclo de vida do servidor DayZ (boot, operação, restart e wipe), que a ferramenta orquestra de forma contínua e segura. O *toxic* remete ao ambiente hostil do jogo.
* **Grafia oficial:** sempre **ToxicLoopZ** preservando maiúsculas e minúsculas (nunca forçar `UPPERCASE` na interface).
* **Logo:** um **ouroboros** (a serpente que morde a própria cauda, símbolo do ciclo sem fim) envolvendo o **símbolo de risco biológico**, armazenado como asset oficial em `web/src/assets/`. É a mesma identidade visual das demais divisões do DIE; a variante da ferramenta leva a assinatura "DIE · Divisão ADM", "by OrdepRoinuj" e a versão.
* **Sufixo Z:** ecossistema DayZ.
* **Prefixo técnico `ORD`:** forma curta usada em binários, variáveis de ambiente, serviços e arquivos.

A missão técnica da plataforma é orquestrar múltiplas instâncias isoladas, manter a ordem determinística de portas e mods e proteger a integridade da persistência com desligamentos graciosos.

| Componente | Identificador Oficial | Função |
| :--- | :--- | :--- |
| **Agente Local (Daemon)** | `ordd` (`ordd.exe` no Windows) | Serviço residente que gerencia processos DayZ, SteamCMD, RCon, backups e expõe a API local. |
| **CLI Administrativa** | `ord` (`ord.exe` no Windows) | Interface de linha de comando para automação, diagnóstico e controle local/remoto do `ordd`. |
| **Interface Web** | `ord-web` | SPA (React + TypeScript) **embarcada no binário do `ordd`** e servida na mesma origem da API. |
| **Banco de Dados** | `ord.db` | SQLite local em modo WAL embarcado no `ordd`. |
| **Arquivo de Configuração** | `ord.toml` | Configuração declarativa opcional do daemon. |
| **Serviço do SO (daemon)** | `ToxicLoopZDaemon` (Windows) / `ordd.service` (Linux) | Unidade de serviço do daemon. |
| **Unidade por instância (Linux)** | `ord-instance@<slug>.service` | Unidade systemd gerada que hospeda cada processo DayZ no Linux. |
| **Prefixo de Ambiente** | `ORD_` | Prefixo exclusivo para todas as variáveis de ambiente do ecossistema. |
| **Prefixo de API Key** | `ord_sk_` | Chaves de automação (§3.4). |
| **Named Pipe / Socket** | `\\.\pipe\ordd` / `/run/ord/ordd.sock` | Canal local da CLI (§3.4). |
| **Pasta de missão** | `ord.<mapa>` | Missão clonada de cada instância (§4.4). |
| **Pasta de dados** | `C:\ToxicLoopZ` / `/var/lib/toxicloopz` | Raiz padrão de `ORD_DATA_DIR`. |
| **Repositório / módulo Go** | `toxicloopz` | Monorepo do daemon, CLI e web. |

---

## 2. Visão Geral, Princípios e Escopo

O **ToxicLoopZ** separa estritamente o **Plano de Controle** (`ord-web` / `ord`) do **Plano de Execução Local** (`ordd` na máquina Bare Metal ou VPS dedicada).

### 2.1 Stack Tecnológica (decisões fechadas)

| Camada | Decisão | Justificativa |
| :--- | :--- | :--- |
| Daemon e CLI | **Go (Golang) >= 1.23**, monorepo único com dois `main` | Binários estáticos, goroutines para fila do SteamCMD, sockets UDP e *streaming* de logs. |
| Driver SQLite | **`modernc.org/sqlite`** (Go puro, sem cgo) | Preserva o binário estático e a compilação cruzada. `mattn/go-sqlite3` é **proibido** (exige cgo). |
| Serviço Windows | `golang.org/x/sys/windows/svc` nativo | Wrappers externos (NSSM, WinSW) são **proibidos**: costumam colocar filhos em Job Objects com *kill-on-close*. |
| Interface Web | **React + TypeScript**, build estático embarcado via `embed.FS` | Mesma origem da API: elimina CORS no caso padrão e permite cookies `SameSite=Strict`. |
| Comunicação | **REST** (CRUD e operações) + **WebSocket** (console, progresso do SteamCMD, telemetria) | — |
| Persistência | **SQLite em modo WAL** | Sem SGBD externo no host de jogos. |

> Não há stack alternativa aceita. Agentes MUST NOT propor Node.js ou outra linguagem para o daemon/CLI.

### 2.2 Requisitos Não-Funcionais Críticos

1. **Sobrevivência a reinícios do daemon:** reiniciar, parar ou atualizar o `ordd` MUST NOT encerrar instâncias DayZ em execução (ver §3.1).
2. **Desligamento do host é gracioso:** reboot/desligamento do SO MUST disparar o encerramento gracioso de todas as instâncias (ver §3.2).
3. **Isolamento por instância:** binários, portas, `.cfg`, BattlEye, perfis, missão e persistência ficam isolados por instância.
4. **Integridade de persistência:** nenhuma instância saudável recebe encerramento forçado antes de esgotar o desligamento gracioso via BattlEye RCon (`#lock` e `#shutdown`).
5. **Imutabilidade de mods em uso:** arquivos de um mod referenciados por qualquer instância MUST NOT ser alterados. Atualizações criam **novas versões** no depósito (ver §4.3).
6. **Customizações sobrevivem a updates:** `app_update ... validate` MUST NOT conseguir sobrescrever a missão customizada de uma instância (ver §4.4).
7. **Meta de memória do daemon:** `ordd` SHOULD operar abaixo de **40 MB** de memória privada (`PrivateUsage` / `RssAnon`), inclusive durante streams de console e análise de arquivos grandes da Economia Central.

### 2.3 Fases de Entrega

| Fase | Escopo | Status / Observações |
| :--- | :--- | :--- |
| **F1 — MVP Windows** | `ordd` + `ord` em Windows; acesso local via Named Pipe; ciclo de vida, mods, depósito versionado, backups, SteamCMD, RCon, health/liveness, wipes, limpeza, histórico de config, auditoria. | Concluída e validada (W1–W4). |
| **F2 — Controle Remoto e Painel de Operações** | `ord-web` embarcado com a área **Infra & Operações** (§12), API HTTP, JWT/refresh, API keys, MFA, RBAC, túnel/proxy, alertas Discord, jogadores e moderação. | Concluída (fatias 1–5); extensão `CR-001` (`/ops/services`, Console Interativo e Anti-Flicker) especificada na §12.9. |
| **F3 — Editor de Conteúdo** | Área **Editor de Conteúdo** do `ord-web` (§13): economia central, anexos, presets, globais, gameplay, clima, loadout de spawn, spawns no mapa, validador com correção automática; ciclo rascunho -> validação -> publicação. | F3 base concluída (fatias 1–6); extensão **F3.2 — Economia Avançada** (`CR-002`) especificada na §13.8. |
| **F4 — Linux** | Suporte a `DayZServer` Linux com unidades `ord-instance@.service`, symlinks e normalização de *case* (⚠ Spike S-3). | Fatia 1 no CI; fatia 2 (`systemd`) em *stash* local. |
| **F5 — Multi-host** *(futuro)* | Um plano de controle gerenciando vários `ordd`. | Futuro. |

Cada seção desta spec marca, quando relevante, a fase em que o item entra (ex.: **[F2]**, **[F3.2]**). Itens sem marcação pertencem à F1.

**Duas áreas de produto:** o ToxicLoopZ tem duas áreas, que compartilham o mesmo daemon, banco, auditoria e RBAC:

1. **Infra & Operações** (F1 na CLI, F2 na web): ciclo de vida, serviços do daemon, atualizações, mods, persistência, backups, console interativo, RCon, jogadores, segurança, auditoria. É a **tela inicial** do aplicativo.
2. **Editor de Conteúdo** (F3 / F3.2): edição e análise dos arquivos de conteúdo da missão de cada instância, sempre passando por rascunho, validação e publicação segura (§13).

**Coexistência com outros gerenciadores:** o ToxicLoopZ MUST ser o único supervisor de uma instância. O `doctor` alerta se detectar na pasta da instância sinais de outro gerenciador (ex.: pasta `.dayz-manager/`, outro processo supervisionando o mesmo executável) ou se o `DayZServer_x64.exe` da instância estiver rodando sem ter sido iniciado ou adotado pelo `ordd`.

### 2.4 Bibliotecas, Layout e Skills de Desenvolvimento

**Princípio:** preferir a biblioteca padrão do Go. Dependências externas só entram quando resolvem um problema que a stdlib não cobre bem. A lista abaixo é **fechada para o backend e a CLI em Go**: adicionar uma dependência Go fora dela exige atualizar esta seção primeiro. As bibliotecas do frontend `web/` estão na tabela "Dependências do frontend", abaixo.

#### Dependências Go aprovadas

| Finalidade | Biblioteca | Fase | Observações |
| :--- | :--- | :--- | :--- |
| Árvore de comandos da CLI | `github.com/spf13/cobra` | F1 | Usada no `ordd` e no `ord`. Sempre `RunE` (nunca `Run`), para propagar erros aos exit codes. |
| Configuração em camadas | `github.com/spf13/viper` | F1 | `SetEnvPrefix("ORD")`, `BindPFlags`, TOML. Implementa a precedência da §7.1. O resultado é desserializado em uma struct tipada e validado uma única vez no boot. O resto do código nunca chama `viper.Get*`. |
| Logs estruturados | `log/slog` (stdlib) | F1 | `JSONHandler` ou `TextHandler` conforme `ORD_LOG_FORMAT`. O mascaramento de valores sensíveis é feito em `ReplaceAttr`. |
| Rotação de logs | `gopkg.in/natefinch/lumberjack.v2` | F1 | Para `logs/ordd.log`. |
| SQLite | `modernc.org/sqlite` via `database/sql` | F1 | Sem cgo (§2.1). Dois `*sql.DB`: escrita com `SetMaxOpenConns(1)` e leitura com pool. **Pragmas MUST ir na DSN**, porque `db.Exec("PRAGMA ...")` só afeta uma conexão do pool: `file:<path>?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)`. O pool de escrita acrescenta `&_txlock=immediate` (`BEGIN IMMEDIATE`), evitando `SQLITE_BUSY` imediato que ignora o `busy_timeout`. |
| Migrações | `github.com/pressly/goose/v3` | F1 | Migrações SQL embarcadas com `embed.FS` e aplicadas por `ordd migrate up`. |
| Queries tipadas | `sqlc` (gerador, não é dependência de runtime) | F1 | SQL escrito à mão em `internal/store/queries/*.sql`; o código Go é gerado. Proibido ORM. |
| File watching | `github.com/fsnotify/fsnotify` | F1 | Com *polling* de fallback (§3.1). |
| Agendamento | `github.com/robfig/cron/v3` | F1 | `restart_cron`, `backup_cron`, checagens periódicas. |
| IDs | `github.com/oklog/ulid/v2` | F1 | `jobs.id`, `backups.id`, `wipes.id`, `content_revisions.id`, `content_revisions.batch_id`. |
| APIs do Windows | `golang.org/x/sys/windows`, `.../windows/svc`, `.../windows/svc/mgr` | F1 | `CreateProcessW`, `GetProcessTimes`, `GetProcessMemoryInfo` (`PrivateUsage`), DPAPI (`CryptProtectData`), junctions, Named Pipe, serviço. |
| Named Pipe | `github.com/Microsoft/go-winio` | F1 | Listener do pipe `\\.\pipe\ordd` com ACL (security descriptor). |
| Compressão e criptografia | `compress/gzip`, `archive/zip`, `crypto/aes`, `crypto/cipher` (stdlib) e `golang.org/x/crypto/argon2` | F1 / F2 / F3 | Backups, compressão de `content_revisions`, AES-256-GCM e Argon2id. |
| WebSocket | `github.com/coder/websocket` | F2 | Console interativo (`/api/instances/{id}/console/ws`), eventos (`/api/events`), progresso e telemetria. |
| Roteamento HTTP | `net/http` (`ServeMux` com padrões do Go 1.22+) | F2 | Sem framework web. |
| JWT | `github.com/golang-jwt/jwt/v5` | F2 | Só HMAC-SHA256; algoritmo fixado na validação. |
| TOTP | `github.com/pquerna/otp` | F2 | MFA. |
| Testes | `github.com/stretchr/testify`, `go.uber.org/goleak` | F1 | `goleak` é obrigatório nos pacotes com goroutines (fila, supervisor, tail, console, subsistemas). |

#### Dependências do frontend (`web/`)

| Finalidade | Biblioteca | Fase | Observações |
| :--- | :--- | :--- | :--- |
| UI | `react`, `react-dom` + TypeScript (`strict`) | F2 | Componentes funcionais; `useSyncExternalStore` + `React.memo` para estabilidade anti-flicker (§12.9). |
| Build e servidor de desenvolvimento | `vite` + `@vitejs/plugin-react` | F2 | O build vai para `web/dist/` e é embarcado no `ordd` (`go:embed`). Em desenvolvimento, o Vite (`localhost:5173`) faz proxy de `/api` e `/v1` para o `ordd`. |
| Rotas | `react-router` | F2 | Rotas da §12.4. |
| Dados da API | `@tanstack/react-query` | F2 | Cache, revalidação e *polling*. O access token fica só em memória; o refresh fica no cookie `HttpOnly`. |
| Tabelas grandes e Console | `@tanstack/react-virtual` | F2 / F3 | Lista de `types.xml` com milhares de itens e virtualização do `<ServerConsole />` (§12.9). |
| Mapa de spawns e territórios | `leaflet` (`CRS.Simple`, renderizador canvas) | F3 | Pan, zoom e milhares de marcadores/zonas sobre a imagem de mapa enviada pelo operador (§13.2, §13.8). Sem tiles nem serviços externos. |
| Fontes | `@fontsource/chakra-petch`, `@fontsource/inter`, `@fontsource/jetbrains-mono` | F2 | Servidas pelo próprio `ordd`. Nenhuma requisição a CDN, o que permite a CSP `default-src 'self'`. |
| Testes | `vitest`, `@testing-library/react`, `jsdom` | F2 | Testes de componentes, menu anti-flicker e lógica de edição. |
| Estilo | CSS próprio, com variáveis seguindo o protótipo | F2 | Sem biblioteca de componentes nem framework de CSS. |

#### Implementações próprias (sem biblioteca)

| Componente | Pacote | Motivo e requisitos obrigatórios |
| :--- | :--- | :--- |
| BattlEye RCon (UDP, CRC32, sequência, keep-alive) | `internal/rcon` | Protocolo pequeno e sem biblioteca Go madura. Testado contra servidor fake em UDP. Requisitos: (1) **keep-alive** a cada <= 30 s; (2) **reconexão transparente**; (3) **remontagem multi-pacote** (`0x00 <total> <índice>`); (4) **ACK** para toda mensagem de servidor (`0x02`); (5) **broker com ring buffer fixo** (500 eventos / 256 KB por instância) para a console interativa (§12.9). |
| Steam A2S (`A2S_INFO`, `A2S_PLAYER`, `A2S_RULES`, challenge) | `internal/a2s` | Protocolo pequeno; evita dependência pouco mantida. |
| Parser da saída do SteamCMD e manifestos `.acf` | `internal/steamcmd` | Específico do domínio (progresso, erros, Steam Guard e leitura de `appworkshop_221100.acf` / `appmanifest_*.acf`). |
| Gerador de `serverDZ.cfg` e `BEServer_x64.cfg` | `internal/gamecfg` | Formato próprio do DayZ/BattlEye. |
| Controle nativo de serviço e subsistemas | `internal/servicecontrol` | Status SCM/systemd, `restart-self` destacado e interface `Subsystem` para os 5 subsistemas internos (§12.9). |
| Editor de XML com preservação de tokens [F3] | `internal/content/xmlpatch` | `encoding/xml` não faz *round-trip* fiel (perde comentários, ordem de atributos e formatação); §13.4. |
| Editor de JSON com preservação de tokens [F3] | `internal/content/jsonpatch` | `encoding/json` embaralha chaves ao usar mapas e reformata espaçamento; preserva ordem de chaves, chaves desconhecidas e indentação (§13.4). |

#### Dependências proibidas

`mattn/go-sqlite3` (cgo) · qualquer ORM (`gorm`, `ent`, `bun`) · frameworks web (`gin`, `echo`, `fiber`) · frameworks de DI (`wire`, `dig`, `fx`, `samber/do`) · `logrus`/`zap` (usar `slog`) · wrappers de serviço (NSSM, WinSW, `kardianos/service`). A injeção de dependência é **manual, por construtores**, montada em `cmd/*/main.go`.

#### Layout do repositório

```text
toxicloopz/
├── cmd/
│   ├── ordd/main.go             # Monta dependências e entrega ao cobra
│   └── ord/main.go
├── internal/
│   ├── config/                  # viper -> struct tipada + validação (portas, chave mestra)
│   ├── platform/                # Nomes de binários e caminhos por SO
│   ├── store/                   # SQLite (DSN pragmas), migrações (goose), queries (sqlc)
│   │   ├── migrations/*.sql
│   │   └── queries/*.sql
│   ├── supervisor/              # Ciclo de vida, reconciliação, readiness, liveness, crash loop, bootdiag
│   ├── servicecontrol/          # Status SCM/systemd, restart-self, controle de subsistemas (§12.9)
│   ├── proc/                    # proc_windows.go / proc_linux.go (spawn destacado, tupla do PID, memória)
│   ├── jobs/                    # Fila do SteamCMD (com prioridade) + travas por instância
│   ├── steamcmd/                # Execução, parser do SteamCMD e parser ACF
│   ├── depot/                   # Versões imutáveis, junctions, GC
│   ├── gamecfg/                 # serverDZ.cfg, BEServer_x64.cfg, linha de comando e -par=
│   ├── keys/                    # Sincronização de .bikey
│   ├── rcon/                    # BattlEye RCon (keep-alive, multi-pacote, ACK, broker 0x02)
│   ├── a2s/                     # Steam Query
│   ├── logtail/                 # fsnotify + polling
│   ├── backup/
│   ├── secrets/                 # AES-GCM, dpapi_windows.go, export
│   ├── tlsgen/                  # Certificado autoassinado LAN (ordd tls self-signed)
│   ├── alerts/                  # Webhook Discord + âncora de auditoria
│   ├── auth/                    # [F2] JWT, refresh rotativo, Argon2id, TOTP, RBAC
│   ├── audit/                   # Append-only + cadeia de hash
│   ├── netcheck/                # Bind de portas e portas reais por PID
│   ├── content/                 # [F3] xmlpatch, jsonpatch, catálogo, validador, rascunho/publicação, health [F3.2]
│   ├── api/                     # Named Pipe (F1), HTTP/WS (F2)
│   └── cli/                     # Comandos cobra do ord
├── web/                         # [F2] React + TypeScript, build embarcado
│   ├── src/
│   │   ├── assets/              # Logo oficial do ToxicLoopZ
│   │   ├── hooks/               # useClockSecond.ts (anti-flicker)
│   │   └── components/          # BrandLogo, AreaSwitcher, Sidebar, RestartCountdown, ServerConsole
├── .claude/skills/              # Skills de Go versionadas com o projeto
├── .golangci.yml
├── .goreleaser.yaml
├── sqlc.yaml
└── go.mod
```

Regras: nada em `pkg/` (o ToxicLoopZ não é biblioteca). Código específico de SO fica em arquivos com sufixo `_windows.go` / `_linux.go`, atrás de uma interface comum. `internal/supervisor` e `internal/jobs` não importam `internal/api`.

#### Ferramentas

* **Go >= 1.23**, `go vet`, `golangci-lint` (config em `.golangci.yml`, executado no CI).
* **GoReleaser** para gerar `ordd`/`ord` de Windows e Linux com versão e commit embutidos via `-ldflags`.
* `govulncheck` no CI.

#### Skills de Go para agentes de IA

As skills do pacote `cc-skills-golang` ficam versionadas em `.claude/skills/` (ou instaladas via `/plugin install cc-skills-golang@samber`). O agente MUST carregar a skill correspondente antes de implementar ou revisar o módulo:

| Módulo / atividade | Skills |
| :--- | :--- |
| Estrutura do repositório | `golang-project-layout` |
| `cmd/*`, `internal/cli` | `golang-cli`, `golang-spf13-cobra` |
| `internal/config` | `golang-spf13-viper` |
| `internal/jobs`, `supervisor`, `servicecontrol`, `logtail`, `rcon`, `a2s` | `golang-concurrency`, `golang-context` |
| `internal/store` | `golang-database` |
| Tratamento de erros e exit codes | `golang-error-handling`, `golang-safety` |
| `internal/secrets`, `auth`, `audit`, `api`, `backup`, `steamcmd` | `golang-security` |
| Logs e métricas | `golang-observability` |
| Testes (§10) | `golang-testing`, `golang-stretchr-testify` |
| Estilo e revisão | `golang-code-style`, `golang-naming`, `golang-lint` |
| CI e releases | `golang-continuous-integration` |
| [F2] API REST | `golang-swagger` |
| Meta de memória (< 40 MB) | `golang-performance`, `golang-benchmark` |

Skills **não aplicáveis** ao ToxicLoopZ (não carregar): `golang-grpc`, `golang-graphql`, `golang-google-wire`, `golang-uber-dig`, `golang-uber-fx`, `golang-samber-do`, `golang-samber-hot`, `golang-samber-ro`, `golang-samber-mo`, `golang-samber-oops`.

Quando uma skill recomendar algo que contradiz esta spec (ex.: um framework de DI ou outro driver SQLite), **a spec prevalece**.

---

## 3. Arquitetura do Agente Local

### 3.1 Supervisão Desacoplada de Processos

O `ordd` nunca é pai "vinculado" de um processo DayZ. Cada instância é lançada de forma destacada e reidentificada após reinícios do daemon.

**Windows (F1):**

* Lançar via `CreateProcessW` com `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP | CREATE_BREAKAWAY_FROM_JOB | CREATE_NO_WINDOW`. Só o handle do `NUL` é herdado (`PROC_THREAD_ATTRIBUTE_HANDLE_LIST`), para nenhum outro handle do daemon vazar para a instância.
* Se o daemon estiver num Job Object que proíbe *breakaway* (`ERROR_ACCESS_DENIED`, comum ao rodar a partir de um terminal ou IDE), o lançamento é repetido sem `CREATE_BREAKAWAY_FROM_JOB` e o daemon registra um aviso: a instância pode cair junto com o Job. Isso é aceitável só em desenvolvimento; o serviço instalado não roda em Job.
* `stdin`, `stdout` e `stderr` do filho MUST ser redirecionados para `NUL` (ou para arquivo em `profiles/`). MUST NOT ligar pipes do daemon ao filho: se o daemon morrer, o filho pode travar ou receber *broken pipe*. A console interativa (§12.9) **não** altera essa regra: opera exclusivamente via BattlEye RCon (UDP) + *tail* de arquivos em `profiles/`.
* Após o *spawn*, persistir no `ord.db` a tupla `(pid, pid_started_at, pid_executable_path)`, obtida via `GetProcessTimes` e `QueryFullProcessImageNameW`.
* Ao reiniciar, o daemon reabre cada PID e só retoma o monitoramento se **os três campos** coincidirem. Divergência = PID reciclado -> instância reconciliada conforme §3.2.1.
* Aplicar `SetProcessAffinityMask` com `cpu_affinity_mask` logo após o *spawn*.

**Linux [F4]:**

* Cada instância roda em uma unidade gerada `ord-instance@<slug>.service` (`Type=simple`, `Restart=no`). O daemon a inicia via D-Bus/`systemctl start`, e o PID vem de `MainPID`.
* Como o processo pertence à própria unidade, parar `ordd.service` não afeta as instâncias, qualquer que seja o `KillMode` do daemon.
* A unidade de instância declara `ExecStop=/usr/local/bin/ord instance stop %i --system-shutdown` e `TimeoutStopSec = ORD_SHUTDOWN_TIMEOUT_SEC + 30`, de modo que o próprio systemd execute o desligamento gracioso.
* A afinidade de CPU é aplicada via `CPUAffinity=` na unidade.

**Canais de observabilidade (todas as plataformas):**

1. **BattlEye RCon (UDP, `127.0.0.1`):** comandos (`say -1`, `#lock`, `#shutdown`, `players`, `#kick`) e eventos/chat (`0x02`).
2. **Steam Query Protocol (A2S, UDP):** status, jogadores, mapa e fila. É a base da *liveness probe* (§5.5).
3. **Tail de arquivos (`fsnotify` + *polling* de fallback):** `*.RPT`, `script_*.log`, `crash_*.log` e `*.ADM` em `profiles/`, transmitidos via WebSocket. É a **única** fonte de console de arquivos, já que o `stdout` do processo não é capturado.

### 3.2 Ciclo de Vida do Daemon e Ciclo de Vida do Host

| Evento | Comportamento obrigatório |
| :--- | :--- |
| `ordd` parado/reiniciado/atualizado (incl. via `/ops/services`) | Instâncias **continuam rodando**. Jobs `running` na fila são marcados `failed` (`error_message = 'daemon_restart'`) e podem ser reenfileirados. Subsistemas pausados em memória voltam ativos no boot. Os estados das instâncias são reconciliados no boot (§3.2.1). |
| Reinício próprio via web (`POST /v1/service/restart`) | Lança helper destacado `ordd service restart-self --wait-pid <pid>` com stdio em `NUL`; solicita parada limpa no SCM, aguarda `SERVICE_STOPPED` (30 s) e chama `StartService` (até 3 retentativas). |
| SteamCMD em execução durante a parada do daemon | O processo do SteamCMD é encerrado. O depósito não é afetado, porque downloads acontecem só no cache (§4.3). |
| Desligamento/reboot do host — Windows | O serviço aceita `SERVICE_ACCEPT_PRESHUTDOWN` e executa o desligamento gracioso **em paralelo** de todas as instâncias `running`, sem os avisos progressivos (envia `say -1`, `#lock` e `#shutdown` direto). O `desired_state` é preservado, para que as instâncias voltem quando o daemon subir depois do reboot (§3.2.1). Requisitos: (1) `ordd service install` grava `SERVICE_CONFIG_PRESHUTDOWN_INFO` via `ChangeServiceConfig2W` com `ORD_SHUTDOWN_TIMEOUT_SEC + 30 s`; (2) durante o desligamento o serviço reporta `svc.StopPending` periodicamente (a cada <= 5 s), incrementando `CheckPoint` e com `WaitHint` coerente. |
| Desligamento/reboot do host — Linux [F4] | Tratado pelo `ExecStop` de cada `ord-instance@.service`. |

#### 3.2.1 Reconciliação no Boot do Daemon

Antes de aceitar comandos, o daemon reconcilia cada instância. "PID vivo" significa que a tupla `(pid, pid_started_at, pid_executable_path)` foi revalidada com sucesso (§3.1).

| Status gravado | PID vivo? | Ação |
| :--- | :--- | :--- |
| `running` | Sim | Retoma liveness. |
| `running` | Não | `crashed`; incrementa `crash_count`; reinicia se `desired_state = 'running'` e `restart_paused = 0`. |
| `starting` | Sim | Retoma a readiness (§5.5) com o prazo contado a partir de `pid_started_at`. |
| `starting` | Não | Boot falhou: `crashed` + `crash_count`. |
| `stopping` | Sim | Retoma o watchdog de shutdown, com prazo a partir do início registrado no job `stop`. Sem job -> reenvia `#shutdown`. |
| `stopping` | Não | `stopped`. |
| `updating` | Sim | Processo subiu durante o update (boot do passo 7): trata como `starting`. |
| `updating` | Não | `stopped` + alerta `update_interrupted`. Junctions e configs são regenerados a partir do banco no próximo `start`; o operador reaplica o update. |
| `frozen` | Sim | Retoma o encerramento forçado (§5.5). |
| `frozen` | Não | `crashed`. |
| `stopped` / `crashed` / `crash_loop` | Sim | PID inesperado vivo: adota como `running` e emite alerta `adopted_process`. |
| `stopped` | Não | Se `desired_state = 'running'` e `restart_paused = 0` (caso típico: parada pelo desligamento do host, que preserva o `desired_state`), inicia a instância. Caso contrário, nenhuma ação. |
| `crashed` / `crash_loop` | Não | Nenhuma ação (o reinício automático de `crashed` já foi agendado quando o crash ocorreu). |

Antes dessa tabela, o daemon resolve os lotes de publicação de conteúdo presos em `applying` [F3] (§13.3, passo 5), para que nenhuma instância suba com uma publicação pela metade.

### 3.3 Filas, Travas e Concorrência

Existem **dois tipos de serialização**, que não devem ser confundidos:

1. **Fila global do SteamCMD (`queue = 'steamcmd'`):** ordenada por `jobs.priority DESC, jobs.seq ASC`, com **uma única execução por vez** (mutex). Prioridade `1` (**urgente**) é dada a jobs que bloqueiam uma instância **já parada**, como o `update_server` disparado no passo 6 do `apply_update` (§5.3); os demais têm prioridade `0`. Um job urgente passa à frente dos que estão `queued`, mas nunca interrompe o job em execução. Dentro da mesma prioridade, a ordem é FIFO. Cobre `deploy`, `update_server` e `download_mod`. Impede a corrupção concorrente de `appworkshop_221100.acf` e `appmanifest_*.acf`. A saída (`stdout`/`stderr`) é transmitida em tempo real pelo `StreamBroker` sanitizado (500 eventos / 256 KB, sem credenciais após `+login`).
   * **Agrupamento em lote de `download_mod` (v3.5):** quando há múltiplos jobs `download_mod` contíguos na cabeça da fila com a mesma `priority`, mesmo `job_type` (nunca atravessando `deploy`/`update_server` anteriores) e `workshop_id` distinto, o executor (`RegisterBatch`, teto padrão `20` itens) os agrupa em **uma única chamada/autenticação** do `steamcmd.exe` (`RunWorkshopBatch`, sem reter stdout completo em RAM). Cada candidato passa por claim atômico (`StartJob`) + re-leitura (`GetJob`) para capturar eventual promoção concorrente a `repair = true`; jobs cancelados antes do claim são descartados. Cada item publicado com sucesso conclui imediatamente (`completed`); itens com falha parcial/transitória recebem **fallback individual** via `Download`, enquanto falhas fatais de sessão/disco (`FailSteamGuard`, `FailAuthRequired`, `FailLogin`, `FailNoSubscribe`, `FailDiskSpace`) ou cancelamento de contexto encerram o lote sem fallback. Lotes de 1 item usam o caminho unitário `runOne`. Pausa de `steamcmd_worker` bloqueia novos lotes sem abortar jobs já `running`.
2. **Trava por instância (`queue = 'instance'`):** no máximo **uma operação de ciclo de vida por instância** ao mesmo tempo (`start`, `stop`, `restart`, `backup`, `restore`, `apply_update`, `wipe`, `wipe_undo`, `cleanup`, `content_publish`). Operações em instâncias diferentes rodam em paralelo e **não** aguardam a fila do SteamCMD.

Um job `apply_update` de instância MAY aguardar a conclusão de jobs `download_mod` dos quais dependa (`payload_json.depends_on`).

### 3.4 Comunicação Segura

**Acesso local (F1):**

* A CLI fala com o daemon por **Named Pipe** `\\.\pipe\ordd` (Windows) ou **Unix Socket** `/run/ord/ordd.sock` (Linux).
* A ACL do pipe/socket restringe o acesso ao grupo `Administrators` (Windows) / grupo `ord` (Linux) e à conta de serviço. No Windows: SDDL `D:P(A;;GA;;;BA)(A;;GA;;;SY)(A;;GA;;;OW)`.
* Transporte: HTTP/1.1 sobre o pipe, com as mesmas rotas `/v1/...` que a API HTTP da F2 expõe. O usuário do SO chega no cabeçalho `X-Ord-Actor`.
* Chamadas locais são tratadas com papel `Owner` e auditadas com `actor_type = 'local_cli'` e o usuário do SO como `actor_id`.

**Acesso remoto [F2]:**

* A API HTTP/WS escuta **exclusivamente** em `127.0.0.1:8740` por padrão.
* **Modelo padrão (Bare Metal / NAT / CGNAT):** túnel de saída via **Cloudflare Tunnel**, **Tailscale** ou *relay* próprio com WebSocket sobre mTLS. Nenhuma porta administrativa é exposta no firewall.
* **Modelo alternativo (VPS):** **Caddy** ou **Nginx** com TLS 1.3 na porta `443`, proxy reverso para o `ordd`, *rate limiting* e proteção contra força bruta.
* **Modelo LAN (Windows):** `ordd tls self-signed` + `api_bind = 0.0.0.0:8740` + regra `ToxicLoopZ painel web` restrita a `remoteip=localsubnet` (§15.6).
* O `ord-web` é servido pelo próprio `ordd` na mesma origem da API. `ORD_CORS_ORIGINS` só é necessário em desenvolvimento (Vite em `localhost:5173`).

**Autenticação, autorização e auditoria [F2]:**

* **JWT** de acesso curto (`15m`, HMAC-SHA256, armazenado **exclusivamente em memória** no navegador, com `authEpoch` contra corrida de refresh) + **Refresh Token rotativo** (armazenado só como hash no banco) em cookie de **sessão** (`HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/api/auth`, **sem `Max-Age`/`Expires`** — CR-004). No boot do `ordd`, todos os refresh tokens ativos são revogados e o segredo JWT é derivado de forma efêmera. Reutilizar um refresh token já rotacionado revoga toda a família de tokens.
* Senhas de usuário com **Argon2id** (m=19 MiB, t=2, p=1, mínimo de 12 caracteres).
* **Força bruta:** 5 falhas por usuário+IP bloqueiam por 15 minutos. Usuário inexistente gasta o mesmo tempo de verificação.
* **API Keys com escopo** (`ord_sk_<prefixo>_<segredo>`): só o hash SHA-256 é armazenado. Podem ter escopo global ou por instância e expiração. **Nunca** executam ações que exigem MFA.
* **MFA (TOTP):** enviado em `X-Ord-OTP` a cada ação; `users.totp_last_step` impede reuso no mesmo passo de 30 s. Obrigatório para: `instance delete`, `backup restore`, `wipe`, `wipe-undo`, `stop --force`, `config set` de senhas, `PUT /v1/instances/{id}/config/mission` (CR-003), `POST /v1/instances/migrate/omega`, `auth create-key`, troca de senha/TOTP de outro usuário, `service.restart`, `service.stop` e parada do subsistema `liveness`.
* **RBAC por instância:** papéis `Owner`, `Admin`, `Moderator` e `Viewer` (matriz na §3.5). Cada rota `/v1` possui política explícita; um teste falha se alguma rota registrada ficar sem política.
* **Audit Log append-only** com cadeia de hash (§8.1).

### 3.5 Matriz RBAC [F2]

| Ação | Owner | Admin | Moderator | Viewer |
| :--- | :---: | :---: | :---: | :---: |
| Ver status, logs, jogadores | ✅ | ✅ | ✅ | ✅ |
| Console interativo: leitura (com IP/GUID `[redacted]` p/ Viewer) | ✅ | ✅ | ✅ | ✅ |
| Console interativo / `rcon send` (comandos, kick, ban) | ✅ | ✅ | ✅ | ❌ |
| start / stop / restart de instâncias | ✅ | ✅ | ✅ | ❌ |
| Ver status de serviços e subsistemas (`/ops/services`) | ✅ | ✅ | ❌ | ❌ |
| Reiniciar/parar `ToxicLoopZDaemon` (MFA) e controlar subsistemas | ✅ | ❌ | ❌ | ❌ |
| Gerenciar mods (`PUT /v1/instances/{id}/mods`, depot update/repair), configs, backups, agendamento SteamCMD | ✅ | ✅ | ❌ | ❌ |
| Troca de missão (`PUT /v1/instances/{id}/config/mission`, MFA) e Migração Omega (MFA) | ✅ | ✅ | ❌ | ❌ |
| Políticas operacionais globais (`PUT /v1/service/config`) | ✅ | ❌ | ❌ | ❌ |
| `backup restore`, *wipe*, *wipe-undo* (MFA) | ✅ | ✅ | ❌ | ❌ |
| Criar/excluir instância (MFA na exclusão) | ✅ | ❌ | ❌ | ❌ |
| Usuários, papéis, API keys, segredos | ✅ | ❌ | ❌ | ❌ |
| [F3] Ver conteúdo, validador e relatório de saúde da economia | ✅ | ✅ | ✅ | ✅ |
| [F3] Editar rascunho de conteúdo | ✅ | ✅ | ❌ | ❌ |
| [F3] Publicar, descartar ou reverter conteúdo | ✅ | ✅ | ❌ | ❌ |

### 3.6 Segredos e Modelo de Ameaça

* **Chave mestra (`AES-256-GCM`, 32 bytes)** protege senhas RCon, senhas do `serverDZ.cfg` e segredos TOTP em repouso. Fontes aceitas, em ordem:
  1. **Windows:** arquivo `config/master.key.dpapi`, protegido via DPAPI no escopo da **máquina** (com entropia própria do ToxicLoopZ) e ACL restrita a Administrators, SYSTEM, o dono e `NT SERVICE\ToxicLoopZDaemon` (leitura). Criado por `ordd secrets init`; cópia de segurança via `ordd secrets export`.
  2. **Linux [F4]:** `LoadCredential=` do systemd (`$CREDENTIALS_DIRECTORY/master.key`).
  3. `ORD_MASTER_KEY_FILE` (arquivo com ACL restrita a `0600` ou equivalente).
  4. `ORD_MASTER_KEY` (hex). **Permitido apenas com `ORD_ENV=development`.** Em produção o daemon recusa a inicialização (exit `3`).
* **Rotação:** `ordd secrets rotate-master-key` recifra todas as colunas `*_enc` das tabelas principais (`instances`, `instance_server_cfg`, `users`) em uma única transação. `config_revisions` não armazena segredos (§4.8).
* **ACLs no Windows:** `ordd service install` aplica ACL restrita (`D:P` sem herança, apenas Administrators, SYSTEM, OWNER RIGHTS e `NT SERVICE\ToxicLoopZDaemon`) à raiz `ORD_DATA_DIR`, às pastas configuradas fora dela e às pastas `battleye/` e `configs/` de cada instância.
* **DACL mínima para `restart-self` (Windows):** `ordd service install` concede exclusivamente `SERVICE_START | SERVICE_STOP | SERVICE_QUERY_STATUS` na DACL do objeto de serviço `ToxicLoopZDaemon` para o SID de `NT SERVICE\ToxicLoopZDaemon`, permitindo o reinício pela web sem elevar privilégios globais.
* **Conta de serviço:** o daemon roda como conta virtual `NT SERVICE\ToxicLoopZDaemon` (Windows) ou usuário `ord` sem shell (Linux). MUST NOT rodar como `LocalSystem`/`root`.
* **Firewall:** regras do Windows Firewall / `nftables` exigem privilégio elevado. São criadas por `ordd firewall sync`, executado de forma elevada pelo operador (ou durante `service install`). O daemon em execução só **verifica** e alerta sobre divergências.
* **Conta Steam:** SHOULD ser uma conta dedicada que possua o DayZ. A senha e o código Steam Guard transitam apenas em memória durante `ord steam auth` e MUST NOT aparecer em logs, auditoria (`metadata_json` registra só `{"user": "<steam_user>"}`) ou payloads de jobs.

---

## 4. Orquestração de Multi-Instâncias

### 4.1 Estrutura de Diretórios

```text
${ORD_DATA_DIR}/                             # Ex: C:\ToxicLoopZ ou /var/lib/toxicloopz
├── bin/
│   ├── ordd.exe
│   └── ord.exe
├── config/
│   ├── ord.toml
│   ├── master.key.dpapi                     # Chave mestra protegida por DPAPI (Windows)
│   └── tls/                                 # Certificados TLS / self-signed LAN [F2]
├── data/
│   └── ord.db                               # SQLite WAL
├── logs/
│   └── ordd.log                             # Logs estruturados JSON
├── maps/                                    # Imagens de mapa enviadas pelo operador [F3]
├── steamcmd/
│   └── steamcmd.exe
├── depot/
│   ├── cache/                               # force_install_dir do SteamCMD para Workshop (descartável)
│   │   └── steamapps/workshop/
│   │       ├── appworkshop_221100.acf       # Fonte autoritativa do timeupdated efetivamente baixado
│   │       └── content/221100/<id>/
│   └── mods/                                # Depósito versionado e IMUTÁVEL (gerenciado só pelo ordd)
│       ├── 1559212036/
│       │   ├── 1731004800/                  # versão = timeupdated lido do .acf
│       │   └── 1732400000/
│       └── local_server_tweaks/
│           └── sha256-3f9a.../              # versão = hash de conteúdo (mods locais)
└── instances/
    └── inst_chernarus_prod/
        ├── server/                          # Binários dedicados (AppID 223350 ou 1042420)
        │   ├── DayZServer_x64.exe
        │   ├── battleye/                    # Origem oficial do BEServer_x64.dll (atualizada pelo app_update)
        │   ├── keys/                        # Gerenciada 100% pelo ordd
        │   ├── mpmissions/
        │   │   ├── dayzOffline.chernarusplus/   # Template vanilla: o validate pode sobrescrever
        │   │   └── ord.chernarusplus/           # Missão da instância (clonada do template)
        │   │       └── storage_1/               # Persistência (storage_<instanceId>)
        │   ├── @CF -> <DATA_DIR>\depot\mods\1559212036\1732400000             (Junction, caminho ABSOLUTO)
        │   └── @Server_Tweaks -> <DATA_DIR>\depot\mods\local_server_tweaks\sha256-3f9a...
        ├── profiles/                        # .RPT, .ADM, script_*.log e configs JSON de mods
        ├── battleye/                        # -BEpath: BEServer_x64.dll (sincronizado pelo DayZ) + BEServer_x64.cfg (gerado)
        ├── configs/
        │   ├── serverDZ.cfg                 # Gerado a partir do banco
        │   └── launch_params.txt            # Só flags auxiliares, via -par= (ver §4.5)
        ├── keys_extra/                      # .bikey adicionais mantidos manualmente pelo admin
        ├── backups/                         # Snapshots .zip com manifest.json (§5.7)
        └── wipes/                           # Persistência movida em wipes reversíveis (§5.8)
```

**Regras de links:**

* **Windows:** NTFS Junctions (`CreateSymbolicLink` não é usado). Junctions **só aceitam alvo absoluto**, então mover `ORD_DATA_DIR` invalida todos os links. `ordd doctor` MUST detectar links quebrados e junctions legadas/órfãs apontando para `depot/mods`; `ord instance relink <slug>` ou `doctor --fix` os recria **apenas em instâncias paradas** (em instâncias rodando o `doctor` emite apenas `Warn`, preservando ADR-03). Pastas comuns e junctions manuais apontando para fora de `depot/mods` (`!IsManagedTarget`) são sempre preservadas.
* **Linux [F4]:** symlinks absolutos.
* **Nome físico da junction (v3.5):** na pasta `server\` da instância, o nome da junction é `@<NomeDoMod>` sanitizado via `depot.ResolveLinkNames` (para leitura rápida no Windows Explorer): remove `@` iniciais, translitera acentos, substitui espaços e caracteres proibidos do Windows/CLI por `_` (compatível com `^@[A-Za-z0-9_.\-]+$`), limita a `64` caracteres, evita dispositivos reservados Windows (`CON`, `PRN`, `AUX`, `NUL`, `COM1..9`, `LPT1..9`) e resolve colisões case-insensitive (NTFS) de forma determinística aplicando o sufixo `_<workshop_id>` a todos os colidentes (fallback para `@<workshop_id>` se vazio).
* **Referências internas preservadas:** banco `ord.db`, depósito físico (`depot/mods/<workshop_id>/<versão>`), API/CLI, `audit_logs`, `keys.Sync`, `content/catalog.go`, `updates` e snapshots/diffs em `settings` continuam **estritamente por `workshop_id`**.

### 4.2 Alocação Determinística de Portas

Cada instância recebe um `port_slot` inteiro (0, 1, 2, ...), único e atômico no banco. As portas são **derivadas** do slot:

```text
game_port  = ORD_PORT_BASE_GAME  + slot * ORD_PORT_STRIDE_GAME     (padrão 2302 + slot*100)
query_port = ORD_PORT_BASE_QUERY + slot * ORD_PORT_STRIDE_QUERY    (padrão 27016 + slot*10)
rcon_port  = game_port + ORD_PORT_RCON_OFFSET                      (padrão +8)
```

| Slot | Game Port (`-port`) | Faixa reservada do motor | Steam Query (`steamQueryPort`) | BattlEye RCon (`RConPort`) |
| :--- | :--- | :--- | :--- | :--- |
| **0** | `2302` | `2302-2306` | `27016` | `2310` |
| **1** | `2402` | `2402-2406` | `27026` | `2410` |
| **2** | `2502` | `2502-2506` | `27036` | `2510` |

* **Faixa reservada do motor:** `game_port ... game_port + 4`. O motor abre `P` e `P+2` em `0.0.0.0`; `P+1`, `P+3` e `P+4` ficam reservadas como margem. O RCon (`+8`) fica fora da faixa.
* **Porta `8766/UDP`:** não é aberta pelo DayZ atual; o ToxicLoopZ não a aloca.
* **Verificação empírica contínua:** após cada boot bem-sucedido, o daemon lista as portas UDP abertas pelo PID da instância (`GetExtendedUdpTable` no Windows, `/proc/net/udp{,6}` no Linux) e registra em log. Qualquer porta fora de `{faixa reservada, query_port, rcon_port}` gera `unexpected_port`. Se `rcon_port` aparecer em qualquer endereço diferente de `127.0.0.1`, emite alerta crítico `rcon_exposed`.
* **Validação na configuração e no boot:** recusa inicialização (exit `3`) em caso de sobreposição até `ORD_PORT_MAX_SLOTS`. Antes do boot, testa *bind* UDP e, se ocupada, falha com `port_in_use` nomeando PID e executável do dono.
* **Política de rede e Firewall (`ordd firewall sync`):**
  1. **Allow Inbound UDP** restrito a **porta + executável** (`DayZServer_x64.exe`) para `P`, `P+2` e `query_port`.
  2. **Block Inbound UDP** explícito em `rcon_port` (todos os perfis) como defesa em profundidade (S-8 confirmou que `RConIP 127.0.0.1` é respeitado).
  3. **Allow Inbound TCP** (`ToxicLoopZ painel web`) na porta da API restrito ao `ordd.exe` e `remoteip=localsubnet` quando `ORD_API_BIND` está fora do loopback.
  4. `ordd doctor` (`firewall_generic`) usa o objeto COM `HNetCfg.FwPolicy2` (sem elevação, ~0,5 s) para detectar regras Allow genéricas sem porta.

### 4.3 Depósito Versionado de Mods

**Fluxo de download (Steam):**

1. O SteamCMD baixa para `depot/cache/` (`force_install_dir depot/cache`, `workshop_download_item 221100 <id> validate`). Quando há múltiplos jobs `download_mod` elegíveis na fila, uma única sessão encadeia `+workshop_download_item 221100 <id> validate` por item via `RunWorkshopBatch` (§3.3). Em jobs de reparo (`repair = true`, via `POST /v1/mods/{mod}/repair`), o cache do item é limpo antes do `validate`, a republicação preserva versões usadas por instâncias ativas (ADR-03) e o relink pós-reparo roda apenas em instâncias paradas.
2. Concluído o download, o daemon lê o `timeupdated` **efetivamente gravado** pelo SteamCMD em `depot/cache/steamapps/workshop/appworkshop_221100.acf`. **Esse valor é a versão.** Se já existir em `mod_versions`, é idempotente.
3. O daemon **copia** o conteúdo para `depot/mods/<id>/<timeupdated>.tmp/`, calcula `content_hash` e tamanho, indexa os `.bikey` e faz `rename` atômico para `depot/mods/<id>/<timeupdated>/`. Hardlinks a partir do cache são **proibidos** (⚠ Spike S-5).
4. Registra a linha em `mod_versions` com `status = 'ready'` e atualiza `mods.remote_updated_at = max(remote_updated_at, timeupdated * 1000)`.

**Normalização de *case* (Linux) [F4]:** ao publicar no depot em host Linux, renomeia a árvore para minúsculas e falha (`case_collision`) se houver colisão.

**Coleções, dependências e mods locais:** `ord mod add` expande coleções via `ISteamRemoteStorage/GetCollectionDetails` com confirmação; itens obrigatórios da página web geram apenas alerta. `ord mod import-local` (ou `POST /v1/mods/local`) copia para `depot/mods/local_<slug>/sha256-<hash>/`.

**Troca de versão e GC:** a junction física `@<NomeDoMod>` em `server\` só muda com a instância parada (migrando automaticamente eventuais links legados `@<id>`). Versões sem referência fora das `ORD_DEPOT_KEEP_VERSIONS` mais recentes viram `gc_pending` e são removidas por `ord depot gc` (ou rotina diária).

### 4.4 Missão da Instância

* Na criação, clona `server/mpmissions/<mission_template>/` para `server/mpmissions/ord.<mapa>/` e grava o hash dos arquivos do template.
* `serverDZ.cfg` aponta `template = "ord.<mapa>";`. Após `app_update`, mudanças no template vanilla emitem `mission_template_changed` (sem merge automático).
* Persistência: `server/mpmissions/<mission_folder>/storage_<instanceId>/`.
* `ordd doctor` alerta quando `db/messages.xml` contém entradas de shutdown/restart concorrentes.

### 4.5 Parâmetros de Inicialização

**Estratégia híbrida (S-1 resolvido):**

| Classe | Onde vai | Parâmetros |
| :--- | :--- | :--- |
| **Estruturais** | **Linha de comando principal** (`argv`) | `-config=`, `-port=`, `-profiles=`, `-BEpath=`, `-mod=`, `-serverMod=`, `-cpuCount=`, `-limitFPS=` |
| **Flags auxiliares** | `configs/launch_params.txt` (`-par=`) | `-doLogs`, `-adminLog`, `-netLog`, `-freezeCheck` e demais itens de `extra_cli_flags_json` |

* `extra_cli_flags_json` MUST rejeitar (exit `2`) qualquer flag estrutural, com `=` contendo caminho/porta, `-par` e `-mission` (`-mission=` entra em modo de teste e encerra o servidor em 10 s).
* Validar limite de 32 767 caracteres do `CreateProcessW` (exit `6`). Working directory: `<root>\server`. No boot (`prepare.go`), `-mod=` e `-serverMod=` recebem os nomes físicos sanitizados `@<NomeDoMod>` resolvidos por `depot.ResolveLinkNames` (compatíveis com `^@[A-Za-z0-9_.\-]+$`).
* `mod reorder` e `PUT /v1/instances/{id}/mods` atualizam `load_order` em **duas fases** na mesma transação (`-load_order`, depois `1..N`).

### 4.6 BattlEye

Antes de cada boot:

1. **Verificar** (não copiar) que `server/battleye/BEServer_x64.dll` existe. Se faltar, recusar o boot com `battleye_init`. O próprio DayZ sincroniza a DLL para o `-BEpath` no boot (S-4 resolvido). O daemon registra SHA-256 e `TimeDateStamp` PE das duas cópias para diagnóstico.
2. Remover arquivos órfãos `BEServer_x64_active_*.cfg` em `<root>/battleye/`.
3. Regerar `BEServer_x64.cfg` com `RConPassword`, `RConIP 127.0.0.1`, `RConPort <explícito>` e `RestrictRCon 0`.

### 4.7 Sincronização de `.bikey`

Em todo boot ou `apply_update`: limpar `server/keys/` preservando `dayz.bikey`, copiar os `.bikey` validados (sem separadores nem `..`) dos mods habilitados com `copy_keys = 1`, copiar `<root>/keys_extra/` e abortar com `bikey_conflict` se houver colisão de nome com hash diferente.

### 4.8 Alterações de Configuração e Histórico

**Nada é escrito nos arquivos de uma instância em execução.**

* Mudanças vão só para o banco (`config_pending_restart = 1` se rodando). Operações em disco com instância rodando são recusadas (exit `9` / `409 Conflict`).
* **Histórico (`config_revisions`):** snapshot JSON completo sem `*_enc` nem valores derivados de senhas. Guarda apenas `has_password` e os contadores `rcon_password_ver`, `password_ver` e `admin_password_ver`. `config restore` preserva sempre as senhas atuais e trata mods Steam coletados pelo GC (re-enfileirando `download_mod`) ou recusa (exit `9`) se um mod `local` estiver ausente.
* Retenção: últimas `ORD_CONFIG_HISTORY_MAX` (padrão `100`) revisões por instância.

---

## 5. Fluxos de Deploy, Atualização e Saúde

### 5.1 Detecção de Atualizações

* **Mods:** checagem em lote a cada `15m` via `ISteamRemoteStorage/GetPublishedFileDetails/v1/` (sem API key). `time_updated` convertido para ms na borda; versão final sempre lida do `.acf`.
* **Servidor:** checagem a cada `30m` via `steamcmd +login <ORD_STEAM_USER> +app_info_update 1 +app_info_print <app_id> +quit` (`+app_info_update 1` obrigatório).
* **Autenticação:** `ORD_STEAM_USER` é obrigatória para deploy, update de servidor (`223350`/`1042420`) e download de mods Workshop (`221100`); login anônimo retorna `No subscription` (validado em W4.3). `ord steam auth` aceita apenas a conta configurada em `ORD_STEAM_USER`.
* **Retentativas:** até `ORD_STEAMCMD_RETRIES` com backoff exponencial; prompts de Steam Guard ou senha encerram o processo imediatamente (`steam_guard_required` / `auth_required`).

### 5.2 Política de Rollout

| `update_mode` | Mod `servermod` | Mod `mod` ou update do servidor |
| :--- | :--- | :--- |
| `immediate` | Aplica assim que o download termina. | Aplica assim que o download termina. |
| `scheduled` | Aguarda a próxima janela de `restart_cron`. | Aguarda a janela **ou** `ORD_CLIENT_UPDATE_MAX_DELAY` (padrão `30m`), o que vier primeiro. |
| `manual` | Não aplica (`update_available`). | Não aplica (`client_mismatch_risk` + alerta). |

### 5.3 Pipeline de Aplicação Segura (`apply_update`)

1. Pré-condições: versões de mods `ready` no depósito.
2. Avisos progressivos (RCon `say -1`) conforme `shutdown_warn_mins_json`; `#lock` aos 60 s.
3. Kick opcional nos últimos 10 s (`kick_before_shutdown = 1`).
4. `#shutdown` + watchdog até `ORD_SHUTDOWN_TIMEOUT_SEC` (`90s`, faixa `30–240`). Sem RCon em instância saudável -> aborta update (`rcon_unavailable`).
5. Backup `pre_update` consistente (`backup_before_upd = 1`).
6. Com a instância parada: `app_update <app_id> validate` urgente (`priority = 1`) se houver update de servidor; atualização de junctions e `.bikey`; aplicação de rascunho `pending_publish` [F3]; regeneração de `serverDZ.cfg`, `BEServer_x64.cfg` e `launch_params.txt`.
7. Boot + health check (§5.5).

### 5.4 Deploy de Nova Instância

Valida slug, reserva `port_slot`, provisiona diretórios com ACLs (§3.6), enfileira `deploy` com `+login <ORD_STEAM_USER>`, clona a missão no primeiro deploy, verifica `server/battleye/BEServer_x64.dll`, gera senha RCon aleatória (24 chars) e `passwordAdmin` (ou usa `--admin-password-stdin`), e conclui em `stopped`.

### 5.5 Health Check, Liveness e Crash Loop

* **Readiness:** inspeciona `.RPT`/`script_*.log`/`crash_*.log` por `ORD_RPT_INSPECT_SEC` (`60s`). Instância vira `running` somente quando **A2S responde e o handshake RCon é aceito** dentro de `ready_timeout_sec` (padrão `ORD_READY_TIMEOUT_SEC = 600`, calibrado no S-6). Grava `instances.last_ready_ms` e alerta quando ultrapassa 70% do prazo.
* **Código de saída:** `DayZServer_x64.exe` sai com `0xFFFFFFFF` (-1) mesmo após `#shutdown` limpo; a classificação usa contexto + linha `Termination successfully completed` no `.RPT`.
* **Liveness:** A2S a cada `30s`; `4` falhas consecutivas + RCon sem resposta -> `frozen` -> encerramento forçado permitido.
* **Crash loop:** `crash_count >= ORD_CRASH_LOOP_MAX` (`3`) -> `crash_loop`, `restart_paused = 1`. 10 min estável zera `crash_count`.

#### 5.5.1 Diagnóstico de Falha de Boot (`bootdiag`)

Classifica falhas em `missing_addon`, `unsigned_pbo`, `port_in_use`, `server_cfg_syntax`, `economy_load`, `script_compile`, `battleye_init` ou `unknown`, sempre anexando até 20 linhas brutas do log em `instances.last_boot_failure_json`.

#### 5.5.2 Restart Inteligente

* `restart_when_empty = 1`: adia restarts agendados enquanto houver jogadores no A2S até `restart_max_defer_min` (`60`). Nunca adia rollouts de mods `mod` ou updates de servidor.
* `mem_restart_mb`: monitora `PrivateUsage` (Windows) / `RssAnon` (Linux); acima do limite por 5 min seguidos dispara restart gracioso com auditoria `instance.mem_restart`.

### 5.6 Parada Manual (`instance stop`)

Fluxo gracioso padrão; `--force-after <dur>` exige `dur >= ORD_SHUTDOWN_TIMEOUT_SEC` (exit `2` abaixo); `--force` exige confirmação/`--yes` e MFA em acesso remoto.

### 5.7 Backups

Tipos: `pre_update`, `pre_restore`, `manual`, `manual --online` (`best_effort`), `scheduled`. Formato `zip` com `manifest.json` (SHA-256 por entrada), excluindo `*.RPT`, `*.log`, `*.ADM`, `*.mdmp`, `*.bidmp`. Restore exige instância parada, MFA, cria `pre_restore` antes e valida todos os hashes em área temporária antes da troca.

### 5.8 Wipe Reversível

Move persistência para `<root>/wipes/<AAAAMMDD-HHMMSS>-<sufixo>/`: `full` (toda `storage_<n>/`) ou `world` (preservando `players.db*`, incluindo `-wal`, `-shm`, `-journal`). `wipe-undo` exige instância parada, `boots_after = 0` e `undone_at IS NULL`, restaurando exatamente para `storage_rel_path`.

### 5.9 Limpeza de Disco

Remove logs > `ORD_LOG_RETENTION_DAYS` (`14`, mantendo o mais recente de cada tipo), crash dumps (`*.mdmp`, `*.bidmp`, `crash_*.log`) e wipes > `ORD_WIPE_RETENTION_DAYS` (`30`, mantendo o mais recente). Suporta `--dry-run`.

---

## 6. Convenções de CLI (`ordd` e `ord`)

Padrão **POSIX/GNU (`<binário> <recurso> <ação> [argumentos] [flags]`)**. Dados em `stdout`; logs/avisos em `stderr`. Tabelas em TTY; JSON/NDJSON quando redirecionado ou com `--json`.

### 6.1 Flags Globais

`-c, --config <path>` · `--data-dir <path>` · `--api-url <url>` · `--json` · `-q, --quiet` · `--log-level <debug|info|warn|error>` · `--version` · `-h, --help`.

### 6.2 Subcomandos do Daemon (`ordd`)

```bash
ordd run                              # Daemon em primeiro plano (SCM/systemd)
ordd service install                  # Registra serviço (conta virtual, PRESHUTDOWN, DACL restart-self, ACLs) + firewall sync
ordd service uninstall
ordd service status
ordd service restart                  # Reinicia ToxicLoopZDaemon preservando instâncias DayZ
ordd doctor [--fix]                   # Diagnóstico completo (incl. data_dir_acl, firewall_generic, subsystems_paused)
ordd migrate up
ordd secrets init                     # Gera/migra a chave mestra para DPAPI / arquivo
ordd secrets export --out <arq> --yes # Exporta cópia de segurança em hex com ACL restrita (nunca em stdout)
ordd secrets rotate-master-key --yes  # Recifra colunas *_enc (exige daemon parado; suporta --resume)
ordd tls self-signed [--force]        # Gera certificado ECDSA P-256 para acesso LAN HTTPS
ordd firewall sync [--dry-run]        # Elevado: alinha regras Allow (jogo/painel LAN) e Block Inbound (RCon)
ordd auth init-owner --username <u> [--password-stdin]   # [F2] Primeiro Owner + TOTP
ordd auth user-add --username <u> [--password-stdin] [--totp=false]  # [F2]
ordd auth role <username> <owner|admin|moderator|viewer|none> [--instance <slug>]  # [F2]
ordd auth create-key --name ci [--role viewer|moderator|admin] [--instance <slug>] [--expires 90d]  # [F2]
```

*(Subcomando interno oculto: `ordd service restart-self --wait-pid <pid>`, invocado pelo daemon em `POST /v1/service/restart`.)*

### 6.3 Subcomandos da CLI Administrativa (`ord`)

```bash
# Ciclo de vida de instâncias
ord instance list [--status running]
ord instance create <slug> --name "Chernarus #1" --map chernarusplus \
       [--template dayzOffline.chernarusplus] [--branch stable|experimental] [--max-players 60] \
       [--admin-password-stdin] [--wait]
ord instance deploy <slug> [--wait]
ord instance inspect <slug> [--json]
ord instance start <slug>
ord instance stop <slug> [--warn-mins 10,5,1] [--force-after 120s] [--force --yes]
ord instance restart <slug> [--reason "Manutenção programada"]
ord instance relink <slug>
ord instance delete <slug> [--purge-files] --yes
ord instance logs <slug> [--type rpt|script|crash|adm] [-f|--follow] [--lines 200]
ord instance config get <slug> [<chave>]
ord instance config set <slug> <chave>=<valor>
ord instance config history <slug>
ord instance config diff <slug> <rev> [<rev2>]
ord instance config restore <slug> <rev>
ord instance wipe <slug> --mode full|world --yes
ord instance wipe-undo <slug> --yes
ord instance cleanup <slug> [--logs] [--dumps] [--wipes] [--dry-run]

# Mods e Depósito
ord mod list <slug>
ord mod add <slug> <workshop_id|url|collection> --type mod|servermod [--order <n>] [--keys|--no-keys]
ord mod import-local <local_slug> --path <dir> [--name "..."]
ord mod attach-local <slug> <local_slug> --type mod|servermod [--order <n>]
ord mod remove <slug> <workshop_id>
ord mod reorder <slug> --type mod|servermod --ids 1559212036,1564026768
ord mod pin <slug> <workshop_id> [--version <v>]
ord mod unpin <slug> <workshop_id>
ord mod versions <workshop_id>
ord mod check [--slug <slug>]
ord mod sync <slug> [--immediate]
ord depot status
ord depot gc [--dry-run] --yes

# Backups, RCon e SteamCMD
ord backup create <slug> [--label pre_wipe] [--online]
ord backup list <slug>
ord backup restore <slug> <backup_id> --yes
ord rcon send <slug> "<comando>"
ord steam auth [--user <steam_user>] [--password-stdin]
ord steam queue list
ord steam queue watch <job_id>
ord steam queue cancel <job_id>

# Editor de Conteúdo [F3]
ord content status|validate|fix|diff|publish|discard|history|revert <slug> ...
```

### 6.4 Códigos de Saída

| Código | Constante | Significado |
| :--- | :--- | :--- |
| `0` | `EXIT_OK` | Sucesso. |
| `1` | `EXIT_ERROR` | Erro interno ou falha inesperada. |
| `2` | `EXIT_USAGE` | Flags inválidas, argumentos ausentes ou valor fora do permitido. |
| `3` | `EXIT_CONFIG` | Falha de configuração, chave mestra ausente/inválida, timeouts fora da faixa ou sobreposição de portas. |
| `4` | `EXIT_DAEMON_UNREACHABLE` | `ordd` offline ou falha de conexão. |
| `5` | `EXIT_AUTH` | Token expirado, API Key inválida, MFA pendente ou RBAC negado. |
| `6` | `EXIT_CONFLICT` | Slug duplicado, porta ocupada, instância em execução, colisão `.bikey`, conflito `base_sha256`/`draft_rev`, linha de comando longa demais. |
| `7` | `EXIT_STEAMCMD` | Falha no SteamCMD após retentativas, Steam Guard requerido ou erro na Steam Web API. |
| `8` | `EXIT_SHUTDOWN_TIMEOUT` | Instância não respondeu ao `#shutdown` dentro do timeout. |
| `9` | `EXIT_PRECONDITION` | Pré-condição não atendida (instância precisa estar parada, RCon indisponível, falta elevação, `ORD_STEAM_USER` ausente, wipe inválido). |

---

## 7. Configuração e Variáveis de Ambiente (`ORD_*`)

### 7.1 Precedência

1. Flags de linha de comando
2. Variáveis de ambiente `ORD_*`
3. `ord.toml` (`ORD_CONFIG_FILE` ou `${ORD_DATA_DIR}/config/ord.toml`)
4. Padrões embutidos

### 7.2 Catálogo

| Variável | Tipo | Padrão | Obrigatória | Sensível | Descrição |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `ORD_ENV` | string | `production` | Não | Não | `development` ou `production`. |
| `ORD_DATA_DIR` | path | `C:\ToxicLoopZ` / `/var/lib/toxicloopz` | Não | Não | Raiz de dados. |
| `ORD_CONFIG_FILE` | path | `${ORD_DATA_DIR}/config/ord.toml` | Não | Não | Arquivo de configuração. |
| `ORD_DB_PATH` | path | `${ORD_DATA_DIR}/data/ord.db` | Não | Não | SQLite WAL. |
| `ORD_STEAMCMD_PATH` | path | `${ORD_DATA_DIR}/steamcmd/steamcmd.exe` | Não | Não | Binário do SteamCMD. |
| `ORD_DEPOT_DIR` | path | `${ORD_DATA_DIR}/depot` | Não | Não | Cache e depósito versionado. |
| `ORD_INSTANCES_DIR` | path | `${ORD_DATA_DIR}/instances` | Não | Não | Diretório pai das instâncias. |
| `ORD_API_BIND` | string | `127.0.0.1:8740` | Não | Não | Escuta HTTP/WS [F2]. Fora do loopback exige TLS. |
| `ORD_API_PUBLIC_URL` | url | *(vazio)* | Não | Não | URL pública [F2]. |
| `ORD_CORS_ORIGINS` | csv | *(vazio)* | Não | Não | Só em `ORD_ENV=development`. |
| `ORD_TLS_CERT_FILE` | path | *(vazio)* | Não | Não | Certificado TLS [F2]. |
| `ORD_TLS_KEY_FILE` | path | *(vazio)* | Não | Sim | Chave TLS [F2]. |
| `ORD_PORT_BASE_GAME` | int | `2302` | Não | Não | Game Port do slot 0. |
| `ORD_PORT_STRIDE_GAME` | int | `100` | Não | Não | Incremento da Game Port por slot. |
| `ORD_PORT_BASE_QUERY` | int | `27016` | Não | Não | Query Port do slot 0. |
| `ORD_PORT_STRIDE_QUERY` | int | `10` | Não | Não | Incremento da Query Port por slot. |
| `ORD_PORT_RCON_OFFSET` | int | `8` | Não | Não | `rcon_port = game_port + offset`. |
| `ORD_PORT_MAX_SLOTS` | int | `20` | Não | Não | Limite de slots para validação de sobreposição. |
| `ORD_MASTER_KEY_FILE` | path | *(vazio)* | Não¹ | Não | Arquivo com chave mestra. |
| `ORD_MASTER_KEY` | hex(64) | *(vazio)* | Não¹ | **Sim** | Só aceito com `ORD_ENV=development`. |
| `ORD_JWT_SECRET` | string | *(nenhum)* | **Sim [F2]** | **Sim** | HMAC-SHA256, mín. 32 bytes. |
| `ORD_JWT_ACCESS_TTL` | duration | `15m` | Não | Não | Access Token. |
| `ORD_JWT_REFRESH_TTL` | duration | `168h` | Não | Não | Refresh Token. |
| `ORD_CLI_API_KEY` | string | *(vazio)* | Não | **Sim** | Autenticação da CLI em acesso remoto/CI [F2]. |
| `ORD_STEAM_USER` | string | *(vazio)* | **Sim²** | Não | Conta Steam proprietária do DayZ (exigida para servidor dedicado e Workshop). |
| `ORD_STEAM_API_KEY` | string | *(vazio)* | Não | **Sim** | Opcional. |
| `ORD_MOD_CHECK_INTERVAL` | duration | `15m` | Não | Não | Checagem em lote da Steam Web API. |
| `ORD_SERVER_CHECK_INTERVAL` | duration | `30m` | Não | Não | Checagem de `buildid`. |
| `ORD_STEAMCMD_RETRIES` | int | `3` | Não | Não | Retentativas com backoff exponencial. |
| `ORD_CLIENT_UPDATE_MAX_DELAY` | duration | `30m` | Não | Não | Atraso máximo de rollout para mods `mod` e updates do servidor em modo `scheduled`. |
| `ORD_DEPOT_KEEP_VERSIONS` | int | `2` | Não | Não | Versões mais recentes mantidas por mod mesmo sem referência. |
| `ORD_SHUTDOWN_TIMEOUT_SEC` | int | `90` | Não | Não | Faixa válida `30–240`; fora dela -> exit `3`. |
| `ORD_RPT_INSPECT_SEC` | int | `60` | Não | Não | Janela de inspeção de logs após o boot. |
| `ORD_READY_TIMEOUT_SEC` | int | `600` | Não | Não | Prazo padrão para A2S + RCon responderem (S-6). |
| `ORD_LIVENESS_INTERVAL_SEC` | int | `30` | Não | Não | Intervalo da probe A2S. |
| `ORD_LIVENESS_FAILURES` | int | `4` | Não | Não | Falhas consecutivas para `frozen`. |
| `ORD_CRASH_LOOP_MAX` | int | `3` | Não | Não | Falhas consecutivas antes de `crash_loop`. |
| `ORD_BACKUP_RETENTION_DEFAULT` | int | `15` | Não | Não | Retenção padrão por tipo de backup. |
| `ORD_WIPE_RETENTION_DAYS` | int | `30` | Não | Não | Idade máxima dos snapshots de wipe. |
| `ORD_LOG_RETENTION_DAYS` | int | `14` | Não | Não | Idade máxima de logs na limpeza. |
| `ORD_CONFIG_HISTORY_MAX` | int | `100` | Não | Não | Revisões de configuração por instância. |
| `ORD_CONTENT_HISTORY_MAX` | int | `50` | Não | Não | [F3] Lotes de publicação (`applied`) por instância. |
| `ORD_CONTENT_MAX_FILE_MB` | int | `50` | Não | Não | [F3] Tamanho máximo de arquivo editável. |
| `ORD_DISCORD_WEBHOOK_URL` | url | *(vazio)* | Não | **Sim** | Alertas Discord (`https://discord.com/api/webhooks/...`) [F2]. |
| `ORD_LOG_LEVEL` | string | `info` | Não | Não | `debug`, `info`, `warn`, `error`. |
| `ORD_LOG_FORMAT` | string | `json` | Não | Não | `json` ou `console`. |

> ¹ Em produção, a chave mestra MUST vir de DPAPI (Windows), `LoadCredential` (Linux) ou `ORD_MASTER_KEY_FILE`. Sem nenhuma fonte válida -> exit `3`.
>
> ² Obrigatória para criar/deployar instâncias (`223350`/`1042420`), atualizar o servidor e baixar mods Workshop (`221100`), pois o login anônimo retorna `No subscription` (W4.3). A senha **nunca** é armazenada; use `ord steam auth`.

---

## 8. Modelagem de Dados

**Convenções:** todos os timestamps são `INTEGER` em **epoch milissegundos UTC**. Campos `*_enc` usam AES-256-GCM (`base64(nonce || ciphertext || tag)`).

### 8.1 Esquema (`ord.db` — SQLite WAL, alinhado às migrações `00001`–`00006`)

```sql
-- Pragmas aplicados POR CONEXÃO via DSN (§2.4):
--   journal_mode=WAL, foreign_keys=1, busy_timeout=5000, synchronous=NORMAL
--   pool de escrita: _txlock=immediate

CREATE TABLE instances (
    id                      TEXT PRIMARY KEY,                     -- slug: ^[a-z0-9_]{3,40}$
    name                    TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'stopped'
                            CHECK (status IN ('stopped','starting','running','stopping',
                                              'updating','crashed','crash_loop','frozen')),
    desired_state           TEXT NOT NULL DEFAULT 'stopped'
                            CHECK (desired_state IN ('running','stopped')),
    auto_restart            INTEGER NOT NULL DEFAULT 0 CHECK (auto_restart IN (0, 1)), -- migração 00005
    restart_paused          INTEGER NOT NULL DEFAULT 0,
    crash_count             INTEGER NOT NULL DEFAULT 0,
    config_pending_restart  INTEGER NOT NULL DEFAULT 0,
    last_boot_failure_json  TEXT,

    pid                     INTEGER,
    pid_started_at          INTEGER,
    pid_executable_path     TEXT,

    server_app_id           INTEGER NOT NULL DEFAULT 223350 CHECK (server_app_id IN (223350, 1042420)),
    server_build_id         TEXT,

    root_path               TEXT NOT NULL UNIQUE,
    mission_template        TEXT NOT NULL DEFAULT 'dayzOffline.chernarusplus',
    mission_folder          TEXT NOT NULL,
    mission_template_hash   TEXT,

    port_slot               INTEGER NOT NULL UNIQUE,
    game_port               INTEGER NOT NULL UNIQUE,
    query_port              INTEGER NOT NULL UNIQUE,
    rcon_port               INTEGER NOT NULL UNIQUE,
    rcon_password_enc       TEXT NOT NULL,
    rcon_password_ver       INTEGER NOT NULL DEFAULT 1,

    cpu_count               INTEGER NOT NULL DEFAULT 4,
    limit_fps               INTEGER NOT NULL DEFAULT 200,
    cpu_affinity_mask       TEXT,
    extra_cli_flags_json    TEXT NOT NULL DEFAULT '["-doLogs","-adminLog","-netLog","-freezeCheck"]',

    auto_update_server      INTEGER NOT NULL DEFAULT 0,
    auto_update_mods        INTEGER NOT NULL DEFAULT 1,
    update_mode             TEXT NOT NULL DEFAULT 'scheduled'
                            CHECK (update_mode IN ('immediate','scheduled','manual')),
    restart_cron            TEXT DEFAULT '0 */6 * * *',
    shutdown_warn_mins_json TEXT NOT NULL DEFAULT '[10,5,1]',
    kick_before_shutdown    INTEGER NOT NULL DEFAULT 0,
    backup_before_upd       INTEGER NOT NULL DEFAULT 1,
    backup_retention        INTEGER NOT NULL DEFAULT 15,
    backup_cron             TEXT,
    ready_timeout_sec       INTEGER,
    last_ready_ms           INTEGER,
    restart_when_empty      INTEGER NOT NULL DEFAULT 0,
    restart_max_defer_min   INTEGER NOT NULL DEFAULT 60,
    mem_restart_mb          INTEGER,

    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL
);

CREATE TABLE instance_server_cfg (
    instance_id             TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
    hostname                TEXT NOT NULL,
    password_enc            TEXT,
    admin_password_enc      TEXT NOT NULL,
    password_ver            INTEGER NOT NULL DEFAULT 0,
    admin_password_ver      INTEGER NOT NULL DEFAULT 1,
    max_players             INTEGER NOT NULL DEFAULT 60,
    instance_id_cfg         INTEGER NOT NULL DEFAULT 1,
    verify_signatures       INTEGER NOT NULL DEFAULT 2,
    disable_3rd_person      INTEGER NOT NULL DEFAULT 0,
    disable_crosshair       INTEGER NOT NULL DEFAULT 0,
    server_time             TEXT NOT NULL DEFAULT 'SystemTime',
    server_time_accel       REAL NOT NULL DEFAULT 1,
    server_night_accel      REAL NOT NULL DEFAULT 1,
    extra_json              TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE mods (
    workshop_id             TEXT PRIMARY KEY,
    name                    TEXT NOT NULL,
    source                  TEXT NOT NULL DEFAULT 'steam' CHECK (source IN ('steam','local')),
    local_source_path       TEXT,
    remote_updated_at       INTEGER NOT NULL DEFAULT 0,
    remote_status           TEXT NOT NULL DEFAULT 'ok'
                            CHECK (remote_status IN ('ok','removed','private','error')),
    last_checked_at         INTEGER,
    CHECK (source = 'steam' OR local_source_path IS NOT NULL),
    CHECK ((source = 'local') = (workshop_id LIKE 'local\_%' ESCAPE '\'))
);

CREATE TABLE mod_versions (
    workshop_id             TEXT NOT NULL REFERENCES mods(workshop_id) ON DELETE RESTRICT,
    version                 TEXT NOT NULL,
    path                    TEXT NOT NULL UNIQUE,
    size_bytes              INTEGER NOT NULL,
    content_hash            TEXT NOT NULL,
    bikeys_json             TEXT NOT NULL DEFAULT '[]',
    status                  TEXT NOT NULL DEFAULT 'ready' CHECK (status IN ('ready','gc_pending')),
    installed_at            INTEGER NOT NULL,
    PRIMARY KEY (workshop_id, version)
);

CREATE TABLE instance_mods (
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    workshop_id             TEXT NOT NULL REFERENCES mods(workshop_id) ON DELETE RESTRICT,
    mod_type                TEXT NOT NULL CHECK (mod_type IN ('mod','servermod')),
    load_order              INTEGER NOT NULL,
    enabled                 INTEGER NOT NULL DEFAULT 1,
    copy_keys               INTEGER NOT NULL,
    auto_update             INTEGER NOT NULL DEFAULT 1,
    active_version          TEXT,
    pinned_version          TEXT,
    PRIMARY KEY (instance_id, workshop_id),
    UNIQUE (instance_id, mod_type, load_order),
    FOREIGN KEY (workshop_id, active_version) REFERENCES mod_versions(workshop_id, version),
    FOREIGN KEY (workshop_id, pinned_version) REFERENCES mod_versions(workshop_id, version)
);

CREATE TABLE jobs (
    seq                     INTEGER PRIMARY KEY AUTOINCREMENT,
    id                      TEXT NOT NULL UNIQUE,
    queue                   TEXT NOT NULL CHECK (queue IN ('steamcmd','instance')),
    instance_id             TEXT REFERENCES instances(id) ON DELETE SET NULL,
    job_type                TEXT NOT NULL CHECK (job_type IN (
                                'deploy','update_server','download_mod',
                                'apply_update','start','stop','restart',
                                'backup','restore','wipe','wipe_undo','cleanup',
                                'content_publish')),
    status                  TEXT NOT NULL DEFAULT 'queued'
                            CHECK (status IN ('queued','running','completed','failed','cancelled')),
    priority                INTEGER NOT NULL DEFAULT 0 CHECK (priority IN (0, 1)),
    attempt                 INTEGER NOT NULL DEFAULT 0,
    progress_pct            INTEGER,
    payload_json            TEXT NOT NULL DEFAULT '{}',
    error_message           TEXT,
    requested_by            TEXT NOT NULL,
    created_at              INTEGER NOT NULL,
    started_at              INTEGER,
    finished_at             INTEGER,
    CHECK (
      (queue = 'steamcmd' AND job_type IN ('deploy','update_server','download_mod'))
      OR
      (queue = 'instance' AND job_type IN ('apply_update','start','stop','restart','backup','restore','wipe','wipe_undo','cleanup','content_publish')
       AND (instance_id IS NOT NULL OR status IN ('completed','failed','cancelled')))
    )
);
CREATE INDEX idx_jobs_queue ON jobs (queue, status, priority DESC, seq);
CREATE INDEX idx_jobs_instance ON jobs (instance_id, status, seq);

CREATE TABLE backups (
    id                      TEXT PRIMARY KEY,
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    kind                    TEXT NOT NULL CHECK (kind IN ('pre_update','pre_restore','manual','scheduled')),
    consistency             TEXT NOT NULL CHECK (consistency IN ('consistent','best_effort')),
    label                   TEXT,
    path                    TEXT NOT NULL UNIQUE,
    size_bytes              INTEGER NOT NULL,
    sha256                  TEXT NOT NULL,
    manifest_json           TEXT NOT NULL,
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL
);

CREATE TABLE wipes (
    id                      TEXT PRIMARY KEY,
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    mode                    TEXT NOT NULL CHECK (mode IN ('full','world')),
    storage_rel_path        TEXT NOT NULL,
    path                    TEXT NOT NULL UNIQUE,
    size_bytes              INTEGER NOT NULL,
    boots_after             INTEGER NOT NULL DEFAULT 0,
    undone_at               INTEGER,
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL
);

CREATE TABLE config_revisions (
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    rev                     INTEGER NOT NULL,
    snapshot_json           TEXT NOT NULL,
    reason                  TEXT,
    restored_from_rev       INTEGER,
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL,
    PRIMARY KEY (instance_id, rev)
);

-- ============================================================
-- Editor de Conteúdo [F3] (§13) — inclui migrações 00003 e 00004
-- ============================================================
CREATE TABLE content_drafts (
    instance_id             TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
    draft_rev               INTEGER NOT NULL DEFAULT 0,
    status                  TEXT NOT NULL DEFAULT 'editing'
                            CHECK (status IN ('editing','pending_publish','conflict')),
    validation_json         TEXT,
    enable_gameplay_file    INTEGER NOT NULL DEFAULT 0,
    updated_by              TEXT,
    updated_at              INTEGER NOT NULL
);

CREATE TABLE content_draft_files (
    instance_id             TEXT NOT NULL REFERENCES content_drafts(instance_id) ON DELETE CASCADE,
    rel_path                TEXT NOT NULL,
    base_sha256             TEXT,
    base_content            BLOB,                                 -- migração 00003: gzip do conteúdo-base para diff 3-vias
    new_content             BLOB,
    updated_by              TEXT NOT NULL,
    updated_at              INTEGER NOT NULL,
    PRIMARY KEY (instance_id, rel_path)
);

CREATE TABLE content_revisions (
    id                      TEXT PRIMARY KEY,
    batch_id                TEXT NOT NULL,
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    rel_path                TEXT NOT NULL,
    content_encoding        TEXT NOT NULL DEFAULT 'gzip' CHECK (content_encoding IN ('gzip','identity')),
    previous_content        BLOB,
    published_sha256        TEXT,
    published_by            TEXT NOT NULL,
    published_at            INTEGER NOT NULL
);
CREATE INDEX idx_content_revisions ON content_revisions (instance_id, rel_path, published_at);
CREATE INDEX idx_content_revisions_batch ON content_revisions (instance_id, batch_id);

CREATE TABLE content_batches (
    batch_id                TEXT PRIMARY KEY,
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    status                  TEXT NOT NULL DEFAULT 'applying'
                            CHECK (status IN ('applying','applied','rolled_back')),
    trigger                 TEXT NOT NULL CHECK (trigger IN ('manual','restart','boot')),
    file_count              INTEGER NOT NULL,
    published_by            TEXT NOT NULL,
    created_at              INTEGER NOT NULL,
    finished_at             INTEGER
);
CREATE INDEX idx_content_batches_status ON content_batches (status);

CREATE TABLE map_settings (                                       -- migração 00004
    map_name                TEXT PRIMARY KEY,                     -- ex: 'deerisle', 'chernarusplus'
    world_size              REAL NOT NULL,                        -- lado do mundo em metros
    image_rel_path          TEXT,                                 -- ex: 'maps/deerisle.png'
    updated_by              TEXT,
    updated_at              INTEGER NOT NULL
);

-- ============================================================
-- Identidade e acesso [F2] — inclui migração 00002
-- ============================================================
CREATE TABLE users (
    id                      TEXT PRIMARY KEY,
    username                TEXT NOT NULL UNIQUE,
    password_hash           TEXT NOT NULL,
    totp_secret_enc         TEXT,
    totp_last_step          INTEGER NOT NULL DEFAULT 0,           -- migração 00002: impede reuso de código TOTP
    disabled                INTEGER NOT NULL DEFAULT 0,
    created_at              INTEGER NOT NULL,
    last_login_at           INTEGER
);

CREATE TABLE role_bindings (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id                 TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    instance_id             TEXT REFERENCES instances(id) ON DELETE CASCADE,
    role                    TEXT NOT NULL CHECK (role IN ('owner','admin','moderator','viewer'))
);
CREATE UNIQUE INDEX idx_role_bindings_scope ON role_bindings (user_id, IFNULL(instance_id, '*'));

CREATE TABLE api_keys (
    id                      TEXT PRIMARY KEY,
    name                    TEXT NOT NULL,
    key_prefix              TEXT NOT NULL UNIQUE,
    key_hash                TEXT NOT NULL,
    role                    TEXT NOT NULL CHECK (role IN ('admin','moderator','viewer')),
    instance_id             TEXT REFERENCES instances(id) ON DELETE CASCADE,
    created_by              TEXT NOT NULL REFERENCES users(id),
    created_at              INTEGER NOT NULL,
    expires_at              INTEGER,
    revoked_at              INTEGER,
    last_used_at            INTEGER
);

CREATE TABLE refresh_tokens (
    id                      TEXT PRIMARY KEY,
    family_id               TEXT NOT NULL,
    user_id                 TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash              TEXT NOT NULL UNIQUE,
    created_at              INTEGER NOT NULL,
    expires_at              INTEGER NOT NULL,
    revoked_at              INTEGER,
    replaced_by             TEXT
);

-- ============================================================
-- Auditoria append-only com cadeia de hash
-- ============================================================
CREATE TABLE audit_logs (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at              INTEGER NOT NULL,
    actor_type              TEXT NOT NULL CHECK (actor_type IN ('user','api_key','local_cli','system')),
    actor_id                TEXT NOT NULL,
    actor_ip                TEXT NOT NULL,
    instance_id             TEXT,
    action                  TEXT NOT NULL,
    result                  TEXT NOT NULL CHECK (result IN ('success','failure','denied')),
    metadata_json           TEXT NOT NULL DEFAULT '{}',
    prev_hash               TEXT NOT NULL,
    hash                    TEXT NOT NULL
);

CREATE TRIGGER audit_logs_no_update BEFORE UPDATE ON audit_logs
BEGIN SELECT RAISE(ABORT, 'audit_logs is append-only'); END;

CREATE TRIGGER audit_logs_no_delete BEFORE DELETE ON audit_logs
BEGIN SELECT RAISE(ABORT, 'audit_logs is append-only'); END;

-- ============================================================
-- Configurações dinâmicas globais do daemon (migração 00006)
-- ============================================================
CREATE TABLE daemon_settings (
    key                     TEXT PRIMARY KEY,                     -- políticas operacionais dinâmicas (sem segredos)
    value                   TEXT NOT NULL,
    updated_by              TEXT NOT NULL,
    updated_at              INTEGER NOT NULL
);
```

### 8.2 Contrato JSON Canônico (API REST e Exportação)

```json
{
  "id": "inst_chernarus_prod",
  "name": "Chernarus Hardcore #1",
  "runtime": {
    "status": "running",
    "desired_state": "running",
    "auto_restart": false,
    "restart_paused": false,
    "crash_count": 0,
    "config_pending_restart": false,
    "last_boot_failure": null,
    "last_ready_ms": 84200,
    "next_restart_at": 1795478400000,
    "live": {
      "players": 42,
      "max_players": 60,
      "at": 1795462500000,
      "cpu_percent": 36.4,
      "private_mb": 8090,
      "metrics_at": 1795462502000
    },
    "pid": 14820,
    "pid_started_at": 1795462100000,
    "server_app_id": 223350,
    "server_branch": "stable",
    "server_build_id": "16492811"
  },
  "paths": {
    "root": "C:\\ToxicLoopZ\\instances\\inst_chernarus_prod",
    "server_bin": "server\\DayZServer_x64.exe",
    "profiles": "profiles",
    "battleye": "battleye",
    "mission_template": "dayzOffline.chernarusplus",
    "mission_folder": "ord.chernarusplus",
    "storage": "server\\mpmissions\\ord.chernarusplus\\storage_1"
  },
  "network": {
    "port_slot": 0,
    "game_port": 2302,
    "query_port": 27016,
    "rcon_port": 2310,
    "rcon_bind_ip": "127.0.0.1"
  },
  "server_cfg": {
    "hostname": "Chernarus Hardcore #1",
    "has_password": false,
    "max_players": 60,
    "instance_id": 1,
    "verify_signatures": 2
  },
  "resources": {
    "cpu_count": 4,
    "limit_fps": 200,
    "cpu_affinity_mask": "0x0F",
    "extra_flags": ["-doLogs", "-adminLog", "-netLog", "-freezeCheck"]
  },
  "automation": {
    "auto_update_server": false,
    "auto_update_mods": true,
    "update_mode": "scheduled",
    "restart_cron": "0 */6 * * *",
    "shutdown_warning_minutes": [10, 5, 1],
    "kick_before_shutdown": false,
    "backup_before_update": true,
    "backup_retention_count": 15,
    "ready_timeout_sec": 600,
    "restart_when_empty": false,
    "restart_max_defer_min": 60,
    "mem_restart_mb": null
  },
  "mods": [
    {
      "workshop_id": "1559212036",
      "name": "CF",
      "source": "steam",
      "type": "mod",
      "load_order": 1,
      "enabled": true,
      "copy_keys": true,
      "auto_update": true,
      "active_version": "1731004800",
      "pinned_version": null,
      "latest_version": "1731004800",
      "sync_status": "up_to_date"
    }
  ]
}
```

A API **nunca** retorna `rcon_password_enc`, `password_enc`, `admin_password_enc`, `totp_secret_enc`, hashes de tokens ou qualquer segredo descriptografado.

**Contratos complementares de Jobs e Aplicação Atômica de Mods (v3.5):**

* **`api.Job` (`GET /v1/jobs`, `GET /v1/jobs/{id}`, `/api/events`):** inclui opcionalmente `workshop_id` (`string,omitempty`) e `repair` (`bool,omitempty`) extraídos exclusivamente de `payload_json` quando `job_type == "download_mod"` (sem vazar segredos — ADR-05).
* **`PUT /v1/instances/{id}/mods` (`inst(RoleAdmin)`):** recebe `{ "mods": [{ "ref", "type", "enabled", "keys", "pinned_version" }] }`, resolve metadados Steam fora da transação SQLite, aplica adições/remoções/`enabled`/`load_order` (2 fases)/`pinned_version` + `MarkConfigPending` atomicamente em `Store.InTx`, enfileira downloads fora da transação e retorna `{ "added", "removed", "updated", "downloads": [{ "workshop_id", "job_id", "deduplicated" }], "config_pending_restart" }`, gravando auditoria `mod.apply` e revisão em `config_revisions`.

---

## 9. Regras e Invariantes para Agentes de IA (Implementation Guardrails)

### MUST

* Lançar `DayZServer_x64.exe` de forma destacada (§3.1), sem pipes de `stdout`/`stderr` ligados ao daemon, e revalidar a tupla `(pid, pid_started_at, pid_executable_path)` antes de qualquer sinal ao SO.
* Registrar o serviço Windows com `golang.org/x/sys/windows/svc`, configurar `SERVICE_CONFIG_PRESHUTDOWN_INFO` e a DACL mínima de `restart-self` no `service install`, e tratar `PRESHUTDOWN` reportando `svc.StopPending` com `CheckPoint`/`WaitHint`.
* Serializar todas as chamadas ao SteamCMD em uma única fila com prioridade (`priority DESC, seq ASC`) e mutex, e serializar operações de ciclo de vida por instância (incluindo `content_publish`).
* Usar `+app_info_update 1` antes de `+app_info_print` em toda checagem de build e usar `+login <ORD_STEAM_USER>` nos downloads do servidor dedicado e Workshop.
* Baixar mods apenas em `depot/cache/` e publicá-los em `depot/mods/<id>/<versão>/` por cópia + `rename` atômico, definindo a versão pelo `timeupdated` do `.acf`.
* Clonar a missão vanilla para `mpmissions/ord.<mapa>/` e apontar o `template` do `serverDZ.cfg` para ela.
* Verificar `server/battleye/BEServer_x64.dll` antes de cada boot e deixar a cópia para o `-BEpath` a cargo do DayZ (§4.6), gravando sempre `RConIP 127.0.0.1` e um `RConPort` explícito.
* Derivar as portas do `port_slot` e validar a ausência de sobreposição na inicialização do daemon.
* Passar os parâmetros estruturais diretamente na linha de comando, usar `-par=` só para flags auxiliares e validar o limite de 32 767 caracteres.
* Executar `#lock` e `#shutdown` via RCon antes de qualquer backup consistente ou atualização, respeitando `ORD_SHUTDOWN_TIMEOUT_SEC` (`30–240` s).
* Aplicar os pragmas do SQLite pela DSN (nunca por `db.Exec`), usar `_txlock=immediate` no pool de escrita e usar timestamps em epoch ms UTC.
* Reconciliar o estado de todas as instâncias no boot do daemon conforme a §3.2.1 antes de aceitar comandos.
* Gravar mudanças de configuração só no banco enquanto a instância roda (`config_pending_restart`) e registrar cada mudança em `config_revisions` **sem campos `*_enc` nem valores derivados de senhas**, usando apenas os contadores `*_password_ver`.
* Usar `PrivateUsage` (Windows) / `RssAnon` (Linux) na métrica de `mem_restart_mb`.
* Executar wipes movendo a persistência para `wipes/` (preservando `players.db*` no modo `world`), gravar `storage_rel_path` e permitir o desfazer apenas quando `boots_after = 0` e `undone_at IS NULL`.
* [F2 / CR-001] Exibir a identidade visual em 4 linhas (`ToxicLoopZ` preservando maiúsculas/minúsculas, `DIE · Divisão ADM`, `by OrdepRoinuj`, versão) usando o asset oficial em `web/src/assets/`; abrir o comutador de áreas como dropdown compacto exclusivo entre as 2 áreas; isolar timers de 1 s em `useClockSecond` (`useSyncExternalStore`) consumido apenas por componentes folha e memoizar `Sidebar`/`AreaSwitcher`.
* [F2 / CR-001] Mascarar IP e GUID como `[redacted]` em eventos RCon `0x02` enviados a sessões `Viewer`, manter *ring buffer* fixo na console (500 eventos / 256 KB por instância), manter estado pausado de subsistemas apenas em memória e exigir MFA para `service.restart`, `service.stop` e parada de `liveness`.
* [F3] Fazer toda edição de conteúdo passar por rascunho -> validação -> publicação via `content_publish`, com diário `content_batches` (`applying`) gravado antes de qualquer troca, retenção por lote inteiro e recuperação no boot.
* [F3] Preservar formato nos arquivos XML (`xmlpatch`) e JSON (`jsonpatch`) editados e manter o teste de *round-trip* byte a byte.
* [F3] Validar `rel_path` proibindo `..`, `\`, caminhos absolutos, drive (`C:`), ADS (`:`), dispositivos reservados (`CON`, `NUL`, ...), segmentos terminados em ponto/espaço e nomes 8.3; normalizar para minúsculas no Windows; recusar diretamente qualquer junction ou symlink dentro da missão (`content.Resolve`, sem depender de `filepath.EvalSymlinks` no Windows).
* [F3.2] Processar `mapgrouppos.xml` em *streaming* no relatório de Saúde da Economia, sem manter DOM residente em RAM, preservando a meta `< 40 MB`.
* [v3.5] Agrupar `download_mod` em lote respeitando estritamente prioridade e ordem contígua (sem atravessar `deploy`/`update_server`), relendo `GetJob` após `StartJob`, publicando itens íntegros imediatamente e executando fallback individual apenas em falhas não fatais; manter `captureOutput = false` em downloads.
* [v3.5] Usar `@<NomeDoMod>` (sanitizado via `depot.ResolveLinkNames`, espaços → `_`) apenas para junctions físicas em `server\` e `-mod=`/`-serverMod=` no boot, mantendo todas as referências internas por `workshop_id` e migrando links legados `@<ID>` apenas em instâncias paradas.
* [v3.5] Em `PUT /v1/instances/{id}/mods`, resolver metadados na Steam Web API e enfileirar downloads **fora** de `Store.InTx`, preservando o rascunho na UI em caso de erro ADR-08.

### MUST NOT

* Nunca encerrar à força (`TerminateProcess`/`SIGKILL`) uma instância saudável cujo RCon esteja disponível antes de esgotar o timeout gracioso.
* Nunca alterar arquivos dentro de `depot/mods/<id>/<versão>/` depois de publicados, nem criar hardlinks entre `depot/cache/` e `depot/mods/`.
* Nunca executar fallback individual de lote SteamCMD após erro fatal de sessão/espaço (`FailSteamGuard`, `FailAuthRequired`, `FailLogin`, `FailNoSubscribe`, `FailDiskSpace`) nem migrar junctions `@<ID>` → `@<NomeDoMod>` em instância ativa.
* Nunca usar seletor de diretórios do sistema de arquivos do host na interface web para mods locais.
* Nunca usar a pasta de missão vanilla como missão ativa de uma instância.
* Nunca gravar parâmetros estruturais ou `-mission=` no arquivo `-par=`.
* Nunca remover `dayz.bikey`, nunca incluir `servermod` em `-mod=`, nunca gravar `RConIP 0.0.0.0`, nunca guardar senhas em `config_revisions`, nunca aceitar `ORD_MASTER_KEY` em produção.
* Nunca rodar o daemon como `LocalSystem`/`root` nem usar wrappers de serviço de terceiros ou `mattn/go-sqlite3`.
* Nunca escrever em arquivos de uma instância em execução fora do boot.
* [F2 / CR-001] Nunca manter `setInterval` de 1 s no componente raiz `App`, `Sidebar` ou `AreaSwitcher`; nunca forçar `UPPERCASE` em `ToxicLoopZ`; nunca abrir overlay de subtelas no comutador de área.
* [F3 / F3.2] Nunca escrever arquivos de conteúdo direto de um editor ou autofix; nunca reescrever XML com `encoding/xml` nem JSON com `encoding/json` sobre mapas; nunca desempacotar `.pbo` nem desbinarizar `config.bin`; nunca editar `profiles/` ao vivo; nunca copiar código, textos ou assets de projetos proprietários listados no Apêndice B.

---

## 10. Testes de Aceitação Mínimos

| # | Cenário | Resultado esperado |
| :--- | :--- | :--- |
| T-1 a T-36 | *(Mantidos integralmente da v3.3: ciclo de vida, tupla PID, depot imutável, BattlEye, RCon, firewall, reorder, reconciliação, PRESHUTDOWN, bootdiag, config revisions sem segredos, wipe/undo, restart inteligente, F2 login/menu, F3 round-trip byte-a-byte, pending_publish, conflito 3-vias, autofix, rotate-master-key + restore, batch revert, queda no rename, rel_path NTFS, fila urgente.)* | Todos aprovados na baseline v3.3. |
| **T-37** | [CR-001] `POST /v1/service/restart` (`Owner` + MFA) com instância DayZ rodando | `ToxicLoopZDaemon` reinicia via `restart-self`, painel reconecta, instância DayZ segue online e `audit_logs` registra `service.restart`. |
| **T-38** | [CR-001] `POST /v1/service/stop` ou `restart` sem MFA, com `Admin` ou com API Key | Recusado (`403`), auditado como `access.denied`; serviço inalterado. |
| **T-39** | [CR-001] Pausar e retomar o subsistema `updates` via `/ops/services` | Status muda para `stopped`, banner de aviso aparece na UI e no `doctor`, painel segue online e retoma após **Iniciar**. |
| **T-40** | [CR-001] Pausar `liveness` (com MFA) e reiniciar `ToxicLoopZDaemon` | Após o reinício do daemon, `liveness` retorna automaticamente a `running` e o banner desaparece. |
| **T-41** | [CR-001] Enviar `say -1 teste` pela aba **Console & Logs** de `/ops/instances/:slug` (`Moderator`) | Comando executado via RCon, eco e resposta exibidos no stream unificado junto ao `.RPT` e entrada `rcon.send` em `audit_logs`. |
| **T-42** | [CR-001] Conectar como `Viewer` em **Console & Logs** durante conexão de jogador | Barra de comandos oculta, envio via WS recusado (`403`) e IP/GUID do evento RCon `0x02` entregues como `[redacted]`. |
| **T-43** | [CR-001] Abrir e fechar 10 conexões simultâneas em `/api/instances/{id}/console/ws` + testar `RConPassword` | `RConPassword` recusado, desconexão limpa na expiração do JWT e zero goroutines vazadas (`goleak`). |
| **T-44** | [CR-001] Inspecionar cabeçalho da sidebar e clicar no comutador de área | Logo de `web/src/assets/`; 4 linhas (`ToxicLoopZ` sem uppercase, `DIE · Divisão ADM`, `by OrdepRoinuj`, versão); dropdown exibe apenas as 2 áreas e fecha com clique fora/`Esc`. |
| **T-45** | [CR-001] Manter `<AreaSwitcher />` aberto por 10 s com `<RestartCountdown />` e `<DaemonUptime />` ativos | Zero re-renderizações em `<AreaSwitcher />` e `<Sidebar />` durante os ticks; sem flicker ou perda de foco. |
| **T-46** | [F3.2] Rodar relatório de Saúde da Economia em missão com `mapgrouppos.xml` grande (> 10 MB) | Relatório identifica loot morto e sobrecarregado mantendo `ordd` dentro da meta `< 40 MB` (parsing em *streaming*). |
| **T-47** | [F3.2] Renomear/excluir um valor em **Definições (`cfglimitsdefinition.xml`)** com `Find usages` | Exibe todas as referências em `types.xml` antes de aplicar alteração no rascunho via `xmlpatch`. |
| **T-48** | [F3.2] Extrair 5 itens com o **Type Splitter** para `custom/weapons_types.xml` | Cria arquivo e registra em `cfgeconomycore.xml` dentro do rascunho; disco intacto até publicação. |
| **T-49** | [F3.2] Validador encontra item com `crafted="1"` e `nominal="5"` e evento referenciando grupo inexistente em `cfgeventgroups.xml` | Reporta aviso/erro correspondente sem falsos positivos em `ZmbM*`/`Animal*`. |
| **T-50** | [F3.2] Tentar abrir `db/types.xml` no editor bruto de **Configs da Missão** | Bloqueado com redirecionamento para o editor estruturado de Loot; `cfgEffectArea.json` abre normalmente com validação JSON no rascunho. |
| **T-51** | [v3.5] Enfileirar múltiplos `download_mod` com prioridades distintas e um `deploy` no meio, simulando falha transitória em 1 item | Agrupa contíguos por prioridade/tipo sem atravessar `deploy`; 1 invocação em lote publica os íntegros e faz fallback individual apenas do item falho; `FailSteamGuard` aborta sem fallback. |
| **T-52** | [v3.5] Sanitizar nomes com acentos/espaços/reservados/colisão e rodar `doctor --fix` sobre junction legada `@<ID>` | Gera `@<NomeDoMod>` com `_<workshop_id>` em colisão; instancia parada migra `@<ID>` → `@<NomeDoMod>` preservando links externos; instância rodando emite apenas `Warn` sem tocar no processo ativo. |
| **T-53** | [v3.5] `PUT /v1/instances/{id}/mods` + `GET /v1/jobs` (`Moderator` vs `Admin`) | `403` para Moderator, `400` em duplicata, `200` atômico para Admin com `enabled`, downloads e `audit.Verify` íntegro; `GET /v1/jobs` expõe `workshop_id`/`repair` em `download_mod` sem segredos. |
| **T-54** | [v3.5] UI `Depot.tsx`, `Queue.tsx` e `InstanceDetail.tsx` (status dinâmico, Aplicar/Descartar, auto-slug, Workshop links) | `Depot` exibe `Atualizando…`/`Reparando…` e limpa ao concluir; `InstanceDetail` acumula rascunho com **Aplicar**/**Descartar**, bloqueia **Recriar Links** com pendências, deriva `local_<slug>` sem campo manual e exibe link Steam Workshop apenas para `source !== "local"`. |

---

## 11. Pendências de Validação (Spikes)

| ID | Pergunta | Status / Impacto |
| :--- | :--- | :--- |
| ~~**S-1, S-2, S-2b, S-2c, S-2d, S-4, S-6, S-8**~~ | Resolvidos empiricamente até a v3.3 (build DayZ 1.30.164289). | Incorporados nas seções §4.2, §4.5, §4.6 e §5.5. |
| **S-3** | 🟡 **Parcialmente resolvido:** mods em minúsculas no Linux confirmados; falta confirmar `keys/`, `profiles/`, missão, nomes BattlEye (`beserver_x64.so`) e aceitação de CRLF. | Estender normalização na F4 se necessário. |
| **S-5** | SteamCMD reescreve Workshop *in-place* ou via temporário + rename? Script corrigido em `spikes/spike-s5-workshop.ps1`. | Até a nova medição, hardlinks cache -> depot continuam proibidos. |
| **S-9** | **[F3.2] Layout binário de `areaflags.map`:** validar em mapas reais (Chernarus, Deer Isle, Sakhal) o cabeçalho e os planos de bits de *usage*/*value* frente a `cfgareaflags.xml`/`cfglimitsdefinition.xml`. | Sem confirmação empírica, o relatório de Saúde da Economia (§13.8) calcula elegibilidade usando apenas `mapgroupproto.xml` + `mapgrouppos.xml`, sem aplicar overrides de `areaflags.map`. |

---

## 12. Interface Web e Navegação [F2]

### 12.1 Estrutura da Tela e Identidade Visual

```text
+----------------------+----------------------------------------------+
|  [logo web/src/assets]  Título da tela          [busca] [ação]      |
|  ToxicLoopZ          |                                              |
|  DIE · Divisão ADM   |  Conteúdo da tela                            |
|  by OrdepRoinuj      |                                              |
|  [v0.1.0]            |                                              |
| -------------------- |                                              |
|  [=] INFRA & OPERAÇÕES v   (dropdown compacto: só as 2 áreas)       |
| -------------------- |                                              |
|  itens da área atual |                                              |
|  ...                 |                                              |
| -------------------- |                                              |
|  ordd · ao vivo  >   |  (clicável -> /ops/services)                 |
+----------------------+----------------------------------------------+
```

* **Identidade visual** (sidebar desktop, barra mobile `< 768 px` e tela de daemon parado): logo oficial de `web/src/assets/` + 4 linhas obrigatórias: `ToxicLoopZ` (preservando maiúsculas/minúsculas, `Chakra Petch` bold), `DIE · Divisão ADM`, `by OrdepRoinuj` e badge de versão em `JetBrains Mono`.
* Visual: fundo quase preto (`#090A0D`), superfície `#11131A`, vermelho de destaque `#E5383B`, `Chakra Petch` nos títulos, `Inter` no texto, `JetBrains Mono` em logs, portas, contadores (`tabular-nums`) e IDs.

### 12.2 Comutador Compacto de Áreas

* O botão logo abaixo da identidade exibe o nome da área atual e abre **um dropdown compacto contendo exclusivamente as duas opções de área** (**Infra & Operações** e **Editor de Conteúdo**), sem listar subtelas nem abrir overlay de tela cheia.
* As telas da área ativa ficam listadas diretamente na sidebar:

| Área | Telas na Sidebar |
| :--- | :--- |
| **Infra & Operações** | Visão geral *(tela inicial)* · Instâncias · **Serviços** *(CR-001)* · Mods e Depósito · Fila SteamCMD · Backups e Wipes · RCon e Jogadores · Auditoria · Configurações |
| **Editor de Conteúdo** | *Seletor de instância* · Loot (`types.xml`) · Eventos · Anexos e cargas · Presets · Definições *(F3.2)* · Economy Core *(F3.2)* · Globais · Gameplay · Loadout de spawn · Clima · Spawns no mapa · Territórios *(F3.2)* · Configs da Missão *(F3.2)* · Saúde da Economia *(F3.2)* · Validador · Rascunho e publicação |

* Trocar de área fecha o dropdown, navega para a tela inicial da área escolhida e **mantém a instância selecionada**. Fecha por clique fora ou `Esc`.

### 12.3–12.8 Implementação Base da F2 (Fatias 1–5)

* **Rotas:** `/ops/overview`, `/ops/instances/:slug`, `/ops/services`, `/ops/depot`, `/ops/queue`, `/ops/backups`, `/ops/rcon/:slug`, `/ops/audit`, `/ops/settings`, `/content/:slug/types`, `/content/:slug/definitions`, `/content/:slug/economy-core`, `/content/:slug/health`, `/content/:slug/territories`, `/content/:slug/configs`, ..., `/content/:slug/publish`.
* **Build e CSP:** `web/dist/` embarcado via `go:embed`; CSP `default-src 'self'` (`style-src 'unsafe-inline'`, `img-src 'self' data: blob:`, `frame-ancestors 'none'`); fontes empacotadas sem CDN.
* **Eventos (`GET /api/events`):** autenticação na primeira mensagem (`5s`), origin check, expiração junto ao JWT; atualiza cache do TanStack Query.
* **Telemetria, Alertas Discord e CLI Remota:** coleta CPU/RAM a cada 5 s, `mem_restart_mb`, webhook Discord com âncora diária da auditoria, `ord --api-url https://...` via `ORD_CLI_API_KEY`.

### 12.9 Extensão CR-001: Serviços Nativos, Console Interativo e Anti-Flicker

* **Tela `/ops/services` (Opção A — Nativa no `ordd`):**
  * **Bloco 1 (`ToxicLoopZDaemon`):** status SCM, `start_type`, conta, PID, `<DaemonUptime />`, versão/commit, barra de memória (`PrivateUsage` vs `< 40 MB`), listeners ativos, atalho para `ordd doctor`, **Reiniciar Serviço** (`POST /v1/service/restart`, `Owner` + MFA, `restart-self` com reconexão automática) e **Parar Serviço** (`POST /v1/service/stop`, `Owner` + MFA + confirmação digitada `ToxicLoopZDaemon`, com aviso de perda temporária do painel enquanto instâncias DayZ permanecem online).
  * **Bloco 2 (5 Subsistemas Internos):** `updates`, `steamcmd_worker`, `liveness` (MFA ao parar), `alerts`, `maintenance`. Controles individuais de **Iniciar** / **Parar** (`POST /v1/service/subsystems/{name}/start|stop`). Estado volátil em memória (todos voltam ativos no restart do daemon). Banner persistente na UI + check `subsystems_paused` no `doctor` quando algum estiver pausado.
* **Console Interativo (`Console & Logs` em `/ops/instances/:slug`):**
  * Substitui a aba `Logs` usando o componente reutilizável `<ServerConsole />` (compartilhado com `/ops/rcon/:slug`), virtualizado com `@tanstack/react-virtual` (máx. 2.000 linhas no cliente, *backfill* 300 linhas / 64 KB).
  * Endpoint `GET /api/instances/{id}/console/ws` (auth na primeira mensagem, *backpressure* com evento `dropped`) multiplexando `.RPT`/`Script`/`ADM`/`Crash` + eventos BattlEye RCon `0x02` (*ring buffer* 500 eventos / 256 KB por instância) + envio de comandos RCon (`Moderator+`).
  * Validações da §12.7 mantidas (bloqueio de `RConPassword`, controle, > 512 chars), confirmação para `#lock`/`#shutdown`, chips `BOOTDIAG`/`ERROR`/`WARN`/`RCON`/`CHAT`, *auto-scroll* pausável e mascaramento `[redacted]` de IP/GUID para `Viewer`.
* **Arquitetura Anti-Flicker:**
  * Hook `web/src/hooks/useClockSecond.ts` (`useSyncExternalStore`) consumido **apenas** por `<RestartCountdown />` e `<DaemonUptime />` (com `tabular-nums`).
  * `App`, `Sidebar`, `AreaSwitcher` e `BrandLogo` declarados no nível de módulo, sem `setInterval`, protegidos por `React.memo` e `useCallback`.
  * Conexão WebSocket e estado de linhas encapsulados exclusivamente dentro de `<ServerConsole />`.

### 12.10 Extensões v3.5 (CR-003, CR-004, CR-005 e Lote SteamCMD / Mods)

* **Troca de missão (`mpmissions`, CR-003) e `auto_restart`:** operação isolada (`PUT /v1/instances/{id}/config/mission`, MFA) com inspeção de integridade (`init.c`, `cfgeconomycore.xml`, `db/types.xml`, `storage_*`) e alternância de `auto_restart` por instância (`00005_instance_auto_restart.sql`).
* **Sessão não persistente (CR-004):** cookie `ord_refresh` estritamente de sessão, token de acesso somente em memória com `authEpoch` e revogação no boot do `ordd`.
* **Políticas operacionais dinâmicas e Console SteamCMD ao vivo (CR-005):** tabela `daemon_settings` (`00006_daemon_settings.sql`) editável em `/ops/services` sem reescrever `ord.toml`; streaming sanitizado do SteamCMD (`StreamBroker`) e agendamento dinâmico em `/ops/queue`; migração guiada do Omega Manager (`preview` + `import` com MFA).
* **Mods, Depósito e Fila (v3.5):**
  * `/ops/depot`: status dinâmico **`Atualizando…`** / **`Reparando…`** com percentual sincronizado via `/v1/jobs` + `/api/events`, limpeza automática ao concluir, respeito à promoção para reparo e link externo seguro para o Steam Workshop (`source !== "local"`).
  * `/ops/queue`: rótulo **`reparar mod`** para jobs `download_mod` com `repair = true` e exibição de `@<workshop_id>` no alvo.
  * `/ops/instances/:slug` (aba **Mods**): rascunho local com barra de **Aplicar** (`PUT /v1/instances/{id}/mods`) e **Descartar**, toggle `enabled`, bloqueio de **Recriar Links** com pendências, aviso explícito de restart pendente sem interromper `DayZServer_x64.exe`, derivação automática de `slug` local (`deriveLocalSlug`, sem campo manual nem seletor de diretórios do host) e link externo do Steam Workshop apenas para mods não locais.

---

## 13. Editor de Conteúdo [F3]

### 13.1 Princípios e Ciclo de Publicação (§13.1–§13.4)

1. Escopo por instância (`mpmissions/<mission_folder>/` + arquivos em `cfgeconomycore.xml`).
2. Zero escrita ao vivo: tudo passa por rascunho compartilhado (`draft_rev`), validação e publicação via fila `instance` (`content_publish`).
3. Preservação de formato byte a byte via `internal/content/xmlpatch` e `internal/content/jsonpatch` (T-26).
4. Diário de publicação `content_batches` (`applying`) + `content_revisions` (gzip) gravados antes de qualquer `MoveFileExW`; recuperação automática no boot (`content.Recover`); retenção por lote inteiro (`ORD_CONTENT_HISTORY_MAX = 50`).
5. Em conflito de `base_sha256` durante boot automático ou `--restart` pós-parada: rascunho vira `conflict`, emite alerta e prossegue o boot com os arquivos do disco.
6. `content.Resolve` recusa qualquer junction ou symlink dentro da missão.

### 13.5 Validador

| Regra | Severidade | Correção automática (no rascunho) |
| :--- | :--- | :--- |
| XML/JSON malformado | Erro | — |
| Arquivo registrado em `cfgeconomycore.xml` inexistente | Erro | Remover registro |
| Arquivo de tipos existente e não registrado | Aviso | Registrar |
| `<type>` duplicado (no mesmo arquivo ou entre arquivos) | Erro | Manter o primeiro |
| `usage`/`value`/`tag`/`category` fora de `cfglimitsdefinition.xml` | Erro | Adicionar ao `cfglimitsdefinition.xml` *(ajustado na §13.7d)* |
| Grupo `user=` desconhecido em `cfglimitsdefinitionuser.xml` | Erro | — |
| `min > nominal` (quando `nominal > 0`) | Erro | Igualar `min` a `nominal` |
| [F3.2] `crafted="1"` com `nominal > 0` ou `min > 0` | Aviso | Zerar `nominal` e `min` |
| Classe em `cfgspawnabletypes`/`cfgrandompresets` ausente de todos os tipos | Aviso | — |
| Evento sem ponto de spawn / ponto órfão (ignorando `Animal*`/`Ambient*`) | Aviso | Remover pontos órfãos |
| [F3.2] Referência quebrada de `cfgeventspawns.xml` para `cfgeventgroups.xml` | Aviso | — |
| [F3.2] Limites/limiares inválidos em `cfgweather.xml` | Erro | — |
| Coordenada fora do tamanho do mundo | Erro | — |
| Item de mod ativo sem entrada na economia | Aviso | Importar arquivo de tipos do mod |

### 13.6 Catálogo de Itens e 13.7 CLI

* Catálogo lê apenas arquivos XML planos (`*types*.xml`) na missão e nas versões ativas dos mods no depósito (não desempacota `.pbo` nem desbinariza `config.bin`).
* CLI: `ord content status|validate|fix|diff|publish [--restart]|discard --yes|history|revert (<rev> | --batch <id>)`.
* F3 base (fatias 1–6) totalmente implementada e verificada em `ordd` real (v3.3).

### 13.8 Extensão F3.2 — Economia Avançada (`CR-002`, Clean-Room)

#### Prioridade 1 (Núcleo F3.2)

1. **Relatório de Saúde da Economia / Balanceamento de Loot (`/content/:slug/health`, somente leitura):**
   * Cruza `types.xml` (e arquivos divididos), `mapgroupproto.xml`, `mapgrouppos.xml`, `events.xml`, `cfgspawnabletypes.xml` e `cfgrandompresets.xml` (e `areaflags.map` somente após validação do **⚠ Spike S-9**).
   * Identifica **loot morto** (0 pontos elegíveis), **loot sobrecarregado** (`nominal` > capacidade real), cobertura por fonte e raridade efetiva, com clique para abrir o item direto em **Loot**.
   * **Restrição de memória:** `mapgrouppos.xml` MUST ser lido em *streaming* (`xml.Decoder`), agregando contagens por classe de prédio sem manter DOM em RAM (`< 40 MB`).
2. **Tela de Definições (`/content/:slug/definitions`):** layout em 4 colunas (`Categories`, `Usage`, `Values`, `Tags`) para `cfglimitsdefinition.xml` (e grupos de `cfglimitsdefinitionuser.xml`) com `Add`, `Rename`, `Delete` e **`Find usages`** em toda a missão.
3. **Tela de `cfgeconomycore.xml` + Type Splitter (`/content/:slug/economy-core`):** gestão visual de `<ce folder>`, arquivos extras registrados, *CE Managed Classes* (com aviso didático contra listar itens comuns) e assistente **Type Splitter** para mover/copiar itens selecionados para arquivos modulares no rascunho.
4. **Refinamentos de Validador (§13.5) e Tabela `content.WorldSize`:** expandir a tabela interna de tamanhos de mundo para ~35–40 mapas da comunidade (Banov, Esseker, TakistanPlus, Bitterroot, Alteria, PNW, Deadfall, Pripyat, etc.).

#### Prioridade 2 (Aproveitamento do Leaflet e Configs Secundárias)

5. **Ambiente e Territórios (`/content/:slug/territories`):** edição visual de `cfgenvironment.xml` e `env/*_territories.xml` (infectados, lobos, ursos, fauna) sobre o componente Leaflet (`CRS.Simple`) existente.
6. **Configs da Missão (`/content/:slug/configs`):** editor de texto com validação JSON/XML passando pelo rascunho para arquivos secundários (`cfgEffectArea.json`, `cfgundergroundtriggers.json`, `economy.xml`, `cfgignorelist.xml`), **bloqueando** arquivos que possuem editor estruturado próprio (evitando sobrescrita acidental).
7. **Clima (`cfgweather.xml`):** adicionar preview XML ao vivo e descrições inline ao lado de cada campo.

#### Explicitamente Fora da F3.2

* Desempacotamento de `.pbo` / `CfgConvert.exe`, download automático do repositório `DayZ-Central-Economy` (ADPL-SA), editor de `mapgroupproto.xml`, pintor de `.tga` / CE Zones e edição ao vivo de `profiles/`.

---

## 14. Linux [F4]

* **Fatia 1 (concluída no CI):** `internal/platform`, `proc` via `/proc` (`setsid`, `RssAnon`, `sched_setaffinity`), portas UDP via `/proc/net/udp{,6}`, troca atômica com `fsync` da pasta, CI em Ubuntu e Windows.
* **Fatia 2 (em *stash* local):** `ord-instance@.service`, `ordd service install` Linux, `LoadCredential=` para a chave mestra (§3.6), socket `/run/ord/ordd.sock` (grupo `ord`) e `--system-shutdown`.
* **Fatias 3–4 (pendentes):** normalização *case* no depot, `doctor` Linux, firewall `ufw`, empacotamento e validação real com `DayZServer` Linux (fechando S-3).

---

## 15. Finalização da Versão Windows (W1–W4)

* **W1 (concluído):** DPAPI escopo máquina + ACL restrita, `ordd secrets init`, `ordd secrets export`, `ordd secrets rotate-master-key`, `ordd service install` idempotente (reaplicando ACL `D:P` em `ORD_DATA_DIR` e firewall).
* **W2 (concluído):** `ord mod check`, `ord mod sync [--immediate]`, `ord instance stop --force-after`.
* **W3 (concluído):** `.goreleaser.yaml` v2 (zip Windows + checksums + `docs/instalacao-windows.md`), `release.yml` em rascunho.
* **W4 (concluído em ambiente real):** serviço `NT SERVICE\ToxicLoopZDaemon`, SteamCMD + login real, deploy e boot de `chernarus_1` (81 s), reboot real do Windows com `PRESHUTDOWN` (`storage_1` íntegro, auto-recovery em 84 s), correção de `data_dir_acl`, Discord com âncora de auditoria e HTTPS TLS 1.3 na LAN via `ordd tls self-signed`.

---

## Apêndice A — Histórico de Revisões

### v3.5

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Lote SteamCMD (§3.3, §4.3, §9, §10) | Agrupamento contíguo de `download_mod` em uma única autenticação/invocação (`RegisterBatch`, `RunWorkshopBatch`, `DownloadBatch`), re-leitura pós-claim para promoção de `repair`, conclusão imediata por item íntegro e fallback individual apenas em falhas não fatais. | Reduzir logins repetidos do SteamCMD e acelerar atualizações em massa mantendo orçamento `< 40 MB` e ADR-03/ADR-05. |
| Junctions físicas `@<NomeDoMod>` (§4.1, §4.3, §4.5, §9, §10) | Junctions NTFS em `server\` e `-mod=`/`-serverMod=` no boot passam a usar `@<NomeDoMod>` sanitizado (Opção A: espaços → `_`, colisão determinística `_<workshop_id>`) com migração segura em instâncias paradas e detecção de órfãs no `doctor`. Todas as referências internas permanecem por `workshop_id`. | Facilitar leitura rápida das pastas de mods no Windows Explorer sem alterar referências internas. |
| API & UI de Mods (§3.5, §8.2, §10, §12.3, §12.10) | Enriquecimento de `api.Job` (`workshop_id`, `repair`), novo endpoint atômico `PUT /v1/instances/{id}/mods` (`inst(RoleAdmin)` + auditoria `mod.apply`), status dinâmico + limpeza ao concluir em `Depot.tsx`, `reparar mod` em `Queue.tsx`, rascunho **Aplicar**/**Descartar** + `enabled` + auto-slug local em `InstanceDetail.tsx` e links externos do Steam Workshop. | Eliminar mutações fragmentadas na aba Mods, refletir o estado real da fila e melhorar a usabilidade operacional. |
| Alinhamento CR-003 / CR-004 / CR-005 (§3.4, §3.5, §8.1, §8.2, §12.3, §12.10) | Incorporadas migrações `00005` (`auto_restart`) e `00006` (`daemon_settings`), sessão não persistente (CR-004), troca de missão com MFA (CR-003), rota `/ops/depot`, políticas operacionais dinâmicas e migração Omega (CR-005). | Manter a `SPEC.md` 100% sincronizada com o código em produção. |

### v3.4

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Alinhamento interno (v3.3) | Atualizada §8.1 com migrações `00002` (`totp_last_step`), `00003` (`base_content`) e `00004` (`map_settings`); §7.2 nota ² corrigida para exigir `ORD_STEAM_USER` no servidor; §13.5 alinhada para `cfglimitsdefinition.xml`; §9 atualizada (`content.Resolve` sem `EvalSymlinks`, fila por prioridade); §6.2/§6.3/§13.7 atualizadas com `secrets export`, `tls self-signed`, `service restart` e `content fix`; §8.2 atualizada com `last_ready_ms`, `live` e `next_restart_at`; §14.1 corrigida (`§2.5` -> `§3.6`). | Eliminar os 9 desalinhamentos detectados na auditoria da v3.3. |
| CR-001 (§1, §2.4, §3.2, §3.5, §3.6, §9, §10, §12.1, §12.2, §12.9) | Incorporados `/ops/services` (Opção A nativa no `ordd` com `restart-self` e 5 subsistemas voláteis), Console Interativo (`<ServerConsole />`, `/api/instances/{id}/console/ws`, broker RCon `0x02`, mascaramento `[redacted]` para `Viewer`), identidade em 4 linhas (`ToxicLoopZ` preservando case, logo em `web/src/assets/`), comutador compacto de 2 áreas e arquitetura anti-flicker (`useClockSecond` + `React.memo`). Testes `T-37` a `T-45`. | Consolidar a CR-001 (Rev. 2) na especificação. |
| CR-002 (§10, §11, §13.5, §13.8, Apêndice B) | Incorporada a extensão **F3.2 — Economia Avançada** (Saúde da Economia em *streaming*, Definições + `Find usages`, Economy Core + Type Splitter, Territórios no Leaflet, Configs da Missão, refinamentos do Validador, tabela expandida de mapas), Spike **S-9** (`areaflags.map`), testes `T-46` a `T-50` e registro do **RaG Economy Manager** no Apêndice B. | Consolidar a CR-002 com governança *clean-room*. |

*(Histórico completo das versões v1 até v3.3 preservado no registro do repositório.)*

---

## Apêndice B — Referências Externas

| Projeto | Licença | Uso permitido nesta spec |
| :--- | :--- | :--- |
| [AristarhUcolov/DayZ-Server-Manager](https://github.com/AristarhUcolov/DayZ-Server-Manager) (Go, painel de servidor único com "fleet" de até 16) | **Proprietária, todos os direitos reservados** (uso pessoal e leitura do código) | **Apenas como referência de ideias e de comportamento do DayZ.** Nenhum código, texto, tradução ou asset pode ser copiado. |
| **RaG Economy Manager** (0.85 Beta, Python/Tkinter, © 2026 RaG Tyson) | **Freeware — Proprietária, todos os direitos reservados** (uso gratuito pessoal/autorizado; proibida cópia, modificação, redistribuição ou inclusão de código) | **Apenas como referência conceitual de domínio CE e UX (implementação 100% *clean-room*).** Nenhum código, texto ou asset pode ser copiado. |

Conhecimento confirmado e ideias incorporadas de forma *clean-room*:

* **DayZ-Server-Manager (v2.9–v3.0):** argumentos estruturais na argv, `GetPublishedFileDetails` sem API key, keep-alive/multi-pacote/ACK do RCon, minúsculas no Linux, `bootdiag`, restart inteligente, `config_revisions`, wipe reversível, limpeza de disco, editores base da F3 e chance real em anexos.
* **RaG Economy Manager (v3.4 / CR-002):** relatório de Saúde da Economia / Balanceamento de Loot (adaptado para *streaming* `< 40 MB`), layout de 4 colunas com `Find usages` em `cfglimitsdefinition.xml`, gestão visual de `cfgeconomycore.xml` + Type Splitter, validação de `crafted="1"` e `cfgeventgroups.xml`, bloqueio de edição bruta para arquivos com módulo dedicado, editor de territórios no mapa e tabela expandida de tamanhos de mundo.
* **Diferenças deliberadas:** o ToxicLoopZ opera como serviço multi-instância desacoplado com RBAC/MFA/auditoria, nunca edita arquivos de instâncias em execução, usa `xmlpatch`/`jsonpatch` com diário transacional `content_batches` e mantém `pbo`/ADPL-SA fora do escopo da F3.2.