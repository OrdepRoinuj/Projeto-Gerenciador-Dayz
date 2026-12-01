# ToxicLoopZ — Especificação Arquitetural (SPEC.md) · v3.4

> **Propósito deste documento:** Fonte de verdade técnica (*Source of Truth*) para planejamento, implementação e auditoria assistida por agentes de IA do **ToxicLoopZ**, um gerenciador local e remoto de múltiplas instâncias de servidores dedicados DayZ (SteamCMD).
>
> **Convenção normativa:** As palavras **MUST**, **MUST NOT**, **SHOULD** e **MAY** seguem a RFC 2119. Itens marcados com **⚠ Spike S-n** dependem de validação empírica listada na §11 antes de serem implementados como definitivos.
>
> O histórico de mudanças em relação à v1 está no Apêndice A; as referências externas e restrições de licença estão no Apêndice B.

---

## 1. Identidade do Projeto e Convenções de Nomenclatura

**ToxicLoopZ** é a ferramenta de administração de servidores da **Divisão ADM** do **DIE (Deer Isle Explorers)**.

* **Toxic + Loop:** o *loop* é o ciclo de vida do servidor DayZ (boot, operação, restart e wipe), que a ferramenta orquestra de forma contínua e segura. O *toxic* remete ao ambiente hostil do jogo.
* **Logo:** um **ouroboros** (a serpente que morde a própria cauda, símbolo do ciclo sem fim) envolvendo o **símbolo de risco biológico**. É a mesma identidade visual das demais divisões do DIE; a variante da ferramenta leva a assinatura "Divisão ADM".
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

### 2.3 Fases de Entrega

| Fase | Escopo | Fora de escopo |
| :--- | :--- | :--- |
| **F1 — MVP Windows** | `ordd` + `ord` em Windows; acesso local via Named Pipe; ciclo de vida, mods, depósito versionado, backups, SteamCMD, RCon, health/liveness, wipes, limpeza, histórico de config, auditoria. | Web, acesso remoto, Editor de Conteúdo, Linux. |
| **F2 — Controle Remoto e Painel de Operações** | `ord-web` embarcado com a área **Infra & Operações** (§12), API HTTP, JWT/refresh, API keys, MFA, RBAC, túnel/proxy, alertas Discord, jogadores e moderação. | Editor de Conteúdo, Linux. |
| **F3 — Editor de Conteúdo** | Área **Editor de Conteúdo** do `ord-web` (§13): economia central, anexos, presets, globais, gameplay, clima, loadout de spawn, spawns no mapa, validador com correção automática; ciclo rascunho -> validação -> publicação. | Linux. |
| **F4 — Linux** | Suporte a `DayZServer` Linux com unidades `ord-instance@.service`, symlinks e normalização de *case* (⚠ Spike S-3). | Multi-host. |
| **F5 — Multi-host** *(futuro)* | Um plano de controle gerenciando vários `ordd`. | — |

Cada seção desta spec marca, quando relevante, a fase em que o item entra (ex.: **[F2]**). Itens sem marcação pertencem à F1.

**Duas áreas de produto:** o ToxicLoopZ tem duas áreas, que compartilham o mesmo daemon, banco, auditoria e RBAC:

1. **Infra & Operações** (F1 na CLI, F2 na web): ciclo de vida, atualizações, mods, persistência, backups, RCon, jogadores, segurança, auditoria. É a **tela inicial** do aplicativo.
2. **Editor de Conteúdo** (F3): edição dos arquivos de conteúdo da missão de cada instância, sempre passando por rascunho, validação e publicação segura (§13).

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
| WebSocket | `github.com/coder/websocket` | F2 | Console, progresso e telemetria. |
| Roteamento HTTP | `net/http` (`ServeMux` com padrões do Go 1.22+) | F2 | Sem framework web. |
| JWT | `github.com/golang-jwt/jwt/v5` | F2 | Só HMAC-SHA256; algoritmo fixado na validação. |
| TOTP | `github.com/pquerna/otp` | F2 | MFA. |
| Testes | `github.com/stretchr/testify`, `go.uber.org/goleak` | F1 | `goleak` é obrigatório nos pacotes com goroutines (fila, supervisor, tail). |

#### Dependências do frontend (`web/`, decididas em 2026-11-26)

| Finalidade | Biblioteca | Fase | Observações |
| :--- | :--- | :--- | :--- |
| UI | `react`, `react-dom` + TypeScript (`strict`) | F2 | Componentes funcionais. |
| Build e servidor de desenvolvimento | `vite` + `@vitejs/plugin-react` | F2 | O build vai para `web/dist/` e é embarcado no `ordd` (`go:embed`). Em desenvolvimento, o Vite (`localhost:5173`) faz proxy de `/api` e `/v1` para o `ordd`. |
| Rotas | `react-router` | F2 | Rotas da §12.4. |
| Dados da API | `@tanstack/react-query` | F2 | Cache, revalidação e *polling*. O access token fica só em memória; o refresh fica no cookie `HttpOnly`. |
| Tabelas grandes e console | `@tanstack/react-virtual` | F2 / F3 | Lista virtualizada de `<ServerConsole />` (§16.3) e tabela de `types.xml` com milhares de itens. |
| Mapa de spawns | `leaflet` (`CRS.Simple`, renderizador canvas) | F3 | Pan, zoom e milhares de marcadores sobre a imagem de mapa enviada pelo operador (§13.2). Sem tiles nem serviços externos. Decidido em 2026-11-26. |
| Fontes | `@fontsource/chakra-petch`, `@fontsource/inter`, `@fontsource/jetbrains-mono` | F2 | Servidas pelo próprio `ordd`. Nenhuma requisição a CDN, o que permite a CSP `default-src 'self'`. |
| Testes | `vitest`, `@testing-library/react`, `jsdom` | F2 | Testes de componentes e da lógica do menu. |
| Estilo | CSS próprio, com variáveis seguindo o protótipo | F2 | Sem biblioteca de componentes nem framework de CSS. |

#### Implementações próprias (sem biblioteca)

| Componente | Pacote | Motivo e requisitos obrigatórios |
| :--- | :--- | :--- |
| BattlEye RCon (UDP, CRC32, sequência, keep-alive) | `internal/rcon` | Protocolo pequeno e sem biblioteca Go madura. Testado contra um servidor fake em UDP. Requisitos obrigatórios: (1) **keep-alive**: enviar um pacote de comando vazio a cada <= 30 s, porque o servidor derruba silenciosamente sessões ociosas (~45 s); (2) **reconexão transparente** com novo login ao detectar sessão perdida; (3) **remontagem de respostas multi-pacote** (cabeçalho `0x00 <total> <índice>`), necessária em `players` e listas de bans com servidor cheio; (4) responder (ACK) toda mensagem de servidor (`0x02`) recebida, senão o BattlEye a reenvia. |
| Steam A2S (`A2S_INFO`, `A2S_PLAYER`, `A2S_RULES`, challenge) | `internal/a2s` | Protocolo pequeno; evita dependência pouco mantida. |
| Parser da saída do SteamCMD e manifestos `.acf` | `internal/steamcmd` | Específico do domínio (progresso, erros, Steam Guard e leitura de `appworkshop_221100.acf` / `appmanifest_*.acf`). |
| Gerador de `serverDZ.cfg` e `BEServer_x64.cfg` | `internal/gamecfg` | Formato próprio do DayZ/BattlEye. |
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
│   ├── store/                   # SQLite (DSN pragmas), migrações (goose), queries (sqlc)
│   │   ├── migrations/*.sql
│   │   └── queries/*.sql
│   ├── supervisor/              # Ciclo de vida, reconciliação, readiness, liveness, crash loop, bootdiag
│   ├── proc/                    # proc_windows.go / proc_linux.go (spawn destacado, tupla do PID, memória)
│   ├── jobs/                    # Fila do SteamCMD + travas por instância
│   ├── steamcmd/                # Execução, parser do SteamCMD e parser ACF
│   ├── depot/                   # Versões imutáveis, junctions, GC
│   ├── gamecfg/                 # serverDZ.cfg, BEServer_x64.cfg, linha de comando e -par=
│   ├── keys/                    # Sincronização de .bikey
│   ├── rcon/                    # BattlEye RCon (keep-alive, multi-pacote, ACK)
│   ├── a2s/                     # Steam Query
│   ├── logtail/                 # fsnotify + polling
│   ├── backup/
│   ├── secrets/                 # AES-GCM, dpapi_windows.go
│   ├── audit/                   # Append-only + cadeia de hash
│   ├── netcheck/                # Bind de portas e portas reais por PID
│   ├── servicecontrol/          # [v3.4] Gestão do serviço (_windows.go/_linux.go) e interface Subsystem
│   ├── content/                 # [F3] xmlpatch, jsonpatch, catálogo, validador, rascunho/publicação
│   ├── api/                     # Named Pipe (F1), HTTP/WS (F2)
│   └── cli/                     # Comandos cobra do ord
├── web/                         # [F2] React + TypeScript, build embarcado
│   └── src/
│       ├── assets/              # Asset oficial da logo (logo-die.jpg, empacotado pelo Vite)
│       └── hooks/
│           └── useClockSecond.ts # [v3.4] Relógio único via useSyncExternalStore (anti-flicker)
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
| `internal/jobs`, `supervisor`, `logtail`, `rcon`, `a2s` | `golang-concurrency`, `golang-context` |
| `internal/store` | `golang-database` |
| Tratamento de erros e exit codes | `golang-error-handling`, `golang-safety` |
| `internal/secrets`, `audit`, `api`, `backup`, `steamcmd` | `golang-security` |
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
* `stdin`, `stdout` e `stderr` do filho MUST ser redirecionados para `NUL` (ou para arquivo em `profiles/`). MUST NOT ligar pipes do daemon ao filho: se o daemon morrer, o filho pode travar ou receber *broken pipe*.
* Após o *spawn*, persistir no `ord.db` a tupla `(pid, pid_started_at, pid_executable_path)`, obtida via `GetProcessTimes` e `QueryFullProcessImageNameW`.
* Ao reiniciar, o daemon reabre cada PID e só retoma o monitoramento se **os três campos** coincidirem. Divergência = PID reciclado -> instância reconciliada conforme §3.2.1.
* Aplicar `SetProcessAffinityMask` com `cpu_affinity_mask` logo após o *spawn*.

**Linux [F4]:**

* Cada instância roda em uma unidade gerada `ord-instance@<slug>.service` (`Type=simple`, `Restart=no`). O daemon a inicia via D-Bus/`systemctl start`, e o PID vem de `MainPID`.
* Como o processo pertence à própria unidade, parar `ordd.service` não afeta as instâncias, qualquer que seja o `KillMode` do daemon.
* A unidade de instância declara `ExecStop=/usr/local/bin/ord instance stop %i --system-shutdown` e `TimeoutStopSec = ORD_SHUTDOWN_TIMEOUT_SEC + 30`, de modo que o próprio systemd execute o desligamento gracioso.
* A afinidade de CPU é aplicada via `CPUAffinity=` na unidade.

**Canais de observabilidade (todas as plataformas):**

1. **BattlEye RCon (UDP, `127.0.0.1`):** comandos (`say -1`, `#lock`, `#shutdown`, `players`, `#kick`) e eventos/chat.
2. **Steam Query Protocol (A2S, UDP):** status, jogadores, mapa e fila. É a base da *liveness probe* (§5.5).
3. **Tail de arquivos (`fsnotify` + *polling* de fallback):** `*.RPT`, `script_*.log`, `crash_*.log` e `*.ADM` em `profiles/`, transmitidos via WebSocket. É a **única** fonte de console, já que o `stdout` do processo não é capturado.

### 3.2 Ciclo de Vida do Daemon e Ciclo de Vida do Host

| Evento | Comportamento obrigatório |
| :--- | :--- |
| `ordd` parado/reiniciado/atualizado | Instâncias **continuam rodando**. Jobs `running` na fila são marcados `failed` (`error_message = 'daemon_restart'`) e podem ser reenfileirados. Os estados das instâncias são reconciliados no boot (§3.2.1). |
| SteamCMD em execução durante a parada do daemon | O processo do SteamCMD é encerrado. O depósito não é afetado, porque downloads acontecem só no cache (§4.3). |
| Desligamento/reboot do host — Windows | O serviço aceita `SERVICE_ACCEPT_PRESHUTDOWN` e executa o desligamento gracioso **em paralelo** de todas as instâncias `running`, sem os avisos progressivos (envia `say -1`, `#lock` e `#shutdown` direto). O `desired_state` é preservado, para que as instâncias voltem quando o daemon subir depois do reboot (§3.2.1). Requisitos: (1) `ordd service install` grava `SERVICE_CONFIG_PRESHUTDOWN_INFO` via `ChangeServiceConfig2W` com `ORD_SHUTDOWN_TIMEOUT_SEC + 30 s`, porque o padrão do Windows é curto demais; (2) durante o desligamento o serviço reporta `svc.StopPending` periodicamente (a cada <= 5 s), incrementando `CheckPoint` e com `WaitHint` coerente, senão o SCM o considera travado. |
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

1. **Fila global do SteamCMD (`queue = 'steamcmd'`):** ordenada por `jobs.priority DESC, jobs.seq ASC`, com **uma única execução por vez** (mutex). Prioridade `1` (**urgente**) é dada a jobs que bloqueiam uma instância **já parada**, como o `update_server` disparado no passo 6 do `apply_update` (§5.3); os demais têm prioridade `0`. Um job urgente passa à frente dos que estão `queued`, mas nunca interrompe o job em execução. Dentro da mesma prioridade, a ordem é FIFO. Cobre `deploy`, `update_server` e `download_mod`. Impede a corrupção concorrente de `appworkshop_221100.acf` e `appmanifest_*.acf`. A saída (`stdout`/`stderr`) é transmitida em tempo real.
2. **Trava por instância (`queue = 'instance'`):** no máximo **uma operação de ciclo de vida por instância** ao mesmo tempo (`start`, `stop`, `restart`, `backup`, `restore`, `apply_update`, `wipe`, `wipe_undo`, `cleanup`, `content_publish`). Operações em instâncias diferentes rodam em paralelo e **não** aguardam a fila do SteamCMD.

Um job `apply_update` de instância MAY aguardar a conclusão de jobs `download_mod` dos quais dependa (`payload_json.depends_on`).

### 3.4 Comunicação Segura

**Acesso local (F1):**

* A CLI fala com o daemon por **Named Pipe** `\\.\pipe\ordd` (Windows) ou **Unix Socket** `/run/ord/ordd.sock` (Linux).
* A ACL do pipe/socket restringe o acesso ao grupo `Administrators` (Windows) / grupo `ord` (Linux) e à conta de serviço. No Windows: SDDL `D:P(A;;GA;;;BA)(A;;GA;;;SY)(A;;GA;;;OW)` (Administrators, SYSTEM e o dono do processo do daemon, que no serviço é `NT SERVICE\ToxicLoopZDaemon`).
* Transporte: HTTP/1.1 sobre o pipe, com as mesmas rotas `/v1/...` que a API HTTP da F2 vai expor. O usuário do SO chega no cabeçalho `X-Ord-Actor`; como o pipe só aceita contas administrativas, o valor é registrado como informado.
* Chamadas locais são tratadas com papel `Owner` e auditadas com `actor_type = 'local_cli'` e o usuário do SO como `actor_id`.

**Acesso remoto [F2]:**

* A API HTTP/WS escuta **exclusivamente** em `127.0.0.1:8740` por padrão.
* **Modelo padrão (Bare Metal / NAT / CGNAT):** túnel de saída via **Cloudflare Tunnel**, **Tailscale** ou *relay* próprio com WebSocket sobre mTLS. Nenhuma porta administrativa é exposta no firewall.
* **Modelo alternativo (VPS):** **Caddy** ou **Nginx** com TLS 1.3 na porta `443`, proxy reverso para o `ordd`, *rate limiting* e proteção contra força bruta.
* O `ord-web` é servido pelo próprio `ordd` na mesma origem da API. `ORD_CORS_ORIGINS` só é necessário em desenvolvimento (Vite em `localhost:5173`).

**Autenticação, autorização e auditoria [F2]:**

* **JWT** de acesso curto (`15m`, HMAC-SHA256) + **Refresh Token rotativo** (armazenado só como hash no banco) em cookie `HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/api/auth`. Reutilizar um refresh token já rotacionado revoga toda a família de tokens.
* Senhas de usuário com **Argon2id**.
* **API Keys com escopo** (`ord_sk_<prefixo>_<segredo>`): só o hash SHA-256 é armazenado. Podem ter escopo global ou por instância e expiração.
* **MFA (TOTP)** obrigatório para: `instance delete`, `backup restore`, *wipe* de persistência, `auth create-key` e rotação de segredos.
* **RBAC por instância:** papéis `Owner`, `Admin`, `Moderator` e `Viewer` (matriz na §3.5).
* **Audit Log append-only** com cadeia de hash (§8.1).
* **Implementação (F2, fatia 1):** pacote `internal/auth`.
  * **Senhas:** Argon2id com m=19 MiB, t=2, p=1 (perfil mínimo da OWASP), para não estourar a meta de memória; mínimo de 12 caracteres.
  * **Força bruta:** 5 falhas por usuário+IP bloqueiam por 15 minutos. Usuário inexistente gasta o mesmo tempo de verificação.
  * **Endereço do cliente:** atrás de proxy/túnel em loopback, vem de `CF-Connecting-IP` ou do último `X-Forwarded-For`.
  * **Rotas de sessão:** `POST /api/auth/login|refresh|logout`, `GET /api/auth/me` (papéis, para o menu), `POST /api/auth/password` (exige a senha atual) e `POST /api/auth/totp`.
  * **Refresh e CSRF:** o refresh e o logout recusam `Origin` de outro host. As rotas `/v1` usam só `Authorization: Bearer` (JWT ou `ord_sk_...`), então não dependem de cookie.
  * **MFA:** o código vai no cabeçalho `X-Ord-OTP`, a cada ação. O passo de 30 s usado fica gravado em `users.totp_last_step` (migração `00002_auth.sql`), então o mesmo código não vale duas vezes.
  * **Onde o MFA é exigido:** exclusão de instância, `backup restore`, *wipe* e *wipe-undo*, `stop --force`, `config set` de chaves de senha, criação de API key e troca de senha ou TOTP de outro usuário.
  * **Quem não passa por MFA:** API keys nunca executam ações com MFA. O pipe local (Owner do SO) não pede MFA.
  * **RBAC:** cada rota `/v1` tem uma política (papel mínimo, escopo global, por instância ou qualquer, e MFA) numa tabela. Um teste falha se alguma rota registrada ficar sem política. `GET /v1/instances` só lista as instâncias em que o usuário tem papel. Negativas viram auditoria `access.denied`.
  * **Listener HTTP:** sobe só com `ORD_JWT_SECRET`. `ORD_API_BIND` fora do loopback exige `ORD_TLS_CERT_FILE` (TLS 1.3); senão o daemon recusa iniciar (exit 3). `ORD_CORS_ORIGINS` só é aceito com `ORD_ENV=development`.
  * **Entrada padrão:** as senhas lidas da entrada padrão descartam o BOM UTF-8 que o PowerShell 5.1 insere ao canalizar texto para um executável.

### 3.5 Matriz RBAC [F2]

| Ação | Owner | Admin | Moderator | Viewer |
| :--- | :---: | :---: | :---: | :---: |
| Ver status, logs, jogadores | ✅ | ✅ | ✅ | ✅ |
| `rcon send` (mensagens, kick, ban) | ✅ | ✅ | ✅ | ❌ |
| start / stop / restart | ✅ | ✅ | ✅ | ❌ |
| Gerenciar mods, configs, backups | ✅ | ✅ | ❌ | ❌ |
| `backup restore`, *wipe* (MFA) | ✅ | ✅ | ❌ | ❌ |
| Criar/excluir instância (MFA na exclusão) | ✅ | ❌ | ❌ | ❌ |
| Usuários, papéis, API keys, segredos | ✅ | ❌ | ❌ | ❌ |
| [F3] Ver conteúdo e resultados do validador | ✅ | ✅ | ✅ | ✅ |
| [F3] Editar rascunho de conteúdo | ✅ | ✅ | ❌ | ❌ |
| [F3] Publicar, descartar ou reverter conteúdo | ✅ | ✅ | ❌ | ❌ |
| [v3.4] Ver estado do serviço e dos subsistemas (§16) | ✅ | ✅ | ❌ | ❌ |
| [v3.4] Reiniciar ou parar o daemon pelo painel (MFA) | ✅ | ❌ | ❌ | ❌ |
| [v3.4] Pausar ou retomar subsistemas (MFA para `liveness` e `backup_schedule`) | ✅ | ❌ | ❌ | ❌ |
| [v3.4] Console da instância: ler (IP/GUID mascarados para Viewer) | ✅ | ✅ | ✅ | ✅ |
| [v3.4] Console da instância: enviar comando RCon | ✅ | ✅ | ✅ | ❌ |

### 3.6 Segredos e Modelo de Ameaça

* **Chave mestra (`AES-256-GCM`, 32 bytes)** protege senhas RCon, senhas do `serverDZ.cfg` e segredos TOTP em repouso. Fontes aceitas, em ordem:
  1. **Windows:** arquivo `config/master.key.dpapi`, protegido via DPAPI no escopo da **máquina** e com ACL restrita a Administrators, SYSTEM, o dono e `NT SERVICE\ToxicLoopZDaemon` (leitura). É o padrão, criado por `ordd secrets init`. O escopo da conta de serviço deixaria de fora os comandos de administrador que precisam da chave (`ordd auth`, `ordd secrets`); ver §15.2.
  2. **Linux [F4]:** `LoadCredential=` do systemd (`$CREDENTIALS_DIRECTORY/master.key`).
  3. `ORD_MASTER_KEY_FILE` (arquivo com ACL restrita a `0600` ou equivalente).
  4. `ORD_MASTER_KEY` (hex). **Permitido apenas com `ORD_ENV=development`.** Em produção o daemon recusa a inicialização (exit `3`).
* **Rotação:** `ordd secrets rotate-master-key` recifra todas as colunas `*_enc` das tabelas principais (`instances`, `instance_server_cfg`, `users`) em uma única transação. `config_revisions` não armazena segredos (§4.8), evitando falhas de descriptografia após rotação.
* **Limite honesto do modelo:** a senha RCon e as senhas do `serverDZ.cfg` precisam existir em **texto puro** nos arquivos lidos pelo DayZ/BattlEye. A cifra no banco protege backups e exportações do `ord.db`, não o host. Por isso o daemon MUST aplicar ACL restrita (conta de serviço + Administrators) nas pastas `battleye/` e `configs/` de cada instância. Implementação: SDDL `D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;FA;;;OW)`, com a herança cortada e acesso só para Administrators, SYSTEM e o dono (a conta do daemon, que também roda a instância). Ela é aplicada na criação da instância e a cada boot; no Linux [F4], `chmod 700`.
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
│   └── certs/                               # Certificados TLS / mTLS [F2]
├── data/
│   └── ord.db                               # SQLite WAL
├── logs/
│   └── ordd.log                             # Logs estruturados JSON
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
        │   ├── @1559212036 -> <DATA_DIR>\depot\mods\1559212036\1732400000   (Junction, caminho ABSOLUTO)
        │   └── @local_server_tweaks -> <DATA_DIR>\depot\mods\local_server_tweaks\sha256-3f9a...
        ├── profiles/                        # .RPT, .ADM, script_*.log e configs JSON de mods
        ├── battleye/                        # -BEpath: BEServer_x64.dll (sincronizado) + BEServer_x64.cfg (gerado)
        ├── configs/
        │   ├── serverDZ.cfg                 # Gerado a partir do banco
        │   └── launch_params.txt            # Só flags auxiliares, via -par= (ver §4.5)
        ├── keys_extra/                      # .bikey adicionais mantidos manualmente pelo admin
        ├── backups/                         # Snapshots .zip com manifest.json (§5.7)
        └── wipes/                           # Persistência movida em wipes reversíveis (§5.8)
```

**Regras de links:**

* **Windows:** NTFS Junctions (`CreateSymbolicLink` não é usado). Junctions **só aceitam alvo absoluto**, então mover `ORD_DATA_DIR` invalida todos os links. `ordd doctor` MUST detectar links quebrados e `ord instance relink <slug>` (ou `doctor --fix`) os recria a partir do banco.
* **Linux [F4]:** symlinks absolutos.
* O nome do link é sempre `@<workshop_id>`.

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

* **Faixa reservada do motor:** `game_port ... game_port + 4`. **Observado empiricamente** (v2.4, `Get-NetUDPEndpoint` em servidor real): o motor abre `P` e `P+2` (2302, 2304). A porta 2306 vista na medição era o RCon do teste (`RConPort 2306`), e não uma porta do motor. `P+1`, `P+3` e `P+4` continuam reservadas como margem, para que nenhuma outra porta do ToxicLoopZ caia entre elas. O RCon (`+8`) fica fora da faixa.
* **Porta `8766/UDP`:** citada por fontes de hospedagem, mas **não foi aberta** pelo DayZ atual. O ToxicLoopZ não a aloca nem cria regra de firewall para ela.
* **Bind:** o servidor escuta em `0.0.0.0` (todas as interfaces).
* **Verificação empírica contínua:** após cada boot bem-sucedido, o daemon lista as portas UDP abertas pelo PID da instância (`GetExtendedUdpTable` no Windows, `/proc/net/udp` + inode do processo no Linux) e registra em log. Qualquer porta fora de `{faixa reservada, query_port, rcon_port}` gera o alerta `unexpected_port`. O socket do RCon pertence ao próprio processo do DayZ (o BattlEye roda dentro dele). Se `rcon_port` aparecer em qualquer endereço diferente de `127.0.0.1` (ex.: `0.0.0.0`), o daemon emite o alerta **crítico** `rcon_exposed`. Isso confirma ou corrige a faixa reservada em produção, sem depender de documentação de terceiros.
* **Validação na configuração:** o daemon MUST recusar a inicialização (exit `3`) se as fórmulas produzirem sobreposição entre quaisquer portas de quaisquer slots até `ORD_PORT_MAX_SLOTS` (game reservada, query e RCon de todos os slots, entre si).
* **Validação no boot:** antes de iniciar, testar *bind* UDP em todas as portas do slot. Porta ocupada -> exit `6` / status `stopped` com erro e diagnóstico `port_in_use` (§5.5.1), **nomeando o processo dono** da porta (PID e executável, via `GetExtendedUdpTable` no Windows). O `doctor` faz a mesma checagem para todas as instâncias paradas.
* **Onde cada porta é configurada:** `game_port` via `-port=`; `query_port` via `steamQueryPort` no `serverDZ.cfg`; `rcon_port` via `RConPort` no `BEServer_x64.cfg`.
* **Política de rede:** só as portas efetivamente usadas ficam públicas: `P`, `P+2` e a porta de Query (`steamQueryPort`, sem deslocamento). As regras são criadas por `ordd firewall sync`. `P+1`, `P+3` e `P+4` ficam reservadas, mas fechadas. RCon MUST ficar em `127.0.0.1` (`RConIP 127.0.0.1`). Confirmado no build 1.30 (S-8): com `RConIP 127.0.0.1` o socket do RCon é aberto só em loopback e não responde pela LAN.
* **Regras criadas por `ordd firewall sync` (Windows), por instância:**
  1. **Allow Inbound UDP** restrito a **porta + executável** (`<root>\server\DayZServer_x64.exe`) para `P`, `P+2` e `query_port`. Nunca regras de "programa inteiro" sem porta.
  2. **Block Inbound UDP** explícito em `rcon_port` (perfil todos). No Windows Firewall um Block explícito vence qualquer Allow, então isso neutraliza regras genéricas para `DayZServer_x64.exe` criadas pelo prompt do Windows ou por outros painéis, como defesa em profundidade caso um `BEServer_x64.cfg` seja editado à mão ou uma versão futura do BattlEye ignore o `RConIP` (o S-8 confirmou que hoje ele é respeitado). O tráfego de loopback não é afetado.
  3. O `doctor` (check `firewall_generic`) alerta sobre regras Allow de entrada, habilitadas e sem porta para o `DayZServer_x64.exe` de uma instância gerenciada. Se a regra `ToxicLoopZ <slug> RCon bloqueio` existir e estiver ativa, o resultado é `ok` (regra neutralizada); se não, é `warn`, com a porta RCon exposta. A leitura não exige elevação e usa o objeto COM `HNetCfg.FwPolicy2`, que devolve valores numéricos independentes do idioma. Leva cerca de 0,5 s; os cmdlets `Get-NetFirewall*` levaram ~90 s numa máquina com 236 regras para `DayZServer_x64.exe`.
* `ordd firewall sync` aplica as regras com `netsh advfirewall` (os argumentos não dependem do idioma do Windows): apaga e recria as regras `ToxicLoopZ <slug> jogo` e `ToxicLoopZ <slug> RCon bloqueio`. Ele confere o token elevado antes de começar (sem elevação: exit `9`, nada alterado) e aceita `--dry-run`. Também apaga, pelo nome, as regras de instâncias excluídas. Os slugs vêm da auditoria (`instance.delete` com sucesso; `audit_logs.instance_id` não tem FK). Um slug reaproveitado por uma instância nova não é tratado como órfão.

### 4.3 Depósito Versionado de Mods

O depósito resolve dois problemas: mods compartilhados entre instâncias rodando em momentos diferentes e a proibição de alterar `.pbo` em uso.

**Fluxo de download (Steam):**

1. O SteamCMD baixa para `depot/cache/` (`force_install_dir depot/cache`, `workshop_download_item 221100 <id> validate`). O cache é descartável e pertence ao SteamCMD.
2. Concluído o download, o daemon lê o `timeupdated` **efetivamente gravado** pelo SteamCMD para aquele item em `depot/cache/steamapps/workshop/appworkshop_221100.acf`. **Esse valor, e não o retornado antes pela Steam Web API, é a versão.** Isso evita a corrida em que a API devolve `T1`, o autor publica `T2` e o SteamCMD baixa `T2`. Se a versão lida já existir em `mod_versions`, o download é descartado (idempotente).
3. O daemon **copia** o conteúdo para `depot/mods/<id>/<timeupdated>.tmp/`, calcula `content_hash` e o tamanho, indexa os `.bikey` e faz `rename` atômico para `depot/mods/<id>/<timeupdated>/`.
   * Hardlinks a partir do cache são **proibidos**: o SteamCMD pode reescrever arquivos no lugar em downloads futuros (⚠ Spike S-5).
4. Registra a linha em `mod_versions` com `status = 'ready'` e atualiza `mods.remote_updated_at = max(remote_updated_at, timeupdated * 1000)`.

**Normalização de *case* (Linux) [F4]:** o servidor DayZ Linux exige nomes de pastas e arquivos de mods em **minúsculas**. Ao publicar uma versão no depot em host Linux, o daemon renomeia a árvore para minúsculas (pastas, `.pbo`, `.bisign`, `keys/`) e falha a publicação (`case_collision`) se dois nomes colidirem após a conversão. Em Windows nada é renomeado.

**Coleções e dependências da Oficina:**

* `ord mod add <slug> <id|url>` aceita o ID ou link de um item **ou de uma coleção**. Coleções são expandidas via `ISteamRemoteStorage/GetCollectionDetails` (API pública, sem key) e cada item entra como mod da instância, na ordem da coleção, mostrando a lista para confirmação antes (`--yes` sem terminal). Coleções aninhadas não são expandidas; itens indisponíveis são pulados e itens que já estão na instância são mantidos.
* **Itens obrigatórios** ("Required items", ex.: CF) não existem na API, só na página web do item. O daemon MAY lê-los dessa página em modo *best-effort* (só o bloco de itens obrigatórios, nunca outros links) e **apenas alerta** sobre os ausentes, oferecendo adicioná-los. Nunca instala dependências sem confirmação. Falha de leitura da página não é erro.

**Mods locais:**

* `ord mod import-local <local_slug> --path <dir>` copia o diretório para `depot/mods/local_<slug>/sha256-<hash>/`. Reimportar com conteúdo novo cria nova versão. O diretório de origem nunca é vinculado diretamente a uma instância.

**Troca de versão:**

* Uma instância só troca o alvo da junction `@<id>` **com o processo parado**, durante `apply_update`/`start`.
* `instance_mods.active_version` registra a versão vinculada. `pinned_version`, se definido, impede atualização automática daquele mod naquela instância.
* **Implementação F1 (até o rollout por janela, §5.2):** o primeiro download de um mod ativa a versão em todas as instâncias que o esperam (`active_version` nulo). Downloads seguintes só publicam a versão; ela entra no **próximo boot** da instância (com `auto_update = 1` e sem pin), quando o supervisor recalcula a versão alvo, recria as junctions e sincroniza as `.bikey`. Mudanças em mods com a instância rodando marcam `config_pending_restart = 1`.
* Nomes de `.bikey` vêm do conteúdo do mod e são validados (sem separadores nem `..`) antes da cópia para `server/keys/`.

**Coleta de lixo:**

* Uma versão vira `gc_pending` quando nenhuma linha de `instance_mods.active_version` a referencia e ela não está entre as `ORD_DEPOT_KEEP_VERSIONS` mais recentes do mod.
* `ord depot gc` remove versões `gc_pending` (execução manual; não há GC automático diário).

**Restrição de compatibilidade com o cliente:** a Oficina entrega aos jogadores **sempre a versão mais recente**. Uma instância com versão antiga de um mod `mod_type = 'mod'` passa a recusar jogadores atualizados por divergência de assinatura. Por isso a política de rollout (§5.2) limita o atraso de atualizações de mods de cliente.

### 4.4 Missão da Instância

* Na criação, o daemon clona `server/mpmissions/<mission_template>/` (ex.: `dayzOffline.chernarusplus`) para `server/mpmissions/ord.<mapa>/` e grava esse nome em `instances.mission_folder`.
* O `serverDZ.cfg` aponta `template = "ord.<mapa>";`. O `app_update ... validate` só restaura arquivos de pastas vanilla, e a missão da instância fica intocada.
* O daemon grava o hash dos arquivos do template no momento do clone. Após `app_update`, se o template vanilla mudou, emite o alerta `mission_template_changed` com a lista de arquivos alterados (ex.: `types.xml`). **Não há merge automático.**
* Persistência: `server/mpmissions/<mission_folder>/storage_<instanceId>/`, com `instanceId` vindo de `instance_server_cfg.instance_id_cfg` (padrão `1`).
* `ordd doctor` SHOULD alertar quando `db/messages.xml` da missão contém entradas de shutdown/restart que concorrem com o agendamento do ToxicLoopZ.

### 4.5 Parâmetros de Inicialização

**Estratégia híbrida (S-1 resolvido):** o `DayZServer_x64.exe` não reconhece de forma confiável parâmetros estruturais dentro do arquivo `-par=`. Os argumentos são divididos em duas classes:

| Classe | Onde vai | Parâmetros |
| :--- | :--- | :--- |
| **Estruturais** (rede, caminhos, mods, recursos nativos) | **Linha de comando principal** (argv do `CreateProcessW`) | `-config=`, `-port=`, `-profiles=`, `-BEpath=`, `-mod=`, `-serverMod=`, `-cpuCount=`, `-limitFPS=` |
| **Flags auxiliares** (logging e diagnóstico, sem valor de caminho/rede) | `configs/launch_params.txt`, referenciado por `-par=` | `-doLogs`, `-adminLog`, `-netLog`, `-freezeCheck` e demais itens de `extra_cli_flags_json` |

Linha de comando gerada (ordem fixa; caminhos absolutos entre aspas):

```text
"<root>\server\DayZServer_x64.exe" "-config=<root>\configs\serverDZ.cfg" -port=2302 "-profiles=<root>\profiles" "-BEpath=<root>\battleye" -cpuCount=4 -limitFPS=200 "-mod=@1559212036;@1564026768" "-serverMod=@local_server_tweaks" "-par=<root>\configs\launch_params.txt"
```

Conteúdo de `configs/launch_params.txt` (um argumento por linha):

```text
-doLogs
-adminLog
-netLog
-freezeCheck
```

Regras:

* Argumentos `-mod=`/`-serverMod=` vazios são omitidos. Se `extra_cli_flags_json` estiver vazio, `-par=` também é omitido.
* **Validação de `extra_cli_flags_json`:** o daemon MUST rejeitar (exit `2`) qualquer flag cujo nome pertença à classe estrutural (comparação *case-insensitive*) ou que contenha `=` com caminho ou porta. Também são recusados `-par` e `-mission`: com `-mission=` o servidor entra num modo de teste que adiciona um jogador local e se encerra sozinho em 10 s (observado nos spikes da v3.3); a missão vem sempre do `template` do `serverDZ.cfg`. Parâmetros estruturais só podem ser definidos pelos campos próprios da instância.
* **Limite de linha de comando:** como `-mod=` volta para a argv, o daemon MUST validar o tamanho total contra o limite de 32 767 caracteres do `CreateProcessW` (exit `6` com erro explícito se excedido). Com nomes curtos `@<workshop_id>` (~12 caracteres por mod), o limite só é atingido com milhares de mods.
* O working directory do processo é `<root>\server`.

**Classificação de mods:**

| `mod_type` | Destino | Ordem | `.bikey` copiadas por padrão |
| :--- | :--- | :--- | :--- |
| `mod` | `-mod=` (exigido do cliente) | `load_order ASC` | Sim (`copy_keys = 1`) |
| `servermod` | `-serverMod=` (só servidor) | `load_order ASC` | Não (`copy_keys = 0`); só com opt-in explícito |

`load_order` é único por `(instance_id, mod_type)`. O SQLite verifica `UNIQUE` linha a linha e não suporta constraints adiáveis, então `mod reorder` MUST atualizar em **duas fases** na mesma transação: primeiro `SET load_order = -load_order` em todos os mods do tipo, depois aplicar `1..N` na nova ordem.

### 4.6 BattlEye

Antes de cada boot:

1. **Verificar** (não copiar) que `server/battleye/BEServer_x64.dll` existe. Se faltar, o boot é recusado com o diagnóstico `battleye_init` (§5.5.1) e a sugestão de rodar `app_update validate`. O ToxicLoopZ **não** copia a DLL para o `-BEpath`: o próprio DayZ faz isso no boot (S-4, abaixo).
2. Remover arquivos órfãos `BEServer_x64_active_*.cfg` em `<root>/battleye/`. Durante a execução o BattlEye renomeia o `BEServer_x64.cfg` para `BEServer_x64_active_<hex>.cfg`. Esse arquivo contém a `RConPassword` em texto puro, por isso a pasta `battleye/` segue a ACL restrita da §3.6 e o arquivo é removido depois de cada parada.
3. Regerar `BEServer_x64.cfg` a partir do banco:

```text
RConPassword <senha descriptografada>
RConIP 127.0.0.1
RConPort 2310
RestrictRCon 0
```

`RConPort` MUST ser sempre gravado explicitamente. O BattlEye do DayZ não tem porta RCon padrão fixa: sem `RConPort`, ele pode escolher uma porta aleatória, o que quebra a alocação determinística e o health check. O valor MUST NOT ser igual à porta do jogo (o BattlEye recusa) e, pela validação de sobreposição da §4.2, também não pode cair na faixa reservada do motor.

**Comportamento observado no build 1.30 (S-4, resolvido na v3.3):**

* No boot, o DayZ sincroniza sozinho `BEServer_x64.dll` de `<pasta do executável>/battleye/` para o `-BEpath`. Se a DLL está ausente no `-BEpath`, ela é copiada. Se a cópia é idêntica, nada é alterado.
* Se `<pasta do executável>/battleye/` não existe, o DayZ **apaga** a DLL que estava no `-BEpath`, o BattlEye não sobe e o servidor fica parado na janela `Server creation failed : <porta>`, com as portas do jogo abertas, mas sem query nem RCon. O daemon trata esse estado como `battleye_init` (o processo não encerra sozinho: o timeout de readiness o derruba).
* A `BEServer_x64.dll` não tem recurso de versão (`FileVersion` e `ProductVersion` vazios). A data de modificação também não serve: cópias com o mesmo SHA-256 tinham datas diferentes. Para diagnóstico, o daemon registra o SHA-256 e o `TimeDateStamp` do cabeçalho PE das duas cópias a cada boot.
* O mesmo vale com `-BEpath` customizado e com o padrão `<profiles>/BattlEye`.
* Numa parada graciosa (`#shutdown`), o próprio BattlEye apaga o `BEServer_x64_active_<hex>.cfg`. O passo 2 acima continua necessário para limpar o que sobra depois de crash ou kill.

Se o BattlEye não estiver ativo, o RCon não existe e o desligamento gracioso é impossível. O health check pós-boot (§5.5) trata falha de *handshake* RCon como falha de boot.

### 4.7 Sincronização de `.bikey`

A pasta `server/keys/` é **totalmente gerenciada** pelo daemon. Em todo boot ou `apply_update`:

1. Remover todos os arquivos de `server/keys/`, **exceto `dayz.bikey`**.
2. Para cada mod habilitado com `copy_keys = 1`, copiar os `.bikey` indexados em `mod_versions.bikeys_json` (pastas `Keys/` ou `Key/`, *case-insensitive*) da `active_version`.
3. Copiar todo o conteúdo de `<root>/keys_extra/`.
4. **Colisão:** dois arquivos com o mesmo nome e hashes diferentes -> abortar o boot com erro `bikey_conflict` listando os mods envolvidos.

O `serverDZ.cfg` é gerado com `verifySignatures = 2` por padrão.

### 4.8 Alterações de Configuração e Histórico

**Nada é escrito nos arquivos de uma instância em execução.** O DayZ mantém *locks* e lê esses arquivos em momentos imprevisíveis. Por isso:

* Toda mudança de configuração (`ord instance config set`, mods, `-cpuCount`, senhas, etc.) é gravada **só no banco**. Se a instância estiver rodando, `instances.config_pending_restart = 1` e a resposta informa que a mudança vale no próximo restart. `serverDZ.cfg`, `BEServer_x64.cfg`, junctions e `.bikey` são regenerados apenas no boot (§4.5–§4.7).
* Operações que tocariam diretamente arquivos de uma instância rodando (restore, wipe, troca de missão, import de mod local para uma instância) são recusadas com exit `9` (API: `409 Conflict`) e a mensagem explica que é preciso parar a instância.
* `ord instance inspect` e o `ord-web` [F2] exibem um aviso de "alterações pendentes de restart", com o diff entre o que está em uso e o que está no banco.

**Histórico de configuração:**

* Cada mudança de configuração de uma instância grava uma linha em `config_revisions` (§8.1) com um **snapshot JSON completo** da configuração não-sensível da instância (campos de `instances` que afetam o boot, `instance_server_cfg` e `instance_mods`), o ator e o motivo.
* **Segredos fora do histórico:** `config_revisions.snapshot_json` MUST NOT armazenar `rcon_password_enc`, `password_enc` ou `admin_password_enc` nem qualquer valor **derivado** das senhas (hash, hash truncado, HMAC): senhas de servidor DayZ costumam ser curtas e um derivado delas é quebrável por força bruta. O snapshot guarda apenas `has_password` e os **contadores de versão** `rcon_password_ver`, `password_ver` e `admin_password_ver` (§8.1), incrementados pelo daemon a cada troca da senha correspondente; o diff mostra "senha alterada" quando o contador muda. Assim, `ordd secrets rotate-master-key` não invalida revisões antigas e `config restore` preserva sempre as senhas atuais da instância.
* **Limite do `config restore` com senhas:** como as senhas atuais são sempre preservadas, restaurar uma revisão em que o servidor não tinha senha de entrada **não** remove a senha atual. Para isso o operador usa `ord instance config set <slug> password=` explicitamente; o `config restore` avisa quando `has_password` da revisão difere do estado atual.
* **Comandos:** `ord instance config history <slug>` lista as revisões; `ord instance config diff <slug> <rev> [<rev2>]` mostra o diff linha a linha do `serverDZ.cfg` (com senhas mascaradas) e da linha de comando **gerados** por cada revisão; `ord instance config restore <slug> <rev>` cria uma **nova** revisão igual à antiga (o histórico nunca é reescrito).
* **Interação de `config restore` com o depósito (`depot gc`):** se a revisão restaurada referenciar um mod Steam removido ou uma `pinned_version` já coletada pelo `depot gc`, o daemon recria o vínculo com `active_version = NULL` e `pinned_version = NULL`, re-enfileira `download_mod` e emite aviso explícito. Se referenciar um mod `source = 'local'` que não exista mais no depósito, o `config restore` MUST falhar com exit `9` listando o mod ausente.
* Retenção: últimas `ORD_CONFIG_HISTORY_MAX` (padrão `100`) revisões por instância.

Implementação F1 (`internal/settings`):

* `config set` aceita várias `chave=valor` de uma vez, aplicadas atomicamente. As chaves usam os nomes do snapshot (`max_players`, `restart_cron`, `shutdown_warn_mins=10,5,1`, `extra_flags=-doLogs,-adminLog`...), mais `extra.<chave>` (vazio remove; números e booleanos viram literais) e as senhas `password` (vazio remove), `admin_password` e `rcon_password` (`random` gera 24 caracteres). Antes de gravar, o daemon gera o `serverDZ.cfg` e a linha de comando com senhas fictícias para validar tudo.
* Geram revisão: `config set`, `config restore`, a criação da instância e toda mudança de mods (`add`, `remove`, `reorder`, `pin`, `unpin`). A auditoria de `config.set` registra só as chaves, nunca os valores.
* `config diff` compara as seções geradas (`serverDZ.cfg`, linha de comando com um argumento por linha, `launch_params.txt`, automação e mods) e mostra "senha ... alterada" pelos contadores de versão. Sem `<rev2>`, compara com a configuração atual.
---

## 5. Fluxos de Deploy, Atualização e Saúde

### 5.1 Detecção de Atualizações

* **Mods:** um *scheduler* (padrão a cada `15m`) envia uma única requisição `POST` em lote para `https://api.steampowered.com/ISteamRemoteStorage/GetPublishedFileDetails/v1/` com todos os `workshop_id` de `source = 'steam'` vinculados a alguma instância. Não exige API key.
  * `result != 1` ou item oculto/removido -> `mods.remote_status = 'removed' | 'private' | 'error'` e alerta. A versão local continua utilizável.
  * `time_updated` (segundos) é convertido para ms na borda (`* 1000`) e gravado em `mods.remote_updated_at`. Se for maior que a versão `ready` mais recente (também convertida para ms na comparação) -> enfileira `download_mod`. A versão final é definida pelo `.acf` após o download (§4.3), nunca por este valor.
* **Servidor:** cronjob (padrão `30m`) executa `steamcmd +login <ORD_STEAM_USER> +app_info_update 1 +app_info_print <app_id> +quit` (anônimo só sem conta configurada) e lê o `buildid` do branch configurado.
  * **`+app_info_update 1` é obrigatório.** Sem ele o SteamCMD devolve dados em cache e a detecção nunca dispara.
  * Compara com `appmanifest_<app_id>.acf` de cada instância.
* **Branches suportados:** `stable` (AppID `223350`) e `experimental` (AppID `1042420`), por instância. Não é possível manter uma instância `stable` em build antigo de forma útil: o cliente do jogo atualiza automaticamente e um servidor desatualizado recusa conexões.
* **Retentativas do SteamCMD:** falhas transitórias (incluindo `Timeout downloading item`) são repetidas até `ORD_STEAMCMD_RETRIES` vezes com backoff exponencial (30 s, 60 s, 120 s...). Esgotadas -> job `failed` + alerta + exit `7` na CLI.
* **Autenticação Workshop:** o download de `221100` exige conta Steam proprietária do DayZ. O daemon reutiliza a sessão em cache do SteamCMD. Se o token expirar, o job fica `failed` com `error_message = 'steam_guard_required'` (pedido de código) ou `'auth_required'` (sem sessão em cache: o SteamCMD pede a senha) até o operador executar `ord steam auth` (ou o fluxo equivalente no `ord-web` [F2]). Os dois prompts são detectados mesmo sem quebra de linha e o SteamCMD é encerrado na hora, para não travar a fila.
* `ord steam auth` roda sem retentativas (repetir login pode bloquear a conta) e usa a mesma trava da fila do SteamCMD. A senha só existe em memória e na linha de comando do processo do SteamCMD durante o login; sem terminal, exige `--password-stdin`.

### 5.2 Política de Rollout

Para cada instância afetada por uma nova versão de mod ou build, o momento de aplicar segue `update_mode`:

| `update_mode` | Mod `servermod` | Mod `mod` ou update do servidor |
| :--- | :--- | :--- |
| `immediate` | Aplica assim que o download termina. | Aplica assim que o download termina. |
| `scheduled` | Aguarda a próxima janela de `restart_cron`. | Aguarda a janela **ou** `ORD_CLIENT_UPDATE_MAX_DELAY` (padrão `30m`), o que vier primeiro. Os clientes já têm a versão nova e não conseguem entrar. |
| `manual` | Não aplica. Marca `sync_status = 'update_available'`. | Não aplica. Marca `sync_status = 'client_mismatch_risk'` e alerta. |

Mods com `pinned_version` ou `auto_update = 0` nunca entram no rollout automático.

Implementação F1 (`internal/updates`):

* O planejador roda a cada 30 s, só para instâncias `running`. A pendência é "mod com versão `ready` mais nova que a ativa (com `auto_update` e sem pin)" ou "`buildid` público diferente do instalado com `auto_update_server = 1`".
* O momento é calculado a partir de quando a pendência foi notada. Sem `restart_cron`, `scheduled` aplica em `ORD_CLIENT_UPDATE_MAX_DELAY` também para `servermod`. Esse marco fica em memória: se o daemon reiniciar, o prazo recomeça.
* Aplicar é um restart com os avisos de `shutdown_warn_mins_json` (§5.3). O `app_update` do servidor roda no meio, com a instância parada, como job urgente. As versões novas de mods entram no boot (§4.3). O restart e o `apply_update` ficam registrados em `jobs` na fila `instance`.
* O `restart_cron` dispara o restart agendado. Com `restart_when_empty = 1`, ele é adiado enquanto o A2S mostrar jogadores, conferindo a cada rodada, até `restart_max_defer_min`. Rollouts de mods de cliente e do servidor nunca são adiados.

### 5.3 Pipeline de Aplicação Segura (`apply_update`)

1. **Pré-condições:** todas as versões de mods necessárias já baixadas e publicadas (`mod_versions.status = 'ready'`). O servidor continua online durante os downloads de mods. Updates do **servidor** não têm pré-download na F1: o delta é aplicado diretamente em `server/` no passo 6, com a instância parada (downtime curto, proporcional ao tamanho do patch).
   * *Evolução futura (fora da F1):* cache compartilhado `depot/server/<app_id>/` atualizado online e sincronizado para `instances/<slug>/server/` no passo 6. Compensa a partir de 3+ instâncias no mesmo branch.
2. **Avisos progressivos (RCon):** `say -1 <mensagem>` em cada minuto de `shutdown_warn_mins_json` (ex.: `[10, 5, 1]`). Aos 60 s, envia `#lock`.
3. **Kick opcional:** se `kick_before_shutdown = 1`, nos últimos 10 s executa `#kick` nos jogadores restantes. Desligado por padrão: o `#shutdown` já serializa os jogadores.
4. **Encerramento gracioso com watchdog:** envia `#shutdown`, monitora o PID e espera até `ORD_SHUTDOWN_TIMEOUT_SEC` (padrão `90s`).
   * Processo encerrou -> segue.
   * Timeout -> encerramento forçado **somente** se o RCon aceitou `#shutdown` ou se a instância já estava classificada `frozen` (§5.5). Emite alerta `anomalous_shutdown`.
   * RCon indisponível com processo saudável -> **abortar** o `apply_update`, manter a instância rodando e alertar (`rcon_unavailable`). Ver §5.6 para parada manual.
5. **Snapshot:** se `backup_before_upd = 1`, cria backup `pre_update` consistente (§5.7).
6. **Aplicação** (instância parada):
   * Se houver update de servidor: `app_update <app_id> validate` em `server/`, na fila do SteamCMD com **prioridade urgente** (`priority = 1`, §3.3), já que a instância está parada esperando. Depois, verificar a presença de `server/battleye/BEServer_x64.dll` (§4.6; o DayZ a leva ao `-BEpath` no boot) e verificar mudanças no template de missão (§4.4).
   * Atualizar `instance_mods.active_version` e recriar as junctions.
   * Sincronizar `.bikey` (§4.7).
   * Se houver rascunho de conteúdo em `pending_publish` [F3], aplicá-lo conforme a política da §13.3 antes de gerar configs.
   * Regerar `serverDZ.cfg`, `BEServer_x64.cfg` e `launch_params.txt`.
7. **Boot + health check** (§5.5). Falha de boot após update -> status `crashed`, alerta com o trecho relevante do `.RPT`. **Não há rollback automático de versão** na F1. O operador pode fixar a versão anterior com `ord mod pin`.

### 5.4 Deploy de Nova Instância

1. Validar slug (`^[a-z0-9_]{3,40}$`), nome, mapa/template e branch.
2. Em transação SQLite: reservar o menor `port_slot` livre, derivar as portas e inserir `instances` + `instance_server_cfg`.
3. Provisionar a árvore (`server/`, `profiles/`, `battleye/`, `configs/`, `keys_extra/`, `backups/`, `wipes/`) e aplicar as ACLs (§3.6).
4. Enfileirar `deploy` na fila do SteamCMD (`app_update <app_id> validate` com `force_install_dir <root>/server`).
5. Clonar a missão (§4.4) e verificar `server/battleye/BEServer_x64.dll` (§4.6).
6. Gerar senha RCon aleatória (CSPRNG, 24 caracteres alfanuméricos), cifrar no banco e gerar `serverDZ.cfg`, `BEServer_x64.cfg` e `launch_params.txt`.
7. Marcar `status = 'stopped'`, `desired_state = 'stopped'`.

Detalhes de implementação:

* Durante o deploy a instância fica em `status = 'updating'` (o `start` é recusado com exit `6`). Falha no SteamCMD -> job `failed` com o código classificado (ex.: `no_subscription`, `steam_guard_required`), instância volta para `stopped` sem `server_build_id`; `ord instance deploy <slug>` repete o `app_update validate` como job urgente.
* O dedicado (`223350`/`1042420`) é baixado com `+login <ORD_STEAM_USER>`, a mesma conta do Workshop, usando a sessão em cache do `ord steam auth`. **Não é anônimo:** com `+login anonymous` a Steam responde `No subscription`. A redação anterior dizia anônimo, e a validação real a desmentiu (§15.6). Sem `ORD_STEAM_USER`, `create`, `deploy` e o update do servidor recusam na hora (exit 9).
* `passwordAdmin`: a senha entra pela CLI (`--admin-password-stdin`) e nunca volta pela API. Sem ela, o daemon gera uma aleatória (16 caracteres) e a guarda cifrada.
* A missão é clonada só no primeiro deploy. Nos seguintes, se o hash do template vanilla mudou, o daemon emite `mission_template_changed` e não toca na missão da instância (T-4).

### 5.5 Health Check, Liveness e Crash Loop

**Readiness (pós-boot):**

* Durante os primeiros `ORD_RPT_INSPECT_SEC` (padrão `60`), inspecionar `.RPT`, `script_*.log` e `crash_*.log` buscando padrões fatais (`Missing addon`, erros de compilação de script, erro de sintaxe XML). Encontrou -> boot falhou.
* A instância é considerada `running` quando **A2S responde e o handshake RCon é aceito** dentro de `ready_timeout_sec` (padrão `ORD_READY_TIMEOUT_SEC` = `600`).
* O A2S responde bem antes do RCon (S-6: 14 s contra 68 s no vanilla; 50 s contra 222 s com 34 mods, Deer Isle e 99 MB de persistência). Por isso o **handshake RCon é o marco real de prontidão**: com A2S respondendo e RCon ainda não, a instância fica em `starting`, nunca em `running`, e o servidor já pode aparecer no navegador de servidores antes de estar pronto.
* Cada boot bem-sucedido grava `instances.last_ready_ms` (tempo até o handshake RCon). O `ord instance inspect` e o `doctor` avisam quando `last_ready_ms` passa de 70% do `ready_timeout_sec` efetivo, sugerindo aumentá-lo.
* Processo encerrou ou timeout -> boot falhou.
* **Código de saída não distingue parada graciosa de crash:** no build 1.30 o `DayZServer_x64.exe` sai com `0xFFFFFFFF` (-1) mesmo depois de um `#shutdown` bem-sucedido (cerca de 8 s no vanilla). O supervisor classifica a saída pelo contexto (houve `#shutdown` enviado pelo daemon? o `.RPT` termina com `Termination successfully completed`?), nunca pelo código de saída.

**Liveness (contínua, só em `running`):**

* A2S a cada `ORD_LIVENESS_INTERVAL_SEC` (padrão `30`).
* `ORD_LIVENESS_FAILURES` (padrão `4`) falhas consecutivas **e** RCon sem resposta -> instância `frozen` -> encerramento forçado permitido -> reinício se `desired_state = 'running'`.

**Saída limpa não pedida pelo daemon:** se o processo sai e o `.RPT` termina com `Termination successfully completed`, mas o daemon não enviou `#shutdown` (admin no jogo, outro painel, `messages.xml`), a saída **não** conta como crash: status `stopped`, alerta `external_shutdown`, e reinício normal se `desired_state = 'running'`.

**Crash loop:**

* Toda saída inesperada ou boot falho incrementa `crash_count`. Um período `running` estável de 10 min zera o contador.
* `crash_count >= ORD_CRASH_LOOP_MAX` -> `status = 'crash_loop'`, `restart_paused = 1`, alerta. Só sai do estado com `ord instance start <slug>` manual.

#### 5.5.1 Diagnóstico de Falha de Boot

Todo boot falho (readiness não atingida, processo encerrado ou padrão fatal no log) MUST produzir um **diagnóstico classificado**, gravado em `instances.last_boot_failure_json`, exibido em `ord instance inspect`, no `ord-web` [F2] e no alerta.

| Código | Sinal (heurístico) | Ação sugerida exibida ao operador |
| :--- | :--- | :--- |
| `missing_addon` | `Missing addon '<nome>'` no `.RPT` | Nomeia o addon; verificar `-mod=`, ordem de carga e dependências (ex.: CF). |
| `unsigned_pbo` | Mensagem de assinatura/`.bisign` inválido | Verificar `.bikey` do mod e `verifySignatures`. |
| `port_in_use` | Falha de *bind* no log ou no teste pré-boot | Nomeia a porta e o processo dono (`netcheck`). |
| `server_cfg_syntax` | Erro de parse do `serverDZ.cfg` | Aponta a linha quando o log a informa. |
| `economy_load` | Erro de XML/CE (`types.xml`, `events.xml`, `cfgeconomycore.xml`) | Nomeia o arquivo. |
| `script_compile` | Erro de compilação em `script_*.log` | Nomeia o mod/arquivo do script. |
| `battleye_init` | BattlEye não inicializou / RCon sem handshake / `server/battleye/` ausente / janela `Server creation failed : <porta>` | Verificar `server/battleye/BEServer_x64.dll` (rodar `app_update validate`) e `-BEpath` (§4.6). |
| `unknown` | Nenhum padrão reconhecido | — |

* A classificação é **heurística**: o diagnóstico sempre inclui as linhas brutas do log que o originaram (até 20), e a UI deixa isso explícito.
* Os padrões ficam em uma tabela versionada em `internal/supervisor/bootdiag`, com teste para cada código usando trechos reais de log.

#### 5.5.2 Restart Inteligente

Complementos ao `restart_cron` (por instância, todos desligados por padrão):

* **Adiar com jogadores online** (`restart_when_empty = 1`): um restart **agendado** é adiado enquanto o A2S reportar jogadores, verificando a cada minuto, até `restart_max_defer_min` (padrão `60`). Esgotado o limite, o restart ocorre normalmente com avisos.
* **Restart por memória** (`mem_restart_mb`): se o consumo privado de memória do processo (`PrivateUsage` via `PROCESS_MEMORY_COUNTERS_EX` no Windows; `RssAnon`/`VmRSS` no Linux [F4], evitando falsos positivos de cache compartilhado de `.pbo` presentes no *Working Set*) ultrapassar o limite por 5 minutos seguidos, agenda um restart com o fluxo normal de avisos (§5.3, passos 2–4) e auditoria `instance.restart` com `reason = 'memory_threshold'`.
* **Nunca adiados:** rollouts de mods `mod` e de update do servidor (§5.2), que respeitam só `ORD_CLIENT_UPDATE_MAX_DELAY`, e restarts manuais.

### 5.6 Parada Manual (`instance stop`)

* Caminho padrão: avisos -> `#lock` -> `#shutdown` -> watchdog (igual à §5.3).
* `--force-after <dur>`: aceito apenas se `dur >= ORD_SHUTDOWN_TIMEOUT_SEC`. Valor menor -> exit `2`.
* `--force` (RCon indisponível ou instância `frozen`): exige confirmação interativa (TTY) ou `--yes`, MFA em acesso remoto [F2], e gera auditoria `instance.force_kill`.

### 5.7 Backups

| Tipo | Quando | Consistência |
| :--- | :--- | :--- |
| `pre_update` | Automático no `apply_update` | `consistent` (instância parada) |
| `pre_restore` | Automático antes de todo `restore` | `consistent` |
| `manual` | `ord backup create` com instância parada | `consistent` |
| `manual --online` | Instância rodando | `best_effort` (arquivos de `storage_*` podem estar em escrita) |
| `scheduled` | Cron opcional por instância (padrão desligado) | `best_effort` se rodando |

**Conteúdo:** pasta completa da missão (`mpmissions/<mission_folder>/`, incluindo `storage_*`), `profiles/` **sem** `*.RPT`/`*.log`/`*.ADM`/`*.mdmp`/`*.bidmp` (minidumps de crash podem passar de 1 GB), `configs/serverDZ.cfg` e `keys_extra/`. Formato `zip` com `manifest.json` (versões de mods ativas, build do servidor, hash SHA-256 de cada arquivo).

**Retenção:** por tipo, mantendo os `backup_retention` mais recentes. Backups `pre_restore` só são removidos manualmente.

**Restore:** exige instância parada (exit `9` caso contrário), MFA [F2], confirmação ou `--yes`. Cria um `pre_restore` antes de sobrescrever.

Implementação F1 (`internal/backup`):

* O zip é conferido inteiro (SHA-256 do arquivo e de cada entrada contra o `manifest.json`, caminhos sem `..` nem absolutos) numa área temporária **antes** de qualquer troca. Corrupção ou entrada suspeita aborta o restore sem alterar nada.
* A missão e `keys_extra/` são trocadas pela versão do backup; a antiga fica guardada até a troca terminar. Em `profiles/`, os arquivos do backup sobrescrevem os atuais e os logs existentes ficam. O `serverDZ.cfg` não é restaurado: ele é regerado do banco a cada boot.
* Backup, restore e wipe tomam a mesma trava de instância do supervisor, para nenhum `start` acontecer no meio. O `pre_update` roda dentro do restart do `apply_update`, que já segura a trava. Se o `pre_update` falhar, a atualização segue com alerta `backup_failed`, porque ela não toca na persistência.
* Num backup online, os arquivos em uso ficam de fora e são listados em `manifest.json` (`skipped`).

### 5.8 Wipe Reversível

Um wipe **nunca apaga** a persistência: ele a **move** para `<root>/wipes/<timestamp>/`, o que permite desfazê-lo.

| Modo | O que é movido | O que fica |
| :--- | :--- | :--- |
| `full` | `storage_<instanceId>/` inteiro | Nada: mundo e personagens recomeçam. |
| `world` | Conteúdo de `storage_<instanceId>/` **exceto** `players.db*` (`players.db`, `players.db-wal`, `players.db-shm`, `players.db-journal`) | Personagens dos jogadores íntegros (incluindo arquivos auxiliares WAL/journal do SQLite). |

Regras:

* Exige instância parada (exit `9`), confirmação ou `--yes`, e MFA [F2]. Registra a auditoria `instance.wipe` com o modo e o caminho do snapshot.
* Cria uma linha em `wipes` (§8.1) gravando `mode`, `storage_rel_path` (caminho relativo da pasta `storage_<instanceId>` naquele momento), `path`, `size_bytes`, `boots_after = 0` e `undone_at = NULL`. Cada boot bem-sucedido da instância incrementa `boots_after` do wipe mais recente.
* **Desfazer** (`ord instance wipe-undo <slug>`) só é permitido se: (1) a instância estiver parada, (2) `boots_after = 0` e (3) `undone_at IS NULL`. Restaura o conteúdo exatamente para `storage_rel_path` (validando se `instance_id_cfg` não diverge do alvo) e marca `undone_at`. Depois que o servidor gerou estado novo ou o wipe já foi desfeito, o comando é recusado (exit `9`) com explicação. O operador ainda pode restaurar manualmente a partir de um backup.
* Retenção: os snapshots de wipe mais antigos que `ORD_WIPE_RETENTION_DAYS` (padrão `30`) são removidos pela limpeza (§5.9), **mantendo sempre o mais recente**.
* A pasta do snapshot é `wipes/<AAAAMMDD-HHMMSS>-<sufixo>`. O sufixo único evita colisão entre dois wipes no mesmo segundo, já que a linha de um wipe desfeito continua em `wipes`.

### 5.9 Limpeza de Disco

* `ord instance cleanup <slug>` remove, por categoria: logs (`*.RPT`, `*.ADM`, `script_*.log`) mais antigos que `ORD_LOG_RETENTION_DAYS` (padrão `14`), **sempre mantendo o mais recente de cada tipo**; crash dumps (`*.mdmp`, `*.bidmp`, `crash_*.log`); snapshots de wipe fora da retenção.
* Flags `--logs`, `--dumps`, `--wipes` (nenhuma = todas) e `--dry-run` (lista o que seria removido e o espaço liberado).
* O *scheduler* executa a limpeza diariamente com a mesma política. O `doctor` alerta quando o disco do `ORD_DATA_DIR` tem menos de 10% livre.
* Arquivos abertos pela instância em execução são ignorados (não é erro).

---

## 6. Convenções de CLI (`ordd` e `ord`)

Padrão **POSIX/GNU (`<binário> <recurso> <ação> [argumentos] [flags]`)**.

### 6.1 Regras de Entrada, Saída e Formatação

* **Canais:** dados estruturados só em `stdout`; logs, progresso e avisos em `stderr`.
* **TTY:** tabelas em terminal interativo; JSON (ou NDJSON em *streaming*: `logs -f`, `steam queue watch`) quando redirecionado ou com `--json`.
* **Operações destrutivas** (`instance delete`, `backup restore`, `instance stop --force`, `depot gc`): confirmação interativa em TTY ou `--yes` em modo não interativo.
* **Flags globais:**
  * `-c, --config <path>`: caminho do `ord.toml`.
  * `--data-dir <path>`: sobrescreve `ORD_DATA_DIR`.
  * `--api-url <url>`: endpoint do daemon. Padrão: Named Pipe/Unix Socket local; aceita `https://...` para acesso remoto [F2].
  * `--json`, `-q, --quiet`, `--log-level <debug|info|warn|error>`, `--version`, `-h, --help`.

### 6.2 Subcomandos do Daemon (`ordd`)

```bash
ordd run                              # Daemon em primeiro plano (usado pelo SCM/systemd)
ordd service install                  # Registra o serviço (conta virtual, PRESHUTDOWN) e cria regras de firewall
ordd service uninstall
ordd service status
ordd service restart                  # [v3.4] Elevado: reinicia o daemon (instâncias continuam no ar), §16.2
ordd doctor [--fix]                   # Chave mestra, migrações, cadeia de auditoria, SteamCMD, disco, subsystems_paused (via pipe), e por instância: binários, BattlEye, junctions (--fix recria em instâncias paradas), portas, outro gerenciador, messages.xml, readiness > 70%, config pendente, crash_loop. Exit 1 se houver erro
ordd migrate up
ordd secrets init                     # Gera a chave mestra (DPAPI / arquivo)
ordd secrets rotate-master-key        # Recifra todas as colunas *_enc (MFA em remoto)
ordd firewall sync                    # Elevado: alinha as regras Allow (P, P+2, query) e Block Inbound (RCon) às portas do banco
ordd auth init-owner --username <u> [--password-stdin]   # [F2] Primeiro Owner (banco sem usuários) + segredo TOTP
ordd auth user-add --username <u> [--password-stdin] [--totp=false]   # [F2] Usuário sem papel
ordd auth role <username> <owner|admin|moderator|viewer|none> [--instance <slug>]  # [F2]
ordd auth create-key --name ci [--role viewer|moderator|admin] [--instance <slug>] [--expires 90d]  # [F2]
```

### 6.3 Subcomandos da CLI Administrativa (`ord`)

```bash
# Ciclo de vida de instâncias
ord instance list [--status running]
ord instance create <slug> --name "Chernarus #1" --map chernarusplus \
       [--template dayzOffline.chernarusplus] [--branch stable|experimental] [--max-players 60] \
       [--admin-password-stdin] [--wait]
ord instance deploy <slug> [--wait]                # Repete o app_update validate (instancia parada; job urgente)
ord instance inspect <slug> [--json]
ord instance start <slug>                         # Também tira a instância de crash_loop
ord instance stop <slug> [--warn-mins 10,5,1] [--force-after 120s] [--force --yes]
ord instance restart <slug> [--reason "Manutenção programada"]
ord instance relink <slug>                        # Recria junctions a partir do banco
ord instance delete <slug> [--purge-files] --yes   # Parada e sem job rodando (exit 9); fila cancelada; depósito intocado
ord instance logs <slug> [--type rpt|script|crash|adm] [-f|--follow] [--lines 200]
ord instance config get <slug> [<chave>]
ord instance config set <slug> <chave>=<valor>    # Grava no banco; vale no próximo boot (§4.8)
ord instance config history <slug>
ord instance config diff <slug> <rev> [<rev2>]
ord instance config restore <slug> <rev>          # Cria nova revisão igual à <rev> preservando senhas atuais
ord instance wipe <slug> --mode full|world --yes  # Move a persistência para wipes/ (§5.8)
ord instance wipe-undo <slug> --yes               # Só se boots_after = 0 e undone_at IS NULL
ord instance cleanup <slug> [--logs] [--dumps] [--wipes] [--dry-run]

# Mods
ord mod list <slug>
ord mod add <slug> <workshop_id|url|collection> --type mod|servermod [--order <n>] [--keys|--no-keys]
ord mod import-local <local_slug> --path <dir> [--name "..."]   # Cria nova versão no depot
ord mod attach-local <slug> <local_slug> --type mod|servermod [--order <n>]
ord mod remove <slug> <workshop_id>
ord mod reorder <slug> --type mod|servermod --ids 1559212036,1564026768
ord mod pin <slug> <workshop_id> [--version <v>]  # Sem --version: fixa a versão ativa
ord mod unpin <slug> <workshop_id>
ord mod versions <workshop_id>
ord mod check [--slug <slug>]                     # Consulta a Steam Web API sem baixar
ord mod sync <slug> [--immediate]                 # Baixa e aplica com restart seguro

# Depósito
ord depot status                                  # Uso de disco por mod/versão
ord depot gc [--dry-run] --yes

# Backups
ord backup create <slug> [--label pre_wipe] [--online]
ord backup list <slug>
ord backup restore <slug> <backup_id> --yes       # Exige instância parada

# RCon e SteamCMD
ord rcon send <slug> "<comando>"
ord steam auth --user <steam_user> [--password-stdin]  # Login interativo + Steam Guard (senha só em memória)
ord steam queue list
ord steam queue watch <job_id>
ord steam queue cancel <job_id>                   # Só jobs 'queued'

# Serviço e subsistemas [v3.4] (§16.2)
ord service status
ord service subsystem start <updates|steamcmd_worker|liveness|alerts|maintenance|backup_schedule>
ord service subsystem stop <updates|steamcmd_worker|liveness|alerts|maintenance|backup_schedule>

# Editor de Conteúdo [F3]: comandos na §13.7
ord content status|validate|diff|publish|discard|history|revert <slug> ...
```

### 6.4 Códigos de Saída

| Código | Constante | Significado |
| :--- | :--- | :--- |
| `0` | `EXIT_OK` | Sucesso. |
| `1` | `EXIT_ERROR` | Erro interno ou falha inesperada. |
| `2` | `EXIT_USAGE` | Flags inválidas, argumentos ausentes ou valor fora do permitido (ex.: `--force-after` abaixo do mínimo). |
| `3` | `EXIT_CONFIG` | Falha ao carregar configuração, chave mestra ausente/inválida, timeouts fora da faixa ou fórmulas de porta com sobreposição. |
| `4` | `EXIT_DAEMON_UNREACHABLE` | `ordd` offline ou falha de conexão. |
| `5` | `EXIT_AUTH` | Token expirado, API Key inválida, MFA pendente ou RBAC negado. |
| `6` | `EXIT_CONFLICT` | Slug duplicado, porta ocupada, instância já em execução, colisão de `.bikey`, conflito de `base_sha256`/`draft_rev`, linha de comando longa demais. |
| `7` | `EXIT_STEAMCMD` | Falha no SteamCMD após retentativas, Steam Guard requerido ou erro na Steam Web API. |
| `8` | `EXIT_SHUTDOWN_TIMEOUT` | A instância não respondeu ao `#shutdown` dentro do timeout. |
| `9` | `EXIT_PRECONDITION` | Pré-condição não atendida: instância precisa estar parada, RCon indisponível para parada graciosa, versão/mod local inexistente, wipe já desfeito ou com boots posteriores. |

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
| **Core e Diretórios** | | | | | |
| `ORD_ENV` | string | `production` | Não | Não | `development` ou `production`. |
| `ORD_DATA_DIR` | path | `C:\ToxicLoopZ` / `/var/lib/toxicloopz` | Não | Não | Raiz de dados. |
| `ORD_CONFIG_FILE` | path | `${ORD_DATA_DIR}/config/ord.toml` | Não | Não | Arquivo de configuração. |
| `ORD_DB_PATH` | path | `${ORD_DATA_DIR}/data/ord.db` | Não | Não | SQLite WAL. |
| `ORD_STEAMCMD_PATH` | path | `${ORD_DATA_DIR}/steamcmd/steamcmd.exe` | Não | Não | Binário do SteamCMD. |
| `ORD_DEPOT_DIR` | path | `${ORD_DATA_DIR}/depot` | Não | Não | Cache e depósito versionado. |
| `ORD_INSTANCES_DIR` | path | `${ORD_DATA_DIR}/instances` | Não | Não | Diretório pai das instâncias. |
| **API e Rede** | | | | | |
| `ORD_API_BIND` | string | `127.0.0.1:8740` | Não | Não | Escuta HTTP/WS [F2]. |
| `ORD_API_PUBLIC_URL` | url | *(vazio)* | Não | Não | URL pública (cookies, links de alertas) [F2]. |
| `ORD_CORS_ORIGINS` | csv | *(vazio)* | Não | Não | Só em desenvolvimento (ex.: `http://localhost:5173`). Vazio = apenas mesma origem. |
| `ORD_TLS_CERT_FILE` | path | *(vazio)* | Não | Não | TLS direto, sem proxy/túnel [F2]. |
| `ORD_TLS_KEY_FILE` | path | *(vazio)* | Não | Sim | Chave TLS [F2]. |
| **Portas** | | | | | |
| `ORD_PORT_BASE_GAME` | int | `2302` | Não | Não | Game Port do slot 0. |
| `ORD_PORT_STRIDE_GAME` | int | `100` | Não | Não | Incremento da Game Port por slot. |
| `ORD_PORT_BASE_QUERY` | int | `27016` | Não | Não | Query Port do slot 0. |
| `ORD_PORT_STRIDE_QUERY` | int | `10` | Não | Não | Incremento da Query Port por slot. |
| `ORD_PORT_RCON_OFFSET` | int | `8` | Não | Não | `rcon_port = game_port + offset`. |
| `ORD_PORT_MAX_SLOTS` | int | `20` | Não | Não | Limite de slots, usado na validação de sobreposição. |
| **Segurança** | | | | | |
| `ORD_MASTER_KEY_FILE` | path | *(vazio)* | Não¹ | Não | Arquivo com a chave mestra (alternativa ao DPAPI/LoadCredential). |
| `ORD_MASTER_KEY` | hex(64) | *(vazio)* | Não¹ | **Sim** | Só aceito com `ORD_ENV=development`. |
| `ORD_JWT_SECRET` | string | *(nenhum)* | **Sim [F2]** | **Sim** | HMAC-SHA256, mín. 32 bytes. |
| `ORD_JWT_ACCESS_TTL` | duration | `15m` | Não | Não | Access Token. |
| `ORD_JWT_REFRESH_TTL` | duration | `168h` | Não | Não | Refresh Token. |
| `ORD_CLI_API_KEY` | string | *(vazio)* | Não | **Sim** | Autenticação da CLI em acesso remoto/CI [F2]. |
| **SteamCMD e Workshop** | | | | | |
| `ORD_STEAM_USER` | string | *(vazio)* | Não² | Não | Conta Steam proprietária do DayZ. |
| `ORD_STEAM_API_KEY` | string | *(vazio)* | Não | **Sim** | Opcional; não é exigida por `GetPublishedFileDetails`. |
| `ORD_MOD_CHECK_INTERVAL` | duration | `15m` | Não | Não | Checagem em lote da Steam Web API. |
| `ORD_SERVER_CHECK_INTERVAL` | duration | `30m` | Não | Não | Checagem de `buildid`. |
| `ORD_STEAMCMD_RETRIES` | int | `3` | Não | Não | Retentativas com backoff exponencial. |
| `ORD_CLIENT_UPDATE_MAX_DELAY` | duration | `30m` | Não | Não | Atraso máximo de rollout para mods `mod` e updates do servidor em modo `scheduled`. |
| `ORD_DEPOT_KEEP_VERSIONS` | int | `2` | Não | Não | Versões mais recentes mantidas por mod mesmo sem referência. |
| **Watchdog, Saúde e Backups** | | | | | |
| `ORD_SHUTDOWN_TIMEOUT_SEC` | int | `90` | Não | Não | Espera pelo `#shutdown` gracioso. Faixa válida `30–240`; fora dela -> exit `3`, para não travar o desligamento do SO. |
| `ORD_RPT_INSPECT_SEC` | int | `60` | Não | Não | Janela de inspeção de logs após o boot. |
| `ORD_READY_TIMEOUT_SEC` | int | `600` | Não | Não | Prazo padrão para A2S + RCon responderem após o boot. Medido no S-6: 222 s com 34 mods; o padrão dá margem de cerca de 2,7 vezes. |
| `ORD_LIVENESS_INTERVAL_SEC` | int | `30` | Não | Não | Intervalo da probe A2S. |
| `ORD_LIVENESS_FAILURES` | int | `4` | Não | Não | Falhas consecutivas para classificar `frozen`. |
| `ORD_CRASH_LOOP_MAX` | int | `3` | Não | Não | Falhas consecutivas antes de `crash_loop`. |
| `ORD_BACKUP_RETENTION_DEFAULT` | int | `15` | Não | Não | Retenção padrão por tipo de backup. |
| `ORD_WIPE_RETENTION_DAYS` | int | `30` | Não | Não | Idade máxima dos snapshots de wipe (o mais recente é sempre mantido). |
| `ORD_LOG_RETENTION_DAYS` | int | `14` | Não | Não | Idade máxima de logs na limpeza (o mais recente de cada tipo é sempre mantido). |
| `ORD_CONFIG_HISTORY_MAX` | int | `100` | Não | Não | Revisões de configuração mantidas por instância. |
| `ORD_CONTENT_HISTORY_MAX` | int | `50` | Não | Não | [F3] Lotes de publicação (`applied`) mantidos por instância; removidos sempre inteiros (§13.3). |
| `ORD_CONTENT_MAX_FILE_MB` | int | `50` | Não | Não | [F3] Tamanho máximo de um arquivo de conteúdo editável. |
| **Observabilidade** | | | | | |
| `ORD_DISCORD_WEBHOOK_URL` | url | *(vazio)* | Não | **Sim** | Alertas [F2]. |
| `ORD_LOG_LEVEL` | string | `info` | Não | Não | `debug`, `info`, `warn`, `error`. |
| `ORD_LOG_FORMAT` | string | `json` | Não | Não | `json` ou `console`. |

> ¹ Em produção, a chave mestra MUST vir de DPAPI (Windows), `LoadCredential` (Linux) ou `ORD_MASTER_KEY_FILE`. Sem nenhuma fonte válida -> exit `3`.
>
> ² Obrigatória apenas quando há mods `source = 'steam'`. A senha da conta Steam **nunca** é armazenada; use `ord steam auth`.

### 7.3 `.env.example`

```dotenv
# === Core ===
ORD_ENV=production
ORD_DATA_DIR=C:\ToxicLoopZ
ORD_LOG_LEVEL=info
ORD_LOG_FORMAT=json

# === Portas ===
ORD_PORT_BASE_GAME=2302
ORD_PORT_STRIDE_GAME=100
ORD_PORT_BASE_QUERY=27016
ORD_PORT_STRIDE_QUERY=10
ORD_PORT_RCON_OFFSET=8
ORD_PORT_MAX_SLOTS=20

# === Segurança ===
# Em produção no Windows, a chave mestra é criada com `ordd secrets init` (DPAPI).
# ORD_MASTER_KEY_FILE=C:\ToxicLoopZ\config\master.key

# === Remoto [F2] ===
# ORD_API_BIND=127.0.0.1:8740
# ORD_API_PUBLIC_URL=[https://ord.seudominio.com](https://ord.seudominio.com)
# ORD_JWT_SECRET=REPLACE_WITH_MIN_32_BYTES_RANDOM_SECRET

# === Steam e Automação ===
ORD_STEAM_USER=seu_usuario_steam
ORD_MOD_CHECK_INTERVAL=15m
ORD_SERVER_CHECK_INTERVAL=30m
ORD_STEAMCMD_RETRIES=3
ORD_CLIENT_UPDATE_MAX_DELAY=30m
ORD_SHUTDOWN_TIMEOUT_SEC=90
ORD_READY_TIMEOUT_SEC=600
ORD_CRASH_LOOP_MAX=3
ORD_BACKUP_RETENTION_DEFAULT=15
```

---

## 8. Modelagem de Dados

**Convenções:** todos os timestamps são `INTEGER` em **epoch milissegundos UTC**, sem exceção. Valores em segundos vindos de fora (Steam Web API, `.acf`) são convertidos na borda. A única representação em segundos permitida é `mod_versions.version` de mods Steam, que é uma **string** identificadora (nome da pasta), não um timestamp para cálculo. Campos `*_enc` usam AES-256-GCM com a chave mestra (formato `base64(nonce || ciphertext || tag)`). Campos `*_json` são JSON válido. `updated_at` é mantido pela camada de repositório da aplicação.

### 8.1 Esquema (`ord.db` — SQLite WAL)

```sql
-- Pragmas aplicados POR CONEXÃO via DSN (§2.4), não por db.Exec:
--   journal_mode=WAL, foreign_keys=1, busy_timeout=5000, synchronous=NORMAL
--   pool de escrita: _txlock=immediate

-- ============================================================
-- Instâncias
-- ============================================================
CREATE TABLE instances (
    id                      TEXT PRIMARY KEY,                     -- slug: ^[a-z0-9_]{3,40}$
    name                    TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'stopped'
                            CHECK (status IN ('stopped','starting','running','stopping',
                                              'updating','crashed','crash_loop','frozen')),
    desired_state           TEXT NOT NULL DEFAULT 'stopped'
                            CHECK (desired_state IN ('running','stopped')),
    restart_paused          INTEGER NOT NULL DEFAULT 0,
    crash_count             INTEGER NOT NULL DEFAULT 0,
    config_pending_restart  INTEGER NOT NULL DEFAULT 0,           -- §4.8
    last_boot_failure_json  TEXT,                                 -- §5.5.1: {code, message, log_lines[], at}

    -- Identidade do processo (revalidada antes de qualquer sinal ao SO)
    pid                     INTEGER,
    pid_started_at          INTEGER,
    pid_executable_path     TEXT,

    -- Servidor
    server_app_id           INTEGER NOT NULL DEFAULT 223350 CHECK (server_app_id IN (223350, 1042420)),
    server_build_id         TEXT,

    -- Caminhos e missão
    root_path               TEXT NOT NULL UNIQUE,
    mission_template        TEXT NOT NULL DEFAULT 'dayzOffline.chernarusplus',
    mission_folder          TEXT NOT NULL,                        -- ex: 'ord.chernarusplus'
    mission_template_hash   TEXT,

    -- Rede (derivada de port_slot)
    port_slot               INTEGER NOT NULL UNIQUE,
    game_port               INTEGER NOT NULL UNIQUE,
    query_port              INTEGER NOT NULL UNIQUE,
    rcon_port               INTEGER NOT NULL UNIQUE,
    rcon_password_enc       TEXT NOT NULL,
    rcon_password_ver       INTEGER NOT NULL DEFAULT 1,           -- §4.8: incrementa a cada troca; nunca derivado da senha

    -- Recursos
    cpu_count               INTEGER NOT NULL DEFAULT 4,
    limit_fps               INTEGER NOT NULL DEFAULT 200,
    cpu_affinity_mask       TEXT,                                 -- ex: '0x0F'
    extra_cli_flags_json    TEXT NOT NULL DEFAULT '["-doLogs","-adminLog","-netLog","-freezeCheck"]',

    -- Automação
    auto_update_server      INTEGER NOT NULL DEFAULT 0,
    auto_update_mods        INTEGER NOT NULL DEFAULT 1,
    update_mode             TEXT NOT NULL DEFAULT 'scheduled'
                            CHECK (update_mode IN ('immediate','scheduled','manual')),
    restart_cron            TEXT DEFAULT '0 */6 * * *',
    shutdown_warn_mins_json TEXT NOT NULL DEFAULT '[10,5,1]',
    kick_before_shutdown    INTEGER NOT NULL DEFAULT 0,
    backup_before_upd       INTEGER NOT NULL DEFAULT 1,
    backup_retention        INTEGER NOT NULL DEFAULT 15,
    backup_cron             TEXT,                                 -- NULL = sem backup agendado
    ready_timeout_sec       INTEGER,                              -- NULL = ORD_READY_TIMEOUT_SEC
    last_ready_ms           INTEGER,                              -- tempo até o handshake RCon no último boot bem-sucedido
    restart_when_empty      INTEGER NOT NULL DEFAULT 0,           -- §5.5.2
    restart_max_defer_min   INTEGER NOT NULL DEFAULT 60,
    mem_restart_mb          INTEGER,                              -- NULL = desligado (PrivateUsage / RssAnon)

    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL
);

-- Campos do serverDZ.cfg (gerado a partir desta tabela)
CREATE TABLE instance_server_cfg (
    instance_id             TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
    hostname                TEXT NOT NULL,
    password_enc            TEXT,                                 -- NULL = servidor sem senha
    admin_password_enc      TEXT NOT NULL,
    password_ver            INTEGER NOT NULL DEFAULT 0,           -- §4.8: 0 = nunca definida
    admin_password_ver      INTEGER NOT NULL DEFAULT 1,
    max_players             INTEGER NOT NULL DEFAULT 60,
    instance_id_cfg         INTEGER NOT NULL DEFAULT 1,           -- instanceId -> storage_<n>
    verify_signatures       INTEGER NOT NULL DEFAULT 2,
    disable_3rd_person      INTEGER NOT NULL DEFAULT 0,
    disable_crosshair       INTEGER NOT NULL DEFAULT 0,
    server_time             TEXT NOT NULL DEFAULT 'SystemTime',
    server_time_accel       REAL NOT NULL DEFAULT 1,
    server_night_accel      REAL NOT NULL DEFAULT 1,
    extra_json              TEXT NOT NULL DEFAULT '{}'            -- Demais chaves, renderizadas literalmente
);
-- Chaves gerenciadas que NÃO podem aparecer em extra_json (comparação case-insensitive):
--   steamQueryPort, instanceId, maxPlayers, hostname, password, passwordAdmin, verifySignatures,
--   disable3rdPerson, disableCrosshair, serverTime, serverTimeAcceleration, serverNightTimeAcceleration
-- Blocos proibidos: "class Missions" (o gerador internal/gamecfg emite o único bloco
--   class Missions { class DayZ { template = "<mission_folder>"; }; };)
-- extra_json só aceita pares chave -> escalar (string, número, booleano); nunca classes/blocos.

-- ============================================================
-- Mods e depósito versionado
-- ============================================================
CREATE TABLE mods (
    workshop_id             TEXT PRIMARY KEY,                     -- '1559212036' ou 'local_<slug>'
    name                    TEXT NOT NULL,
    source                  TEXT NOT NULL DEFAULT 'steam' CHECK (source IN ('steam','local')),
    local_source_path       TEXT,                                 -- origem do último import (local)
    remote_updated_at       INTEGER NOT NULL DEFAULT 0,           -- time_updated da Steam * 1000 (epoch ms)
    remote_status           TEXT NOT NULL DEFAULT 'ok'
                            CHECK (remote_status IN ('ok','removed','private','error')),
    last_checked_at         INTEGER,
    CHECK (source = 'steam' OR local_source_path IS NOT NULL),
    CHECK ((source = 'local') = (workshop_id LIKE 'local\_%' ESCAPE '\'))
);

CREATE TABLE mod_versions (
    workshop_id             TEXT NOT NULL REFERENCES mods(workshop_id) ON DELETE RESTRICT,
    version                 TEXT NOT NULL,                        -- timeupdated do .acf (steam) | 'sha256-<hex>' (local)
    path                    TEXT NOT NULL UNIQUE,
    size_bytes              INTEGER NOT NULL,
    content_hash            TEXT NOT NULL,
    bikeys_json             TEXT NOT NULL DEFAULT '[]',           -- [{"file":"cf.bikey","sha256":"..."}]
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
    copy_keys               INTEGER NOT NULL,                     -- padrão da aplicação: 1 p/ mod, 0 p/ servermod
    auto_update             INTEGER NOT NULL DEFAULT 1,
    active_version          TEXT,                                 -- NULL até o primeiro download concluir
    pinned_version          TEXT,
    PRIMARY KEY (instance_id, workshop_id),
    UNIQUE (instance_id, mod_type, load_order),
    FOREIGN KEY (workshop_id, active_version) REFERENCES mod_versions(workshop_id, version),
    FOREIGN KEY (workshop_id, pinned_version) REFERENCES mod_versions(workshop_id, version)
);

-- ============================================================
-- Jobs (fila do SteamCMD + operações por instância)
-- ============================================================
CREATE TABLE jobs (
    seq                     INTEGER PRIMARY KEY AUTOINCREMENT,    -- ordem FIFO
    id                      TEXT NOT NULL UNIQUE,                 -- ULID exposto na API/CLI
    queue                   TEXT NOT NULL CHECK (queue IN ('steamcmd','instance')),
    instance_id             TEXT REFERENCES instances(id) ON DELETE SET NULL,
    job_type                TEXT NOT NULL CHECK (job_type IN (
                                'deploy','update_server','download_mod',             -- steamcmd
                                'apply_update','start','stop','restart',
                                'backup','restore','wipe','wipe_undo','cleanup',
                                'content_publish')),                                 -- instance
    status                  TEXT NOT NULL DEFAULT 'queued'
                            CHECK (status IN ('queued','running','completed','failed','cancelled')),
    priority                INTEGER NOT NULL DEFAULT 0 CHECK (priority IN (0, 1)),  -- 1 = bloqueia instância parada (§3.3)
    attempt                 INTEGER NOT NULL DEFAULT 0,
    progress_pct            INTEGER,
    payload_json            TEXT NOT NULL DEFAULT '{}',           -- inclui depends_on: [job_id]
    error_message           TEXT,
    requested_by            TEXT NOT NULL,                        -- actor_id ou 'system'
    created_at              INTEGER NOT NULL,
    started_at              INTEGER,
    finished_at             INTEGER,
    CHECK (
      (queue = 'steamcmd' AND job_type IN ('deploy','update_server','download_mod'))
      OR
      (queue = 'instance' AND job_type IN ('apply_update','start','stop','restart','backup','restore','wipe','wipe_undo','cleanup','content_publish')
       -- instance_id só pode ser NULL em jobs terminais (instância excluída depois: ON DELETE SET NULL)
       AND (instance_id IS NOT NULL OR status IN ('completed','failed','cancelled')))
    )
);
CREATE INDEX idx_jobs_queue ON jobs (queue, status, priority DESC, seq);
CREATE INDEX idx_jobs_instance ON jobs (instance_id, status, seq);

-- ============================================================
-- Backups
-- ============================================================
CREATE TABLE backups (
    id                      TEXT PRIMARY KEY,                     -- ULID
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    kind                    TEXT NOT NULL CHECK (kind IN ('pre_update','pre_restore','manual','scheduled')),
    consistency             TEXT NOT NULL CHECK (consistency IN ('consistent','best_effort')),
    label                   TEXT,
    path                    TEXT NOT NULL UNIQUE,
    size_bytes              INTEGER NOT NULL,
    sha256                  TEXT NOT NULL,
    manifest_json           TEXT NOT NULL,                        -- build, versões de mods, arquivos
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL
);

-- ============================================================
-- Wipes reversíveis (§5.8)
-- ============================================================
CREATE TABLE wipes (
    id                      TEXT PRIMARY KEY,                     -- ULID
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    mode                    TEXT NOT NULL CHECK (mode IN ('full','world')),
    storage_rel_path        TEXT NOT NULL,                        -- ex: 'server/mpmissions/ord.chernarusplus/storage_1'
    path                    TEXT NOT NULL UNIQUE,                 -- <root>/wipes/<timestamp>/
    size_bytes              INTEGER NOT NULL,
    boots_after             INTEGER NOT NULL DEFAULT 0,           -- > 0 bloqueia o wipe-undo
    undone_at               INTEGER,                              -- NOT NULL bloqueia novo wipe-undo
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL
);

-- ============================================================
-- Histórico de configuração (§4.8)
-- ============================================================
CREATE TABLE config_revisions (
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    rev                     INTEGER NOT NULL,                     -- 1, 2, 3... por instância
    snapshot_json           TEXT NOT NULL,                        -- instances (campos de boot) + instance_server_cfg + instance_mods; SEM campos *_enc
    reason                  TEXT,
    restored_from_rev       INTEGER,
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL,
    PRIMARY KEY (instance_id, rev)
);

-- ============================================================
-- Editor de Conteúdo [F3] (§13)
-- ============================================================
CREATE TABLE content_drafts (
    instance_id             TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
    draft_rev               INTEGER NOT NULL DEFAULT 0,           -- concorrência otimista
    status                  TEXT NOT NULL DEFAULT 'editing'
                            CHECK (status IN ('editing','pending_publish','conflict')),
    validation_json         TEXT,                                 -- último resultado do validador
    enable_gameplay_file    INTEGER NOT NULL DEFAULT 0,           -- 1 -> ativa enableCfgGameplayFile=1 na publicação
    updated_by              TEXT,
    updated_at              INTEGER NOT NULL
);

CREATE TABLE content_draft_files (
    instance_id             TEXT NOT NULL REFERENCES content_drafts(instance_id) ON DELETE CASCADE,
    rel_path                TEXT NOT NULL,                        -- relativo à pasta da missão; validado (§13.3)
    base_sha256             TEXT,                                 -- NULL = arquivo novo
    new_content             BLOB,                                 -- NULL = remoção do arquivo
    updated_by              TEXT NOT NULL,
    updated_at              INTEGER NOT NULL,
    PRIMARY KEY (instance_id, rel_path)
);

CREATE TABLE content_revisions (
    id                      TEXT PRIMARY KEY,                     -- ULID da revisão do arquivo
    batch_id                TEXT NOT NULL,                        -- ULID compartilhado por todos os arquivos da mesma publicação
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    rel_path                TEXT NOT NULL,
    content_encoding        TEXT NOT NULL DEFAULT 'gzip' CHECK (content_encoding IN ('gzip','identity')),
    previous_content        BLOB,                                 -- conteúdo antes da publicação (comprimido gzip; NULL = não existia)
    published_sha256        TEXT,                                 -- hash do conteúdo não-comprimido após a publicação (NULL = removido)
    published_by            TEXT NOT NULL,
    published_at            INTEGER NOT NULL
);
CREATE INDEX idx_content_revisions ON content_revisions (instance_id, rel_path, published_at);
CREATE INDEX idx_content_revisions_batch ON content_revisions (instance_id, batch_id);

-- Diário de publicação (§13.3): gravado ANTES de qualquer arquivo real mudar
CREATE TABLE content_batches (
    batch_id                TEXT PRIMARY KEY,                     -- ULID; content_revisions.batch_id aponta para cá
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

-- ============================================================
-- Identidade e acesso [F2]
-- ============================================================
CREATE TABLE users (
    id                      TEXT PRIMARY KEY,
    username                TEXT NOT NULL UNIQUE,
    password_hash           TEXT NOT NULL,                        -- Argon2id (PHC string)
    totp_secret_enc         TEXT,
    disabled                INTEGER NOT NULL DEFAULT 0,
    created_at              INTEGER NOT NULL,
    last_login_at           INTEGER
);

CREATE TABLE role_bindings (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id                 TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    instance_id             TEXT REFERENCES instances(id) ON DELETE CASCADE,   -- NULL = global
    role                    TEXT NOT NULL CHECK (role IN ('owner','admin','moderator','viewer'))
);
CREATE UNIQUE INDEX idx_role_bindings_scope ON role_bindings (user_id, IFNULL(instance_id, '*'));

CREATE TABLE api_keys (
    id                      TEXT PRIMARY KEY,
    name                    TEXT NOT NULL,
    key_prefix              TEXT NOT NULL UNIQUE,                 -- parte visível de ord_sk_<prefix>_...
    key_hash                TEXT NOT NULL,                        -- SHA-256 do segredo
    role                    TEXT NOT NULL CHECK (role IN ('admin','moderator','viewer')),
    instance_id             TEXT REFERENCES instances(id) ON DELETE CASCADE,   -- NULL = global
    created_by              TEXT NOT NULL REFERENCES users(id),
    created_at              INTEGER NOT NULL,
    expires_at              INTEGER,
    revoked_at              INTEGER,
    last_used_at            INTEGER
);

CREATE TABLE refresh_tokens (
    id                      TEXT PRIMARY KEY,
    family_id               TEXT NOT NULL,                        -- reuso detectado -> revoga a família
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
    actor_ip                TEXT NOT NULL,                        -- 'local' para pipe/socket
    instance_id             TEXT,                                 -- sem FK: o log sobrevive à exclusão da instância
    action                  TEXT NOT NULL,                        -- ex: 'instance.restart', 'mod.reorder', 'rcon.send'
    result                  TEXT NOT NULL CHECK (result IN ('success','failure','denied')),
    metadata_json           TEXT NOT NULL DEFAULT '{}',           -- NUNCA contém segredos
    prev_hash               TEXT NOT NULL,                        -- hash da linha anterior ('0'*64 na primeira)
    hash                    TEXT NOT NULL                         -- SHA-256(prev_hash || JSON canônico dos campos)
);

CREATE TRIGGER audit_logs_no_update BEFORE UPDATE ON audit_logs
BEGIN SELECT RAISE(ABORT, 'audit_logs is append-only'); END;

CREATE TRIGGER audit_logs_no_delete BEFORE DELETE ON audit_logs
BEGIN SELECT RAISE(ABORT, 'audit_logs is append-only'); END;
```

> `ordd doctor` verifica a integridade da cadeia de hash do `audit_logs`. A cadeia e os triggers detectam e impedem adulteração acidental ou por API, mas não protegem contra quem tem acesso de escrita direto ao arquivo `ord.db`. Para isso, exportar periodicamente o hash mais recente para um destino externo (alerta/Discord) [F2].

### 8.2 Contrato JSON Canônico (API REST e Exportação)

```json
{
  "id": "inst_chernarus_prod",
  "name": "Chernarus Hardcore #1",
  "runtime": {
    "status": "running",
    "desired_state": "running",
    "restart_paused": false,
    "crash_count": 0,
    "config_pending_restart": false,
    "last_boot_failure": null,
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
    },
    {
      "workshop_id": "1564026768",
      "name": "Community-Online-Tools",
      "source": "steam",
      "type": "mod",
      "load_order": 2,
      "enabled": true,
      "copy_keys": true,
      "auto_update": true,
      "active_version": "1730120000",
      "pinned_version": null,
      "latest_version": "1732400000",
      "sync_status": "update_pending",
      "rollout_deadline": 1795464000000
    },
    {
      "workshop_id": "local_server_tweaks",
      "name": "Server-Side Tuning Module",
      "source": "local",
      "type": "servermod",
      "load_order": 1,
      "enabled": true,
      "copy_keys": false,
      "auto_update": false,
      "active_version": "sha256-3f9a0c...",
      "pinned_version": null,
      "latest_version": "sha256-3f9a0c...",
      "sync_status": "local_managed"
    }
  ]
}
```

**Campos derivados (não persistidos):** `server_branch` (`223350` -> `stable`, `1042420` -> `experimental`), `paths.storage`, `latest_version`, `sync_status`, `rollout_deadline` e `has_password`.

**Valores de `sync_status`:** `up_to_date` · `downloading` · `update_pending` (versão nova pronta, aguardando janela) · `update_available` (modo `manual`, `servermod`) · `client_mismatch_risk` (modo `manual`, `mod`) · `pinned` · `remote_removed` · `local_managed`.

A API **nunca** retorna `rcon_password_enc`, `password_enc`, `admin_password_enc`, `totp_secret_enc`, hashes de tokens ou qualquer segredo descriptografado.
---

## 9. Regras e Invariantes para Agentes de IA (Implementation Guardrails)

### MUST

* Lançar `DayZServer_x64.exe` de forma destacada (§3.1), sem pipes de `stdout`/`stderr` ligados ao daemon, e revalidar a tupla `(pid, pid_started_at, pid_executable_path)` antes de qualquer sinal ao SO.
* Registrar o serviço Windows com `golang.org/x/sys/windows/svc`, configurar `SERVICE_CONFIG_PRESHUTDOWN_INFO` no `service install` e tratar `PRESHUTDOWN` reportando `svc.StopPending` com `CheckPoint`/`WaitHint` enquanto encerra todas as instâncias graciosamente.
* Serializar todas as chamadas ao SteamCMD em uma única fila FIFO (`jobs.seq`) com mutex, e serializar operações de ciclo de vida por instância (incluindo `content_publish`).
* Usar `+app_info_update 1` antes de `+app_info_print` em toda checagem de build.
* Baixar mods apenas em `depot/cache/` e publicá-los em `depot/mods/<id>/<versão>/` por cópia + `rename` atômico. Versões publicadas são imutáveis.
* Clonar a missão vanilla para `mpmissions/ord.<mapa>/` e apontar o `template` do `serverDZ.cfg` para ela.
* Verificar `server/battleye/BEServer_x64.dll` antes de cada boot e deixar a cópia para o `-BEpath` a cargo do DayZ (§4.6), gravando sempre `RConIP 127.0.0.1` e um `RConPort` explícito (nunca omitido, nunca igual à porta do jogo).
* Derivar as portas do `port_slot` e validar a ausência de sobreposição na inicialização do daemon.
* Passar os parâmetros estruturais (`-config`, `-port`, `-profiles`, `-BEpath`, `-mod`, `-serverMod`, `-cpuCount`, `-limitFPS`) diretamente na linha de comando, usar `-par=` só para flags auxiliares e validar o limite de 32 767 caracteres.
* Executar `#lock` e `#shutdown` via RCon antes de qualquer backup consistente ou atualização, respeitando `ORD_SHUTDOWN_TIMEOUT_SEC` (`30–240` s).
* Ignorar mods `source = 'local'` nas consultas à Steam Web API e nos jobs do SteamCMD.
* Seguir a precedência `CLI > ORD_* > ord.toml > defaults` e mascarar valores sensíveis em logs e no `ordd doctor`.
* Retornar os exit codes `0`–`9` e separar dados (`stdout`) de logs (`stderr`).
* Registrar toda mutação administrativa, inclusive tentativas negadas, em `audit_logs` com cadeia de hash.
* Usar `modernc.org/sqlite` e timestamps em epoch ms UTC, convertendo valores em segundos na borda.
* Aplicar os pragmas do SQLite pela DSN (nunca por `db.Exec`) e usar `_txlock=immediate` no pool de escrita.
* Definir a versão de um mod Steam pelo `timeupdated` gravado no `appworkshop_221100.acf` após o download, nunca pelo valor consultado antes na Steam Web API.
* Reordenar mods em duas fases dentro da transação (`-load_order`, depois `1..N`).
* Reconciliar o estado de todas as instâncias no boot do daemon conforme a §3.2.1 antes de aceitar comandos.
* Gravar mudanças de configuração só no banco enquanto a instância roda (`config_pending_restart`) e registrar cada mudança em `config_revisions` **sem campos `*_enc` nem valores derivados de senhas**, usando apenas os contadores `*_password_ver` (§4.8).
* Dar prioridade urgente na fila do SteamCMD aos jobs que bloqueiam uma instância parada (§3.3).
* Produzir um diagnóstico classificado, com as linhas brutas do log, para todo boot falho (§5.5.1).
* Usar `PrivateUsage` (Windows) / `RssAnon` (Linux) na métrica de `mem_restart_mb` (§5.5.2).
* Executar wipes movendo a persistência para `wipes/` (preservando `players.db*` no modo `world`), gravar `storage_rel_path` e permitir o desfazer apenas quando `boots_after = 0` e `undone_at IS NULL` (§5.8).
* [F2] Abrir o `ord-web` em Infra & Operações › Visão geral e oferecer as duas áreas pelo menu hambúrguer abaixo da identidade visual (§12).
* [F3] Fazer toda edição de conteúdo passar por rascunho -> validação -> publicação via fila `instance` (`content_publish`), com `batch_id`, compressão `gzip` em `content_revisions`, checagem de `base_sha256` e escrita com **diário gravado antes** de qualquer arquivo real mudar (`content_batches` em `applying`), rollback em erro e recuperação de lotes `applying` no boot do daemon (§13.3).
* [F3] Reter revisões de conteúdo **por lote inteiro**, nunca por arquivo (§13.3).
* [F3] Em conflito de `pending_publish` durante boot automático (`restart_cron`, `apply_update`, crash recovery), marcar o rascunho como `conflict`, emitir alerta e **prosseguir o boot** com os arquivos atuais do disco (§13.3).
* [F3] Preservar formato (comentários, ordem, espaços) nos arquivos XML (`xmlpatch`) e JSON (`jsonpatch`) editados e manter o teste de *round-trip* byte a byte (§13.4).
* [F3] Validar `rel_path` proibindo `..`, `\`, caminhos absolutos, letra de drive (`C:`), *Alternate Data Streams* (`:`), nomes de dispositivo reservados, segmentos terminados em ponto/espaço e nomes curtos 8.3; normalizar para minúsculas em hosts Windows; e verificar que o caminho resolvido (`filepath.EvalSymlinks`) permanece estritamente dentro da pasta da missão.
* Usar apenas as dependências Go aprovadas na §2.4, seguir o layout do repositório definido lá e carregar a skill de Go correspondente antes de implementar cada módulo.
* [v3.4] Manter o estado "pausado" dos subsistemas apenas em memória, retornando todos a `running` a cada boot do daemon, mantendo o observador passivo de saída do processo DayZ ativo mesmo com `liveness` pausado.
* [v3.4] Usar *ring buffer* fixo no broker do console (500 eventos ou 256 KB por instância) e fila limitada com descarte por cliente no WebSocket (`dropped`).
* [v3.4] Conferir o papel dentro do handler em toda rota fora de `/v1` (WebSockets em `/api/...`), pois o teste automático de cobertura de políticas cobre apenas `/v1`.
* [v3.4] No `ord-web`: carregar a logo apenas de `web/src/assets/` e grafar a marca exatamente como `ToxicLoopZ`.

### MUST NOT

* Nunca encerrar à força (`TerminateProcess`/`SIGKILL`) uma instância saudável cujo RCon esteja disponível antes de esgotar o timeout gracioso. Com RCon indisponível, só com `--force` explícito do operador.
* Nunca alterar arquivos dentro de `depot/mods/<id>/<versão>/` depois de publicados, nem trocar a junction de uma instância em execução.
* Nunca criar hardlinks entre `depot/cache/` e `depot/mods/`.
* Nunca usar a pasta de missão vanilla como missão ativa de uma instância.
* Nunca gravar parâmetros estruturais (rede, caminhos, mods, `-cpuCount`, `-limitFPS`) no arquivo apontado por `-par=`.
* Nunca remover `dayz.bikey` durante a higienização de `server/keys/`.
* Nunca incluir mods `servermod` em `-mod=` nem copiar suas `.bikey` sem `copy_keys = 1` explícito.
* Nunca armazenar ou registrar em log a senha da conta Steam ou o código Steam Guard.
* Nunca guardar senhas (`*_enc` ou texto puro) dentro de `config_revisions.snapshot_json`.
* Nunca gravar `RConIP 0.0.0.0` nem retornar segredos (cifrados ou não) na API REST.
* Nunca aceitar `ORD_MASTER_KEY` via variável de ambiente com `ORD_ENV=production`.
* Nunca rodar o daemon como `LocalSystem`/`root` nem usar wrappers de serviço de terceiros.
* Nunca usar `mattn/go-sqlite3` ou qualquer dependência que exija cgo.
* Nunca escrever em arquivos de uma instância em execução (cfg, missão, persistência, junctions, `keys/`) fora do boot.
* [F3] Nunca escrever arquivos de conteúdo direto de um editor ou da correção automática; nunca reescrever XML com `encoding/xml` nem JSON com `encoding/json` sobre mapas; nunca desempacotar `.pbo` ou desbinarizar `config.bin` no Catálogo de Itens; nunca ativar `enableCfgGameplayFile = 1` antes da publicação.
* Nunca apagar persistência em um wipe; nunca instalar dependências da Oficina sem confirmação do operador.
* Nunca copiar código, textos ou assets de projetos com licença proprietária usados como referência (Apêndice B).
* Nunca adicionar dependência Go fora da lista da §2.4 (em especial ORMs, frameworks web, frameworks de DI, `logrus`/`zap`) sem antes atualizar a spec.
* [v3.4] Nunca dar à conta `NT SERVICE\ToxicLoopZDaemon` permissão sobre o próprio objeto de serviço no SCM: os servidores DayZ rodam nessa conta. O restart pelo painel usa as ações de recuperação (§16.2).
* [v3.4] Nunca entregar IP ou GUID de jogador a uma conexão de `Viewer` no console; mascarar no broker, antes de serializar.
* [v3.4] Nunca aplicar `text-transform: uppercase` em `ToxicLoopZ` nem manter timers de 1 s (`setInterval` ou estado de relógio) nos componentes do *shell* (`App`, `Layout`, `Sidebar`, `AreaSwitcher`).

---

## 10. Testes de Aceitação Mínimos

| # | Cenário | Resultado esperado |
| :--- | :--- | :--- |
| T-1 | Reiniciar `ToxicLoopZDaemon` com 2 instâncias rodando | Instâncias continuam online; daemon retoma o monitoramento com a tupla validada. |
| T-2 | Matar o processo DayZ e reciclar o PID com outro processo | Daemon detecta divergência da tupla e marca `crashed` sem sinalizar o processo alheio. |
| T-3 | Atualizar o CF usado pelas instâncias A (rodando) e B (atualizando) | B passa para a nova versão; A continua com a versão antiga intacta até sua janela. |
| T-4 | `app_update 223350 validate` com `types.xml` customizado | `ord.chernarusplus/db/types.xml` inalterado; alerta `mission_template_changed` se o vanilla mudou. |
| T-5 | Apagar `BEServer_x64.dll` de `<root>/battleye/` | O DayZ a recopia de `server/battleye/` no boot; handshake RCon OK. Apagar `server/battleye/` inteira -> boot recusado com `battleye_init`. |
| T-6 | RCon com senha errada durante um `apply_update` agendado | Update abortado, instância segue rodando, alerta `rcon_unavailable`. |
| T-7 | Dois mods com `.bikey` de mesmo nome e conteúdo diferente | Boot abortado com `bikey_conflict` (exit `6`). |
| T-8 | Configuração com `PORT_STRIDE_QUERY` causando sobreposição | Daemon recusa iniciar (exit `3`). |
| T-9 | Reboot do Windows com instância rodando | `#shutdown` enviado antes do desligamento; `storage_1` íntegro. |
| T-10 | Tentativa de `UPDATE audit_logs` via SQL | Abortada pelo trigger; `doctor` confirma a cadeia íntegra. |
| T-11 | Boot de 2 instâncias (slots 0 e 1) simultâneas | Log de portas por PID mostra apenas portas dentro de `{faixa reservada, query, rcon}` de cada slot; nenhum `unexpected_port`. |
| T-12 | Boot com `BEServer_x64.cfg` gerado pelo ToxicLoopZ | `rcon_port` aparece sob o PID da instância ligado a `127.0.0.1`; nenhum `rcon_exposed`. |
| T-13 | Remover manualmente `RConPort` do `BEServer_x64.cfg` e reiniciar pelo ToxicLoopZ | O arquivo é regerado com `RConPort` explícito antes do boot. |
| T-14 | `mod reorder` trocando os mods de ordem 1 e 2 | Transação concluída sem `UNIQUE constraint failed`. |
| T-15 | API retorna `T1`, mas o SteamCMD baixa `T2` | Versão publicada como `T2` (lida do `.acf`); nenhum re-download na próxima checagem. |
| T-16 | Boot normal | SHA-256 e `TimeDateStamp` das duas cópias da `BEServer_x64.dll` registrados no log do boot; nenhum arquivo copiado pelo daemon. |
| T-17 | Matar o `ordd` com uma instância em `stopping` e outra em `updating` | No boot, as duas são reconciliadas conforme a §3.2.1, sem estados presos. |
| T-18 | Reboot do Windows com 3 instâncias e `ORD_SHUTDOWN_TIMEOUT_SEC=120` | SCM aguarda (StopPending com CheckPoint crescente); as 3 saem graciosamente. |
| T-19 | Remover um mod exigido (`@CF`) e iniciar | Boot falha com diagnóstico `missing_addon` nomeando o addon e as linhas do `.RPT`. |
| T-20 | `config set` com a instância rodando | Arquivos da instância inalterados; `config_pending_restart = 1`; nova revisão sem segredos; aplicado no restart seguinte. |
| T-21 | Wipe `world` com `players.db` e `players.db-wal` presentes, depois `wipe-undo` sem boot | `players.db*` preservados no wipe; undo restaura o mundo exatamente para `storage_rel_path` e marca `undone_at`; um segundo `wipe-undo` é recusado (exit `9`). |
| T-22 | Wipe, um boot, depois `wipe-undo` | Undo recusado (exit `9`) com explicação. |
| T-23 | Restart agendado com `restart_when_empty = 1` e 5 jogadores online | Adiado até esvaziar ou até `restart_max_defer_min`; rollout de mod `mod` não é adiado. |
| T-24 | Porta da instância ocupada por outro programa | Boot recusado com `port_in_use` nomeando PID e executável do dono. |
| T-25 | [F2] Login no `ord-web` | Abre em Infra & Operações › Visão geral; o menu hambúrguer lista as duas áreas e respeita o papel do usuário. |
| T-26 | [F3] Abrir e salvar `types.xml` e `cfggameplay.json` vanilla sem edições | Arquivos publicados byte a byte idênticos aos originais (`xmlpatch` e `jsonpatch`). |
| T-27 | [F3] Editar `nominal` de um item e publicar com a instância rodando | Disco inalterado até o próximo boot; status `pending_publish`; aplicado no boot com nova revisão (`batch_id` + gzip). |
| T-28 | [F3] Arquivo alterado em disco por fora depois de iniciado o rascunho | Em publicação manual: abortada com conflito e diff de três vias; em boot automático (`restart_cron`/`apply_update`): rascunho vira `conflict`, emite alerta e a instância sobe normalmente com os arquivos do disco. |
| T-29 | [F3] Validador encontra `min > nominal` e `usage` desconhecido | Publicação bloqueada; correção automática gera alterações no rascunho, sem escrever em disco. |
| T-30 | Rotacionar chave mestra (`rotate-master-key`) e executar `config restore` para revisão anterior | Restauração concluída sem erro de descriptografia; senhas RCon e `serverDZ.cfg` atuais permanecem preservadas. |
| T-31 | [F3] Publicar alteração simultânea em `cfgeconomycore.xml` + `custom_types.xml` e reverter via `--batch <batch_id>` | Ambos os arquivos retornam ao estado anterior no rascunho de forma atômica, sem referências órfãs. |
| T-32 | [F3] Matar o `ordd` entre o primeiro e o segundo `rename` de um lote de 3 arquivos | No boot do daemon, o lote em `applying` é revertido a partir de `previous_content` (ou concluído, se todos os destinos já batem com `published_sha256`); nenhum `.ord.tmp` sobra; nenhum falso conflito no rascunho. |
| T-33 | Trocar a senha de entrada duas vezes e listar `config history` | Snapshots contêm só `has_password` e `password_ver` (1 → 2 → 3); nenhum hash ou derivado da senha no `ord.db`. |
| T-34 | [F3] Editar 60 vezes `types.xml` e 1 vez `cfgeconomycore.xml` no mesmo lote inicial, com `ORD_CONTENT_HISTORY_MAX = 50` | O lote inicial é removido inteiro ou mantido inteiro; `revert --batch` de qualquer lote retido restaura todos os seus arquivos. |
| T-35 | [F3] Rascunho com `rel_path` `db/CON.xml`, `db/types.xml.` e `db/TYPES~1.XML`; depois `db/Types.xml` e `db/types.xml` | Os três primeiros são recusados; os dois últimos resultam em uma única linha no rascunho (Windows). |
| T-36 | `apply_update` com update de servidor enquanto dois `download_mod` estão na fila | O `update_server` urgente roda logo após o job em execução, antes dos downloads enfileirados. |
| T-37 | [v3.4] `POST /v1/service/restart` (Owner + MFA) com instância rodando | O daemon sai com `ExitSelfRestart`, o SCM o religa em uns 5 s pelas ações de recuperação, o painel reconecta, a instância segue no ar (tupla revalidada) e `service.restart` fica auditado. Validado no SCM real. |
| T-38 | [v3.4] `restart` ou `stop` sem MFA, como Admin ou com API key | `403`, auditado como `access.denied`, serviço inalterado. |
| T-39 | [v3.4] Pausar e retomar `updates`, e pausar `maintenance` com um `backup_cron` devido | `updates` vai a `stopped`, com banner no painel e `warn subsystems_paused` no `doctor` (via pipe); o painel continua no ar; `maintenance` pausado **não** impede o backup agendado; tudo volta ao iniciar. |
| T-40 | [v3.4] Pausar `liveness` (com MFA) e reiniciar o daemon | Depois do boot, `liveness` volta a `running` sozinho e o banner some. |
| T-41 | [v3.4] `say -1 teste` pela aba Console & Logs (Moderator) | Executado pela sessão RCon da instância; eco e resposta na linha do tempo junto do `.RPT`; `rcon.send` auditado com `source: instance_console`. |
| T-42 | [v3.4] Viewer no console durante a conexão de um jogador | Barra de comandos oculta, envio pelo WebSocket recusado (`forbidden`), IP e GUID entregues como `[redacted]`. |
| T-43 | [v3.4] 10 conexões simultâneas no console e tentativa de `RConPassword` | Comando recusado, desconexão limpa ao vencer o JWT e nenhuma goroutine vazada (`goleak`), inclusive na sessão RCon. |
| T-44 | [v3.4] Cabeçalho da barra lateral e seletor de áreas | Logo de `web/src/assets/`; quatro linhas exatas (`ToxicLoopZ` sem maiúsculas forçadas, `DIE · Divisão ADM`, `by OrdepRoinuj`, versão vinda do daemon); dropdown só com as 2 áreas, fechando com clique fora ou `Esc`. |
| T-45 | [v3.4] Dropdown aberto 10 s na Visão geral (com `<RestartCountdown />`) e em Serviços (com `<DaemonUptime />`) | Zero renderizações de `<AreaSwitcher />` e `<Sidebar />` durante os ticks; sem cintilamento nem perda de foco. |

---

## 11. Pendências de Validação (Spikes)

Itens que MUST ser validados empiricamente no build atual do DayZ antes de serem tratados como definitivos.

| ID | Pergunta | Impacto se falhar |
| :--- | :--- | :--- |
| ~~**S-1**~~ | ✅ **Resolvido (v2.1):** parâmetros estruturais não são reconhecidos de forma confiável via `-par=`; o arquivo serve só para flags auxiliares. | Estratégia híbrida adotada (§4.5). Pendente apenas confirmar se `-cpuCount`/`-limitFPS` funcionariam no `-par=`; por segurança ficam na argv. |
| ~~**S-2**~~ | ✅ **Resolvido (v2.4):** o motor abre `P` e `P+2` em `0.0.0.0`; a 2306 da medição era o RCon (`RConPort 2306`). | Faixa `P...P+4` mantida como margem; firewall abre só `P` e `P+2`. |
| ~~**S-2b**~~ | ✅ **Resolvido (v2.3):** `8766/UDP` não é aberta. | Nenhuma ação. |
| ~~**S-2c**~~ | ✅ **Resolvido (v2.5):** o `serverDZ.cfg` do teste tinha `steamQueryPort = 27017`. O servidor abre exatamente a porta configurada, sem deslocamento. | Uma porta de query por slot; nenhuma mudança na alocação. |
| ~~**S-2d**~~ | ✅ **Resolvido (v2.4):** o RCon apareceu sim, como 2306, sob o PID do próprio DayZ. Sem `RConPort` o BattlEye pode escolher porta aleatória; a porta do jogo não é aceita. | `RConPort` sempre explícito (§4.6) e alerta `rcon_exposed` quando o bind não é `127.0.0.1` (§4.2). |
| ~~**S-8**~~ | ✅ **Resolvido (v3.3):** no build 1.30.164289, com `RConIP 127.0.0.1` o RCon abriu em `127.0.0.1:<RConPort>`, aceitou login por loopback e não respondeu pelo IP da LAN. Script: `spikes/spike-rcon-ready.ps1`. | O Block Inbound na `rcon_port` (§4.2) fica como defesa em profundidade. |
| **S-3** | 🟡 **Parcialmente resolvido (v2.9):** referência externa (Apêndice B) confirma que o servidor Linux exige nomes de pastas e arquivos de mods em minúsculas; normalização especificada na §4.3. Falta confirmar se `keys/`, `profiles/` e a missão também são afetados, os nomes do BattlEye (`beserver_x64.so`/`.cfg`) e se CRLF nos arquivos gerados é aceito (§14.2). | Estender a normalização a outras pastas se necessário [F4]. |
| ~~**S-4**~~ | ✅ **Resolvido (v3.3):** o DayZ copia sozinho a DLL de `<exe>/battleye/` para o `-BEpath` no boot e a apaga se a origem faltar (`Server creation failed`). A DLL não tem `FileVersion` e a data de modificação não é confiável. Nas instalações medidas, todas as cópias tinham o mesmo SHA-256. | Regra de cópia por `FileVersion` removida; o daemon só verifica a origem (§4.6). |
| **S-5** | O SteamCMD reescreve arquivos do Workshop no lugar ou via arquivo temporário + rename? Indício (v3.3): existem as pastas de staging `workshop/downloads` e `workshop/temp`, o que sugere download separado + move, mas falta medir. Script: `spikes/spike-s5-workshop.ps1` (snapshot do FileId do NTFS antes e comparação depois de um update real). A primeira medição (v3.3) foi **descartada**: o script lia a estrutura `BY_HANDLE_FILE_INFORMATION` desalinhada e comparava tamanho em vez de FileId; corrigido e com nova linha de base. Até a nova medição, a proibição vale como padrão seguro. | Confirma (ou relaxa) a proibição de hardlinks cache -> depot. |
| ~~**S-6**~~ | ✅ **Resolvido (v3.3):** build 1.30.164289, mesma máquina. Vanilla (Chernarus, sem persistência): A2S 14 s, RCon 68 s. Servidor real do DIE (34 mods + 2 server mods, Deer Isle, 99 MB de `storage_1`, configs de mods geradas do zero): A2S 50 s, RCon 222 s, cerca de 8 GB de RAM. | `ORD_READY_TIMEOUT_SEC` passa de `300` para `600`; RCon é o marco de prontidão; `last_ready_ms` e aviso a 70% do prazo (§5.5). |
| **S-9** | [v3.4] O BattlEye aceita uma sessão RCon de longa duração por instância (keep-alive a cada 30 s ou menos) **ao mesmo tempo** que as conexões curtas das ações (parar, reiniciar, boot)? E entrega os eventos `0x02` a todas as sessões logadas? | Se não aceitar, todas as ações passam a usar a sessão longa antes de ligar o console (§16.3). |

---

## 12. Interface Web e Navegação [F2]

### 12.1 Estrutura da Tela

```text
+----------------------+----------------------------------------------+
|  [logo DIE]          |  Título da tela          [busca] [ação]      |
|  TOXICLOOPZ          |                                              |
|  DIE · DIVISÃO ADM   |  Conteúdo da tela                            |
| -------------------- |                                              |
|  [=] INFRA & OPERAÇÕES v                                            |
| -------------------- |                                              |
|  itens da área atual |                                              |
|  ...                 |                                              |
| -------------------- |                                              |
|  status do ordd      |                                              |
+----------------------+----------------------------------------------+
```

* **Identidade visual** no canto superior esquerdo: logo do DIE, "TOXICLOOPZ" e "DIE · DIVISÃO ADM".
* **Botão do menu hambúrguer** logo abaixo da identidade, mostrando o nome da **área atual** ("INFRA & OPERAÇÕES" ou "EDITOR DE CONTEÚDO").
* Abaixo do botão, a lista de telas **da área atual**. No rodapé da coluna, o status do `ordd`.
* Visual conforme o protótipo (`prototipo/`): fundo quase preto, vermelho de destaque `#E5383B`, Chakra Petch nos títulos, Inter no texto, JetBrains Mono em logs, portas e IDs.

### 12.2 Menu Hambúrguer

> **v3.4:** o *overlay* abaixo é substituído pelo **seletor compacto de áreas** (§16.4): o dropdown mostra só as duas áreas, e as telas ficam na lista fixa da barra lateral. O texto a seguir descreve o desenho da F2.

Ao abrir, o menu mostra **as duas áreas** e todas as suas telas, para trocar de área ou ir direto a uma tela:

| Área | Telas |
| :--- | :--- |
| **Infra & Operações** | Visão geral *(tela inicial)* · Instâncias · Mods e Depósito · Fila SteamCMD · Backups e Wipes · RCon e Jogadores · Auditoria · Configurações |
| **Editor de Conteúdo** | *Seletor de instância* · Loot (`types.xml`) · Eventos · Anexos e cargas · Presets · Globais · Gameplay · Loadout de spawn · Clima · Spawns no mapa · Validador · Rascunho e publicação |

Comportamento:

* Abre como painel sobre o conteúdo (*overlay*), com fundo escurecido. Fecha ao escolher uma tela, ao clicar fora ou com `Esc`.
* Acessível: `<button aria-expanded aria-controls>`, foco preso no painel enquanto aberto e devolvido ao botão ao fechar; navegação por setas e `Enter`.
* Mostra só as telas que o papel do usuário pode ver (§3.5). Sem permissão em nenhuma instância para conteúdo, a área Editor de Conteúdo não aparece.
* Trocar de área **mantém a instância selecionada** quando ela existe nas duas (ex.: de "Instâncias › inst_deerisle_prod" para "Editor › Loot" da mesma instância).
* Indicadores no menu: contagem de atualizações de mods pendentes (Infra) e de alterações não publicadas no rascunho (Editor).

### 12.3 Tela Inicial

* Após o login, o aplicativo **sempre abre em Infra & Operações › Visão geral**, salvo quando o usuário chega por um link direto.
* A Visão geral mostra: instâncias ativas, jogadores online, fila do SteamCMD e próximo restart (com o anel "loop"), um card por instância (status, jogadores, CPU/RAM, portas, mods, ações), fila do SteamCMD e eventos recentes da auditoria.

### 12.4 Rotas e Estado

* Rotas estáveis para links diretos: `/ops/overview`, `/ops/instances/:slug`, `/ops/mods`, `/ops/queue`, `/ops/backups`, `/ops/rcon/:slug`, `/ops/services`, `/ops/audit`, `/ops/settings`, `/content/:slug/types`, `/content/:slug/events`, ..., `/content/:slug/publish`.
* A preferência de interface (última instância usada no Editor) fica no `localStorage` do navegador; nada de autorização depende dela.
* Abaixo de 768 px a coluna lateral vira uma barra superior com a identidade e o botão do menu; tabelas largas rolam na horizontal.

### 12.5 Implementação (F2, fatia 2)

* **Build:** `web/` (Vite + React + TypeScript) gera `web/dist/`, embarcado no `ordd` pelo pacote Go `web` (`go:embed all:dist`). Para gerar o pacote: rode `npm ci && npm run build` em `web/` e depois `go build ./cmd/ordd`.
  * Sem o build, só existe `dist/.gitkeep` e a raiz responde 503 com essa instrução. A API continua funcionando.
  * Em desenvolvimento, `npm run dev` em `web/` faz proxy de `/api` e `/v1` para o `ordd` (`ORD_DEV_API`, padrão `http://127.0.0.1:8740`).
* **Servido pela API HTTP:**
  * Rotas do app (`/ops/...`, `/login`) devolvem o `index.html` sem cache, com CSP `default-src 'self'` (só `style-src` aceita `'unsafe-inline'`) e `frame-ancestors 'none'`.
  * `/assets/*` (nomes com hash) vai com cache de um ano.
  * Arquivo inexistente responde 404 e não vira `index.html`.
  * As fontes são só o subconjunto latino, empacotado, sem CDN. O build todo tem cerca de 650 KB.
* **Sessão:** o access token fica só em memória. Ao abrir a página, o app tenta `POST /api/auth/refresh` pelo cookie. Num 401, o cliente faz um refresh e repete a chamada uma vez; se falhar de novo, volta para o login guardando o link direto.
* **Menu:** cada tela tem papel mínimo e escopo (`any` = papel em qualquer instância; `global`):
  * RCon e Jogadores: Moderator;
  * Auditoria: Admin global;
  * Configurações: Owner.
  * A área Editor de Conteúdo fica oculta até a F3.
* **Dados novos da API para a Visão geral:**
  * `runtime.live`: último A2S lido pelo supervisor (readiness e liveness), com jogadores, máximo e horário. Fica `null` com a instância parada ou se a leitura passou de 3 intervalos de liveness.
  * `runtime.next_restart_at`: próximo disparo do `restart_cron`, com a instância rodando.
  * `GET /v1/audit?limit=N`: Admin global.
* **Telas desta fatia:** login, layout com menu e Visão geral. As outras telas mostram um aviso até as próximas fatias.

### 12.6 Implementação (F2, fatia 3)

* **WebSocket `GET /api/events`:**
  * **Autenticação:** pela primeira mensagem (`{"type":"auth","token":"<access>"}`, prazo de 5 s). O navegador não manda `Authorization` no handshake, e token em query string iria parar em log de proxy.
  * **Origem:** a mesma do host, ou uma de `ORD_CORS_ORIGINS`; outras são recusadas no handshake.
  * **Expiração:** o servidor fecha a conexão quando o access token venceria, e o cliente reconecta com um token novo. Um usuário desabilitado cai em até 15 minutos.
* **De onde vêm os eventos:** um *hub* lê o banco a cada 1 s e envia `job` (status e `progress_pct`, mais o estado final quando o job sai da fila) e `instance` (mudança de status, ou `deleted`). Cada evento vai só para quem vê a instância. Assim `jobs` e `supervisor` continuam sem importar `api`.
* **No cliente:**
  * Os eventos atualizam o cache do TanStack Query. Quando um job termina, o cliente relê a fila, as instâncias e o depósito. O polling de 15 s não roda enquanto chegam eventos.
  * A cada reconexão (`hello`), tudo é relido.
  * O rodapé mostra "ao vivo" ou "sem eventos".
* **MFA na web:** se a API responde 403 pedindo TOTP, um diálogo pede o código e a ação é repetida com `X-Ord-OTP`. A exclusão de instância ainda pede que se digite o slug antes (§6.1).
* **Telas:**
  * **Instâncias:** lista com busca e "Nova instância" (Owner). O detalhe tem as abas Resumo, Mods, Configuração e Logs.
    * **Mods:** reordenar, fixar ou desafixar, remover e adicionar por ID ou link.
    * **Configuração:** valores do banco, edição por chave com motivo, e histórico de revisões.
    * **Logs:** tail de RPT, script, crash ou ADM.
  * **Fila SteamCMD:** progresso ao vivo, cancelar job na fila (Admin global) e histórico com erros.
  * **Mods e Depósito:** versões por mod, quem usa cada uma, tamanho e "coletar sem uso" (GC, Admin global).

### 12.7 Implementação (F2, fatia 4)

* **API nova:**
  * `GET /v1/instances/{id}/players` (Viewer): saída de `players` do BattlEye, interpretada. IP e GUID só aparecem para Moderator ou acima.
  * `GET /v1/instances/{id}/wipes` (Viewer): marca `undoable` só no wipe mais recente que não teve boot depois nem foi desfeito.
  * `GET /v1/audit`: filtros `action` (prefixo), `instance`, `actor`, `result` e paginação por `before=<id>`.
  * O TOTP recém-criado vem com `qr_png`, uma *data URL* que a CSP permite (`img-src data:`).
* **`POST /v1/instances/{id}/rcon` agora recusa:**
  * comando vazio ou com mais de 512 caracteres;
  * caracteres de controle (uma quebra de linha não pode virar um segundo comando);
  * `RConPassword`: a senha RCon é gerenciada (`config set rcon_password`, com MFA), e o comando a gravaria na auditoria.
  * A tela também limpa o texto antes de montar `kick`, `ban` e `say -1`.
* **Telas:**
  * **Backups e Wipes:**
    * criar backup (com opção online, *best effort*);
    * restaurar, com o slug digitado e TOTP;
    * wipe do mundo ou completo, com o slug e TOTP;
    * desfazer wipe, com TOTP;
    * limpeza de disco com prévia antes de apagar.
  * **RCon e Jogadores:** lista de jogadores (atualiza a cada 10 s), expulsar e banir, mensagem para todos, console RCon e log ao vivo (RPT, ADM ou script) por `logs?follow=1` em *streaming* com `fetch`.
  * **Auditoria:** filtros, "carregar mais", metadados ao clicar na linha e "Verificar cadeia".
  * **Configurações (Owner):** usuários (criar, com QR do TOTP mostrado uma vez; papéis globais ou por instância; desabilitar; trocar senha e TOTP com MFA) e API keys (criar com MFA, com a key mostrada uma vez; revogar).
  * **Minha conta** (todos, pelo nome no rodapé): trocar a própria senha (encerra todas as sessões) e configurar ou trocar o próprio TOTP.

### 12.8 Implementação (F2, fatia 5): telemetria, alertas e CLI remota

* **Telemetria:**
  * A cada 5 s, o supervisor lê o tempo de CPU (`GetProcessTimes`) e o `PrivateUsage` de cada instância vigiada.
  * `runtime.live` passa a ter `cpu_percent` (em % do host: todos os núcleos = 100), `private_mb` e `metrics_at`. `at = 0` indica A2S sem leitura recente, e os jogadores ficam desconhecidos.
  * Os cards da Visão geral e o detalhe mostram CPU e RAM.
* **Restart por memória (`mem_restart_mb`, §5.5.2):** estava só gravado; agora é aplicado. Acima do limite, o daemon faz um restart seguro com os avisos da instância, uma vez por processo.
  * O evento `instance.mem_restart` vai para a auditoria (ator `system`) e para o Discord.
* **Alertas (`ORD_DISCORD_WEBHOOK_URL`, pacote `internal/alerts`):**
  * **URL aceita:** só webhook `https://discord.com/api/webhooks/...`. Fora disso, o daemon recusa iniciar (exit 3). A URL nunca vai para log.
  * **O que é alertado:** mudança de status para `crashed`, `crash_loop` (com a última falha de boot) e `frozen`; recuperação para `running`; jobs que falharam; e restart por memória.
  * **Âncora da auditoria (§8.1):** o id e o hash mais recentes da cadeia, 1 min depois do boot e depois a cada 24 h.
  * **Envio:** fila sem bloqueio (100 itens) e uma nova tentativa num 429, respeitando `retry_after`. As menções ficam desligadas (`allowed_mentions` vazio).
* **CLI remota:**
  * `ord --api-url https://host[:porta]` usa a API key de `ORD_CLI_API_KEY`; sem a key, exit 5.
  * `http://` só é aceito para 127.0.0.1 ou localhost, porque fora disso a key iria em texto puro.
  * A auditoria registra o prefixo da key (`ord_sk_<prefixo>`), nunca a key inteira.
  * As ações que exigem MFA continuam fora do alcance de API keys.

---

## 13. Editor de Conteúdo [F3]

### 13.1 Princípios

1. **Escopo por instância:** o conteúdo editado é o da missão da instância (`server/mpmissions/<mission_folder>/`, §4.4) e os arquivos que ela registra em `cfgeconomycore.xml`.
2. **Nunca editar arquivos ao vivo:** toda edição vai para um **rascunho** no banco. Os arquivos só mudam na **publicação**, com a mesma regra da §4.8: instância rodando -> publicação adiada para o próximo boot.
3. **Preservar o arquivo do autor:** comentários, ordem de elementos e atributos, indentação, codificação e quebras de linha fora dos nós alterados ficam intactos. Uma edição produz o **menor diff possível**.
4. **Validar antes de publicar:** erros de validação bloqueiam a publicação; avisos não.
5. **Tudo reversível e auditado:** cada publicação gera revisões restauráveis (agrupadas por `batch_id`) e uma entrada `content.publish` na auditoria.

### 13.2 Arquivos Cobertos

| Tela | Arquivos | Observações |
| :--- | :--- | :--- |
| Loot | `db/types.xml` e todo arquivo de tipo registrado em `cfgeconomycore.xml` | Origem de cada item visível (vanilla, arquivo de mod, arquivo próprio). |
| Eventos | `db/events.xml`, `cfgeventspawns.xml` | Cruzamento: evento sem ponto de spawn, ponto órfão. |
| Anexos e cargas | `cfgspawnabletypes.xml` | Mostra a chance real de cada item (`chance_slot * peso / soma_pesos`). |
| Presets | `cfgrandompresets.xml` | Referenciáveis a partir de Anexos. |
| Globais | `db/globals.xml` | Formulário com descrição de cada variável conhecida. |
| Gameplay | `cfggameplay.json` | Formulário gerado a partir do arquivo + modo JSON bruto. Marca `content_drafts.enable_gameplay_file = 1`; a chave `enableCfgGameplayFile = 1` só é gravada em `instance_server_cfg.extra_json` (com revisão em `config_revisions`) **no momento da publicação**, nunca durante a edição do rascunho. |
| Loadout de spawn | Presets de spawn gear (JSON) registrados no `cfggameplay.json` | Detecta missões que ainda equipam o jogador pelo `init.c` e avisa. |
| Clima | `cfgweather.xml` | Presets e edição manual por canal. |
| Spawns no mapa | `cfgeventspawns.xml`, `cfgplayerspawnpoints.xml` | Sobre uma **imagem de mapa enviada pelo operador**, com o tamanho do mundo configurado por mapa. O ToxicLoopZ não distribui imagens de mapas de terceiros. |
| Validador | Todos os acima + `cfgeconomycore.xml`, `cfglimitsdefinition.xml`, `cfglimitsdefinitionuser.xml` | §13.5. |

O `db/messages.xml` é tratado só pelo `doctor` (§4.4), por conflitar com os restarts do ToxicLoopZ.

### 13.3 Rascunho, Validação e Publicação

* **Validação estrita de `rel_path`:** todo `rel_path` em `content_draft_files` MUST usar `/` como separador, proibir `..`, `\`, caminhos absolutos, letra de drive (`C:`) e *Alternate Data Streams* (`:`). No Windows também MUST recusar: nomes de dispositivo reservados em qualquer segmento, com ou sem extensão (`CON`, `PRN`, `AUX`, `NUL`, `COM1`–`COM9`, `LPT1`–`LPT9`); segmentos terminados em ponto ou espaço; segmentos com `~` seguido de dígito (nomes curtos 8.3, ex.: `TYPES~1.XML`); e caracteres de controle ou `<>"|?*`. Em hosts Windows, o `rel_path` é **normalizado para minúsculas** antes de virar chave em `content_draft_files`, de modo que `db/Types.xml` e `db/types.xml` (o mesmo arquivo no NTFS) não gerem duas linhas; a grafia original do arquivo em disco é preservada na escrita. Antes de ler ou escrever, o daemon resolve o caminho final (`filepath.EvalSymlinks` no destino ou no diretório pai existente) e confirma que ele permanece estritamente dentro de `<root>/server/mpmissions/<mission_folder>/`.
* **Rascunho compartilhado:** cada instância tem **um rascunho compartilhado**. Cada arquivo alterado vira uma linha em `content_draft_files` (§8.1) com o conteúdo novo completo (limitado a `ORD_CONTENT_MAX_FILE_MB`) e o **hash do arquivo em disco no momento em que a edição começou** (`base_sha256`). Concorrência otimista: duas pessoas editando o mesmo arquivo do rascunho -> a segunda gravação com `draft_rev` desatualizado é recusada (`409` / exit `6`) e a tela recarrega.
* **Publicar** (`content.publish`, papéis Owner/Admin, serializado pela fila `instance` via job `content_publish`):
  1. Validação completa (§13.5). Algum erro -> publicação recusada.
  2. Se a instância estiver rodando:
     * Sem `--restart`: o rascunho fica `pending_publish` e é aplicado no próximo boot, antes de gerar as configs (§4.5).
     * Com `--restart` ("Publicar e reiniciar com aviso"): o daemon pré-verifica `base_sha256` em todos os arquivos **antes** de parar a instância (falhando rápido com conflito sem causar downtime) e só então agenda o restart pelo fluxo da §5.3, revalidando `base_sha256` após a parada.
  3. **Tratamento de conflito (`base_sha256` divergente do disco) com a instância parada:**
     * Em publicação manual (`ord content publish` / UI): aborta sem alterar nada, marca o rascunho como `status = 'conflict'` e apresenta diff de três vias (base, disco, rascunho).
     * Em boot automático (`restart_cron`, `apply_update`, crash recovery) com rascunho `pending_publish`: marca o rascunho como `status = 'conflict'`, emite o alerta `content_publish_conflict` e **prossegue o boot normalmente** com os arquivos válidos já presentes no disco, evitando derrubar um servidor em produção por conflito de rascunho.
  4. **Escrita em lote com diário (sem conflito).** O banco registra a intenção **antes** de qualquer arquivo real mudar, para que uma queda do daemon ou do host em qualquer ponto seja recuperável:
     1. **Diário (transação SQLite 1):** gera um `batch_id` (ULID), insere a linha em `content_batches` com `status = 'applying'` e grava todas as linhas de `content_revisions` do lote, com o `previous_content` lido do disco (gzip) e o `published_sha256` esperado.
     2. **Preparo:** escreve **todos** os arquivos novos como `<nome>.ord.tmp` no mesmo diretório do destino, com `fsync`, validando I/O e espaço em disco antes de tocar qualquer arquivo real.
     3. **Troca:** executa os `rename` (`MoveFileExW` com `MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH` no Windows). Erro no meio → restaura os arquivos já trocados a partir de `previous_content`, remove os `.ord.tmp`, marca o lote `rolled_back` e aborta.
     4. **Conclusão (transação SQLite 2):** marca o lote `applied`, aplica `enableCfgGameplayFile = 1` em `instance_server_cfg` + `config_revisions` se `enable_gameplay_file = 1`, e limpa o rascunho.
  5. **Recuperação após queda:** na reconciliação de boot do daemon (§3.2.1), antes de qualquer `start`, cada lote em `applying` é resolvido arquivo a arquivo: se **todos** os destinos já têm o `published_sha256` esperado, o lote é concluído (passo 4.4); caso contrário, os arquivos já trocados são restaurados de `previous_content` e o lote vira `rolled_back`, com alerta `content_publish_recovered`. Em seguida, `.ord.tmp` órfãos na pasta da missão são removidos (o `doctor` também os detecta).
  6. **Revalidação após a parada (`--restart`):** se o `base_sha256` divergir depois que a instância parou, aplica-se a mesma regra do boot automático: rascunho `conflict`, alerta `content_publish_conflict` e boot com os arquivos atuais do disco.
* **Descartar rascunho** e **reverter publicação:** a reversão aceita tanto um `revision_id` isolado quanto um `--batch <batch_id>` inteiro, criando um novo rascunho com os conteúdos anteriores restaurados (descomprimidos do `gzip`) que passa pelo mesmo ciclo de validação e publicação.
* **Retenção por lote:** mantém os últimos `ORD_CONTENT_HISTORY_MAX` (padrão `50`) **lotes** `applied` por instância; a limpeza remove sempre **lotes inteiros** (linha de `content_batches` + todas as suas `content_revisions`), para que um `revert --batch` nunca fique parcial. Lotes `rolled_back` são removidos após 7 dias.

### 13.4 Preservação de Formato

* XML é editado por um modelo que **preserva os tokens originais** (`internal/content/xmlpatch`): comentários, atributos desconhecidos, ordem, espaços e entidades. `encoding/xml` da stdlib não é usado para reescrever arquivos, porque não preserva o original.
* JSON é editado por um patcher de tokens próprio (`internal/content/jsonpatch`) que preserva a ordem das chaves, chaves desconhecidas, indentação e quebras de linha. `encoding/json` sobre mapas não é usado para reescrever arquivos.
* **Teste obrigatório:** abrir e salvar sem edições produz arquivo **byte a byte idêntico** (XML e JSON), verificado sobre as missões vanilla de todos os mapas oficiais e sobre arquivos de mods populares.

### 13.5 Validador

| Regra | Severidade | Correção automática |
| :--- | :--- | :--- |
| XML/JSON malformado | Erro | — |
| Arquivo registrado em `cfgeconomycore.xml` inexistente | Erro | Remover o registro (proposto) |
| Arquivo de tipos existente e não registrado | Aviso | Registrar |
| `<type>` duplicado (no mesmo arquivo ou entre arquivos) | Erro | Manter o primeiro |
| `usage`/`value`/`tag`/`category` fora de `cfglimitsdefinition*` | Erro | Adicionar ao `cfglimitsdefinitionuser.xml` |
| `min > nominal` | Erro | Igualar `min` a `nominal` |
| Classe em `cfgspawnabletypes`/`cfgrandompresets` ausente de todos os arquivos de tipos | Aviso | — |
| Evento sem ponto de spawn / ponto de spawn de evento inexistente | Aviso | Remover pontos órfãos |
| Coordenada fora do tamanho do mundo | Erro | — |
| Item de mod ativo sem nenhuma entrada na economia | Aviso | Importar o arquivo de tipos do mod (proposto) |

* A **correção automática nunca escreve em disco**: ela gera alterações no rascunho, listadas uma a uma para revisão antes da publicação.
* O validador também roda automaticamente após cada `apply_update` com mudança de versão de mod e alerta sobre novos avisos.

### 13.6 Catálogo de Itens

* Montado a partir de todos os arquivos de tipos da missão e dos arquivos XML planos (`*types*.xml`) presentes na árvore das **versões ativas** dos mods da instância no depósito (ex.: pastas `CE/`, `Info/`, `Extras/`, §4.3).
* **Limite de escopo:** o catálogo **não** desempacota arquivos `.pbo` nem desbinariza `config.bin`.
* Alimenta autocompletar, a busca "onde encontrar" (categoria, usos, tier, tags) e a importação de tipos de um mod para a missão (cópia do arquivo para uma pasta própria da missão + registro em `cfgeconomycore.xml`, como rascunho).

### 13.7a Plano de Entrega da F3 (2026-11-26)

1. **Fundação:**
   * `internal/content/xmlpatch` e `internal/content/jsonpatch`, com o teste byte a byte (T-26) sobre as missões vanilla e de mods de uma pasta local (`ORD_TEST_MISSIONS`; os arquivos de terceiros não entram no repositório, e o teste é pulado sem a pasta).
   * Validação de `rel_path` (T-35).
   * Rascunho compartilhado com `draft_rev`.
2. **Publicação:** job `content_publish` com diário, `.ord.tmp` e `MoveFileExW` *write-through*; recuperação no boot (T-32); `pending_publish` aplicado antes do boot (T-27); conflito com diff de três vias (T-28); reversão por revisão ou lote (T-31); retenção por lote (T-34); CLI da §13.7.
3. **Validador e catálogo:** regras da §13.5 com correção automática só no rascunho (T-29); catálogo das versões ativas dos mods (§13.6); validação depois de `apply_update` com mudança de mod.
4. **Web, área Editor e Loot:** seletor de instância, tabela virtualizada de tipos com origem, Validador, Rascunho e publicação.
5. **Web:** Eventos (com o cruzamento com spawns), Anexos e cargas (chance real), Presets, Globais e Clima.
6. **Web:** Gameplay (formulário + JSON bruto), Loadout de spawn (com aviso para `init.c`) e Spawns no mapa (Leaflet, imagem enviada pelo operador, tamanho do mundo por mapa).

### 13.7b Implementação (F3, fatia 1)

* **`xmlpatch`:**
  * Divide o arquivo em tokens que cobrem todos os bytes (BOM, declaração, comentários, CDATA, tags e texto) e monta a árvore com os offsets de cada parte.
  * Edições: `SetAttr`, `RemoveAttr`, `SetText`, `Remove` (tira a linha inteira), `InsertAfter`/`InsertBefore`/`AppendChild` (com o recuo dos irmãos e a quebra de linha do arquivo). Todas são aplicadas de uma vez sobre os bytes originais, e edições sobrepostas são recusadas.
* **`jsonpatch`:**
  * Mesma abordagem para JSON. Preserva tab e espaço misturados e a grafia dos números (`1.0`). Aceita comentários `//` e `/* */`, que alguns mods usam.
  * Edições: `Set`/`SetRaw`, `AddMember`, `RemoveMember` (acerta a vírgula), `Append`. O resultado é sempre validado de novo.
* **T-26 (byte a byte):** verificado em 2026-11-26 sobre os quatro mapas vanilla, o Deer Isle (duas versões) e os mods instalados no host de desenvolvimento.
  * **XML:** 650 arquivos idênticos byte a byte. Os 4 recusados são `.xml` de mods que na verdade são listas de texto, e o validador os apontará como erro.
  * **JSON:** 1301 arquivos idênticos, nenhum recusado.
  * Uma edição de `nominal` muda só o trecho editado.
* **`rel_path` (T-35):** `content.CleanRelPath` aplica todas as regras da §13.3. `content.Resolve` recusa qualquer junction ou symlink no caminho dentro da missão, em vez de usar `filepath.EvalSymlinks`: no Windows ele não segue junctions, que são pontos de montagem, e uma junction para fora da missão passaria despercebida.
* **Rascunho:**
  * `content.Service`: `Status`, `Read` (rascunho ou disco, com `conflict` quando o disco mudou depois que a edição começou), `Save` (concorrência otimista por `draft_rev`: desatualizado → `409`/exit `6`; conteúdo igual ao disco tira o arquivo do rascunho), `Drop` e `Discard`.
  * `base_sha256` é o hash do disco na primeira gravação.
  * API: `GET|DELETE /v1/instances/{id}/content` e `GET|PUT|DELETE /v1/instances/{id}/content/file?path=`. Ler pede Viewer; editar e descartar pedem Admin. Tudo auditado.
  * Novas variáveis: `ORD_CONTENT_MAX_FILE_MB` (padrão 50) e `ORD_CONTENT_HISTORY_MAX` (padrão 50).
* **Grafia dos nomes (resolvido na fatia 2):** no Windows a chave do rascunho fica em minúsculas. A publicação descobre a grafia real de cada segmento existente no disco (`Types.xml` continua `Types.xml`). Arquivos novos são criados com o nome em minúsculas, o que não muda nada para o DayZ no Windows, porque o NTFS não diferencia.

### 13.7c Implementação (F3, fatia 2): publicação

* **Fila e trava:** `POST /v1/instances/{id}/content/publish {"restart":bool}` roda como job `content_publish` da fila `instance` (`jobs.Track`). Com a instância parada, aplica sob a trava dela (`WithStopped`).
* **Instância rodando:**
  * Sem `restart`: o rascunho fica `pending_publish`, e o supervisor o aplica pelo gancho `BeforeBoot`, logo antes de gerar as configs de cada boot.
  * Com `restart`: confere os conflitos antes de parar e aplica dentro do `BeforeStart` do restart, que usa os avisos da instância.
* **Diário (§13.3, passo 4):**
  1. A transação 1 grava `content_batches` (`applying`) e as `content_revisions` (`previous_content` com gzip e `published_sha256`).
  2. Escreve todos os `.ord.tmp` com `fsync`.
  3. Troca cada arquivo com `MoveFileExW(REPLACE_EXISTING|WRITE_THROUGH)`. Remoções apagam o arquivo. Um erro no meio restaura os arquivos já trocados, e o lote vira `rolled_back`.
  4. A transação 2 marca `applied` e apaga o rascunho. Se `enable_gameplay_file = 1`, grava `extra.enableCfgGameplayFile=1` por `config set`, com revisão.
* **Recuperação (§13.3, passo 5):** `content.Recover` roda no boot do daemon antes da reconciliação. Ele conclui ou reverte cada lote em `applying` e apaga os `.ord.tmp` órfãos com `os.Root`, preso à pasta da missão.
* **Conflito:**
  * Manual: exit `6`, rascunho `conflict` e diff de três vias por `GET .../content/diff?path=`. A migração `00003_content_base.sql` guarda o conteúdo-base com gzip em `content_draft_files.base_content`.
  * Boot automático ou restart: o rascunho vira `conflict`, sai o alerta `content.publish_conflict` (Discord) e o boot segue com o disco.
* **Validação:** sem o validador completo (fatia 3), a publicação já recusa XML ou JSON malformado, com exit `9`, a linha do erro e os detalhes no JSON da resposta (`details`).
* **Reversão e retenção:** `POST .../content/revert {"revision_id"|"batch_id"}` cria um rascunho com o conteúdo anterior; um arquivo que não existia vira remoção. A retenção remove lotes inteiros além de `ORD_CONTENT_HISTORY_MAX`, e os `rolled_back` depois de 7 dias.
* **CLI:** `ord content status|validate|diff|publish [--restart]|discard --yes|history|revert (<rev> | --batch <id>)`. O diff unificado usa o algoritmo de Myers (`internal/content/diff`).
* **Testes:** T-27, T-28 (manual, boot e restart sem downtime), T-31, T-32 (queda simulada entre a primeira e a segunda troca, e depois da última) e T-34, além da CLI de ponta a ponta.

### 13.7d Implementação (F3, fatia 3): validador e catálogo

* **Base da validação:** `content.Validate` roda sobre a visão efetiva da missão, o disco com o rascunho por cima. Os arquivos de tipos são o `db/types.xml` mais os `<ce folder><file type="types">` de `cfgeconomycore.xml`. Cada problema traz `rule`, `path`, `line`, `severity`, `message` e, quando existe, `fix {id, description}`.
* **Ajustes nas regras da §13.5, vindos da validação sobre as missões reais:**
  * **`min > nominal`:** só vale com `nominal > 0`. O vanilla tem 172 tipos com `nominal 0` e `min 1`; `nominal 0` desativa o item. Fica um erro de dados real do Sakhal vanilla (`BatteryCharger`, `min 18` e `nominal 13`), que o validador acusa e corrige com um clique. Decisão de 2026-11-26: a regra continua como **erro**, conforme a tabela acima. Instâncias Sakhal têm a publicação bloqueada até a correção ser aplicada.
  * **Evento sem ponto de spawn:** ignora eventos de animais (`Animal*`, `Ambient*` ou filhos `Animal_*`), que nascem pelos territórios (`env/*.xml`). O vanilla tem 3 desses e 1 ponto órfão real (`VehicleTransitBus`).
  * **Limite desconhecido:** um problema por valor, com a contagem e exemplos, e não um por tipo. Exemplo real: `category "vehiclesparts"` usada por 45 tipos do Expansion num servidor do host de desenvolvimento.
  * **Destino da correção de limite:** a correção acrescenta o valor ao `cfglimitsdefinition.xml`, na lista certa, e não ao `cfglimitsdefinitionuser.xml`: o arquivo *user* só define grupos (`<user name>`). Um grupo `user=` desconhecido é erro sem correção automática.
  * **Coordenadas:** valem para `cfgeventspawns.xml` e `cfgplayerspawnpoints.xml`, com o tamanho do mundo de `content.WorldSize` (chernarusplus, enoch, sakhal, deerisle, namalsk). Mapas fora da tabela ficam sem a regra até a configuração por mapa da fatia 6.
* **Correções (T-29):** `POST .../content/fix {"fix_ids":[...],"draft_rev":N}` e `ord content fix <slug> [--all | <id>...]`.
  * Um editor `xmlpatch` por arquivo junta todas as correções escolhidas. Os registros novos em `cfgeconomycore.xml` vão para um `<ce folder>` existente ou novo.
  * O resultado entra no rascunho; o disco nunca muda.
  * O `AppendChild` passou a inserir antes da tag de fechamento, para não colidir com a remoção do último filho no mesmo lote.
* **Catálogo (§13.6):** `GET .../content/catalog?q=` lista os itens da missão e os `*types*.xml` (raiz `<types>`) das versões ativas dos mods no depósito, lidos com `os.Root` e sem abrir `.pbo`. Cada item traz `in_mission`. A regra de itens de mod fora da economia propõe importar o arquivo como `custom/<id do mod>_<arquivo>` e registrá-lo.
* **Depois de atualizar mods:** quando um boot avança a versão de algum mod, o supervisor emite `instance.mods_changed`. O daemon valida e alerta (`content.validation_after_update`) se houver problemas.
* **Teste sobre o vanilla:** as missões vanilla dos quatro mapas oficiais não têm nenhum erro, só avisos. Missões de servidor, com arquivos próprios registrados, entram só no log do teste.
* **Bug corrigido no `store.Open`:** `#`, `%` e `?` no caminho do banco agora são escapados na URI do SQLite. Antes, um `#` cortava o caminho, e uma pasta como `C:\Servidores\DayZ #1` abriria outro arquivo.

### 13.7e Implementação (F3, fatia 4): área Editor na web

* **API de tipos:**
  * `GET .../content/types` lista os `<type>` de todos os arquivos de tipos (disco com o rascunho por cima), com números, flags, categoria, usos, tiers e tags. Grupos aparecem como `user:<nome>`.
  * `PATCH .../content/types {draft_rev, changes:[{file, name, numbers?, flags?, category?, usage?, value?, tag?, delete?}]}` aplica edições mínimas com `xmlpatch` no rascunho. Listas são substituídas inteiras, e um número `null` remove o campo.
* **Navegação:**
  * A área Editor de Conteúdo aparece no menu hambúrguer com seletor de instância. As rotas são `/content/:slug/types|validate|publish`.
  * A instância escolhida fica no `localStorage`, junto com a do seletor das telas de operação, e é mantida ao trocar de área ou de tela.
* **Loot:** tabela virtualizada (`@tanstack/react-virtual`) com os 2.382 tipos do vanilla de Chernarus, busca, filtros por arquivo e categoria e marcação dos arquivos no rascunho. O painel de edição tem números, flags, categoria, usos, tiers e tags, avisa quando `min > nominal` e permite remover o tipo. Só Admin edita.
* **Validador:** contagem de erros, avisos e correções, lista com seleção e "Aplicar N correções no rascunho".
* **Rascunho e publicação:**
  * Mostra os arquivos com o diff colorido (com conflito, também base → disco), "tirar do rascunho", publicar (no próximo boot, se a instância estiver rodando), publicar e reiniciar com aviso, descartar (com confirmação pelo slug) e o histórico com "Reverter lote".
* **Verificação de ponta a ponta (2026-11-26):** com o `ordd` real e uma cópia da missão vanilla de Chernarus, editar o `nominal` do AKM na web e publicar gerou um `types.xml` de 1.057.471 bytes que difere do original em um único byte.
* As demais telas do Editor (Eventos, Anexos e cargas, Presets, Globais, Clima, Gameplay, Loadout e Spawns no mapa) ficam para as fatias 5 e 6.

### 13.7f Implementação (F3, fatia 5): Eventos, Anexos, Presets, Globais e Clima

* **API genérica de XML:** em vez de uma API por arquivo, as cinco telas usam duas rotas.
  * `GET .../content/xml?path=` devolve a árvore efetiva (disco com o rascunho por cima): nome, atributos, texto e linha de cada elemento.
  * `POST .../content/xml {path, draft_rev, ops}` aplica operações mínimas com `xmlpatch`: `set_attr`, `remove_attr`, `set_text`, `remove`, `append` e `insert_after`.
  * Cada operação acha o elemento por um seletor a partir da raiz: nome mais atributo-chave (`event name=X`) ou a posição entre irmãos de mesmo nome. Um seletor que não existe mais responde `409`.
* **Eventos:** lista de `db/events.xml` com nominal, min/max, posição, ativo, filhos e pontos de `cfgeventspawns.xml`. Mostra "sem pontos" com a mesma regra do validador e os grupos de pontos órfãos, com remoção. O editor cobre números, posição, limit, ativo e os atributos dos filhos.
* **Anexos e cargas** e **Presets:**
  * Mostram, por bloco, a chance real de cada item: `chance_bloco × peso ÷ soma_pesos`. Um bloco com `preset=` usa a chance e os itens de `cfgrandompresets.xml`, e um preset inexistente é sinalizado.
  * Dá para editar as chances e adicionar ou remover itens e blocos.
  * A tela Presets mostra quais tipos usam cada preset.
* **Globais:** formulário com o tipo (inteiro ou decimal, validado) e a descrição em português das 30 variáveis vanilla. Variáveis desconhecidas são mantidas como estão.
* **Clima:**
  * `enable` (o vanilla vem com `enable="0"`, ou seja, ignorado) e `reset`.
  * Canais (nuvens, neblina, chuva, vento, direção do vento e neve) com todos os atributos, e tempestade.
  * Predefinições: Ensolarado, Nublado com chuva e Neblina densa.
* **Verificação de ponta a ponta (2026-11-26, `ordd` real e missão vanilla de Chernarus):**
  * A chance real do AKM bate com o cálculo (`KashtanOptic` 30%, `PSO11Optic` 20%).
  * A edição de `ZombieMaxCount` mudou uma linha do `db/globals.xml`.
  * No `cfgweather.xml`, que usa CRLF, `enable` mais a predefinição de chuva mudaram exatamente 3 linhas, com comentários e quebras de linha intactos.

### 13.7g Implementação (F3, fatia 6): Gameplay, Loadout de spawn e Spawns no mapa

* **API genérica de JSON:** `GET .../content/json?path=` devolve o texto efetivo, o erro de sintaxe (se houver) e `enable_gameplay`. `POST .../content/json {path, draft_rev, ops}` aplica com `jsonpatch` as operações `set`, `add`, `remove` (membro de objeto) e `append` (array), com o caminho por chaves e índices.
* **`enableCfgGameplayFile`:** qualquer gravação de `cfggameplay.json` no rascunho (operações ou texto inteiro) marca `enable_gameplay_file`. A chave `enableCfgGameplayFile = 1` só vai para a configuração da instância na publicação, como uma revisão de configuração com o motivo "conteudo: cfggameplay.json publicado".
* **Gameplay:** formulário gerado a partir do próprio arquivo, agrupado por seção. Cada campo tem o controle do seu tipo (caixa para booleano, número validado, texto, lista de valores simples em JSON) e as chaves mais usadas têm descrição em português. Listas de objetos ficam no modo **JSON bruto**, que só grava JSON válido. Um arquivo malformado abre direto no modo bruto.
* **Loadout de spawn:**
  * Lista `PlayerData.spawnGearPresetFiles` com um resumo de cada arquivo (nome, peso, personagens, itens por slot e inventário) e a edição em JSON bruto.
  * "Criar a partir do modelo" grava `custom/loadout_<nome>.json` (formato de spawn gear do DayZ 1.19+) e o registra no cfggameplay.json, criando a chave se ela faltar (o vanilla não a tem). "Tirar da lista" só desregistra; o arquivo fica.
  * **Aviso do init.c:** quando `StartingEquipSetup` (fora de comentários) cria ou remove itens, a tela avisa que esses itens se somam aos loadouts.
* **Spawns no mapa:**
  * Leaflet com `CRS.Simple`: 1 unidade é 1 metro, `lat = z` e `lng = x`, com a imagem em `[[0,0],[lado,lado]]` e o norte para cima. O Leaflet vai num pedaço separado do bundle, baixado só ao abrir a tela.
  * Camadas: jogadores (`fresh`, `hop`, `travel`, com o grupo escolhido em destaque) e eventos (um por vez). Com "clique no mapa adiciona ponto" ligado, o clique grava `<pos>` no grupo ou evento escolhido (eventos levam `a="0"`). Clicar num ponto mostra as coordenadas e permite removê-lo.
  * **Mapas** (migração 00004 `map_settings`): o lado do mundo configurado vence a tabela interna e também vale para a regra de posição do validador. A imagem é enviada pelo operador (PNG, JPEG ou WebP, detectados pelos primeiros bytes, até 32 MB) e fica em `<ORD_DATA_DIR>/maps/<mapa>.<ext>`; o ToxicLoopZ não distribui imagens de mapas de terceiros.
  * Rotas: `GET .../content/map` (mapa da instância), `GET /v1/maps/{map}` e `GET /v1/maps/{map}/image` (qualquer papel), `PUT /v1/maps/{map}` e `PUT /v1/maps/{map}/image` (Admin global).
  * A página baixa a imagem com o token e a mostra por `URL.createObjectURL`, por isso a CSP passou a aceitar `blob:` em `img-src` (só nessa diretiva).
* **Verificação de ponta a ponta (2026-11-26, `ordd` real e missão vanilla de Chernarus):**
  * Gameplay: `disablePersonalLight` e `staminaMax` mudaram só as duas linhas, com os tabs do arquivo preservados.
  * Loadout: criar "Padrão DIE" gravou o arquivo novo e acrescentou `spawnGearPresetFiles` em `PlayerData`. O aviso do init.c apareceu com o init.c vanilla.
  * Mapa: 49 pontos `fresh` na posição certa sobre a imagem. Um ponto adicionado e depois removido deixou o `cfgplayerspawnpoints.xml` idêntico ao original, e ele saiu do rascunho. O ponto de evento acrescentou uma linha.
  * A publicação gravou `enableCfgGameplayFile = 1` (revisão de configuração 1).
* A F3 está completa.

### 13.7 CLI do Editor

```bash
ord content status <slug>                             # Arquivos no rascunho, conflitos, pending_publish
ord content validate <slug> [--json]                  # Validação completa do rascunho sobre o disco
ord content diff <slug> [<arquivo>]                   # Diff rascunho x disco
ord content publish <slug> [--restart]                # Publica (ou agenda para o próximo boot)
ord content discard <slug> --yes
ord content history <slug> [<arquivo>]                # Exibe revision_id e batch_id
ord content revert <slug> (<revision_id> | --batch <batch_id>)  # Cria rascunho com o conteúdo anterior
```

As telas ricas (tabelas, formulários, mapa) são exclusivas do `ord-web`. A CLI cobre o ciclo de publicação e a validação, úteis para automação e CI.
---

## 14. Linux [F4]

### 14.1 Plano de Entrega da F4 (2026-11-26)

A máquina de desenvolvimento é Windows, sem WSL nem Docker. O código Linux é testado no **GitHub Actions** (`ubuntu-latest`, com systemd e sudo) a cada push. Localmente ele só é compilado e passa pelo lint com `GOOS=linux`. Os parsers de `/proc` não têm *build tag*, então seus testes rodam também no Windows. O DayZServer Linux real fica para a fatia 4, num host com a conta Steam do operador, só com o OK dele.

1. **Fundação:**
   * Nomes de binário por plataforma (`DayZServer_x64.exe` ou `DayZServer`, `steamcmd.exe` ou `steamcmd.sh`) num único pacote, `internal/platform`.
   * `proc` pelo `/proc`:
     * Identidade `(pid, início, executável)`. O início é `btime` + `starttime` de `/proc/<pid>/stat`, e o executável vem de `readlink /proc/<pid>/exe`, sem o sufixo ` (deleted)`.
     * CPU de `utime + stime`, memória de `RssAnon` (§5.5.2) e afinidade por `sched_getaffinity`.
   * Lançamento direto com `setsid` e stdio em `/dev/null`. Ele serve para desenvolvimento e testes; o serviço usa systemd a partir da fatia 2.
   * Portas UDP por PID: `/proc/net/udp{,6}` com os inodes casados com `/proc/<pid>/fd`.
   * Troca atômica com `fsync` da pasta depois do `rename`.
   * Workflow `ci.yml`: web (vitest e build), `go vet`, `go test` e golangci-lint em Linux, mais `go test` em Windows.
2. **systemd:**
   * Unidade gerada `ord-instance@<slug>.service` (§3.1), iniciada e parada pelo `systemctl`, com o PID vindo de `MainPID`.
   * `ExecStop` com `ord instance stop %i --system-shutdown` e `CPUAffinity=`.
   * `ordd service install|uninstall|status` no Linux, com `ordd.service`, `LoadCredential=` para a chave mestra (§2.5) e o grupo `ord` no socket `/run/ord/ordd.sock`.
3. **Depot e operação:**
   * Normalização para minúsculas ao publicar no depot, com `case_collision` (§4.3). O S-3 decide se `keys/` e a missão também entram.
   * `ordd doctor` com as verificações Linux (systemd, socket, permissões 0700, binário executável).
   * Firewall: com `ufw` ativo, regras por porta da instância; sem ele, só a lista das portas a abrir.
4. **Empacotamento e teste real:**
   * Caminhos padrão: `/var/lib/toxicloopz` para os dados e `/etc/toxicloopz` para a configuração.
   * Script de instalação, com usuário e grupo `ord` e as unidades.
   * Rodada com o DayZServer Linux real: boot, RCon, A2S, restart gracioso e reboot do host.

### 14.2 Implementação (F4, fatia 1): fundação

* **`internal/platform`:** `ServerBinary`, `SteamCMDBinary`, `BattlEyeLib`, `BattlEyeCfg`, `ServerPath()` e `BattlEyeActiveGlob()`. Nenhum outro pacote fixa mais nomes de binário.
* **Linha de comando:** `gamecfg.Command` ganhou `Args`, o argv sem aspas e sem o executável, que o Linux passa ao `execve`. A `CommandLine` do Windows continua byte a byte igual.
* **`proc` no Linux:**
  * Os parsers (`procfs.go`) leem `stat`, `btime`, `RssAnon` e `exe`.
  * `Spawn` usa `setsid`, stdio em `/dev/null` e `sched_setaffinity`. O daemon colhe o zumbi do filho e guarda o código de saída (morto por sinal vira `0xFFFFFFFF`, como no Windows). Um processo reaberto depois de restart do daemon é acompanhado por *polling* do `/proc`.
  * Zumbi conta como processo que não roda.
  * `Identity.Matches` compara o executável com `SameExe`, que diferencia maiúsculas no Linux.
* **Portas UDP por PID:** `/proc/net/udp` e `udp6` (cada palavra de 32 bits em little-endian; IPv4 mapeado em IPv6 vira IPv4), com os inodes casados por `/proc/<pid>/fd`. O diagnóstico `port_in_use` passa a mostrar o processo dono também no Linux.
* **Troca atômica:** `rename` seguido de `fsync` da pasta.
* **Testes:**
  * Os parsers de `/proc` têm testes sem *build tag*, que rodam no Windows.
  * `proc_linux_test.go` e os testes de portas rodam só no CI.
  * Os testes que fixam a linha exata do `CreateProcessW` e as regras do Windows Firewall passaram a ser só Windows.
  * Os sockets de teste ficam numa pasta temporária curta, porque `sun_path` aceita no máximo 108 bytes.
* **CI (`.github/workflows/ci.yml`):**
  * Job `web`: typecheck, vitest e build.
  * Job `go` em Ubuntu e Windows: build da web, `go vet`, `go test` (com `-race` no Linux) e golangci-lint v2.15.0.
* **Primeira rodada do CI (2026-11-26):**
  * Web e Windows passaram. No Linux, `proc` e `netcheck` (o código novo) passaram de primeira.
  * O `-race` achou 7 corridas, todas em dublês de teste: o servidor A2S falso e o `rcontest` tinham campos mudados depois de o loop começar. O `rcontest` ganhou `SetHandler`/`SetChunkSize` sob o mutex, e o A2S falso recebe as opções antes de iniciar.
  * As demais falhas eram de *fixture*: `db/Types.xml` com maiúscula (no Linux é outro arquivo), raízes `C:\` nos testes do `gamecfg` e o DSN com caminho do Windows.
  * No Linux, o validador acusa corretamente um `Types.xml` com maiúscula como não registrado.
* **A confirmar na rodada real (fatia 4), com o S-3:**
  * Os nomes do BattlEye no Linux (`beserver_x64.so` e `beserver_x64.cfg`, assumidos em minúsculas).
  * Se o servidor Linux aceita os arquivos gerados com CRLF (`serverDZ.cfg`, `launch_params.txt`). Hoje eles continuam com CRLF em todas as plataformas.
* **F4 interrompida (2026-11-26), por decisão do usuário, para fechar o Windows (§15).** A fatia 2 (systemd) ficou quase pronta num stash local (`git stash list`):
  * Template `ord-instance@.service` com o launcher `ordd instance-exec`.
  * Regra do polkit.
  * `ordd service install` no Linux.
  * `LoadCredential`.
  * `--system-shutdown --main-pid` no `ExecStop`.
  * Teste com systemd real para o CI.

---

## 15. Finalização da versão Windows

### 15.1 Plano (2026-11-26)

* **W1:** chave mestra pela DPAPI (`ordd secrets init`), rotação (`ordd secrets rotate-master-key`, T-30) e `ordd service install` completo, com acesso da conta virtual à pasta de dados e regras de firewall.
* **W2:** `ord mod check`, `ord mod sync` e `ord instance stop --force-after`.
* **W3:** `.goreleaser.yaml` (binários com versão e commit) e guia de instalação no Windows.
* **W4:** validações reais, com o operador:
  * Serviço instalado e reboot com instâncias rodando (T-9, T-18).
  * `firewall sync` elevado.
  * SteamCMD e Workshop com a conta Steam do operador (fecha o S-5).
  * Webhook do Discord e acesso remoto por HTTPS.

### 15.2 Implementação (W1): chave mestra e serviço

* **Fontes da chave (§3.6), em ordem:** `<ORD_DATA_DIR>/config/master.key.dpapi`, `ORD_MASTER_KEY_FILE` e `ORD_MASTER_KEY`. O `ordd run`, o `ordd auth` e o `ordd doctor` usam a mesma ordem. O `doctor` mostra a fonte e avisa quando a chave não está na DPAPI.
* **Escopo da DPAPI: máquina, e não a conta de serviço** (desvio consciente da redação original):
  * No escopo da conta, só o serviço abriria a chave, e os comandos de administrador que precisam dela (`ordd auth init-owner`, `ordd secrets`) deixariam de funcionar.
  * No escopo da máquina, o blob não abre em outro computador. Quem o lê aqui é decidido pela ACL do arquivo: Administrators, SYSTEM e o dono com controle total, e `NT SERVICE\ToxicLoopZDaemon` só lendo. Uma entropia própria amarra o blob ao ToxicLoopZ.
* **SID da conta virtual:** é calculado (S-1-5-80 mais o SHA-1 do nome em maiúsculas), então a ACL vale antes de o serviço existir. O teste confere com o vetor do próprio Windows (`TrustedInstaller`).
* **`ordd secrets init`:**
  * Se já há chave em uso (arquivo ou variável), protege essa mesma chave. Antes, confere que ela abre todos os segredos do banco.
  * Sem chave e sem segredos no banco, gera uma nova.
  * Sem chave e com segredos cifrados, recusa (exit 9), porque uma chave nova os perderia.
  * Nunca sobrescreve um `master.key.dpapi` existente (exit 6).
* **`ordd secrets rotate-master-key --yes`:**
  * Exige o daemon parado, porque ele guarda a chave na memória (exit 9 se a API local responde). As instâncias continuam rodando.
  * Recifra as quatro colunas `*_enc` (`instances.rcon_password_enc`, `instance_server_cfg.password_enc` e `admin_password_enc`, `users.totp_secret_enc`) numa transação. Um valor que não abra cancela tudo.
  * Ordem sem janela de perda: grava `<fonte>.new` já com a ACL, confirma a transação e troca o arquivo.
  * Com um `.new` presente, `Load` recusa abrir (`ErrRotationPending`). O `--resume` conclui ou desfaz conforme a chave que abre o banco.
  * Fica auditado (`secrets.rotate_master_key`).
* **`ordd service install`:**
  * Exige console elevado.
  * Antes de registrar, recusa se não houver chave (ou se ela só estiver na variável), reaplica a ACL do arquivo da chave e dá à conta virtual controle herdável de `ORD_DATA_DIR` e das pastas configuradas fora dela (depot, instâncias, banco).
  * Reaplica a ACL restrita em `configs/` e `battleye/` das instâncias existentes. Essa ACL passou a incluir a conta do serviço, para o caso de as pastas terem sido criadas por outra conta.
  * Depois de registrar, roda o `firewall sync`.
* **Verificado:** testes de DPAPI, ACL, rotação (inclusive a queda antes e depois do commit) e dos comandos de ponta a ponta. Com o binário real, `secrets init` gerou a chave e o `doctor` a encontrou pela DPAPI. O arquivo ficou com exatamente as quatro entradas de ACL esperadas, e `service install` sem elevação recusou (exit 9).
* **Falta validar no W4:** o serviço instalado de verdade abrindo o banco e a chave como `NT SERVICE\ToxicLoopZDaemon`.

### 15.3 Implementação (W2): mod check, mod sync e --force-after

* **`ord mod check [--slug]`** (`POST /v1/mods/check`, Admin global; `POST /v1/instances/{id}/mods/check`, Moderator da instância):
  * Consulta a Steam Web API e atualiza `remote_status`/`remote_updated_at`, **sem enfileirar download**.
  * Por mod mostra: Workshop (data ou `removed`/`private`/`error`), versão mais recente do depósito e se há versão nova a baixar. Com `--slug`, também a versão ativa, o pin e se uma versão do depósito entra no próximo boot.
  * A checagem automática (`CheckMods`) passou a usar a mesma consulta e continua enfileirando.
* **`ord mod sync <slug> [--immediate]`** (`POST /v1/instances/{id}/mods/sync`, Admin da instância, auditado como `mod.sync`):
  * Vale para os mesmos mods que o boot avança (`auto_update` ligado e sem pin). Os demais saem em `skipped` com o motivo: fixado, `auto_update` desligado ou Workshop `removed`/`private`.
  * Enfileira só os downloads necessários e responde na hora. Em segundo plano, espera os jobs e aplica pelo mesmo caminho do rollout: backup `pre_update`, restart seguro com os avisos da instância e job `apply_update` com o solicitante.
  * `--immediate` dispensa os avisos (só `#lock` e `#shutdown`).
  * Instância parada: as versões novas entram no próximo boot, sem restart. Download que falha gera o alerta `mod_sync_download_failed` e só o que baixou é aplicado.
  * O sync é só de mods; o servidor continua seguindo o `update_mode`.
* **`ord instance stop --force-after <dur>`** (`force_after_sec` no `StopRequest`):
  * Estende a espera depois do `#shutdown` antes de encerrar à força.
  * Abaixo de `ORD_SHUTDOWN_TIMEOUT_SEC` é recusado (exit 2) sem tocar na instância. O mínimo é conferido no daemon, que conhece a configuração.
  * Sem a flag vale o timeout padrão (o comportamento anterior).
* **Testes:** check sem download, sync com download simulado e restart com avisos, `--immediate`, instância parada ou já atualizada, mods ignorados. Com o DayZ falso que trava no `#shutdown`: recusa abaixo do mínimo e espera estendida, conferida pelo tempo.

### 15.4 Implementação (W3): release e guia de instalação

* **`.goreleaser.yaml` (v2):**
  * Gera `ordd.exe` e `ord.exe` (windows/amd64, `CGO_ENABLED=0`, `-trimpath`, `-s -w`), com `main.version` e `main.commit` embutidos.
  * Compila a web antes (hook `npm ci` + `npm run build` em `web/`), porque o `ordd` embute `web/dist`.
  * Empacota `toxicloopz_<versão>_windows_amd64.zip` com os dois binários e `docs/instalacao-windows.md`, mais o `checksums.txt` (SHA-256).
  * O Linux fica de fora até a F4 voltar.
* **Release:** o workflow `release.yml` só roda com uma tag `v*` e cria a release como **rascunho**; o operador revisa e publica. Criar a tag é decisão do operador.
* **CI:** o job `release-snapshot` roda `goreleaser check` e `release --snapshot --clean` a cada push, sem publicar. Ele confere que a versão do snapshot está dentro do `ordd.exe` (com `-trimpath` o `go version -m` não mostra o `-ldflags`) e que o zip tem os três arquivos.
* **Verificado localmente:** com as mesmas `-ldflags`, `ordd --version` e `ord --version` respondem `0.1.0-teste (abc1234)`. Os binários têm 17,2 MB (`ordd`, com a web) e 11,7 MB (`ord`).
* **`docs/instalacao-windows.md`:** requisitos, arquivos e SHA-256, `ord.toml`, `migrate up`, `secrets init`, `service install`, firewall, primeiro owner, primeira instância, atualização, backup e remoção. Cada comando foi conferido com o código.
  * O guia registra o limite da DPAPI: a chave não abre em outro computador. A recuperação usa a cópia de segurança (§15.5) ou, sem ela, a redefinição das senhas das instâncias com `config set` e o recadastro do TOTP.

### 15.5 Cópia de segurança da chave mestra (`ordd secrets export`)

* **Por quê:** a DPAPI no escopo da máquina (§15.2) não abre a chave em outro computador. Sem cópia, perder o servidor perde os segredos do banco.
* **`ordd secrets export --out <arquivo> --yes`:**
  * Grava a chave em hex num arquivo **novo**, com a mesma ACL restrita da chave (§3.6). Nunca sobrescreve (exit 6).
  * **Nunca escreve na saída padrão**: a chave ficaria no histórico do terminal e em logs. Exige `--out` e `--yes` (exit 2 sem eles).
  * Recusa com rotação pendente (exit 6). Fica auditado como `secrets.export`, com a fonte e o caminho, nunca a chave.
* **Restauração:** com `ORD_MASTER_KEY_FILE=<cópia>`, o `ordd secrets init` existente migra a cópia para a DPAPI do computador novo, depois de conferir que ela abre os segredos do banco. Não precisou de comando novo.
* **Rotação:** depois de `rotate-master-key`, a cópia antiga não abre mais nada. O guia manda exportar de novo.
* **Teste de ponta a ponta:**
  * Exporta e confere que a chave não aparece na saída e que o arquivo tem a ACL restrita.
  * Apaga o `master.key.dpapi`, simulando o servidor perdido: o banco não abre.
  * Restaura pela cópia: o segredo TOTP volta a abrir, com a mesma chave, e a auditoria tem `secrets.export`.

### 15.6 Validações reais (W4)

**W4.1, serviço instalado (2026-11-26, máquina do operador, binários `0.1.0-w4` do commit `99470b3`, sem nenhuma instalação anterior):**

* No console elevado do operador, seguindo o guia: `migrate up` (00001–00004), `secrets init` (chave nova na DPAPI), `secrets export` (cópia na Área de Trabalho, a mover para fora do servidor), `service install` e `Start-Service`. O `doctor` deu tudo `ok`, com o único aviso esperado do SteamCMD ainda não instalado.
* **Conferido de fora, sem elevação:**
  * Serviço `Running` e `AUTO_START`, na conta `NT SERVICE\ToxicLoopZDaemon`.
  * O `ordd.log` mostra `ordd iniciando` (produção) e `API local pronta`: o serviço abriu o banco e a chave DPAPI como a conta virtual.
  * O `ord.db`, criado pelo `migrate up` elevado antes da instalação, recebeu por herança o controle total do serviço (o `GrantService` propaga aos filhos). O `ordd.log` também.
  * Um console sem elevação recebe acesso negado no pipe `\\.\pipe\ordd` e no `master.key.dpapi`, como pedem as ACLs.

**W4.2, SteamCMD e login Steam (2026-11-26):**

* SteamCMD oficial instalado em `C:\ToxicLoopZ\steamcmd` (assinatura válida da Valve Corp.). Ele se atualizou sozinho, rodando como a conta do serviço, e `steam_user` foi gravado no `ord.toml`. A sessão da conta do operador ficou no cache do SteamCMD.
* **Bug real 1, Steam Guard:**
  * A regra `steam guard` também casava com `Steam Guard code provided.`, linha que o SteamCMD imprime quando **aceita** o código. O runner tratava a linha como um novo pedido de código e matava o SteamCMD no meio do login (depois de `Waiting for user info...`), e a CLI dizia "o Steam recusou o codigo".
  * A regra agora só casa com pedidos reais: `Steam Guard code:`, "enter the Steam Guard" (código por e-mail), `Two-factor code:`, `need two-factor`, `Invalid Login Auth Code` e `Account Logon Denied`.
  * O teste usa as linhas reais do `console_log.txt`, e o SteamCMD falso passou a imprimir a confirmação. Com a regra antiga o `TestAuth` falha, o que prova que ele pega o bug.
* **Bug real 2, conta errada chegando à Steam:**
  * O operador copiou o usuário de exemplo do guia (`sua_conta`). O `ord steam auth` aceitou e tentou na Steam duas vezes (`Invalid Password`), gastando tentativas que contam para o bloqueio da conta.
  * Agora o daemon só aceita a conta de `ORD_STEAM_USER`, que é a que os downloads usam. Outra conta é recusada **sem chegar à Steam** (exit 2), e sem `--user` vale a conta configurada.
* As duas correções ficaram para a próxima versão instalada; os binários `0.1.0-w4` do serviço ainda têm os bugs. A sessão já está em cache, então isso não bloqueia o W4.

**W4.3, primeira instância, 1ª tentativa (2026-11-26):**

* **Bug real 3, a spec estava errada:** `ord instance create chernarus_1` falhou em segundos com `ERROR! Failed to install app '223350' (No subscription)`. O DayZ Server **não** baixa com `+login anonymous`, ao contrário do que o §5.1 dizia.
  * Agora o `app_update` usa `+login <ORD_STEAM_USER>`, com a sessão em cache, e o `app_info` também usa a conta quando há uma.
  * Sem `ORD_STEAM_USER`, `create`, `redeploy` e o próprio job de deploy recusam na hora (exit 9).
  * O SteamCMD falso passou a recusar o anônimo no 223350/1042420, como a Steam real.
  * O §5.1 foi corrigido.
* A falha foi limpa: classificada como `no_subscription` (exit 7), sem baixar nada. A instância ficou `stopped` sem arquivos de servidor, pronta para `ord instance deploy`.

**W4.3, primeira instância, 2ª tentativa (binários `0.1.0-w4.3`, com a correção do login):**

* `ord instance deploy chernarus_1 --wait`: job urgente concluído (100%), com o DayZ Server baixado pela conta do operador.
* `ordd firewall sync`: Allow UDP 2302, 2304 e 27016 restrito ao `DayZServer_x64.exe` da instância, mais Block UDP 2310 (RCon).
* `ord instance start chernarus_1`: **pronta em 1 min 21 s**, contada até o RCon aceitar login.
* **Conferido de fora:**
  * O processo `DayZServer_x64` abriu **só** 2302, 2304 e 27016 em `0.0.0.0`, e o RCon 2310 **só em `127.0.0.1`** (essência do T-11 e do T-12).
  * As duas regras de firewall existem como pedido.
  * Uma consulta A2S local respondeu com o nome "DIE Chernarus #1".

**W4.4, reboot do Windows com a instância rodando (2026-11-26, T-9):**

* Antes: `chernarus_1` rodando (PID 25792), serviço com `ACCEPTS_PRESHUTDOWN` e `PreshutdownTimeout = 120000` ms no registro, `storage_1` com 60 arquivos.
* **No desligamento:**
  * O RPT mostra `16:13:41.868 [LOCK] Server was locked.`, o `#lock` mandado pelo serviço no PRESHUTDOWN.
  * O servidor terminou sozinho às 16:13:56 com `--- Termination successfully completed ---`, uns 15 s depois. O `ordd.log` registra `instancia parada` e então `ordd encerrado`. O Windows só reiniciou depois disso.
* **Na volta:**
  * Boot do Windows às 16:14:17, serviço de pé sozinho às 16:14:31.
  * A reconciliação viu `instancia parada com desired_state=running: iniciando` e relançou a instância (PID 11852). Ela ficou **pronta às 16:16:00 (84 s)**, com as mesmas portas (RCon só em `127.0.0.1`).
* **Persistência:** `storage_1` foi de 60 para 61 arquivos (+11 KB, o save final), e o servidor subiu sobre ela normalmente. O `desired_state` foi preservado, como pede o §3.2.
* **T-18:** a espera do SCM foi validada com 1 instância. O cenário de 3 instâncias simultâneas fica para quando houver mais de uma.

**W4.5, achado de segurança antes do Discord (bug real 4):**

* `C:\ToxicLoopZ`, criada na raiz do `C:`, herdou `Usuários autenticados: Modificar` e `Usuários: Ler`. O `service install` só **somava** uma ACE do serviço (`GrantService`) e não tirava nada.
* Na prática, qualquer conta local comum lia o `ord.toml` (onde ficam o webhook e o `jwt_secret`) e podia alterar o `ord.toml`, o `ord.db` e até o `steamcmd.exe` que o serviço executa. Isso dá execução como `NT SERVICE\ToxicLoopZDaemon`, que lê a chave mestra.
* O guia prometia uma ACL restrita no `config\` que o código não aplicava.
* **Correção:**
  * O `service install` aplica a ACL restrita inteira (`D:P`, com Administrators, SYSTEM, OWNER RIGHTS e a conta do serviço, herdável) a `ORD_DATA_DIR` e às pastas configuradas fora dela. Filhos com ACL própria e protegida (a chave e `configs/`/`battleye/`) mantêm a sua.
  * Rodar `service install` de novo virou reparo: com `ErrAlreadyInstalled`, ele só reaplica ACLs e firewall.
  * O `doctor` ganhou a verificação `data_dir_acl` (aviso se BU, AU, WD ou IU tiverem acesso).
  * O guia foi corrigido.
  * Testes: `OpenToUsers` detecta uma pasta aberta via `icacls` e a dá por fechada depois do `Restrict`; o preparo do serviço fecha uma pasta que nasce aberta.
* **Aplicado na máquina (binários `0.1.0-w4.5`):**
  * O `service install` rodado de novo reaplicou ACLs e firewall (`ja instalado: permissoes e firewall reaplicados`).
  * `C:\ToxicLoopZ` ficou só com OWNER RIGHTS, SYSTEM, Administrators e `NT SERVICE\ToxicLoopZDaemon`, e o `doctor` dá `ok data_dir_acl`.
  * Um console sem elevação já não abre a pasta.
  * A instância continuou no ar durante a troca.

**W4.6, Discord (2026-11-26):**

* `discord_webhook_url` foi gravado no `ord.toml`, agora restrito. A mensagem "Âncora da auditoria", que o serviço manda 1 min depois de iniciar, chegou no canal.
* **Lição de processo:** na primeira tentativa, o operador pôs a URL no texto do `Read-Host` (o comando tinha um texto que parecia lugar de colar), e ela vazou para o chat e para o histórico do PowerShell.
  * O webhook vazado foi apagado no Discord e o histórico, limpo. O ToxicLoopZ nunca chegou a gravar essa URL, porque a entrada veio vazia.
  * O passo foi refeito lendo a URL da área de transferência (`Get-Clipboard`), validando o formato, gravando e limpando a área de transferência, num comando sem nada para editar.
  * **Regra:** segredos nunca entram na linha de comando nem no chat.

**W4.7, acesso ao painel pela rede local por HTTPS (2026-11-26, escolha do operador; a internet fica para túnel ou proxy, §3.4):**

* **Novo:**
  * `ordd tls self-signed` (`internal/tlsgen`): certificado ECDSA P-256 para o nome da máquina, `localhost` e os IPs ativos (sem link-local). Válido por até 825 dias. A chave fica em `<ORD_DATA_DIR>/config/tls` com a ACL da chave mestra, nunca é sobrescrita sem `--force`, e o comando mostra a impressão digital SHA-256 para conferir no navegador.
  * Regra `ToxicLoopZ painel web` no `firewall sync`: TCP só na porta da API, só para o `ordd.exe` e **só da rede local** (`remoteip=localsubnet`). Ela sai quando a API volta ao loopback.
  * Guia: caminhos do Windows no `ord.toml` com aspas **simples**, porque em aspas duplas o TOML lê `\` como escape.
  * Testes: handshake TLS 1.3 real com o certificado gerado, SAN e `VerifyHostname`, a regra só fora do loopback e com `localsubnet`, remoção, elevação e dry-run.
* **Na máquina (binários `0.1.0-w4.7`):**
  * Certificado gerado (`192.168.0.68` e o nome da máquina), `api_bind = 0.0.0.0:8740`, TLS e `jwt_secret` aleatório gravados no `ord.toml`. O segredo foi gerado dentro do script, sem aparecer na tela nem no log.
  * `API HTTP pronta, tls: true`. A instância continuou no ar (`retomando monitoramento`).
* **Conferido de fora:**
  * Pelo IP da rede, o handshake fechou em **TLS 1.3**, e a impressão digital servida é **idêntica** à gerada.
  * `GET /api/auth/me` sem sessão devolve `401`, e HTTP sem TLS é recusado (`400`).
  * Regra de firewall ativa com `RemoteIP: LocalSubnet`.
* O operador criou o owner (`ordd auth init-owner`, com o TOTP cadastrado no app pela semente) e **entrou no painel a partir de outro dispositivo da rede**, com senha e TOTP.

**W4 concluído.** Ficam em aberto: o T-18 com 3 instâncias simultâneas (validado com 1) e o acesso pela internet (túnel ou proxy).

---

## 16. CR-001: Gestão do Serviço, Console Interativo e Refinamentos de UI [pós-W4]

> Origem: Change Request **CR-001** (Rev. 2, 2026-11-27), incorporada na v3.4 **com ajustes** feitos depois de conferir a CR contra o código. Decisão arquitetural mantida: **Opção A**, tudo dentro do `ordd`, sem um segundo serviço do sistema. Os ajustes estão marcados com **[ajuste]** e explicados na §16.6.

### 16.1 Escopo

1. **Tela Serviços (`/ops/services`):**
   * Estado do `ToxicLoopZDaemon`.
   * Reiniciar e parar o daemon pelo painel.
   * Iniciar, parar e ver o status dos subsistemas internos.
2. **Console & Logs** no detalhe da instância (`/ops/instances/:slug`): *tail* dos logs mais eventos do BattlEye RCon (`0x02`) mais envio de comandos RCon, numa só linha do tempo.
3. **Identidade visual, seletor compacto de áreas e regras anti-flicker** no `ord-web`.

**Fora de escopo:**
* Um segundo serviço do sistema (*bootstrapper*) para iniciar o daemon pela web quando ele estiver parado. Iniciar um daemon parado continua sendo ação do host.
* Qualquer pipe ligado ao `DayZServer_x64.exe` (§3.1).
* O *overlay* de tela cheia com todas as subtelas.
* Dependências novas em Go ou npm.

### 16.2 Serviço e subsistemas

**Limite assumido (Opção A):** o painel é servido pelo próprio `ordd`. Parar o `ToxicLoopZDaemon` derruba o painel; as instâncias DayZ continuam no ar (§3.1, §3.2).

**Bloco 1, o daemon:**

* **Estado mostrado:**
  * Estado no SCM, tipo de início, conta, PID, `started_at` (o *uptime* é calculado num componente folha, §16.4), versão e commit.
  * Memória privada (`PrivateUsage` no Windows, `RssAnon` no Linux).
  * Canais ativos: pipe, HTTP/TLS, clientes WebSocket e Discord.
  * Resumo do último `doctor`.
* **Reiniciar (`POST /v1/service/restart`), [ajuste]:**
  * Exige Owner e MFA, e é recusado para API keys. Fica auditado como `service.restart` e responde `202`.
  * O daemon encerra de forma ordenada (como no `Stop`, sem tocar nas instâncias) e sai com um código de erro reservado, `ExitSelfRestart`. O **SCM religa o serviço sozinho** pelas ações de recuperação que o `service install` já configura.
  * Para isso, o `service install` (inclusive no modo de reparo em hosts W4 já instalados, §15.6) liga `FailureActionsOnNonCrashFailures` e configura as 3 ações de recuperação como `SC_ACTION_RESTART` (nunca `SC_ACTION_NONE`, para o 3º restart em 24 h não deixar o serviço parado), com primeiro atraso curto de 5 s.
  * `can_self_restart` é avaliado dinamicamente: retorna `false` fora do SCM (ex.: `ordd run` em desenvolvimento) ou quando a recuperação não estiver configurada, desabilitando o botão na UI.
  * **Não há processo auxiliar nem permissão nova na DACL do serviço.** Os servidores DayZ rodam na mesma conta virtual, então dar a ela `SERVICE_START`/`SERVICE_STOP` deixaria código rodando no DayZ (um mod de servidor, por exemplo) derrubar o gerenciador.
  * O contador de falhas das ações de recuperação (zerado em 24 h) fica documentado: depois de 3 restarts pelo painel no mesmo dia, o atraso sobe para 60 s.
  * No Linux, `Restart=on-failure` no `ordd.service` faz o mesmo papel (§14.1, fatia 2), e a regra do polkit não muda.
  * O cliente mostra "Reiniciando daemon...", consulta `/api/auth/me` até o serviço voltar e reconecta o WebSocket.
* **Parar (`POST /v1/service/stop`):**
  * Exige Owner, MFA e a confirmação digitando `ToxicLoopZDaemon`, e é recusado para API keys.
  * Antes de confirmar, avisa que o painel cai até alguém iniciar o serviço no host e que as instâncias continuam no ar.
  * Fica auditado como `service.stop`. O daemon sai **com código 0**, que não aciona as ações de recuperação; não precisa de permissão no SCM.
* **CLI [ajuste]:** `ordd service restart` (console elevado, equivale a `Restart-Service`), `ord service status` e `ord service subsystem start|stop <nome>`.

**Bloco 2, os subsistemas internos.**

Cada um implementa `servicecontrol.Subsystem` (`Name`, `Start(ctx)`, `Stop(ctx)`, `Status`) e para sem derrubar a API:

| Subsistema | Nome | O que controla | Ao parar | MFA para parar |
| :--- | :--- | :--- | :--- | :---: |
| Atualizações | `updates` | Checagem da Steam Web API, `buildid`, rollouts e `restart_cron` (`internal/updates`) | Suspende as detecções e os restarts agendados; as ações manuais continuam. | Não |
| Fila SteamCMD | `steamcmd_worker` | Consumo da fila `steamcmd` (`internal/jobs`) | Não inicia jobs novos; o job em andamento termina. | Não |
| Saúde | `liveness` | Sondagens A2S/RCon, CPU/RAM e `mem_restart_mb` (`internal/supervisor`) | Suspende a detecção de `frozen`, a recuperação automática e as métricas; o observador passivo de saída do processo DayZ permanece ativo para não deixar crashes presos em `running`. | **Sim** |
| Alertas | `alerts` | Webhook do Discord (`internal/alerts`) | Pausa os alertas. | Não |
| Limpeza **[ajuste]** | `maintenance` | Limpeza diária de logs, dumps e snapshots de wipe (`internal/backup`, parte de limpeza) | Suspende a limpeza automática; o `ord instance cleanup` continua. | Não |
| Backups agendados **[ajuste]** | `backup_schedule` | `backup_cron` de cada instância (`internal/backup`, parte agendada) | Suspende os backups agendados; o `ord backup create` continua. | **Sim** |

* **[ajuste]** A CR juntava em `maintenance` um "GC diário do depósito" que não existe (o GC do depósito é só manual) com a limpeza. A limpeza e os backups agendados moram no mesmo laço (`backup.RunScheduled`), e pausar um não pode parar o outro em silêncio.
* **O estado pausado vive só em memória.** Ao reiniciar o daemon, todos os subsistemas voltam ativos, para nenhum monitor crítico ficar esquecido desligado.
* **Estado degradado:**
  * Com algum subsistema parado, o `ord-web` mostra um banner discreto no topo. A lista leve `paused_subsystems` vem em `GET /api/auth/me` (e é atualizada via `/api/events`), evitando chamadas `403` a `/v1/service/status` para papéis abaixo de `Admin` global.
  * O `ordd doctor` dá `warn subsystems_paused`. **[ajuste]** O `doctor` roda em outro processo, então o check consulta o daemon pelo pipe local (`GET /v1/service/status`). Com o daemon fora do ar, o check sai como `skip`.

### 16.3 Console & Logs

O DayZ continua lançado sem pipes (§3.1). A interatividade vem do RCon (UDP) e do *tail* de `profiles/` (`internal/logtail`).

* **Sessão RCon de longa duração por instância [ajuste]:**
  * Hoje cada ação abre e fecha a própria conexão RCon (parar, reiniciar, a sondagem de liveness, o boot). O console precisa de **uma sessão por instância `running`** (`rcon.Session`): login, keep-alive a cada 30 s ou menos, reconexão com backoff e fim junto com o processo.
  * Os eventos `0x02` (chat, conexões, avisos, kicks e bans) vão para um **broker por instância com ring buffer fixo** (500 eventos ou 256 KB).
  * A sondagem de liveness passa a usar o último keep-alive da sessão em vez de abrir uma conexão a cada ciclo.
  * ⚠ **Spike S-9:** confirmar que o BattlEye aceita a sessão longa ao mesmo tempo que as conexões curtas das ações durante a transição.
* **Linha do tempo única:**
  * Linhas do `.RPT`, eventos `0x02`, comandos enviados (`[RCON >]`) e respostas (`[RCON <]`), em ordem cronológica e com marcas visuais distintas.
  * Seletor de fonte: `unified` (padrão), `rpt`, `script`, `adm` e `crash`, mais os arquivos antigos, só para leitura.
* **Comandos:**
  * Barra fixa na base, visível para Moderator ou acima e oculta para Viewer.
  * Histórico com `↑`/`↓` e atalhos: `players`, `say -1`, `admins`, `bans`, `#monitor 1`, `#lock` e `#unlock`. Comandos disruptivos (`#shutdown`, `#lock`) pedem confirmação.
  * As validações da §12.7 continuam: comando vazio, mais de 512 caracteres, caracteres de controle e `RConPassword`.
* **Desempenho:**
  * Lista virtualizada (`@tanstack/react-virtual`), buffer circular de 2.000 linhas no navegador e *backfill* inicial de 300 linhas ou 64 KB.
  * Pausar/retomar o auto-scroll com contador de linhas novas, filtro por texto e chips `ERROR`, `WARN`, `RCON`, `CHAT` e `BOOTDIAG` (padrões da §5.5.1). Também limpar, copiar e baixar um trecho.
  * Todo o estado (linhas, filtros e WebSocket) fica dentro de `<ServerConsole />`. O componente é compartilhado com `/ops/rcon/:slug`.
* **WebSocket (`GET /api/instances/{id}/console/ws`):**
  * Autentica pela primeira mensagem (5 s), confere o `Origin`, fecha quando o JWT vence e reconecta no cliente (§12.6).
  * Fila de saída limitada por cliente; se o navegador não acompanhar, descarta lotes e manda `{"type":"dropped","count":N}`.
  * **[ajuste]** O teste de cobertura de políticas só vale para as rotas `/v1`. Esta rota MUST conferir o papel por dentro, como o `/api/events`: leitura para Viewer, comandos para Moderator.
  * `GET /v1/instances/{id}/logs?follow=1` continua igual para a CLI.
* **Privacidade:** para conexões de Viewer, o broker mascara IP e GUID dos eventos `0x02` como `[redacted]`, antes de serializar, com a mesma regra do `GET /v1/instances/{id}/players` (§12.7). O teste usa as mensagens reais do BattlEye (`connected`, `Verified GUID`, `kicked`).
* **Auditoria:** `rcon.send` com `{"source":"instance_console","command":"..."}`, sem segredos.

### 16.4 Identidade, seletor de áreas e anti-flicker

* **Bloco de identidade:**
  * Logo oficial de `web/src/assets/` (`logo-die.jpg`, empacotado no build).
  * Ao lado, quatro linhas:
    1. `ToxicLoopZ` em Chakra Petch negrito, com **maiúsculas e minúsculas exatas** (MUST NOT usar `text-transform: uppercase`).
    2. `DIE · Divisão ADM`.
    3. `by OrdepRoinuj`.
    4. A versão em badge JetBrains Mono, **vinda do daemon [ajuste]**, porque o build da web não a conhece: `GET /api/auth/me` passa a retornar `version` (além de `paused_subsystems`).
* **Seletor compacto de áreas (substitui o overlay da §12.2):**
  * Abaixo da identidade fica um botão com ícone de menu, o nome da área ativa e `▾`. Ele abre um dropdown com **só as duas áreas**: Infra & Operações e Editor de Conteúdo (esta só com permissão de leitura de conteúdo em alguma instância).
  * As telas da área ativa ficam na lista fixa da coluna lateral, ou na gaveta em telas com menos de 768 px. Na área **Editor de Conteúdo**, o seletor de instância permanece fixo no topo da lista lateral.
  * Trocar de área fecha o dropdown, vai para a tela inicial da área e **preserva a instância selecionada**.
  * Acessibilidade: `aria-expanded`, `aria-haspopup="menu"`, `aria-controls`, fechamento com clique fora ou `Esc` (devolvendo o foco) e itens `menuitemradio` com `aria-checked`.
* **Anti-flicker:**
  * `App`, `Layout`, `Sidebar` e `AreaSwitcher` MUST NOT ter `setInterval` nem estado de relógio de 1 s.
  * Os contadores (`<RestartCountdown />`, `<DaemonUptime />`) recebem timestamps imutáveis e usam um relógio de módulo via `useSyncExternalStore` (`web/src/hooks/useClockSecond.ts`).
  * `BrandLogo`, `BrandIdentityBlock`, `AreaSwitcher` e `Sidebar` são declarados no nível do módulo, com `React.memo` e handlers estáveis. O `open` do dropdown vive dentro do `AreaSwitcher`.
  * Números que mudam usam `tabular-nums`.
  * **[ajuste]** Hoje o único timer está na página `Overview.tsx`, fora do *shell*. Antes de dar o cintilamento como resolvido, ele MUST ser reproduzido (T-45 mede as renderizações). Se aparecer, a causa provável é estado atualizado por eventos do WebSocket acima do *shell*.
* **Navegação:** item **Serviços** (`/ops/services`) em Infra & Operações, com atalho no indicador de status do `ordd` no rodapé da barra lateral. A aba **Logs** do detalhe da instância vira **Console & Logs**.

### 16.5 Rotas, RBAC e auditoria

| Rota | Escopo e papel | MFA | API key | Descrição |
| :--- | :--- | :---: | :---: | :--- |
| `GET /v1/service/status` | Global, Admin | Não | Sim | Daemon (estado, PID, `started_at`, memória, canais) e subsistemas. |
| `POST /v1/service/restart` | Global, Owner | **Sim** | **Não** | Restart pelas ações de recuperação do SCM (`202`). |
| `POST /v1/service/stop` | Global, Owner | **Sim** | **Não** | Parada ordenada com código 0 (`202`). |
| `POST /v1/service/subsystems/{name}/start` | Global, Owner | Não | Sim | Retoma o subsistema. |
| `POST /v1/service/subsystems/{name}/stop` | Global, Owner | **Sim** para `liveness` e `backup_schedule` | **Não** para esses dois | Pausa o subsistema. |
| `GET /api/instances/{id}/console/ws` | Instância: Viewer (leitura), Moderator (comandos) | Não | Não (JWT) | Linha do tempo única e comandos RCon. |

* **Auditoria:** `service.restart`, `service.stop`, `service.subsystem.start` e `service.subsystem.stop` (com `{"subsystem":"<nome>"}`), e `rcon.send` com `source: instance_console`.
* **Goroutines:** os encerramentos do WebSocket, o ciclo `Start`/`Stop` dos subsistemas e a sessão RCon passam pelo `goleak`.

#### Payload canônico de `GET /v1/service/status`

```json
{
  "daemon": {
    "service_name": "ToxicLoopZDaemon",
    "scm_state": "running",
    "start_type": "auto",
    "service_account": "NT SERVICE\\ToxicLoopZDaemon",
    "pid": 4812,
    "started_at": 1795722000000,
    "uptime_sec": 3600,
    "version": "0.1.0",
    "commit": "99470b3",
    "private_mb": 24.6,
    "can_self_restart": true,
    "listeners": {
      "local_pipe": true,
      "http_bind": "0.0.0.0:8740",
      "tls_enabled": true,
      "ws_clients": 2,
      "discord_enabled": true
    },
    "doctor_summary": {
      "ok": 12,
      "warn": 0,
      "error": 0,
      "checked_at": 1795725500000
    }
  },
  "subsystems": [
    { "name": "updates", "status": "running", "changed_at": 1795722000000, "requires_mfa_to_stop": false },
    { "name": "steamcmd_worker", "status": "running", "changed_at": 1795722000000, "requires_mfa_to_stop": false },
    { "name": "liveness", "status": "running", "changed_at": 1795722000000, "requires_mfa_to_stop": true },
    { "name": "alerts", "status": "running", "changed_at": 1795722000000, "requires_mfa_to_stop": false },
    { "name": "maintenance", "status": "running", "changed_at": 1795722000000, "requires_mfa_to_stop": false },
    { "name": "backup_schedule", "status": "running", "changed_at": 1795722000000, "requires_mfa_to_stop": true }
  ]
}
```

#### Mensagens do WebSocket `GET /api/instances/{id}/console/ws`

**Cliente -> Servidor:**

```json
{"type": "auth", "token": "<access_jwt>", "source": "unified", "backfill": 300}
{"type": "subscribe", "source": "unified|rpt|script|adm|crash"}
{"type": "rcon_cmd", "id": "req_1", "command": "players"}
```

**Servidor -> Cliente:**

```json
{"type": "hello", "instance_id": "inst_deerisle_prod", "role": "moderator", "can_send": true}
{"type": "line", "source": "rpt|rcon_event|rcon_cmd|rcon_resp|script|adm|crash", "ts": 1795725600123, "text": "...", "actor": "OrdepRoinuj", "bootdiag": null}
{"type": "rcon_ack", "id": "req_1", "ok": true, "response": "...", "error": null}
{"type": "dropped", "count": 42}
{"type": "error", "code": "forbidden|invalid_command|rcon_offline", "message": "..."}
```

### 16.6 Ajustes em relação à CR-001 e por quê

| Ponto da CR | Ajuste | Motivo |
| :--- | :--- | :--- |
| Restart por processo auxiliar e ACE `SERVICE_START`/`STOP` para a conta virtual | Ações de recuperação do SCM (`FailureActionsOnNonCrashFailures`) e saída com `ExitSelfRestart` | Os servidores DayZ rodam na mesma conta: a ACE deixaria código do DayZ derrubar o gerenciador. O SCM já religa o serviço; menos peças e nenhuma permissão nova. |
| `maintenance` com "GC diário do depósito" | `maintenance` (limpeza) separado de `backup_schedule` (com MFA) | O GC diário não existe; limpeza e backups agendados dividem o mesmo laço, e pausar um pararia o outro sem aviso. |
| `doctor` com `subsystems_paused` | Consulta o daemon pelo pipe; `skip` sem daemon | O `doctor` é outro processo e não vê o estado em memória. |
| "O `internal/rcon` passa a publicar eventos `0x02`" | Sessão RCon de longa duração por instância, mais o spike S-9 | Hoje toda conexão RCon é curta e por ação; sem uma sessão contínua não há eventos para publicar. |
| Anti-flicker como correção | Reproduzir antes (T-45) | O único timer atual está numa página, fora do *shell*. |
| Política do WebSocket do console | Conferência do papel dentro do handler | O teste de cobertura só cobre `/v1`. |
| Versão "do build/daemon" | Vem do daemon (`/api/auth/me`) | O build da web não conhece a versão. |
| Só web | CLI equivalente (`ordd service restart`, `ord service ...`) | Paridade com o resto do produto. |

### 16.7 Plano de entrega

1. **CR-3, UI** (primeiro: pequena e visível): identidade em 4 linhas, `AreaSwitcher` com as 2 áreas, `useClockSecond` e os contadores folha, item Serviços com a tela ainda só de leitura, e os testes T-44 e T-45.
2. **CR-2, console:** `rcon.Session` e o broker (depois do spike S-9), mascaramento, o WebSocket com *backpressure*, `<ServerConsole />` e os testes T-41 a T-43.
3. **CR-1, serviço e subsistemas:** `internal/servicecontrol`, restart pelas ações de recuperação, parar, os 6 subsistemas, o banner, o `subsystems_paused`, a CLI e os testes T-37 a T-40. **Validação no SCM real antes de fechar.**

---

## Apêndice A — Histórico de Revisões

> As entradas anteriores à v2.8 usam o nome antigo do projeto (**OrdeoZ**, prefixo `ORDEOZ_`) e foram mantidas como registro histórico.

### v3.4

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| CR-001 (§16, nova) | Tela Serviços (estado do daemon, restart, parada e 6 subsistemas pausáveis), Console & Logs no detalhe da instância (sessão RCon longa, broker com ring buffer, WebSocket, mascaramento de IP/GUID) e refinamentos de UI (identidade em 4 linhas, seletor compacto de áreas, anti-flicker). | Change Request CR-001 Rev. 2, incorporada com ajustes. |
| Restart pelo painel (§16.2, §9) | Pelas ações de recuperação do SCM (`FailureActionsOnNonCrashFailures`, saída `ExitSelfRestart`), sem processo auxiliar e **sem** dar à conta virtual permissão sobre o próprio serviço. | Os servidores DayZ rodam na mesma conta: a ACE proposta deixaria código do DayZ derrubar o gerenciador. |
| Subsistemas (§16.2, §4.3, §5.2) | `maintenance` (limpeza) separado de `backup_schedule` (com MFA); removidas referências ao GC diário inexistente; `subsystems_paused` do `doctor` consulta o daemon pelo pipe; `paused_subsystems` exposto no `/api/auth/me`. | O "GC diário do depósito" da CR não existe; a limpeza e os backups agendados dividem o mesmo laço; o `doctor` é outro processo. |
| RCon (§16.3, §11) | `rcon.Session` de longa duração por instância; spike S-9 sobre a convivência com as conexões curtas. | Hoje toda conexão RCon é curta e por ação. |
| Stack, RBAC, CLI, guardrails, testes e UI (§2.4, §3.5, §6.2–§6.3, §9, §10, §12.2, §12.4) | `internal/servicecontrol` e `useClockSecond.ts` no layout; `@tanstack/react-virtual` em F2/F3; linhas novas na matriz RBAC; `ordd service restart` e `ord service ...`; guardrails separados entre `MUST` e `MUST NOT`; T-37 a T-45; rota `/ops/services` e payloads JSON embutidos na §16.5. | Matriz de impacto da CR-001, com os ajustes acima. |

### v3.3

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| BattlEye (§4.6, §5.3, §5.4, §5.5.1, §9) | O daemon deixa de copiar `BEServer_x64.dll`: só verifica `server/battleye/` antes do boot. Documentados a sincronização feita pelo próprio DayZ, a falha `Server creation failed` quando a origem falta e o `BEServer_x64_active_<hex>.cfg` com a senha em texto puro. Removida a dependência de `FileVersion`. | Spike S-4: a DLL não tem recurso de versão, a data de modificação não é confiável e o DayZ já faz a cópia. |
| RCon (§4.2) | `RConIP 127.0.0.1` confirmado; Block Inbound mantido como defesa em profundidade. | Spike S-8. |
| Readiness (§5.5, §7, §8.1, §8.2) | `ORD_READY_TIMEOUT_SEC` de `300` para `600`; RCon como marco real de prontidão; coluna `instances.last_ready_ms` e aviso a 70% do prazo. | Spike S-6: 222 s até o RCon com 34 mods. |
| Spikes (§11) | S-4, S-6 e S-8 resolvidos; S-5 com script de medição. Scripts em `spikes/`. | Validação empírica no build 1.30.164289. |
| Testes (§10) | T-5 e T-16 reescritos. | Refletir o novo comportamento da DLL. |

### v3.2

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Publicação de Conteúdo (§13.3, §3.2.1, §8.1) | Escrita com **diário primeiro**: `content_batches` em `applying` + `content_revisions` gravados antes de qualquer `rename`; conclusão em segunda transação; recuperação de lotes `applying` e limpeza de `.ord.tmp` na reconciliação de boot; `--restart` com revalidação falha segue a regra do boot automático. | Na v3.1 os arquivos eram trocados antes de gravar as revisões: uma queda nesse intervalo perdia o conteúdo anterior e gerava falso conflito. |
| Segredos no histórico (§4.8, §8.1) | Hash truncado das senhas substituído por contadores `rcon_password_ver`, `password_ver` e `admin_password_ver`; `config restore` documenta que não remove a senha atual e avisa quando `has_password` difere. | Senhas de servidor DayZ são curtas; qualquer derivado delas é quebrável por força bruta. |
| Retenção de conteúdo (§13.3, §7.2) | `ORD_CONTENT_HISTORY_MAX` passa a contar **lotes** por instância, removidos sempre inteiros. | Retenção por arquivo deixava `revert --batch` parcial. |
| `rel_path` no Windows (§13.3, §9) | Recusa nomes de dispositivo reservados, segmentos terminados em ponto/espaço, nomes curtos 8.3 e caracteres inválidos; normalização para minúsculas como chave. | Fechar caminhos que escapam da validação ou duplicam o mesmo arquivo no NTFS. |
| Fila do SteamCMD (§3.3, §5.3, §8.1) | Coluna `jobs.priority`; `update_server` do `apply_update` roda como urgente, à frente dos jobs enfileirados. | Evitar instância parada esperando downloads de mods na fila. |
| Testes (§10) | T-32 a T-36. | Cobrir as correções acima. |

### v3.1

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Segredos e Histórico (§3.6, §4.8, §8.1, §9) | Removidos campos `*_enc` de `config_revisions.snapshot_json`; `config restore` preserva senhas atuais e trata mods ausentes/coletados pelo `depot gc`. | `rotate-master-key` invalidava senhas cifradas em snapshots antigos, e reverter config não deve restaurar senhas antigas. |
| Publicação de Conteúdo (§3.3, §8.1, §13.3, §13.7) | `content_publish` adicionado à fila `instance`; `batch_id` + compressão `gzip` em `content_revisions`; pré-checagem de `base_sha256` em `--restart`; conflito em boot automático marca `conflict` e prossegue boot com arquivos do disco; escrita em duas fases com rollback em memória; `enableCfgGameplayFile = 1` aplicado só na publicação. | Serialização contra backups/starts, reversão atômica multi-arquivo, evitar inflar `ord.db`, proteger produção contra boot travado por rascunho e evitar estado parcial em disco. |
| JSON e Catálogo (§2.4, §13.4, §13.6) | Adicionado `internal/content/jsonpatch` na tabela de implementações próprias; escopo da lista fechada de dependências esclarecido (Go vs. `web/`); Catálogo de Itens explicitamente restrito a XML planos (sem desempacotar `.pbo`). | Evitar quebra de preservação de formato JSON e evitar escopo oculto de parser PBO/RAP. |
| Wipe e Memória (§5.5.2, §5.8, §8.1) | Wipe `world` preserva `players.db*` (incluindo `-wal`/`-shm`/`-journal`); tabela `wipes` ganha `storage_rel_path` e `wipe-undo` exige `undone_at IS NULL`; `mem_restart_mb` usa `PrivateUsage` (Windows) / `RssAnon` (Linux). | Evitar corrupção do SQLite de jogadores no wipe `world`, impedir undo duplicado/desalinhado e reduzir falsos positivos de memória. |
| Alinhamento e Testes (§4.1, §8.2, §9, §10, §13.3) | Pasta `wipes/` adicionada na §4.1; campos v2.9 adicionados no JSON da §8.2; validação estrita de `rel_path` no Windows (drive/ADS/`EvalSymlinks`); título da §10 corrigido e testes T-30 e T-31 adicionados. | Coerência interna completa para freeze da F1. |

### v3.0

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Escopo e fases (§2.3) | Editor de Conteúdo entra no escopo como **F3**. Linux passa para **F4** (marcações `[F3]` -> `[F4]`) e multi-host para **F5**. Duas áreas de produto: Infra & Operações e Editor de Conteúdo. | Decisão do produto: incluir os editores. |
| Interface (§12, nova) | Tela inicial em Infra & Operações › Visão geral; identidade no canto superior esquerdo; **menu hambúrguer logo abaixo**, com as telas das duas áreas; rotas, acessibilidade e responsividade. | Conceito de navegação definido pelo produto. |
| Editor de Conteúdo (§13, nova) | Arquivos cobertos, ciclo rascunho -> validação -> publicação com conflito por hash, preservação de formato, validador com correção automática só em rascunho, catálogo de itens, CLI `ord content`. | Editar conteúdo sem arriscar a instância nem perder o arquivo do autor. |
| Stack e layout (§2.4) | `internal/content` e `xmlpatch` como implementação própria. | `encoding/xml` não preserva o arquivo. |
| RBAC (§3.5), dados (§8.1), variáveis (§7.2) | Permissões de conteúdo; tabelas `content_drafts`, `content_draft_files`, `content_revisions`; `ORD_CONTENT_HISTORY_MAX`, `ORD_CONTENT_MAX_FILE_MB`. | Suporte ao §13. |
| Guardrails (§9), testes (§10) | Regras de navegação e de conteúdo; T-25 a T-29. | — |

### v2.9

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Escopo (§2.3) | Edição de conteúdo de jogo declarada fora de escopo (candidata a F5); regra de coexistência com outros gerenciadores. | Separar operação de conteúdo e evitar dois supervisores na mesma instância. |
| Configuração (§4.8) | Mudanças só no banco com a instância rodando (`config_pending_restart`); operações de arquivo recusadas com exit `9`/`409`; histórico `config_revisions` com diff e restauração. | DayZ mantém *locks* nos arquivos; mudanças precisam ser rastreáveis e reversíveis. |
| Mods (§4.3) | Normalização para minúsculas no Linux; coleções da Oficina; alerta de itens obrigatórios ausentes. | Referência externa (Apêndice B). |
| Portas (§4.2) | Porta ocupada nomeia o processo dono. | Diagnóstico mais rápido. |
| Saúde (§5.5.1, §5.5.2) | Diagnóstico classificado de boot falho; restart adiado com jogadores e restart por memória. | Operação mais clara e menos restarts com servidor cheio. |
| Wipe e limpeza (§5.8, §5.9) | Wipe reversível (`full`/`world`) e limpeza de logs, dumps e snapshots. | Evitar perda irreversível e falta de disco. |
| Dados (§8.1) | Colunas `config_pending_restart`, `last_boot_failure_json`, `restart_when_empty`, `restart_max_defer_min`, `mem_restart_mb`; tabelas `wipes` e `config_revisions`; novos tipos de job. | Suporte aos fluxos acima. |
| CLI, variáveis, guardrails, testes | Comandos `config history/diff/restore`, `wipe`, `wipe-undo`, `cleanup`; `ORD_WIPE_RETENTION_DAYS`, `ORD_LOG_RETENTION_DAYS`, `ORD_CONFIG_HISTORY_MAX`; novas regras MUST/MUST NOT; T-19 a T-24; S-3 parcialmente resolvido. | — |
| Referências (Apêndice B) | Novo apêndice com a referência analisada e a restrição de licença. | Registrar a origem das ideias sem copiar código proprietário. |

### v2.8

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Identidade (§1) | Projeto renomeado de **OrdeoZ** para **ToxicLoopZ**, ferramenta da Divisão ADM do DIE (Deer Isle Explorers). Nova seção de identidade (nome, logo ouroboros + biohazard). | Alinhamento com a identidade visual do DIE. |
| Identificadores | `ordeozd` -> `ordd`; `ordeoz` -> `ord`; `ordeoz-web` -> `ord-web`; `ordeoz.db`/`.toml` -> `ord.db`/`ord.toml`; `OrdeoZDaemon` -> `ToxicLoopZDaemon`; `ORDEOZ_*` -> `ORD_*`; `ordeoz_sk_` -> `ord_sk_`; pipe/socket `ordd`; missão `ord.<mapa>`; usuário/grupo `ord`; dados em `C:\ToxicLoopZ` / `/var/lib/toxicloopz`; repositório `toxicloopz`. | Prefixo técnico curto `ORD`. |

### v2.7

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Update do servidor (§5.3) | F1 aplica o delta direto em `server/` com a instância parada; cache compartilhado de binários fica como evolução futura. | O passo 1 exigia um cache de servidor que não existia na §4.1. |
| Versão de mods (§4.3, §5.1) | Versão lida do `appworkshop_221100.acf` após o download; download idempotente. | Corrida entre a consulta à API (`T1`) e o download (`T2`). |
| Timestamps (§8) | `mods.remote_updated_at` em ms; conversão na borda; `version` documentada como string. | Unidades misturadas na mesma tabela. |
| SQLite (§2.4, §8.1) | Pragmas na DSN e `_txlock=immediate` no pool de escrita. | `PRAGMA` via `db.Exec` vale só para uma conexão do pool; `SQLITE_BUSY` imediato. |
| Reconciliação (§3.2.1) | Tabela de reconciliação para todos os estados no boot do daemon. | Estados transitórios ficavam sem tratamento após queda do daemon. |
| `mod reorder` (§4.5) | Atualização em duas fases. | SQLite verifica `UNIQUE` linha a linha, sem constraints adiáveis. |
| `extra_json` (§8.1) | Lista de chaves proibidas completa; bloco `class Missions` proibido; só escalares. | Colunas da própria tabela podiam ser duplicadas; `template` não é chave de topo. |
| Backups (§5.7) | Exclusão de `*.mdmp` e `*.bidmp`. | Minidumps podem passar de 1 GB. |
| `jobs` (§8.1) | `CHECK` composto fila x tipo x `instance_id`, permitindo NULL só em jobs terminais. | Integridade no banco. |
| PRESHUTDOWN (§3.2) | `ChangeServiceConfig2W` no install, `StopPending` com `CheckPoint`; `ORD_SHUTDOWN_TIMEOUT_SEC` limitado a `30–240`. | Sem isso o Windows encerra o serviço antes do fim do gracioso. |
| Firewall (§4.2) | Allow por porta + executável; Block Inbound explícito na `rcon_port`; `doctor` alerta sobre regras genéricas. | Regras genéricas para `DayZServer_x64.exe` exporiam o RCon. |
| RCon (§2.4) | Keep-alive, reconexão, remontagem multi-pacote e ACK de mensagens do servidor. | Detalhes do protocolo BattlEye fáceis de esquecer. |
| BattlEye DLL (§4.6) | Cópia só se ausente ou mais nova (`FileVersion`). Substituída na v3.3 (S-4): o DayZ faz a cópia; o daemon só verifica a origem. | Evitar downgrade da DLL autoatualizada pelo BattlEye. |
| Flags (§8.1, §8.2) | Grafia única `-doLogs`, `-adminLog`, `-netLog`, `-freezeCheck`. | Consistência com a §4.5 e possível case-sensitivity no Linux. |
| Testes (§10) | T-14 a T-18. | Cobrir as correções acima. |

### v2.6

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Stack (§2.4) | Nova seção com dependências aprovadas e proibidas, implementações próprias (RCon, A2S), layout do repositório, ferramentas e mapeamento módulo -> skill de Go. | Sem bibliotecas fixadas, cada agente escolheria as suas. As skills `cc-skills-golang` passam a orientar a implementação. |
| Guardrails (§9) | Regras sobre a lista fechada de dependências e o uso das skills. | — |

### v2.5

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Portas (§4.2) / Spikes | S-2c resolvido: a query usa exatamente `steamQueryPort`. Firewall abre uma única porta de query por slot. | `serverDZ.cfg` do servidor medido tinha `steamQueryPort = 27017`, a mesma porta observada. |

### v2.4

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Portas (§4.2) | Corrigida a leitura da medição: o motor usa `P` e `P+2`; a 2306 era o RCon. Firewall abre só `P` e `P+2` + query. Alerta crítico `rcon_exposed`. | O teste tinha `RConPort 2306`, e o RCon estava em `0.0.0.0`. |
| BattlEye (§4.6, §9) | `RConPort` sempre explícito e diferente da porta do jogo. | O BattlEye do DayZ não tem porta RCon padrão fixa e pode escolher uma aleatória se omitida. |
| Testes / Spikes | T-12 e T-13; S-2d resolvido; S-8 criado (respeito ao `RConIP`). | — |

### v2.3

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Portas (§4.2) | Registradas as portas observadas (`P`, `P+2`, `P+4`, bind `0.0.0.0`). Firewall abre só essas e a query. Removida a restrição sobre `8766`. | Medição real com `Get-NetUDPEndpoint` no processo do servidor: 2302, 2304, 2306 e 27017. |
| Spikes | S-2 e S-2b resolvidos; criados S-2c (query em 27017) e S-2d (RCon não observado). | Pontos da mesma medição que ainda dependem da configuração do teste. |

### v2.2

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Portas (§4.2) | Faixa reservada ampliada de `P...P+3` para `P...P+4`; política sobre `8766/UDP`; registro das portas reais por PID com alerta `unexpected_port`. | Informação de hospedagem (S-2): DayZ usa 2302 e adjacentes até 2305/2306, além de 27016 e, em alguns casos, 8766. |
| Testes / Spikes | T-11 adicionado; S-2 parcialmente resolvido; S-2b criado para a porta 8766. | Fontes de hospedagem não são autoritativas: o próprio daemon confirma em produção. |

### v2.1

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Inicialização (§4.5) | `-par=` deixa de concentrar todos os argumentos. Parâmetros estruturais vão para a linha de comando; o arquivo guarda só flags auxiliares. Validação de `extra_cli_flags_json` e do limite de 32 767 caracteres. | Validação prática (S-1): `-config`, `-port`, `-profiles` e `-mod` falham ou não são reconhecidos quando passados dentro do arquivo `-par=`. |
| Guardrails (§9) | Novas regras MUST/MUST NOT sobre a separação argv x `-par=`. | Impedir que agentes voltem a colocar parâmetros estruturais no arquivo. |

### v2 (revisão sobre a v1)

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Escopo | Fases F1–F4; Linux movido para F3, web/auth para F2. | Escopo da v1 era o produto inteiro, sem ordem de entrega. |
| Stack | Removida a alternativa Node.js; fixados `modernc.org/sqlite`, `x/sys/windows/svc` e SPA embarcado. | Decisões abertas geram implementações divergentes entre agentes; `mattn/go-sqlite3` quebrava a promessa de binário estático. |
| Processos | Flags de `CreateProcessW`, proibição de pipes de `stdout`, unidades systemd por instância, tratamento de `PRESHUTDOWN`. | A v1 prometia sobreviver a reinícios do daemon sem garantir; no Linux o `KillMode` padrão mataria as instâncias. |
| Depósito | Depósito versionado e imutável (`depot/mods/<id>/<versão>/`) + `depot/cache/` + GC. | A v1 promovia mods sobrescrevendo arquivos usados por outras instâncias, contradizendo a própria regra MUST NOT. |
| Rollout | `ORD_CLIENT_UPDATE_MAX_DELAY` e `sync_status = client_mismatch_risk`. | Clientes recebem sempre a versão mais nova da Oficina; atrasos longos bloqueiam jogadores. |
| Missão | Clone para `mpmissions/ord.<mapa>/`; `storage_<instanceId>`. | `app_update validate` sobrescrevia customizações da missão vanilla. |
| BattlEye | Cópia obrigatória de `BEServer_x64.dll` para o `-BEpath`. | Sem a DLL não há BattlEye nem RCon, e todo shutdown viraria kill forçado. |
| Portas | `port_slot` + strides separados + offset de RCon + validação de sobreposição. | A tabela da v1 usava stride 10 na query port, incompatível com `ORD_PORT_STRIDE` único de 100. |
| Mods | `mod_type`: `client`/`both` -> `mod`; `server` -> `servermod`. `load_order` único por tipo. Mods locais importados como versões. | `client` e `both` tinham comportamento idêntico; ordem relativa ambígua. |
| `.bikey` | `keys_extra/` e detecção de colisão. | Higienização apagava chaves manuais; colisões passavam despercebidas. |
| SteamCMD | `+app_info_update 1`, retentativas com backoff, branch experimental (`1042420`). | Sem `app_info_update` a detecção usa cache; timeouts de Workshop são comuns. |
| Saúde | Readiness separada (RPT 60 s / ready 300 s), liveness A2S, estados `frozen` e `crash_loop`. | 60 s era pouco para servidores modados; travamentos sem crash não eram detectados. |
| Shutdown | Sem RCon -> aborta update; `--force-after` com mínimo; `--force` explícito; kick opcional. | Coerência com a regra de nunca matar antes do gracioso. |
| Backups | Missão completa + configs de `profiles/`, tabela `backups`, tipos, consistência, `pre_restore`. | A v1 salvava só `storage_1`, perdendo economia e configs de mods. |
| Segurança | Chave mestra via DPAPI/LoadCredential, rotação, conta de serviço, ACLs, firewall elevado, matriz RBAC, refresh rotativo, MFA no restore. | Lacunas de operação e modelo de ameaça. |
| Dados | Tabelas `instance_server_cfg`, `mod_versions`, `backups`, `users`, `role_bindings`, `api_keys`, `refresh_tokens`; `jobs.seq`; `pid_executable_path`; auditoria com triggers + cadeia de hash; timestamps unificados. | Itens citados na v1 sem schema correspondente. |
| CLI | Novos comandos (`relink`, `config`, `pin`, `import-local`, `depot gc`, `secrets`, `firewall sync`, `queue cancel`); exit code `9`. | Cobrir os novos fluxos. |
| Qualidade | Seções de testes de aceitação (§10) e spikes (§11). | Tornar a spec verificável. |

---

## Apêndice B — Referências Externas

| Projeto | Licença | Uso permitido nesta spec |
| :--- | :--- | :--- |
| [AristarhUcolov/DayZ-Server-Manager](https://github.com/AristarhUcolov/DayZ-Server-Manager) (Go, painel de servidor único com "fleet" de até 16) | **Proprietária, todos os direitos reservados** (uso pessoal e leitura do código) | **Apenas como referência de ideias e de comportamento do DayZ.** Nenhum código, texto, tradução ou asset pode ser copiado. |

Conhecimento confirmado ou ideias inspiradas por essa referência (analisada em 2026-11-25):

* **Confirmações:** argumentos estruturais passados direto na linha de comando (§4.5); `GetPublishedFileDetails` sem API key (§5.1); keep-alive, multi-pacote e ACK do RCon (§2.4); nomes em minúsculas no servidor Linux (§4.3, S-3).
* **Ideias incorporadas na v2.9:** diagnóstico classificado de falha de boot (§5.5.1), restart inteligente (§5.5.2), bloqueio de escrita com a instância rodando e histórico de configuração (§4.8), wipe reversível (§5.8), limpeza de disco (§5.9), coleções e itens obrigatórios da Oficina (§4.3), dono da porta ocupada (§4.2).
* **Ideias incorporadas na v3.0:** o conjunto de editores de conteúdo (§13), incluindo a exibição da chance real de spawn em anexos e o validador com correção automática. No ToxicLoopZ eles passam obrigatoriamente pelo ciclo rascunho -> validação -> publicação, que a referência não tem.
* **Diferenças deliberadas:** o ToxicLoopZ roda como serviço separado das instâncias (a referência vive na pasta do servidor e usa NSSM), revalida o processo por PID + hora de início + executável (a referência usa só o executável), nunca mata uma instância saudável por falta de RCon (a referência força o encerramento), usa depósito de mods deduplicado (a referência copia por servidor) e mantém auditoria/RBAC (a referência tem um único login).