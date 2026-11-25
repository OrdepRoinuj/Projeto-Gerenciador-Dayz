# OrdeoZ — Especificação Arquitetural (SPEC.md) · v2.7

> **Propósito deste documento:** Fonte de verdade técnica (*Source of Truth*) para planejamento, implementação e auditoria assistida por agentes de IA do **OrdeoZ**, um gerenciador local e remoto de múltiplas instâncias de servidores dedicados DayZ (SteamCMD).
>
> **Convenção normativa:** As palavras **MUST**, **MUST NOT**, **SHOULD** e **MAY** seguem a RFC 2119. Itens marcados com **⚠ Spike S-n** dependem de validação empírica listada na §11 antes de serem implementados como definitivos.
>
> O histórico de mudanças está no Apêndice A.

---

## 1. Identidade do Projeto e Convenções de Nomenclatura

O nome **OrdeoZ** (fusão da assinatura autoral **Ordeo** com a raiz latina *ordo* — ordem, arranjo, disciplina — e o sufixo **Z** do ecossistema DayZ) define a identidade técnica da plataforma: orquestrar múltiplas instâncias isoladas, manter a ordem determinística de portas e mods e proteger a integridade da persistência com desligamentos graciosos.

| Componente | Identificador Oficial | Função |
| :--- | :--- | :--- |
| **Agente Local (Daemon)** | `ordeozd` (`ordeozd.exe` no Windows) | Serviço residente que gerencia processos DayZ, SteamCMD, RCon, backups e expõe a API local. |
| **CLI Administrativa** | `ordeoz` (`ordeoz.exe` no Windows) | Interface de linha de comando para automação, diagnóstico e controle local/remoto do `ordeozd`. |
| **Interface Web** | `ordeoz-web` | SPA (React + TypeScript) **embarcada no binário do `ordeozd`** e servida na mesma origem da API. |
| **Banco de Dados** | `ordeoz.db` | SQLite local em modo WAL embarcado no `ordeozd`. |
| **Arquivo de Configuração** | `ordeoz.toml` | Configuração declarativa opcional do daemon. |
| **Serviço do SO (daemon)** | `OrdeoZDaemon` (Windows) / `ordeozd.service` (Linux) | Unidade de serviço do daemon. |
| **Unidade por instância (Linux)** | `ordeoz-instance@<slug>.service` | Unidade systemd gerada que hospeda cada processo DayZ no Linux. |
| **Prefixo de Ambiente** | `ORDEOZ_` | Prefixo exclusivo para todas as variáveis de ambiente do ecossistema. |

---

## 2. Visão Geral, Princípios e Escopo

O **OrdeoZ** separa estritamente o **Plano de Controle** (`ordeoz-web` / `ordeoz`) do **Plano de Execução Local** (`ordeozd` na máquina Bare Metal ou VPS dedicada).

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

1. **Sobrevivência a reinícios do daemon:** reiniciar, parar ou atualizar o `ordeozd` MUST NOT encerrar instâncias DayZ em execução (ver §3.1).
2. **Desligamento do host é gracioso:** reboot/desligamento do SO MUST disparar o encerramento gracioso de todas as instâncias (ver §3.2).
3. **Isolamento por instância:** binários, portas, `.cfg`, BattlEye, perfis, missão e persistência ficam isolados por instância.
4. **Integridade de persistência:** nenhuma instância saudável recebe encerramento forçado antes de esgotar o desligamento gracioso via BattlEye RCon (`#lock` e `#shutdown`).
5. **Imutabilidade de mods em uso:** arquivos de um mod referenciados por qualquer instância MUST NOT ser alterados. Atualizações criam **novas versões** no depósito (ver §4.3).
6. **Customizações sobrevivem a updates:** `app_update ... validate` MUST NOT conseguir sobrescrever a missão customizada de uma instância (ver §4.4).

### 2.3 Fases de Entrega

| Fase | Escopo | Fora de escopo |
| :--- | :--- | :--- |
| **F1 — MVP Windows** | `ordeozd` + `ordeoz` em Windows; acesso local via Named Pipe; ciclo de vida, mods, depósito versionado, backups, SteamCMD, RCon, health/liveness, auditoria. | Web, acesso remoto, Linux. |
| **F2 — Controle Remoto** | `ordeoz-web` embarcado, API HTTP, JWT/refresh, API keys, MFA, RBAC, túnel/proxy, alertas Discord. | Linux. |
| **F3 — Linux** | Suporte a `DayZServer` Linux com unidades `ordeoz-instance@.service`, symlinks e normalização de *case* (⚠ Spike S-3). | Multi-host. |
| **F4 — Multi-host** *(futuro)* | Um plano de controle gerenciando vários `ordeozd`. | — |

Cada seção desta spec marca, quando relevante, a fase em que o item entra (ex.: **[F2]**). Itens sem marcação pertencem à F1.

### 2.4 Bibliotecas, Layout e Skills de Desenvolvimento

**Princípio:** preferir a biblioteca padrão do Go. Dependências externas só entram quando resolvem um problema que a stdlib não cobre bem. A lista abaixo é **fechada**: adicionar uma dependência fora dela exige atualizar esta seção primeiro.

#### Dependências aprovadas

| Finalidade | Biblioteca | Fase | Observações |
| :--- | :--- | :--- | :--- |
| Árvore de comandos da CLI | `github.com/spf13/cobra` | F1 | Usada no `ordeozd` e no `ordeoz`. Sempre `RunE` (nunca `Run`), para propagar erros aos exit codes. |
| Configuração em camadas | `github.com/spf13/viper` | F1 | `SetEnvPrefix("ORDEOZ")`, `BindPFlags`, TOML. Implementa a precedência da §7.1. O resultado é desserializado em uma struct tipada e validado uma única vez no boot. O resto do código nunca chama `viper.Get*`. |
| Logs estruturados | `log/slog` (stdlib) | F1 | `JSONHandler` ou `TextHandler` conforme `ORDEOZ_LOG_FORMAT`. O mascaramento de valores sensíveis é feito em `ReplaceAttr`. |
| Rotação de logs | `gopkg.in/natefinch/lumberjack.v2` | F1 | Para `logs/ordeozd.log`. |
| SQLite | `modernc.org/sqlite` via `database/sql` | F1 | Sem cgo (§2.1). Pool de escrita dedicado (`SetMaxOpenConns(1)`) com `_txlock=immediate` e pool separado de leitura. Pragmas MUST ser aplicados via DSN (`_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)`), nunca via `db.Exec` único. |
| Migrações | `github.com/pressly/goose/v3` | F1 | Migrações SQL embarcadas com `embed.FS` e aplicadas por `ordeozd migrate up`. |
| Queries tipadas | `sqlc` (gerador, não é dependência de runtime) | F1 | SQL escrito à mão em `internal/store/queries/*.sql`; o código Go é gerado. Proibido ORM. |
| File watching | `github.com/fsnotify/fsnotify` | F1 | Com *polling* de fallback (§3.1). |
| Agendamento | `github.com/robfig/cron/v3` | F1 | `restart_cron`, `backup_cron`, checagens periódicas. |
| IDs | `github.com/oklog/ulid/v2` | F1 | `jobs.id`, `backups.id`. |
| APIs do Windows | `golang.org/x/sys/windows`, `.../windows/svc`, `.../windows/svc/mgr` | F1 | `CreateProcessW`, `GetProcessTimes`, DPAPI (`CryptProtectData`), junctions, Named Pipe, serviço, PE `FileVersion`. |
| Named Pipe | `github.com/Microsoft/go-winio` | F1 | Listener do pipe `\\.\pipe\ordeozd` com ACL (security descriptor). |
| Criptografia | `crypto/aes`, `crypto/cipher` (stdlib) e `golang.org/x/crypto/argon2` | F1 / F2 | AES-256-GCM e Argon2id. |
| WebSocket | `github.com/coder/websocket` | F2 | Console, progresso e telemetria. |
| Roteamento HTTP | `net/http` (`ServeMux` com padrões do Go 1.22+) | F2 | Sem framework web. |
| JWT | `github.com/golang-jwt/jwt/v5` | F2 | Só HMAC-SHA256; algoritmo fixado na validação. |
| TOTP | `github.com/pquerna/otp` | F2 | MFA. |
| Testes | `github.com/stretchr/testify`, `go.uber.org/goleak` | F1 | `goleak` é obrigatório nos pacotes com goroutines (fila, supervisor, tail). |

#### Implementações próprias (sem biblioteca)

| Componente | Pacote | Motivo e requisitos obrigatórios |
| :--- | :--- | :--- |
| BattlEye RCon (UDP, CRC32, sequência) | `internal/rcon` | Protocolo pequeno e sem biblioteca Go madura. MUST implementar *keep-alive* periódico (~30 s) com reconexão transparente e remontagem de respostas multi-pacote (`0x00 <total> <index>`). Testado contra servidor fake em UDP. |
| Steam A2S (`A2S_INFO`, `A2S_PLAYER`, `A2S_RULES`, challenge) | `internal/a2s` | Protocolo pequeno; evita dependência pouco mantida. |
| Parser da saída do SteamCMD e manifestos ACF | `internal/steamcmd` | Específico do domínio (progresso, erros, Steam Guard e leitura de `appworkshop_221100.acf` / `appmanifest_*.acf`). |
| Gerador de `serverDZ.cfg` e `BEServer_x64.cfg` | `internal/gamecfg` | Formato próprio do DayZ/BattlEye. |

#### Dependências proibidas

`mattn/go-sqlite3` (cgo) · qualquer ORM (`gorm`, `ent`, `bun`) · frameworks web (`gin`, `echo`, `fiber`) · frameworks de DI (`wire`, `dig`, `fx`, `samber/do`) · `logrus`/`zap` (usar `slog`) · wrappers de serviço (NSSM, WinSW, `kardianos/service`). A injeção de dependência é **manual, por construtores**, montada em `cmd/*/main.go`.

#### Layout do repositório

```text
ordeoz/
├── cmd/
│   ├── ordeozd/main.go          # Monta dependências e entrega ao cobra
│   └── ordeoz/main.go
├── internal/
│   ├── config/                  # viper -> struct tipada + validação (portas, chave mestra)
│   ├── store/                   # SQLite (DSN pragmas), migrações (goose), queries (sqlc)
│   │   ├── migrations/*.sql
│   │   └── queries/*.sql
│   ├── supervisor/              # Ciclo de vida, reconciliação, readiness, liveness, crash loop
│   ├── proc/                    # proc_windows.go / proc_linux.go (spawn destacado, tupla do PID)
│   ├── jobs/                    # Fila do SteamCMD + travas por instância
│   ├── steamcmd/                # Execução, parser do SteamCMD e parser ACF
│   ├── depot/                   # Versões imutáveis, junctions, GC
│   ├── gamecfg/                 # serverDZ.cfg, BEServer_x64.cfg, linha de comando e -par=
│   ├── keys/                    # Sincronização de .bikey
│   ├── rcon/                    # BattlEye RCon (keep-alive + multi-pacote)
│   ├── a2s/                     # Steam Query
│   ├── logtail/                 # fsnotify + polling
│   ├── backup/
│   ├── secrets/                 # AES-GCM, dpapi_windows.go
│   ├── audit/                   # Append-only + cadeia de hash
│   ├── netcheck/                # Bind de portas e portas reais por PID
│   ├── api/                     # Named Pipe (F1), HTTP/WS (F2)
│   └── cli/                     # Comandos cobra do ordeoz
├── web/                         # [F2] React + TypeScript, build embarcado
├── .claude/skills/              # Skills de Go versionadas com o projeto
├── .golangci.yml
├── .goreleaser.yaml
├── sqlc.yaml
└── go.mod
```

Regras: nada em `pkg/` (o OrdeoZ não é biblioteca). Código específico de SO fica em arquivos com sufixo `_windows.go` / `_linux.go`, atrás de uma interface comum. `internal/supervisor` e `internal/jobs` não importam `internal/api`.

#### Ferramentas

* **Go >= 1.23**, `go vet`, `golangci-lint` (config em `.golangci.yml`, executado no CI).
* **GoReleaser** para gerar `ordeozd`/`ordeoz` de Windows e Linux com versão e commit embutidos via `-ldflags`.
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

Skills **não aplicáveis** ao OrdeoZ (não carregar): `golang-grpc`, `golang-graphql`, `golang-google-wire`, `golang-uber-dig`, `golang-uber-fx`, `golang-samber-do`, `golang-samber-hot`, `golang-samber-ro`, `golang-samber-mo`, `golang-samber-oops`.

Quando uma skill recomendar algo que contradiz esta spec (ex.: um framework de DI ou outro driver SQLite), **a spec prevalece**.

---

## 3. Arquitetura do Agente Local

### 3.1 Supervisão Desacoplada de Processos

O `ordeozd` nunca é pai "vinculado" de um processo DayZ. Cada instância é lançada de forma destacada e reidentificada após reinícios do daemon.

**Windows (F1):**

* Lançar via `CreateProcessW` com `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP | CREATE_BREAKAWAY_FROM_JOB | CREATE_NO_WINDOW`.
* `stdin`, `stdout` e `stderr` do filho MUST ser redirecionados para `NUL` (ou para arquivo em `profiles/`). MUST NOT ligar pipes do daemon ao filho: se o daemon morrer, o filho pode travar ou receber *broken pipe*.
* Após o *spawn*, persistir no `ordeoz.db` a tupla `(pid, pid_started_at, pid_executable_path)`, obtida via `GetProcessTimes` e `QueryFullProcessImageNameW`.
* Ao reiniciar, o daemon reabre cada PID e só retoma o monitoramento se **os três campos** coincidirem. Divergência = PID reciclado -> instância tratada conforme a tabela de reconciliação (§3.2).
* Aplicar `SetProcessAffinityMask` com `cpu_affinity_mask` logo após o *spawn*.

**Linux [F3]:**

* Cada instância roda em uma unidade gerada `ordeoz-instance@<slug>.service` (`Type=simple`, `Restart=no`). O daemon a inicia via D-Bus/`systemctl start`, e o PID vem de `MainPID`.
* Como o processo pertence à própria unidade, parar `ordeozd.service` não afeta as instâncias, qualquer que seja o `KillMode` do daemon.
* A unidade de instância declara `ExecStop=/usr/local/bin/ordeoz instance stop %i --system-shutdown` e `TimeoutStopSec = ORDEOZ_SHUTDOWN_TIMEOUT_SEC + 30`, de modo que o próprio systemd execute o desligamento gracioso.
* A afinidade de CPU é aplicada via `CPUAffinity=` na unidade.

**Canais de observabilidade (todas as plataformas):**

1. **BattlEye RCon (UDP, `127.0.0.1`):** comandos (`say -1`, `#lock`, `#shutdown`, `players`, `#kick`) e eventos/chat, mantendo sessão com *keep-alive* e remontagem de respostas fragmentadas.
2. **Steam Query Protocol (A2S, UDP):** status, jogadores, mapa e fila. É a base da *liveness probe* (§5.5).
3. **Tail de arquivos (`fsnotify` + *polling* de fallback):** `*.RPT`, `script_*.log`, `crash_*.log` e `*.ADM` em `profiles/`, transmitidos via WebSocket. É a **única** fonte de console, já que o `stdout` do processo não é capturado.

### 3.2 Ciclo de Vida do Daemon, Reconciliação e Desligamento do Host

| Evento | Comportamento obrigatório |
| :--- | :--- |
| `ordeozd` parado/reiniciado/atualizado | Instâncias **continuam rodando**. Jobs `running` na fila são marcados `failed` (`error_message = 'daemon_restart'`) e podem ser reenfileirados. |
| SteamCMD em execução durante a parada do daemon | O processo do SteamCMD é encerrado. O depósito não é afetado, porque downloads acontecem só no cache (§4.3). |
| Desligamento/reboot do host — Windows | `ordeozd service install` MUST configurar `SERVICE_CONFIG_PRESHUTDOWN_INFO` via `ChangeServiceConfig2W` com timeout de `ORDEOZ_SHUTDOWN_TIMEOUT_SEC + 30 s`. O serviço aceita `SERVICE_ACCEPT_PRESHUTDOWN`, executa o desligamento gracioso **em paralelo** de todas as instâncias `running` sem avisos progressivos (`say -1`, `#lock`, `#shutdown` direto) e reporta periodicamente `svc.StopPending` incrementando `CheckPoint` e atualizando `WaitHint` para evitar término prematuro pelo SCM. |
| Desligamento/reboot do host — Linux [F3] | Tratado pelo `ExecStop` de cada `ordeoz-instance@.service`. |

**Reconciliação de estados no boot do daemon (`ordeozd run`):**

Ao iniciar, antes de aceitar novos jobs, o supervisor revalida a tupla `(pid, pid_started_at, pid_executable_path)` de toda instância cujo status não seja `stopped`, `crashed` ou `crash_loop`:

| Status gravado no banco | Processo vivo (tupla válida) | Processo morto ou PID reciclado |
| :--- | :--- | :--- |
| `running` | Retoma monitoramento (liveness + logtail + RCon). | Marca `crashed`, limpa PID, incrementa `crash_count` e aplica política de auto-recovery se `desired_state = 'running'`. |
| `starting` | Retoma rotina de *readiness* (§5.5) usando o tempo restante ou uma nova janela curta. | Marca `crashed`, limpa PID e incrementa `crash_count`. |
| `stopping` | Retoma espera pelo término do PID (respeitando `ORDEOZ_SHUTDOWN_TIMEOUT_SEC`). | Marca `stopped` e limpa PID. |
| `updating` | Mantém `running` se A2S/RCon responderem e emite alerta `interrupted_update` (job já marcado `failed`). | Marca `stopped`, limpa PID, emite alerta `interrupted_update` (operador ou scheduler pode reenfileirar). |
| `frozen` | Mantém `frozen` e segue política de recuperação (§5.5). | Marca `crashed` e limpa PID. |

### 3.3 Filas, Travas e Concorrência

Existem **dois tipos de serialização**, que não devem ser confundidos:

1. **Fila global do SteamCMD (`queue = 'steamcmd'`):** FIFO estrita por `jobs.seq`, com **uma única execução por vez** (mutex). Cobre `deploy`, `update_server` e `download_mod`. Impede a corrupção concorrente de `appworkshop_221100.acf` e `appmanifest_*.acf`. A saída (`stdout`/`stderr`) é transmitida em tempo real.
2. **Trava por instância (`queue = 'instance'`):** no máximo **uma operação de ciclo de vida por instância** ao mesmo tempo (`start`, `stop`, `restart`, `backup`, `restore`, `apply_update`). Operações em instâncias diferentes rodam em paralelo e **não** aguardam a fila do SteamCMD.

Um job `apply_update` de instância MAY aguardar a conclusão de jobs `download_mod` dos quais dependa (`payload_json.depends_on`).

### 3.4 Comunicação Segura

**Acesso local (F1):**

* A CLI fala com o daemon por **Named Pipe** `\\.\pipe\ordeozd` (Windows) ou **Unix Socket** `/run/ordeoz/ordeozd.sock` (Linux).
* A ACL do pipe/socket restringe o acesso ao grupo `Administrators` (Windows) / grupo `ordeoz` (Linux) e à conta de serviço.
* Chamadas locais são tratadas com papel `Owner` e auditadas com `actor_type = 'local_cli'` e o usuário do SO como `actor_id`.

**Acesso remoto [F2]:**

* A API HTTP/WS escuta **exclusivamente** em `127.0.0.1:8740` por padrão.
* **Modelo padrão (Bare Metal / NAT / CGNAT):** túnel de saída via **Cloudflare Tunnel**, **Tailscale** ou *relay* próprio com WebSocket sobre mTLS. Nenhuma porta administrativa é exposta no firewall.
* **Modelo alternativo (VPS):** **Caddy** ou **Nginx** com TLS 1.3 na porta `443`, proxy reverso para o `ordeozd`, *rate limiting* e proteção contra força bruta.
* O `ordeoz-web` é servido pelo próprio `ordeozd` na mesma origem da API. `ORDEOZ_CORS_ORIGINS` só é necessário em desenvolvimento (Vite em `localhost:5173`).

**Autenticação, autorização e auditoria [F2]:**

* **JWT** de acesso curto (`15m`, HMAC-SHA256) + **Refresh Token rotativo** (armazenado só como hash no banco) em cookie `HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/api/auth`. Reutilizar um refresh token já rotacionado revoga toda a família de tokens.
* Senhas de usuário com **Argon2id**.
* **API Keys com escopo** (`ordeoz_sk_<prefixo>_<segredo>`): só o hash SHA-256 é armazenado. Podem ter escopo global ou por instância e expiração.
* **MFA (TOTP)** obrigatório para: `instance delete`, `backup restore`, *wipe* de persistência, `auth create-key` e rotação de segredos.
* **RBAC por instância:** papéis `Owner`, `Admin`, `Moderator` e `Viewer` (matriz na §3.5).
* **Audit Log append-only** com cadeia de hash (§8.1).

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

### 3.6 Segredos e Modelo de Ameaça

* **Chave mestra (`AES-256-GCM`, 32 bytes)** protege senhas RCon, senhas do `serverDZ.cfg` e segredos TOTP em repouso. Fontes aceitas, em ordem:
  1. **Windows:** arquivo `config/master.key.dpapi`, protegido via DPAPI no escopo da conta de serviço (padrão, criado por `ordeozd secrets init`).
  2. **Linux [F3]:** `LoadCredential=` do systemd (`$CREDENTIALS_DIRECTORY/master.key`).
  3. `ORDEOZ_MASTER_KEY_FILE` (arquivo com ACL restrita a `0600` ou equivalente).
  4. `ORDEOZ_MASTER_KEY` (hex). **Permitido apenas com `ORDEOZ_ENV=development`.** Em produção o daemon recusa a inicialização (exit `3`).
* **Rotação:** `ordeozd secrets rotate-master-key` recifra todos os campos `*_enc` em uma única transação.
* **Limite honesto do modelo:** a senha RCon e as senhas do `serverDZ.cfg` precisam existir em **texto puro** nos arquivos lidos pelo DayZ/BattlEye. A cifra no banco protege backups e exportações do `ordeoz.db`, não o host. Por isso o daemon MUST aplicar ACL restrita (conta de serviço + Administrators) nas pastas `battleye/` e `configs/` de cada instância.
* **Conta de serviço:** o daemon roda como conta virtual `NT SERVICE\OrdeoZDaemon` (Windows) ou usuário `ordeoz` sem shell (Linux). MUST NOT rodar como `LocalSystem`/`root`.
* **Firewall:** regras do Windows Firewall / `nftables` exigem privilégio elevado. São criadas por `ordeozd firewall sync`, executado de forma elevada pelo operador (ou durante `service install`). Além de liberar `P`, `P+2` e `query_port` vinculadas ao executável da instância, `firewall sync` MUST criar regra explícita de **Block Inbound** em `rcon_port` para tráfego não-loopback (defesa em profundidade caso exista regra genérica permitindo `DayZServer_x64.exe` ou caso S-8 confirme bind em `0.0.0.0`). O daemon em execução só **verifica** e alerta sobre divergências.
* **Conta Steam:** SHOULD ser uma conta dedicada que possua o DayZ. A senha e o código Steam Guard transitam apenas em memória durante `ordeoz steam auth` e MUST NOT aparecer em logs, auditoria (`metadata_json` registra só `{"user": "<steam_user>"}`) ou payloads de jobs.

---

## 4. Orquestração de Multi-Instâncias

### 4.1 Estrutura de Diretórios

```text
${ORDEOZ_DATA_DIR}/                          # Ex: C:\OrdeoZ ou /var/lib/ordeoz
├── bin/
│   ├── ordeozd.exe
│   └── ordeoz.exe
├── config/
│   ├── ordeoz.toml
│   ├── master.key.dpapi                     # Chave mestra protegida por DPAPI (Windows)
│   └── certs/                               # Certificados TLS / mTLS [F2]
├── data/
│   └── ordeoz.db                            # SQLite WAL
├── logs/
│   └── ordeozd.log                          # Logs estruturados JSON
├── steamcmd/
│   └── steamcmd.exe
├── depot/
│   ├── cache/                               # force_install_dir do SteamCMD para Workshop (descartável)
│   │   └── steamapps/workshop/
│   │       ├── appworkshop_221100.acf       # Fonte autoritativa do timeupdated efetivamente baixado
│   │       └── content/221100/<id>/
│   └── mods/                                # Depósito versionado e IMUTÁVEL (gerenciado só pelo ordeozd)
│       ├── 1559212036/
│       │   ├── 1731004800/                  # versão = timeupdated lido do ACF após download
│       │   └── 1732400000/
│       └── local_server_tweaks/
│           └── sha256-3f9a.../              # versão = hash de conteúdo (mods locais)
└── instances/
    └── inst_chernarus_prod/
        ├── server/                          # Binários dedicados (AppID 223350 ou 1042420)
        │   ├── DayZServer_x64.exe
        │   ├── battleye/                    # Origem oficial do BEServer_x64.dll (atualizada pelo app_update)
        │   ├── keys/                        # Gerenciada 100% pelo ordeozd
        │   ├── mpmissions/
        │   │   ├── dayzOffline.chernarusplus/   # Template vanilla: o validate pode sobrescrever
        │   │   └── ordeoz.chernarusplus/        # Missão da instância (clonada do template)
        │   │       └── storage_1/               # Persistência (storage_<instanceId>)
        │   ├── @1559212036 -> <DATA_DIR>\depot\mods\1559212036\1732400000   (Junction, caminho ABSOLUTO)
        │   └── @local_server_tweaks -> <DATA_DIR>\depot\mods\local_server_tweaks\sha256-3f9a...
        ├── profiles/                        # .RPT, .ADM, script_*.log e configs JSON de mods
        ├── battleye/                        # -BEpath: BEServer_x64.dll (sincronizado) + BEServer_x64.cfg (gerado)
        ├── configs/
        │   ├── serverDZ.cfg                 # Gerado a partir do banco
        │   └── launch_params.txt            # Só flags auxiliares, via -par= (ver §4.5)
        ├── keys_extra/                      # .bikey adicionais mantidos manualmente pelo admin
        └── backups/
```

**Regras de links:**

* **Windows:** NTFS Junctions (`CreateSymbolicLink` não é usado). Junctions **só aceitam alvo absoluto**, então mover `ORDEOZ_DATA_DIR` invalida todos os links. `ordeozd doctor` MUST detectar links quebrados e `ordeoz instance relink <slug>` (ou `doctor --fix`) os recria a partir do banco.
* **Linux [F3]:** symlinks absolutos.
* O nome do link é sempre `@<workshop_id>`.

### 4.2 Alocação Determinística de Portas

Cada instância recebe um `port_slot` inteiro (0, 1, 2, ...), único e atômico no banco. As portas são **derivadas** do slot:

```text
game_port  = ORDEOZ_PORT_BASE_GAME  + slot * ORDEOZ_PORT_STRIDE_GAME     (padrão 2302 + slot*100)
query_port = ORDEOZ_PORT_BASE_QUERY + slot * ORDEOZ_PORT_STRIDE_QUERY    (padrão 27016 + slot*10)
rcon_port  = game_port + ORDEOZ_PORT_RCON_OFFSET                         (padrão +8)
```

| Slot | Game Port (`-port`) | Faixa reservada do motor | Steam Query (`steamQueryPort`) | BattlEye RCon (`RConPort`) |
| :--- | :--- | :--- | :--- | :--- |
| **0** | `2302` | `2302-2306` | `27016` | `2310` |
| **1** | `2402` | `2402-2406` | `27026` | `2410` |
| **2** | `2502` | `2502-2506` | `27036` | `2510` |

* **Faixa reservada do motor:** `game_port ... game_port + 4`. **Observado empiricamente** (v2.4, `Get-NetUDPEndpoint` em servidor real): o motor abre `P` e `P+2` (2302, 2304). A porta 2306 vista na medição era o RCon do teste (`RConPort 2306`), e não uma porta do motor. `P+1`, `P+3` e `P+4` continuam reservadas como margem, para que nenhuma outra porta do OrdeoZ caia entre elas. O RCon (`+8`) fica fora da faixa.
* **Porta `8766/UDP`:** citada por fontes de hospedagem, mas **não foi aberta** pelo DayZ atual. O OrdeoZ não a aloca nem cria regra de firewall para ela.
* **Bind:** o servidor escuta em `0.0.0.0` (todas as interfaces).
* **Verificação empírica contínua:** após cada boot bem-sucedido, o daemon lista as portas UDP abertas pelo PID da instância (`GetExtendedUdpTable` no Windows, `/proc/net/udp` + inode do processo no Linux) e registra em log. Qualquer porta fora de `{faixa reservada, query_port, rcon_port}` gera o alerta `unexpected_port`. O socket do RCon pertence ao próprio processo do DayZ (o BattlEye roda dentro dele). Se `rcon_port` aparecer em qualquer endereço diferente de `127.0.0.1` (ex.: `0.0.0.0`), o daemon emite o alerta **crítico** `rcon_exposed`. Isso confirma ou corrige a faixa reservada em produção, sem depender de documentação de terceiros.
* **Validação na configuração:** o daemon MUST recusar a inicialização (exit `3`) se as fórmulas produzirem sobreposição entre quaisquer portas de quaisquer slots até `ORDEOZ_PORT_MAX_SLOTS` (game reservada, query e RCon de todos os slots, entre si).
* **Validação no boot:** antes de iniciar, testar *bind* UDP em todas as portas do slot. Porta ocupada -> exit `6` / status `stopped` com erro.
* **Onde cada porta é configurada:** `game_port` via `-port=`; `query_port` via `steamQueryPort` no `serverDZ.cfg`; `rcon_port` via `RConPort` no `BEServer_x64.cfg`.
* **Política de rede:** só as portas efetivamente usadas ficam públicas: `P`, `P+2` e `query_port` (`steamQueryPort`, sem deslocamento), liberadas em regras de **Allow** vinculadas ao executável da instância via `ordeozd firewall sync`. `P+1`, `P+3` e `P+4` ficam reservadas, mas fechadas. RCon MUST ficar em `127.0.0.1` (`RConIP 127.0.0.1`) e recebe regra explícita de **Block Inbound** em tráfego não-loopback no firewall (§3.6).

### 4.3 Depósito Versionado de Mods

O depósito resolve dois problemas: mods compartilhados entre instâncias rodando em momentos diferentes e a proibição de alterar `.pbo` em uso.

**Fluxo de download (Steam):**

1. O SteamCMD baixa para `depot/cache/` (`force_install_dir depot/cache`, `workshop_download_item 221100 <id> validate`). O cache é descartável e pertence ao SteamCMD.
2. Concluído o download, o daemon MUST ler o campo `timeupdated` efetivamente gravado para o item em `depot/cache/steamapps/workshop/appworkshop_221100.acf` para definir `<versão>`. Isso elimina a *race condition* caso o autor publique uma nova atualização entre a checagem da Steam Web API e a conclusão do download.
3. Se `<versão>` já existir em `mod_versions` com `status = 'ready'` e mesmo `content_hash`, o job conclui como idempotente. Caso contrário, o daemon **copia** o conteúdo para `depot/mods/<id>/<versão>.tmp/`, calcula `content_hash` e o tamanho, indexa os `.bikey` e faz `rename` atômico para `depot/mods/<id>/<versão>/`.
   * Hardlinks a partir do cache são **proibidos**: o SteamCMD pode reescrever arquivos no lugar em downloads futuros (⚠ Spike S-5).
4. Registra a linha em `mod_versions` com `status = 'ready'` e atualiza `mods.remote_updated_at = max(remote_updated_at, timeupdated * 1000)`.

**Mods locais:**

* `ordeoz mod import-local <local_slug> --path <dir>` copia o diretório para `depot/mods/local_<slug>/sha256-<hash>/`. Reimportar com conteúdo novo cria nova versão. O diretório de origem nunca é vinculado diretamente a uma instância.

**Troca de versão:**

* Uma instância só troca o alvo da junction `@<id>` **com o processo parado**, durante `apply_update`/`start`.
* `instance_mods.active_version` registra a versão vinculada. `pinned_version`, se definido, impede atualização automática daquele mod naquela instância.

**Coleta de lixo:**

* Uma versão vira `gc_pending` quando nenhuma linha de `instance_mods.active_version` a referencia e ela não está entre as `ORDEOZ_DEPOT_KEEP_VERSIONS` mais recentes do mod.
* `ordeoz depot gc` (e o *scheduler* diário) remove versões `gc_pending`.

**Restrição de compatibilidade com o cliente:** a Oficina entrega aos jogadores **sempre a versão mais recente**. Uma instância com versão antiga de um mod `mod_type = 'mod'` passa a recusar jogadores atualizados por divergência de assinatura. Por isso a política de rollout (§5.2) limita o atraso de atualizações de mods de cliente.

### 4.4 Missão da Instância

* Na criação, o daemon clona `server/mpmissions/<mission_template>/` (ex.: `dayzOffline.chernarusplus`) para `server/mpmissions/ordeoz.<mapa>/` e grava esse nome em `instances.mission_folder`.
* O `serverDZ.cfg` aponta `template = "ordeoz.<mapa>";` dentro do bloco `class Missions`. O `app_update ... validate` só restaura arquivos de pastas vanilla, e a missão da instância fica intocada.
* O daemon grava o hash dos arquivos do template no momento do clone. Após `app_update`, se o template vanilla mudou, emite o alerta `mission_template_changed` com a lista de arquivos alterados (ex.: `types.xml`). **Não há merge automático.**
* Persistência: `server/mpmissions/<mission_folder>/storage_<instanceId>/`, com `instanceId` vindo de `instance_server_cfg.instance_id_cfg` (padrão `1`).
* `ordeozd doctor` SHOULD alertar quando `db/messages.xml` da missão contém entradas de shutdown/restart que concorrem com o agendamento do OrdeoZ.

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
* **Validação de `extra_cli_flags_json`:** o daemon MUST rejeitar (exit `2`) qualquer flag cujo nome pertença à classe estrutural (comparação *case-insensitive*) ou que contenha `=` com caminho ou porta. Parâmetros estruturais só podem ser definidos pelos campos próprios da instância.
* **Limite de linha de comando:** como `-mod=` volta para a argv, o daemon MUST validar o tamanho total contra o limite de 32 767 caracteres do `CreateProcessW` (exit `6` com erro explícito se excedido). Com nomes curtos `@<workshop_id>` (~12 caracteres por mod), o limite só é atingido com milhares de mods.
* O working directory do processo é `<root>\server`.

**Classificação de mods:**

| `mod_type` | Destino | Ordem | `.bikey` copiadas por padrão |
| :--- | :--- | :--- | :--- |
| `mod` | `-mod=` (exigido do cliente) | `load_order ASC` | Sim (`copy_keys = 1`) |
| `servermod` | `-serverMod=` (só servidor) | `load_order ASC` | Não (`copy_keys = 0`); só com opt-in explícito |

`load_order` é único por `(instance_id, mod_type)`. Reordenações (`mod reorder`) MUST ser executadas em duas fases na mesma transação SQLite (mover para valores negativos temporários e então atribuir `1..N`), pois o SQLite verifica constraints `UNIQUE` linha a linha.

### 4.6 BattlEye

Antes de cada boot (e após todo `app_update`):

1. Sincronizar `server/battleye/BEServer_x64.dll` para `<root>/battleye/BEServer_x64.dll` **somente se** o destino estiver ausente **ou** se a origem tiver PE `FileVersion` estritamente mais nova (ou `mtime` mais novo caso não haja `FileVersion` comparável). Isso evita fazer *downgrade* de uma DLL que o próprio BattlEye tenha autoatualizado em tempo de execução (⚠ Spike S-4).
2. Remover arquivos órfãos `BEServer_x64_active_*.cfg` em `<root>/battleye/`.
3. Regerar `BEServer_x64.cfg` a partir do banco:

```text
RConPassword <senha descriptografada>
RConIP 127.0.0.1
RConPort 2310
RestrictRCon 0
```

`RConPort` MUST ser sempre gravado explicitamente. O BattlEye do DayZ não tem porta RCon padrão fixa: sem `RConPort`, ele pode escolher uma porta aleatória, o que quebra a alocação determinística e o health check. O valor MUST NOT ser igual à porta do jogo (o BattlEye recusa) e, pela validação de sobreposição da §4.2, também não pode cair na faixa reservada do motor.

Se o BattlEye não estiver ativo, o RCon não existe e o desligamento gracioso é impossível. O health check pós-boot (§5.5) trata falha de *handshake* RCon como falha de boot.

### 4.7 Sincronização de `.bikey`

A pasta `server/keys/` é **totalmente gerenciada** pelo daemon. Em todo boot ou `apply_update`:

1. Remover todos os arquivos de `server/keys/`, **exceto `dayz.bikey`**.
2. Para cada mod habilitado com `copy_keys = 1`, copiar os `.bikey` indexados em `mod_versions.bikeys_json` (pastas `Keys/` ou `Key/`, *case-insensitive*) da `active_version`.
3. Copiar todo o conteúdo de `<root>/keys_extra/`.
4. **Colisão:** dois arquivos com o mesmo nome e hashes diferentes -> abortar o boot com erro `bikey_conflict` listando os mods envolvidos.

O `serverDZ.cfg` é gerado com `verifySignatures = 2` por padrão.

---

## 5. Fluxos de Deploy, Atualização e Saúde

### 5.1 Detecção de Atualizações

* **Mods:** um *scheduler* (padrão a cada `15m`) envia uma única requisição `POST` em lote para `https://api.steampowered.com/ISteamRemoteStorage/GetPublishedFileDetails/v1/` com todos os `workshop_id` de `source = 'steam'` vinculados a alguma instância. Não exige API key.
  * `result != 1` ou item oculto/removido -> `mods.remote_status = 'removed' | 'private' | 'error'` e alerta. A versão local continua utilizável.
  * Converte `time_updated * 1000` para epoch ms UTC e atualiza `mods.remote_updated_at`. Se `time_updated` for maior que a versão `ready` mais recente -> enfileira `download_mod`.
* **Servidor:** cronjob (padrão `30m`) executa `steamcmd +login anonymous +app_info_update 1 +app_info_print <app_id> +quit` e lê o `buildid` do branch configurado.
  * **`+app_info_update 1` é obrigatório.** Sem ele o SteamCMD devolve dados em cache e a detecção nunca dispara.
  * Compara com `appmanifest_<app_id>.acf` de cada instância.
* **Branches suportados:** `stable` (AppID `223350`) e `experimental` (AppID `1042420`), por instância. Não é possível manter uma instância `stable` em build antigo de forma útil: o cliente do jogo atualiza automaticamente e um servidor desatualizado recusa conexões.
* **Retentativas do SteamCMD:** falhas transitórias (incluindo `Timeout downloading item`) são repetidas até `ORDEOZ_STEAMCMD_RETRIES` vezes com backoff exponencial (30 s, 60 s, 120 s...). Esgotadas -> job `failed` + alerta + exit `7` na CLI.
* **Autenticação Workshop:** o download de `221100` exige conta Steam proprietária do DayZ. O daemon reutiliza a sessão em cache do SteamCMD. Se o token expirar, o job fica `failed` com `error_message = 'steam_guard_required'` até o operador executar `ordeoz steam auth` (ou o fluxo equivalente no `ordeoz-web` [F2]).

### 5.2 Política de Rollout

Para cada instância afetada por uma nova versão de mod ou build, o momento de aplicar segue `update_mode`:

| `update_mode` | Mod `servermod` | Mod `mod` ou update do servidor |
| :--- | :--- | :--- |
| `immediate` | Aplica assim que o download termina. | Aplica assim que o download termina. |
| `scheduled` | Aguarda a próxima janela de `restart_cron`. | Aguarda a janela **ou** `ORDEOZ_CLIENT_UPDATE_MAX_DELAY` (padrão `30m`), o que vier primeiro. Os clientes já têm a versão nova e não conseguem entrar. |
| `manual` | Não aplica. Marca `sync_status = 'update_available'`. | Não aplica. Marca `sync_status = 'client_mismatch_risk'` e alerta. |

Mods com `pinned_version` ou `auto_update = 0` nunca entram no rollout automático.

### 5.3 Pipeline de Aplicação Segura (`apply_update`)

1. **Pré-condições:** todas as versões de mods necessárias já baixadas no depósito (`mod_versions.status = 'ready'`). O servidor permanece online durante o download dos mods. *(Atualizações dos binários do servidor ocorrem diretamente em `server/` no Passo 6, com a instância parada, via delta patch na fila `steamcmd`.)*
2. **Avisos progressivos (RCon):** `say -1 <mensagem>` em cada minuto de `shutdown_warn_mins_json` (ex.: `[10, 5, 1]`). Aos 60 s, envia `#lock`.
3. **Kick opcional:** se `kick_before_shutdown = 1`, nos últimos 10 s executa `#kick` nos jogadores restantes. Desligado por padrão: o `#shutdown` já serializa os jogadores.
4. **Encerramento gracioso com watchdog:** envia `#shutdown`, monitora o PID e espera até `ORDEOZ_SHUTDOWN_TIMEOUT_SEC` (padrão `90s`).
   * Processo encerrou -> segue.
   * Timeout -> encerramento forçado **somente** se o RCon aceitou `#shutdown` ou se a instância já estava classificada `frozen` (§5.5). Emite alerta `anomalous_shutdown`.
   * RCon indisponível com processo saudável -> **abortar** o `apply_update`, manter a instância rodando e alertar (`rcon_unavailable`). Ver §5.6 para parada manual.
5. **Snapshot:** se `backup_before_upd = 1`, cria backup `pre_update` consistente (§5.7).
6. **Aplicação** (instância parada):
   * Se houver update de servidor: enfileira e aguarda `update_server` (`app_update <app_id> validate` em `server/`) na fila global do SteamCMD. Depois, sincroniza `BEServer_x64.dll` (§4.6) e verifica mudanças no template de missão (§4.4).
   * Atualiza `instance_mods.active_version` e recria as junctions.
   * Sincroniza `.bikey` (§4.7).
   * Regera `serverDZ.cfg`, `BEServer_x64.cfg` e `launch_params.txt`.
7. **Boot + health check** (§5.5). Falha de boot após update -> status `crashed`, alerta com o trecho relevante do `.RPT`. **Não há rollback automático de versão** na F1. O operador pode fixar a versão anterior com `ordeoz mod pin`.

### 5.4 Deploy de Nova Instância

1. Validar slug (`^[a-z0-9_]{3,40}$`), nome, mapa/template e branch.
2. Em transação SQLite: reservar o menor `port_slot` livre, derivar as portas e inserir `instances` + `instance_server_cfg`.
3. Provisionar a árvore (`server/`, `profiles/`, `battleye/`, `configs/`, `keys_extra/`, `backups/`) e aplicar as ACLs (§3.6).
4. Enfileirar `deploy` na fila do SteamCMD (`app_update <app_id> validate` com `force_install_dir <root>/server`).
5. Clonar a missão (§4.4) e copiar `BEServer_x64.dll` (§4.6).
6. Gerar senha RCon aleatória (CSPRNG, 24 caracteres alfanuméricos), cifrar no banco e gerar `serverDZ.cfg`, `BEServer_x64.cfg` e `launch_params.txt`.
7. Marcar `status = 'stopped'`, `desired_state = 'stopped'`.

### 5.5 Health Check, Liveness e Crash Loop

**Readiness (pós-boot):**

* Durante os primeiros `ORDEOZ_RPT_INSPECT_SEC` (padrão `60`), inspecionar `.RPT`, `script_*.log` e `crash_*.log` buscando padrões fatais (`Missing addon`, erros de compilação de script, erro de sintaxe XML). Encontrou -> boot falhou.
* A instância é considerada `running` quando **A2S responde e o handshake RCon é aceito** dentro de `ready_timeout_sec` (padrão `ORDEOZ_READY_TIMEOUT_SEC` = `300`; servidores modados com persistência grande podem levar minutos para carregar).
* Processo encerrou ou timeout -> boot falhou.

**Liveness (contínua, só em `running`):**

* A2S a cada `ORDEOZ_LIVENESS_INTERVAL_SEC` (padrão `30`).
* `ORDEOZ_LIVENESS_FAILURES` (padrão `4`) falhas consecutivas **e** RCon sem resposta -> instância `frozen` -> encerramento forçado permitido -> reinício se `desired_state = 'running'`.

**Crash loop:**

* Toda saída inesperada ou boot falho incrementa `crash_count`. Um período `running` estável de 10 min zera o contador.
* `crash_count >= ORDEOZ_CRASH_LOOP_MAX` -> `status = 'crash_loop'`, `restart_paused = 1`, alerta. Só sai do estado com `ordeoz instance start <slug>` manual.

### 5.6 Parada Manual (`instance stop`)

* Caminho padrão: avisos -> `#lock` -> `#shutdown` -> watchdog (igual à §5.3).
* `--force-after <dur>`: aceito apenas se `dur >= ORDEOZ_SHUTDOWN_TIMEOUT_SEC`. Valor menor -> exit `2`.
* `--force` (RCon indisponível ou instância `frozen`): exige confirmação interativa (TTY) ou `--yes`, MFA em acesso remoto [F2], e gera auditoria `instance.force_kill`.

### 5.7 Backups

| Tipo | Quando | Consistência |
| :--- | :--- | :--- |
| `pre_update` | Automático no `apply_update` | `consistent` (instância parada) |
| `pre_restore` | Automático antes de todo `restore` | `consistent` |
| `manual` | `ordeoz backup create` com instância parada | `consistent` |
| `manual --online` | Instância rodando | `best_effort` (arquivos de `storage_*` podem estar em escrita) |
| `scheduled` | Cron opcional por instância (padrão desligado) | `best_effort` se rodando |

**Conteúdo:** pasta completa da missão (`mpmissions/<mission_folder>/`, incluindo `storage_*`), `profiles/` **excluindo** `*.RPT`, `*.log`, `*.ADM`, `*.mdmp` e `*.bidmp`, além de `configs/serverDZ.cfg` e `keys_extra/`. Formato `zip` com `manifest.json` (versões de mods ativas, build do servidor, hash SHA-256 de cada arquivo).

**Retenção:** por tipo, mantendo os `backup_retention` mais recentes. Backups `pre_restore` só são removidos manualmente.

**Restore:** exige instância parada (exit `9` caso contrário), MFA [F2], confirmação ou `--yes`. Cria um `pre_restore` antes de sobrescrever.

---

## 6. Convenções de CLI (`ordeozd` e `ordeoz`)

Padrão **POSIX/GNU (`<binário> <recurso> <ação> [argumentos] [flags]`)**.

### 6.1 Regras de Entrada, Saída e Formatação

* **Canais:** dados estruturados só em `stdout`; logs, progresso e avisos em `stderr`.
* **TTY:** tabelas em terminal interativo; JSON (ou NDJSON em *streaming*: `logs -f`, `steam queue watch`) quando redirecionado ou com `--json`.
* **Operações destrutivas** (`instance delete`, `backup restore`, `instance stop --force`, `depot gc`): confirmação interativa em TTY ou `--yes` em modo não interativo.
* **Flags globais:**
  * `-c, --config <path>`: caminho do `ordeoz.toml`.
  * `--data-dir <path>`: sobrescreve `ORDEOZ_DATA_DIR`.
  * `--api-url <url>`: endpoint do daemon. Padrão: Named Pipe/Unix Socket local; aceita `https://...` para acesso remoto [F2].
  * `--json`, `-q, --quiet`, `--log-level <debug|info|warn|error>`, `--version`, `-h, --help`.

### 6.2 Subcomandos do Daemon (`ordeozd`)

```bash
ordeozd run                              # Daemon em primeiro plano (usado pelo SCM/systemd)
ordeozd service install                  # Registra o serviço (conta virtual, PRESHUTDOWN) e cria regras de firewall
ordeozd service uninstall
ordeozd service status
ordeozd doctor [--fix]                   # Permissões, SteamCMD, portas (incl. portas reais por PID), WAL, disco, junctions, cadeia de auditoria, messages.xml
ordeozd migrate up
ordeozd secrets init                     # Gera a chave mestra (DPAPI / arquivo)
ordeozd secrets rotate-master-key        # Recifra todos os campos *_enc (MFA em remoto)
ordeozd firewall sync                    # Elevado: alinha regras Allow (P, P+2, query) e Block Inbound (RCon) às portas do banco
ordeozd auth init-owner                  # [F2] Primeiro Owner + segredo TOTP
ordeozd auth create-key --name ci [--instance <slug>] [--scopes ...] [--expires 90d]  # [F2]
```

### 6.3 Subcomandos da CLI Administrativa (`ordeoz`)

```bash
# Ciclo de vida de instâncias
ordeoz instance list [--status running]
ordeoz instance create <slug> --name "Chernarus #1" --map chernarusplus \
       [--template dayzOffline.chernarusplus] [--branch stable|experimental] [--max-players 60]
ordeoz instance inspect <slug> [--json]
ordeoz instance start <slug>                         # Também tira a instância de crash_loop
ordeoz instance stop <slug> [--warn-mins 10,5,1] [--force-after 120s] [--force --yes]
ordeoz instance restart <slug> [--reason "Manutenção programada"]
ordeoz instance relink <slug>                        # Recria junctions a partir do banco
ordeoz instance delete <slug> [--purge-files] --yes
ordeoz instance logs <slug> [--type rpt|script|crash|adm] [-f|--follow] [--lines 200]
ordeoz instance config get <slug> [<chave>]
ordeoz instance config set <slug> <chave>=<valor>    # Campos do serverDZ.cfg / instância

# Mods
ordeoz mod list <slug>
ordeoz mod add <slug> <workshop_id> --type mod|servermod [--order <n>] [--keys|--no-keys]
ordeoz mod import-local <local_slug> --path <dir> [--name "..."]   # Cria nova versão no depot
ordeoz mod attach-local <slug> <local_slug> --type mod|servermod [--order <n>]
ordeoz mod remove <slug> <workshop_id>
ordeoz mod reorder <slug> --type mod|servermod --ids 1559212036,1564026768
ordeoz mod pin <slug> <workshop_id> [--version <v>]  # Sem --version: fixa a versão ativa
ordeoz mod unpin <slug> <workshop_id>
ordeoz mod versions <workshop_id>
ordeoz mod check [--slug <slug>]                     # Consulta a Steam Web API sem baixar
ordeoz mod sync <slug> [--immediate]                 # Baixa e aplica com restart seguro

# Depósito
ordeoz depot status                                  # Uso de disco por mod/versão
ordeoz depot gc [--dry-run] --yes

# Backups
ordeoz backup create <slug> [--label pre_wipe] [--online]
ordeoz backup list <slug>
ordeoz backup restore <slug> <backup_id> --yes       # Exige instância parada

# RCon e SteamCMD
ordeoz rcon send <slug> "<comando>"
ordeoz steam auth --user <steam_user>                # Login interativo + Steam Guard (senha só em memória)
ordeoz steam queue list
ordeoz steam queue watch <job_id>
ordeoz steam queue cancel <job_id>                   # Só jobs 'queued'
```

### 6.4 Códigos de Saída

| Código | Constante | Significado |
| :--- | :--- | :--- |
| `0` | `EXIT_OK` | Sucesso. |
| `1` | `EXIT_ERROR` | Erro interno ou falha inesperada. |
| `2` | `EXIT_USAGE` | Flags inválidas, argumentos ausentes ou valor fora do permitido (ex.: `--force-after` abaixo do mínimo). |
| `3` | `EXIT_CONFIG` | Falha ao carregar configuração, chave mestra ausente/inválida, timeouts fora do limite ou fórmulas de porta com sobreposição. |
| `4` | `EXIT_DAEMON_UNREACHABLE` | `ordeozd` offline ou falha de conexão. |
| `5` | `EXIT_AUTH` | Token expirado, API Key inválida, MFA pendente ou RBAC negado. |
| `6` | `EXIT_CONFLICT` | Slug duplicado, porta ocupada, instância já em execução, colisão de `.bikey`, linha de comando longa demais. |
| `7` | `EXIT_STEAMCMD` | Falha no SteamCMD após retentativas, Steam Guard requerido ou erro na Steam Web API. |
| `8` | `EXIT_SHUTDOWN_TIMEOUT` | A instância não respondeu ao `#shutdown` dentro do timeout. |
| `9` | `EXIT_PRECONDITION` | Pré-condição não atendida: instância precisa estar parada, RCon indisponível para parada graciosa, versão de mod inexistente. |

---

## 7. Configuração e Variáveis de Ambiente (`ORDEOZ_*`)

### 7.1 Precedência

1. Flags de linha de comando
2. Variáveis de ambiente `ORDEOZ_*`
3. `ordeoz.toml` (`ORDEOZ_CONFIG_FILE` ou `${ORDEOZ_DATA_DIR}/config/ordeoz.toml`)
4. Padrões embutidos

### 7.2 Catálogo

| Variável | Tipo | Padrão | Obrigatória | Sensível | Descrição |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Core e Diretórios** | | | | | |
| `ORDEOZ_ENV` | string | `production` | Não | Não | `development` ou `production`. |
| `ORDEOZ_DATA_DIR` | path | `C:\OrdeoZ` / `/var/lib/ordeoz` | Não | Não | Raiz de dados. |
| `ORDEOZ_CONFIG_FILE` | path | `${ORDEOZ_DATA_DIR}/config/ordeoz.toml` | Não | Não | Arquivo de configuração. |
| `ORDEOZ_DB_PATH` | path | `${ORDEOZ_DATA_DIR}/data/ordeoz.db` | Não | Não | SQLite WAL. |
| `ORDEOZ_STEAMCMD_PATH` | path | `${ORDEOZ_DATA_DIR}/steamcmd/steamcmd.exe` | Não | Não | Binário do SteamCMD. |
| `ORDEOZ_DEPOT_DIR` | path | `${ORDEOZ_DATA_DIR}/depot` | Não | Não | Cache e depósito versionado. |
| `ORDEOZ_INSTANCES_DIR` | path | `${ORDEOZ_DATA_DIR}/instances` | Não | Não | Diretório pai das instâncias. |
| **API e Rede** | | | | | |
| `ORDEOZ_API_BIND` | string | `127.0.0.1:8740` | Não | Não | Escuta HTTP/WS [F2]. |
| `ORDEOZ_API_PUBLIC_URL` | url | *(vazio)* | Não | Não | URL pública (cookies, links de alertas) [F2]. |
| `ORDEOZ_CORS_ORIGINS` | csv | *(vazio)* | Não | Não | Só em desenvolvimento (ex.: `http://localhost:5173`). Vazio = apenas mesma origem. |
| `ORDEOZ_TLS_CERT_FILE` | path | *(vazio)* | Não | Não | TLS direto, sem proxy/túnel [F2]. |
| `ORDEOZ_TLS_KEY_FILE` | path | *(vazio)* | Não | Sim | Chave TLS [F2]. |
| **Portas** | | | | | |
| `ORDEOZ_PORT_BASE_GAME` | int | `2302` | Não | Não | Game Port do slot 0. |
| `ORDEOZ_PORT_STRIDE_GAME` | int | `100` | Não | Não | Incremento da Game Port por slot. |
| `ORDEOZ_PORT_BASE_QUERY` | int | `27016` | Não | Não | Query Port do slot 0. |
| `ORDEOZ_PORT_STRIDE_QUERY` | int | `10` | Não | Não | Incremento da Query Port por slot. |
| `ORDEOZ_PORT_RCON_OFFSET` | int | `8` | Não | Não | `rcon_port = game_port + offset`. |
| `ORDEOZ_PORT_MAX_SLOTS` | int | `20` | Não | Não | Limite de slots, usado na validação de sobreposição. |
| **Segurança** | | | | | |
| `ORDEOZ_MASTER_KEY_FILE` | path | *(vazio)* | Não¹ | Não | Arquivo com a chave mestra (alternativa ao DPAPI/LoadCredential). |
| `ORDEOZ_MASTER_KEY` | hex(64) | *(vazio)* | Não¹ | **Sim** | Só aceito com `ORDEOZ_ENV=development`. |
| `ORDEOZ_JWT_SECRET` | string | *(nenhum)* | **Sim [F2]** | **Sim** | HMAC-SHA256, mín. 32 bytes. |
| `ORDEOZ_JWT_ACCESS_TTL` | duration | `15m` | Não | Não | Access Token. |
| `ORDEOZ_JWT_REFRESH_TTL` | duration | `168h` | Não | Não | Refresh Token. |
| `ORDEOZ_CLI_API_KEY` | string | *(vazio)* | Não | **Sim** | Autenticação da CLI em acesso remoto/CI [F2]. |
| **SteamCMD e Workshop** | | | | | |
| `ORDEOZ_STEAM_USER` | string | *(vazio)* | Não² | Não | Conta Steam proprietária do DayZ. |
| `ORDEOZ_STEAM_API_KEY` | string | *(vazio)* | Não | **Sim** | Opcional; não é exigida por `GetPublishedFileDetails`. |
| `ORDEOZ_MOD_CHECK_INTERVAL` | duration | `15m` | Não | Não | Checagem em lote da Steam Web API. |
| `ORDEOZ_SERVER_CHECK_INTERVAL` | duration | `30m` | Não | Não | Checagem de `buildid`. |
| `ORDEOZ_STEAMCMD_RETRIES` | int | `3` | Não | Não | Retentativas com backoff exponencial. |
| `ORDEOZ_CLIENT_UPDATE_MAX_DELAY` | duration | `30m` | Não | Não | Atraso máximo de rollout para mods `mod` e updates do servidor em modo `scheduled`. |
| `ORDEOZ_DEPOT_KEEP_VERSIONS` | int | `2` | Não | Não | Versões mais recentes mantidas por mod mesmo sem referência. |
| **Watchdog, Saúde e Backups** | | | | | |
| `ORDEOZ_SHUTDOWN_TIMEOUT_SEC` | int | `90` | Não | Não | Espera pelo `#shutdown` gracioso. Limite válido: `30` a `240` s (fora da faixa -> exit `3`), compatível com `PRESHUTDOWN`. |
| `ORDEOZ_RPT_INSPECT_SEC` | int | `60` | Não | Não | Janela de inspeção de logs após o boot. |
| `ORDEOZ_READY_TIMEOUT_SEC` | int | `300` | Não | Não | Prazo padrão para A2S + RCon responderem após o boot. |
| `ORDEOZ_LIVENESS_INTERVAL_SEC` | int | `30` | Não | Não | Intervalo da probe A2S. |
| `ORDEOZ_LIVENESS_FAILURES` | int | `4` | Não | Não | Falhas consecutivas para classificar `frozen`. |
| `ORDEOZ_CRASH_LOOP_MAX` | int | `3` | Não | Não | Falhas consecutivas antes de `crash_loop`. |
| `ORDEOZ_BACKUP_RETENTION_DEFAULT` | int | `15` | Não | Não | Retenção padrão por tipo de backup. |
| **Observabilidade** | | | | | |
| `ORDEOZ_DISCORD_WEBHOOK_URL` | url | *(vazio)* | Não | **Sim** | Alertas [F2]. |
| `ORDEOZ_LOG_LEVEL` | string | `info` | Não | Não | `debug`, `info`, `warn`, `error`. |
| `ORDEOZ_LOG_FORMAT` | string | `json` | Não | Não | `json` ou `console`. |

> ¹ Em produção, a chave mestra MUST vir de DPAPI (Windows), `LoadCredential` (Linux) ou `ORDEOZ_MASTER_KEY_FILE`. Sem nenhuma fonte válida -> exit `3`.
>
> ² Obrigatória apenas quando há mods `source = 'steam'`. A senha da conta Steam **nunca** é armazenada; use `ordeoz steam auth`.

### 7.3 `.env.example`

```dotenv
# === Core ===
ORDEOZ_ENV=production
ORDEOZ_DATA_DIR=C:\OrdeoZ
ORDEOZ_LOG_LEVEL=info
ORDEOZ_LOG_FORMAT=json

# === Portas ===
ORDEOZ_PORT_BASE_GAME=2302
ORDEOZ_PORT_STRIDE_GAME=100
ORDEOZ_PORT_BASE_QUERY=27016
ORDEOZ_PORT_STRIDE_QUERY=10
ORDEOZ_PORT_RCON_OFFSET=8
ORDEOZ_PORT_MAX_SLOTS=20

# === Segurança ===
# Em produção no Windows, a chave mestra é criada com `ordeozd secrets init` (DPAPI).
# ORDEOZ_MASTER_KEY_FILE=C:\OrdeoZ\config\master.key

# === Remoto [F2] ===
# ORDEOZ_API_BIND=127.0.0.1:8740
# ORDEOZ_API_PUBLIC_URL=https://ordeoz.seudominio.com
# ORDEOZ_JWT_SECRET=REPLACE_WITH_MIN_32_BYTES_RANDOM_SECRET

# === Steam e Automação ===
ORDEOZ_STEAM_USER=seu_usuario_steam
ORDEOZ_MOD_CHECK_INTERVAL=15m
ORDEOZ_SERVER_CHECK_INTERVAL=30m
ORDEOZ_STEAMCMD_RETRIES=3
ORDEOZ_CLIENT_UPDATE_MAX_DELAY=30m
ORDEOZ_SHUTDOWN_TIMEOUT_SEC=90
ORDEOZ_READY_TIMEOUT_SEC=300
ORDEOZ_CRASH_LOOP_MAX=3
ORDEOZ_BACKUP_RETENTION_DEFAULT=15
```

---

## 8. Modelagem de Dados

**Convenções:** todos os timestamps são `INTEGER` em **epoch milissegundos UTC** (sem exceções). Campos `*_enc` usam AES-256-GCM com a chave mestra (formato `base64(nonce || ciphertext || tag)`). Campos `*_json` são JSON válido. `updated_at` é mantido pela camada de repositório da aplicação.

**Configuração de conexão SQLite (`modernc.org/sqlite`):**
Os pragmas abaixo MUST ser passados via DSN em **ambos** os pools (escrita e leitura), nunca por um único `db.Exec`, garantindo aplicação em toda conexão aberta pelo `database/sql`:

```text
file:<ORDEOZ_DB_PATH>?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate
```

*(O pool de leitura omite `_txlock=immediate` e pode adicionar `mode=ro` após a inicialização das migrações.)*

### 8.1 Esquema (`ordeoz.db` — SQLite WAL)

```sql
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
    mission_folder          TEXT NOT NULL,                        -- ex: 'ordeoz.chernarusplus'
    mission_template_hash   TEXT,

    -- Rede (derivada de port_slot)
    port_slot               INTEGER NOT NULL UNIQUE,
    game_port               INTEGER NOT NULL UNIQUE,
    query_port              INTEGER NOT NULL UNIQUE,
    rcon_port               INTEGER NOT NULL UNIQUE,
    rcon_password_enc       TEXT NOT NULL,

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
    ready_timeout_sec       INTEGER,                              -- NULL = ORDEOZ_READY_TIMEOUT_SEC

    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL
);

-- Campos do serverDZ.cfg (gerado a partir desta tabela)
CREATE TABLE instance_server_cfg (
    instance_id             TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
    hostname                TEXT NOT NULL,
    password_enc            TEXT,                                 -- NULL = servidor sem senha
    admin_password_enc      TEXT NOT NULL,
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
-- Chaves e blocos gerenciados PROIBIDOS em extra_json (rejeitados pela validação):
-- hostname, password, passwordAdmin, maxPlayers, instanceId, verifySignatures,
-- disable3rdPerson, disableCrosshair, serverTime, serverTimeAcceleration,
-- serverNightTimeAcceleration, steamQueryPort, template, class Missions

-- ============================================================
-- Mods e depósito versionado
-- ============================================================
CREATE TABLE mods (
    workshop_id             TEXT PRIMARY KEY,                     -- '1559212036' ou 'local_<slug>'
    name                    TEXT NOT NULL,
    source                  TEXT NOT NULL DEFAULT 'steam' CHECK (source IN ('steam','local')),
    local_source_path       TEXT,                                 -- origem do último import (local)
    remote_updated_at       INTEGER NOT NULL DEFAULT 0,           -- time_updated da Steam * 1000 (epoch ms UTC)
    remote_status           TEXT NOT NULL DEFAULT 'ok'
                            CHECK (remote_status IN ('ok','removed','private','error')),
    last_checked_at         INTEGER,
    CHECK (source = 'steam' OR local_source_path IS NOT NULL),
    CHECK ((source = 'local') = (workshop_id LIKE 'local\_%' ESCAPE '\'))
);

CREATE TABLE mod_versions (
    workshop_id             TEXT NOT NULL REFERENCES mods(workshop_id) ON DELETE RESTRICT,
    version                 TEXT NOT NULL,                        -- timeupdated do ACF (steam) | 'sha256-<hex>' (local)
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
    load_order              INTEGER NOT NULL,                     -- reorder em 2 fases na transação (-load_order -> 1..N)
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
    job_type                TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'queued'
                            CHECK (status IN ('queued','running','completed','failed','cancelled')),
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
        (queue = 'instance' AND instance_id IS NOT NULL
         AND job_type IN ('apply_update','start','stop','restart','backup','restore'))
    )
);
CREATE INDEX idx_jobs_queue ON jobs (queue, status, seq);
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
    key_prefix              TEXT NOT NULL UNIQUE,                 -- parte visível de ordeoz_sk_<prefix>_...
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

> `ordeozd doctor` verifica a integridade da cadeia de hash do `audit_logs`. A cadeia e os triggers detectam e impedem adulteração acidental ou por API, mas não protegem contra quem tem acesso de escrita direto ao arquivo `ordeoz.db`. Para isso, exportar periodicamente o hash mais recente para um destino externo (alerta/Discord) [F2].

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
    "pid": 14820,
    "pid_started_at": 1795462100000,
    "server_app_id": 223350,
    "server_branch": "stable",
    "server_build_id": "16492811"
  },
  "paths": {
    "root": "C:\\OrdeoZ\\instances\\inst_chernarus_prod",
    "server_bin": "server\\DayZServer_x64.exe",
    "profiles": "profiles",
    "battleye": "battleye",
    "mission_template": "dayzOffline.chernarusplus",
    "mission_folder": "ordeoz.chernarusplus",
    "storage": "server\\mpmissions\\ordeoz.chernarusplus\\storage_1"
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
    "ready_timeout_sec": 300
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
* Reconciliar todos os estados transitórios (`starting`, `stopping`, `updating`, `frozen`) no boot do daemon conforme a tabela da §3.2 antes de processar novos jobs.
* Registrar o serviço Windows com `golang.org/x/sys/windows/svc`, configurar `SERVICE_CONFIG_PRESHUTDOWN_INFO` no `service install` e tratar `PRESHUTDOWN` reportando `svc.StopPending` com `CheckPoint`/`WaitHint` enquanto encerra as instâncias graciosamente.
* Serializar todas as chamadas ao SteamCMD em uma única fila FIFO (`jobs.seq`) com mutex, e serializar operações de ciclo de vida por instância.
* Usar `+app_info_update 1` antes de `+app_info_print` em toda checagem de build.
* Baixar mods apenas em `depot/cache/`, ler o `timeupdated` efetivo de `appworkshop_221100.acf` após o download e publicá-los em `depot/mods/<id>/<versão>/` por cópia + `rename` atômico. Versões publicadas são imutáveis.
* Executar `mod reorder` em duas fases dentro de uma única transação SQLite (valores negativos temporários -> `1..N`).
* Clonar a missão vanilla para `mpmissions/ordeoz.<mapa>/` e apontar o `template` do `serverDZ.cfg` para ela.
* Sincronizar `BEServer_x64.dll` para `<root>/battleye/` antes de cada boot e após cada `app_update` **sem causar downgrade** (copiar apenas se ausente ou se a origem tiver `FileVersion`/`mtime` mais novo), gravando sempre `RConIP 127.0.0.1` e um `RConPort` explícito.
* Derivar as portas do `port_slot`, validar a ausência de sobreposição na inicialização do daemon e aplicar regra explícita de Block Inbound na `rcon_port` (tráfego não-loopback) no `firewall sync`.
* Passar os parâmetros estruturais (`-config`, `-port`, `-profiles`, `-BEpath`, `-mod`, `-serverMod`, `-cpuCount`, `-limitFPS`) diretamente na linha de comando, usar `-par=` só para flags auxiliares e validar o limite de 32 767 caracteres.
* Implementar `internal/rcon` com *keep-alive* periódico (~30 s), reconexão transparente e remontagem de respostas multi-pacote.
* Executar `#lock` e `#shutdown` via RCon antes de qualquer backup consistente ou atualização, respeitando `ORDEOZ_SHUTDOWN_TIMEOUT_SEC` (`30..240` s).
* Ignorar mods `source = 'local'` nas consultas à Steam Web API e nos jobs do SteamCMD.
* Seguir a precedência `CLI > ORDEOZ_* > ordeoz.toml > defaults` e mascarar valores sensíveis em logs e no `ordeozd doctor`.
* Retornar os exit codes `0`–`9` e separar dados (`stdout`) de logs (`stderr`).
* Registrar toda mutação administrativa, inclusive tentativas negadas, em `audit_logs` com cadeia de hash.
* Usar `modernc.org/sqlite` com pragmas aplicados via DSN (pool de escrita `SetMaxOpenConns(1)` + `_txlock=immediate`) e todos os timestamps em epoch ms UTC.
* Usar apenas as dependências aprovadas na §2.4, seguir o layout do repositório definido lá e carregar a skill de Go correspondente antes de implementar cada módulo.

### MUST NOT

* Nunca encerrar à força (`TerminateProcess`/`SIGKILL`) uma instância saudável cujo RCon esteja disponível antes de esgotar o timeout gracioso. Com RCon indisponível, só com `--force` explícito do operador.
* Nunca alterar arquivos dentro de `depot/mods/<id>/<versão>/` depois de publicados, nem trocar a junction de uma instância em execução.
* Nunca criar hardlinks entre `depot/cache/` e `depot/mods/`.
* Nunca sobrescrever `<root>/battleye/BEServer_x64.dll` por uma versão mais antiga da pasta `server/battleye/`.
* Nunca usar a pasta de missão vanilla como missão ativa de uma instância.
* Nunca gravar parâmetros estruturais (rede, caminhos, mods, `-cpuCount`, `-limitFPS`) no arquivo apontado por `-par=`.
* Nunca remover `dayz.bikey` durante a higienização de `server/keys/`.
* Nunca incluir mods `servermod` em `-mod=` nem copiar suas `.bikey` sem `copy_keys = 1` explícito.
* Nunca incluir `*.mdmp`, `*.bidmp`, `*.RPT`, `*.log` ou `*.ADM` nos arquivos de backup.
* Nunca armazenar ou registrar em log a senha da conta Steam ou o código Steam Guard.
* Nunca gravar `RConIP 0.0.0.0` nem retornar segredos (cifrados ou não) na API REST.
* Nunca aceitar `ORDEOZ_MASTER_KEY` via variável de ambiente com `ORDEOZ_ENV=production`.
* Nunca rodar o daemon como `LocalSystem`/`root` nem usar wrappers de serviço de terceiros.
* Nunca usar `mattn/go-sqlite3` ou qualquer dependência que exija cgo.
* Nunca adicionar dependência fora da lista da §2.4 (em especial ORMs, frameworks web, frameworks de DI, `logrus`/`zap`) sem antes atualizar a spec.

---

## 10. Testes de Aceitação Mínimos (F1)

| # | Cenário | Resultado esperado |
| :--- | :--- | :--- |
| T-1 | Reiniciar `OrdeoZDaemon` com 2 instâncias rodando | Instâncias continuam online; daemon retoma o monitoramento com a tupla validada. |
| T-2 | Matar o processo DayZ e reciclar o PID com outro processo | Daemon detecta divergência da tupla e marca `crashed` sem sinalizar o processo alheio. |
| T-3 | Atualizar o CF usado pelas instâncias A (rodando) e B (atualizando) | B passa para a nova versão (com versão lida do ACF); A continua com a versão antiga intacta até sua janela. |
| T-4 | `app_update 223350 validate` com `types.xml` customizado | `ordeoz.chernarusplus/db/types.xml` inalterado; alerta `mission_template_changed` se o vanilla mudou. |
| T-5 | Apagar `BEServer_x64.dll` de `<root>/battleye/` | Recopiado no próximo boot; handshake RCon OK. |
| T-6 | RCon com senha errada durante um `apply_update` agendado | Update abortado, instância segue rodando, alerta `rcon_unavailable`. |
| T-7 | Dois mods com `.bikey` de mesmo nome e conteúdo diferente | Boot abortado com `bikey_conflict` (exit `6`). |
| T-8 | Configuração com `PORT_STRIDE_QUERY` causando sobreposição | Daemon recusa iniciar (exit `3`). |
| T-9 | Reboot do Windows com instância rodando | `#shutdown` enviado antes do desligamento; `storage_1` íntegro. |
| T-10 | Tentativa de `UPDATE audit_logs` via SQL | Abortada pelo trigger; `doctor` confirma a cadeia íntegra. |
| T-11 | Boot de 2 instâncias (slots 0 e 1) simultâneas | Log de portas por PID mostra apenas portas dentro de `{faixa reservada, query, rcon}` de cada slot; nenhum `unexpected_port`. |
| T-12 | Boot com `BEServer_x64.cfg` gerado pelo OrdeoZ | `rcon_port` aparece sob o PID da instância ligado a `127.0.0.1`; nenhum `rcon_exposed`. |
| T-13 | Remover manualmente `RConPort` do `BEServer_x64.cfg` e reiniciar pelo OrdeoZ | O arquivo é regerado com `RConPort` explícito antes do boot. |
| T-14 | `ordeoz mod reorder` trocando ordens 1 <-> 2 em uma instância | Transação conclui sem `UNIQUE constraint failed`; ordem persistida e refletida em `-mod=`. |
| T-15 | Reiniciar `OrdeoZDaemon` com instância em estado `updating` (PID morto) e outra em `stopping` (PID morto) | Reconciliação marca ambas como `stopped`, emite `interrupted_update` na primeira e libera novas operações. |
| T-16 | `<root>/battleye/BEServer_x64.dll` com `FileVersion` superior à de `server/battleye/` | Boot preserva a DLL mais nova sem fazer downgrade. |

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
| **S-8** | O BattlEye do DayZ atual respeita `RConIP 127.0.0.1` (bind só em loopback)? Na medição o RCon estava em `0.0.0.0`, provavelmente porque o teste não tinha `RConIP`. | Como mitigação preventiva (v2.7), `firewall sync` já aplica Block Inbound em `rcon_port` para tráfego não-loopback. |
| **S-3** | Requisitos de *case* de caminhos e arquivos (mods, `keys/`, `.pbo`) no `DayZServer` Linux | Normalização de *case* na publicação de versões no depot [F3]. |
| **S-4** | O `app_update` atualiza `server/battleye/BEServer_x64.dll` e o BattlEye se autoatualiza em `-BEpath` customizado? | A comparação por `FileVersion`/`mtime` (v2.7) já protege contra downgrade; o spike confirma o comportamento exato do BattlEye. |
| **S-5** | O SteamCMD reescreve arquivos do Workshop no lugar ou via arquivo temporário + rename? | Confirma (ou relaxa) a proibição de hardlinks cache -> depot. |
| **S-6** | Tempo real de readiness (A2S + RCon) em servidores com 15–30 mods e persistência grande | Calibrar `ORDEOZ_READY_TIMEOUT_SEC`. |

---

## Apêndice A — Histórico de Revisões

### v2.7 (Freeze da F1)

| Área | Mudança | Motivo |
| :--- | :--- | :--- |
| Atualização (§5.3) | Removida a contradição sobre "cache de `update_server`" no Passo 1; binários do servidor são atualizados diretamente em `server/` no Passo 6 com a instância parada. | A estrutura de diretórios não previa cache de binários do servidor; alinha pré-condição com execução real. |
| Depósito (§4.3) | Versão de mod Steam lida do `timeupdated` gravado em `appworkshop_221100.acf` após o download. | Elimina *race condition* se o autor atualizar o mod entre a consulta da Web API e o download do SteamCMD. |
| SQLite (§2.4, §8, §8.1) | Pragmas obrigatórios via DSN (`_pragma=...` e `_txlock=immediate`); `mods.remote_updated_at` padronizado em epoch ms UTC; constraint cruzada `(queue, job_type, instance_id)` em `jobs`; `mod reorder` explícito em 2 fases; lista completa de chaves/blocos proibidos em `extra_json`. | Evita `SQLITE_BUSY`, mistura de unidades de tempo, violação de `UNIQUE` no reorder e inconsistências de fila. |
| Reconciliação e SCM (§3.2, §7.2) | Tabela de reconciliação de estados transitórios no boot do daemon; detalhamento de `SERVICE_CONFIG_PRESHUTDOWN_INFO`, `CheckPoint`/`WaitHint` e faixa válida (`30..240` s) para `ORDEOZ_SHUTDOWN_TIMEOUT_SEC`. | Garante recuperação determinística após quedas do daemon e compatibilidade real com o Windows SCM. |
| BattlEye, RCon e Firewall (§2.4, §3.6, §4.2, §4.6) | Sincronização de `BEServer_x64.dll` sem downgrade (compara `FileVersion`/`mtime`); Block Inbound explícito em `rcon_port` (não-loopback) no `firewall sync`; requisitos de keep-alive e multi-pacote no `internal/rcon`. | Evita downgrade de DLL autoatualizada, protege RCon contra regras genéricas do Windows Firewall e fecha lacunas do protocolo RCon. |
| Backups e Polimento (§4.5, §5.7, §8.1, §10) | Exclusão de `*.mdmp` e `*.bidmp` nos backups; capitalização padronizada (`-doLogs`, `-adminLog`, `-netLog`, `-freezeCheck`); adicionados testes T-14, T-15 e T-16. | Evita crash dumps gigantes em backups e padroniza flags para portabilidade futura (F3). |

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
| Rollout | `ORDEOZ_CLIENT_UPDATE_MAX_DELAY` e `sync_status = client_mismatch_risk`. | Clientes recebem sempre a versão mais nova da Oficina; atrasos longos bloqueiam jogadores. |
| Missão | Clone para `mpmissions/ordeoz.<mapa>/`; `storage_<instanceId>`. | `app_update validate` sobrescrevia customizações da missão vanilla. |
| BattlEye | Cópia obrigatória de `BEServer_x64.dll` para o `-BEpath`. | Sem a DLL não há BattlEye nem RCon, e todo shutdown viraria kill forçado. |
| Portas | `port_slot` + strides separados + offset de RCon + validação de sobreposição. | A tabela da v1 usava stride 10 na query port, incompatível com `ORDEOZ_PORT_STRIDE` único de 100. |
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