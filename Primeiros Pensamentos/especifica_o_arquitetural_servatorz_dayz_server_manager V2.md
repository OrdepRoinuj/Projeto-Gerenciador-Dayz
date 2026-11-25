# ServatorZ — Especificação Arquitetural (SPEC.md)

> **Propósito deste documento:** Fonte de verdade técnica (*Source of Truth*) para planejamento, implementação e auditoria assistida por agentes de IA do **ServatorZ**, um gerenciador local e remoto de múltiplas instâncias de servidores dedicados DayZ (SteamCMD).

## 1. Identidade do Projeto e Convenções de Nomenclatura

O nome **ServatorZ** (do latim *servator* — preservador, guardião — combinado ao sufixo **Z** do ecossistema DayZ) traduz o foco central da plataforma: preservar a integridade dos servidores, proteger a persistência (`storage_1/`) contra corrupções com desligamentos graciosos e manter múltiplas instâncias orquestradas de forma segura.

| Componente | Identificador Oficial | Função |
| :--- | :--- | :--- |
| **Agente Local (Daemon)** | `servatorzd` (`servatorzd.exe` no Windows) | Serviço residente que gerencia processos DayZ, SteamCMD, RCon, backups e expõe a API local. |
| **CLI Administrativa** | `servatorz` (`servatorz.exe` no Windows) | Interface de linha de comando para automação, diagnóstico e controle local/remoto do `servatorzd`. |
| **Interface Web** | `servatorz-web` | Painel SPA (React + TypeScript) para administração remota, telemetria e console em tempo real. |
| **Banco de Dados** | `servatorz.db` | SQLite local em modo WAL embarcado no `servatorzd`. |
| **Arquivo de Configuração** | `servatorz.toml` | Configuração declarativa opcional do daemon (sobrescrita por variáveis `SERVATORZ_*` e flags CLI). |
| **Serviço do SO** | `ServatorZDaemon` (Windows) / `servatorzd.service` (Linux) | Unidade de serviço gerenciada pelo SCM do Windows ou `systemd`. |
| **Prefixo de Ambiente** | `SERVATORZ_` | Prefixo exclusivo para todas as variáveis de ambiente do ecossistema. |

## 2. Visão Geral e Princípios Arquiteturais

O **ServatorZ** separa estritamente o **Plano de Controle Remoto** (`servatorz-web` / `servatorz`) do **Plano de Execução Local** (`servatorzd` na máquina Bare Metal ou VPS dedicada).

### 2.1 Stack Tecnológica

* **Agente Local (`servatorzd`) e CLI (`servatorz`):** **Go (Golang)** — binários estáticos sem dependências de runtime, consumo típico abaixo de 40 MB de RAM e concorrência nativa (goroutines) para gerenciar fila do SteamCMD, sockets UDP e *streaming* de logs. *(Alternativa aceita: Node.js + TypeScript caso se priorize linguagem única no monorepo).*
* **Interface Web (`servatorz-web`):** SPA responsiva em **React + TypeScript** comunicando-se via API REST (CRUD e operações administrativas) e **WebSockets (WSS)** (console em tempo real, progresso do SteamCMD e telemetria de CPU/RAM/jogadores).
* **Persistência Local:** **SQLite em modo WAL** (*Write-Ahead Logging*) embarcado no `servatorzd`, eliminando a dependência de SGBD externo no host de jogos.

### 2.2 Requisitos Não-Funcionais Críticos

1. **Sobrevivência a reinícios do Daemon:** Reiniciar ou atualizar o `servatorzd` não pode encerrar instâncias DayZ em execução.
2. **Isolamento total por instância:** Binários, portas, arquivos `.cfg`, BattlEye, perfis e `storage_1/` ficam isolados por instância.
3. **Integridade de persistência:** Nenhuma instância pode receber encerramento forçado sem antes esgotar o desligamento gracioso via BattlEye RCon (`#lock` e `#shutdown`).
4. **Deduplicação de armazenamento:** Mods da Oficina Steam são baixados uma única vez no depósito central (`depot/`) e vinculados às instâncias via NTFS Junctions ou Symlinks.

## 3. Arquitetura do Agente Local e Comunicação Segura

### 3.1 Gerenciamento Desacoplado de Subprocessos

O `servatorzd` opera sobre `DayZServer_x64.exe` (Windows) ou o binário Linux utilizando **supervisão desacoplada**:

* **Execução Destacada (*Detached*):** Cada instância é iniciada em um grupo de processos independente do processo pai. Ao iniciar, o `servatorzd` persiste no `servatorz.db` a tupla `(pid, pid_started_at, executable_path)`. Em um reinício do daemon, essa tupla é revalidada no SO para retomar o monitoramento sem derrubar jogadores conectados.
* **Isolamento de Recursos:** Aplicação de máscara de afinidade de CPU (*CPU Affinity Mask*) combinada aos parâmetros `-cpuCount=` e `-limitFPS=` por instância, prevenindo degradação cruzada de *tick rate*.
* **Três Canais de Observabilidade:**
  1. **BattlEye RCon (UDP):** Envio de comandos (`say -1`, `#lock`, `#shutdown`, `players`) e leitura de eventos/chat.
  2. **Steam Query Protocol (A2S UDP):** Leitura leve de status online, contagem de jogadores, mapa ativo e fila de entrada.
  3. **File Watchers (`fsnotify`):** Monitoramento contínuo em *tail* de `*.RPT`, `script_*.log` e `crash_*.log` dentro de `profiles/`, transmitido via WebSocket.
* **Fila Serializada do SteamCMD (Mutex):** Todas as chamadas ao SteamCMD passam por uma **Job Queue FIFO com trava exclusiva**, impedindo a corrupção concorrente de `appworkshop_221100.acf`. A saída (`stdout`/`stderr`) de cada job é enviada em tempo real para os clientes conectados.

### 3.2 Comunicação Segura (Control Plane para Agente Local)

* **Modelo Zero-Trust com Túnel de Saída (Padrão para Bare Metal / NAT / CGNAT):**
  * O `servatorzd` escuta exclusivamente em `127.0.0.1` (ou Unix Socket/Named Pipe para CLI local).
  * Estabelece túnel criptografado **de saída** via **Cloudflare Tunnel (`cloudflared`)**, **Tailscale** ou *Relay Server* próprio com WebSocket sobre mTLS.
  * Nenhuma porta administrativa HTTP/API é exposta no firewall local; apenas as portas UDP de jogo/query do DayZ ficam acessíveis publicamente.
* **Modelo Direto com Proxy Reverso (Alternativa para VPS Dedicada):**
  * **Caddy** ou **Nginx** realiza terminação TLS 1.3 na porta `443` com proxy reverso para o `servatorzd` local, aplicando *rate limiting* e proteção contra força bruta.
* **Autenticação, Autorização e Auditoria:**
  * **JWT** de curta duração (15 minutos) + **Refresh Token** em cookie `HttpOnly`, `Secure`, `SameSite=Strict`.
  * **API Keys com escopo** (`servatorz_sk_...`) para automação via CLI remota ou CI/CD.
  * **MFA (TOTP)** obrigatório para operações destrutivas (exclusão de instância, *wipe* de persistência).
  * **RBAC por instância:** Papéis `Owner`, `Admin`, `Moderator` e `Viewer`.
  * **Audit Log imutável:** Registro completo de ator, timestamp UTC, IP de origem, instância alvo e comando executado.

## 4. Orquestração de Multi-Instâncias

### 4.1 Estrutura de Diretórios e Depósito Central de Mods

Binários dedicados (`AppID 223350`), perfis, configurações e persistência permanecem isolados por instância, permitindo manter ambientes de *Staging* e *Produção* em versões distintas do DayZ. Os mods da Oficina (`AppID 221100`) ficam centralizados em `depot/` e são mapeados via **NTFS Junctions** (`mklink /J` no Windows) ou **Symlinks** (Linux).

```text
${SERVATORZ_DATA_DIR}/                 # Ex: C:\ServatorZ ou /var/lib/servatorz
├── bin/
│   ├── servatorzd.exe                 # Daemon principal
│   └── servatorz.exe                  # CLI administrativa
├── config/
│   ├── servatorz.toml                 # Configuração base do daemon
│   └── certs/                         # Certificados TLS / mTLS
├── data/
│   └── servatorz.db                   # Banco SQLite (modo WAL)
├── logs/
│   └── servatorzd.log                 # Logs estruturados JSON do daemon
├── steamcmd/
│   └── steamcmd.exe                   # Instalação única do SteamCMD
├── depot/                             # Depósito central compartilhado de Workshop
│   ├── staging/                       # Área temporária para download sem travar .pbo ativo
│   └── steamapps/
│       └── workshop/
│           └── content/221100/
│               ├── 1559212036/        # Ex: CF
│               └── 1564026768/        # Ex: Community-Online-Tools
└── instances/
    ├── inst_chernarus_prod/
    │   ├── server/                    # Binários dedicados isolados (AppID 223350)
    │   │   ├── DayZServer_x64.exe
    │   │   ├── keys/                  # Higienizada automaticamente (.bikey)
    │   │   ├── mpmissions/            # Contém storage_1/ (persistência isolada)
    │   │   ├── @1559212036 -> ../../../depot/.../1559212036 (Junction/Symlink)
    │   │   └── @1564026768 -> ../../../depot/.../1564026768 (Junction/Symlink)
    │   ├── profiles/                  # Logs (.RPT) e configurações JSON de mods
    │   ├── battleye/                  # BEServer_x64.cfg (isolado via -BEpath)
    │   ├── configs/
    │   │   ├── serverDZ.cfg
    │   │   └── launch_params.txt      # Arquivo -par= (contorna limite de CLI do SO)
    │   └── backups/                   # Snapshots pré-update de storage_1/
    └── inst_deerisle_staging/
        └── ...
```

### 4.2 Alocação Determinística de Portas de Rede

Como o motor do DayZ utiliza portas UDP adjacentes (`port`, `port + 1`, `port + 2`), o `servatorzd` aloca blocos espaçados (incremento padrão de `+100` por slot) e valida a disponibilidade do socket no SO antes do boot:

| Slot | Game Port (`-port`) | Steam Query (`steamQueryPort`) | BattlEye RCon (`RConPort`) | Política de Rede / Firewall |
| :--- | :--- | :--- | :--- | :--- |
| **Instância 0** | `2302` | `27016` | `2310` | UDP público em Game/Query; RCon restrito a `127.0.0.1` |
| **Instância 1** | `2402` | `27026` | `2410` | UDP público em Game/Query; RCon restrito a `127.0.0.1` |
| **Instância 2** | `2502` | `27036` | `2510` | UDP público em Game/Query; RCon restrito a `127.0.0.1` |

* **Segurança de RCon:** Sempre gravar `RConIP 127.0.0.1` no `BEServer_x64.cfg`.
* **Rotação do BattlEye:** O DayZ renomeia `BEServer_x64.cfg` para `BEServer_x64_active_XXXX.cfg` na inicialização. Antes de cada boot, o `servatorzd` remove arquivos `_active_` órfãos, regera `BEServer_x64.cfg` a partir do banco e passa `-BEpath="<caminho_absoluto>\battleye"`.

### 4.3 Parâmetros de Inicialização, Classificação de Mods e Chaves `.bikey`

* **Arquivo `-par=`:** Links de mods usam o padrão curto `@<workshop_id>` e todos os argumentos são gravados em `configs/launch_params.txt`. O comando final executado pelo SO é apenas:

```text
DayZServer_x64.exe -par="<caminho_absoluto>\configs\launch_params.txt"
```

* **Classificação de Mods:**
  * `client` ou `both`: incluídos em `-mod=@id1;@id2;...` em ordem estrita de `load_order ASC`.
  * `server`: incluídos exclusivamente em `-serverMod=@id3;@id4;...` em ordem de `load_order ASC` (não exigidos do cliente).
* **Sincronização Limpa de `.bikey`:** Em todo boot ou atualização:
  1. Remover todos os arquivos de `server/keys/` preservando obrigatoriamente `dayz.bikey`.
  2. Para cada mod habilitado com `mod_type IN ('client', 'both')` e `copy_keys = 1`, localizar pastas `Keys/` ou `Key/` (case-insensitive) e copiar os `.bikey` atualizados para `server/keys/`.

## 5. Fluxos de Deploy e Atualização Automática

### 5.1 Detecção Leve de Atualizações

* **Mods (Steam Web API):** Um *scheduler* envia periodicamente (padrão a cada 15 min) uma única requisição `POST` em lote para `https://api.steampowered.com/ISteamRemoteStorage/GetPublishedFileDetails/v1/` contendo todos os `workshop_id` ativos com `source = 'steam'`. Compara `time_updated` remoto com `local_updated_at` no SQLite e só aciona o SteamCMD quando há divergência.
* **Servidor DayZ (AppID `223350`):** Cronjob separado consulta o `buildid` via `steamcmd +login anonymous +app_info_print 223350 +quit` e compara com `appmanifest_223350.acf` de cada instância.
* **Autenticação SteamCMD para Workshop:** O download de mods do DayZ (`221100`) exige conta Steam proprietária do jogo. O `servatorzd` reutiliza a sessão em cache do SteamCMD e expõe fluxo interativo (via `servatorz steam auth` ou WebSocket no `servatorz-web`) para inserção de código Steam Guard caso o token expire.

### 5.2 Pipeline de Atualização Segura (Anti-Corrupção de Saves)

1. **Detecção e Enfileiramento:** Divergência registrada. Em modo `scheduled`, o job aguarda a janela de `restart_cron`; em `immediate` ou acionamento manual, entra na Job Queue FIFO do SteamCMD.
2. **Pré-Download em Staging (Zero Downtime Inicial):** Com o servidor online, o SteamCMD baixa mods atualizados em `depot/staging/` (`workshop_download_item 221100 <id> validate`), evitando falhas por *file lock* nos `.pbo` em leitura.
3. **Avisos Progressivos e Bloqueio (RCon):** Dispara avisos globais (`say -1`) conforme `shutdown_warn_mins` (ex.: 10m, 5m, 1m). A 60 segundos do reinício envia `#lock` e, nos últimos 10 segundos, desconecta jogadores remanescentes para forçar serialização imediata em `players.db`.
4. **Encerramento Gracioso com Watchdog:** Envia `#shutdown` via RCon e monitora o PID. Apenas se o processo permanecer congelado após `SERVATORZ_SHUTDOWN_TIMEOUT_SEC` (padrão `90s`) aplica encerramento forçado e emite alerta de shutdown anômalo.
5. **Snapshot de Persistência:** Com o processo encerrado e sem *locks*, compacta `mpmissions/<mission>/storage_1/` em `backups/pre_update_<timestamp>.zip`, respeitando a política de retenção (`backup_retention`).
6. **Aplicação, Promoção e Chaves:**
   * Aplica `app_update 223350` em `server/` caso haja update do core.
   * Promove os mods de `depot/staging/` para `depot/steamapps/workshop/content/221100/`.
   * Recria Junctions/Symlinks conforme `load_order`.
   * Higieniza `server/keys/` e copia os `.bikey` atualizados.
   * Regera `configs/launch_params.txt` e `battleye/BEServer_x64.cfg`.
7. **Inicialização e Health Check Pós-Boot:** Sobe o processo destacado, audita os logs `.RPT` nos primeiros 60 segundos buscando erros fatais (*Missing addon*, erro de sintaxe XML) e confirma resposta A2S + handshake RCon. Após 3 falhas consecutivas (*crash loop*), pausa o *auto-restart* e dispara alerta.

### 5.3 Fluxo de Deploy de Nova Instância (Do Zero)

1. Validar slug único, nome e pasta de missão.
2. Reservar próximo bloco livre de portas (`game_port`, `query_port`, `rcon_port`) em transação atômica no SQLite.
3. Provisionar a árvore de diretórios isolada (`server/`, `profiles/`, `battleye/`, `configs/`, `backups/`).
4. Enfileirar job `deploy` na fila serializada do SteamCMD (`app_update 223350 validate`).
5. Gerar `serverDZ.cfg`, `BEServer_x64.cfg` (com senha forte aleatória criptografada no banco) e `launch_params.txt`.
6. Marcar instância como `stopped` e pronta para configuração de mods e inicialização.

## 6. Convenções de CLI (`servatorzd` e `servatorz`)

A CLI segue o padrão **POSIX/GNU (`<binário> <recurso> <ação> [argumentos] [flags]`)**, com suporte nativo a automação via pipelines e scripts.

### 6.1 Regras de Entrada, Saída e Formatação

* **Canais de Saída:** Dados estruturados vão exclusivamente para `stdout`; logs de diagnóstico, barras de progresso e avisos vão para `stderr`.
* **Detecção de TTY:** Quando conectado a um terminal interativo, imprime tabelas formatadas; quando redirecionado ou com `--json`, emite JSON válido (ou NDJSON para comandos de *streaming* como `logs -f` e `steam queue watch`).
* **Operações Destrutivas:** Comandos como `instance delete` e `backup restore` exigem confirmação interativa em TTY ou flag explícita `--yes` em modo não-interativo.
* **Flags Globais (válidas em todos os subcomandos):**
  * `-c, --config <path>`: Caminho para `servatorz.toml`.
  * `--data-dir <path>`: Sobrescreve `SERVATORZ_DATA_DIR`.
  * `--api-url <url>`: Endpoint do daemon (padrão `http://127.0.0.1:8740`).
  * `--json`: Força saída em JSON/NDJSON estruturado.
  * `-q, --quiet`: Suprime saída informativa.
  * `--log-level <debug|info|warn|error>`: Nível de verbosidade em `stderr`.
  * `--version` / `-h, --help`: Exibe versão/commit e ajuda contextual.

### 6.2 Subcomandos do Daemon (`servatorzd`)

```bash
servatorzd run                         # Inicia o daemon em primeiro plano (usado por SCM/systemd)
servatorzd service install             # Registra ServatorZDaemon (Windows Service) ou servatorzd.service (Linux)
servatorzd service uninstall           # Remove o registro do serviço do SO
servatorzd service status              # Exibe estado do serviço e PID ativo
servatorzd doctor                      # Verifica permissões, SteamCMD, portas, SQLite WAL e espaço em disco
servatorzd migrate up                  # Aplica migrações pendentes no servatorz.db
servatorzd auth init-owner             # Cria o primeiro usuário Owner e gera segredo TOTP (MFA)
servatorzd auth create-key --name ci   # Gera API Key escopada (servatorz_sk_...) para automação
```

### 6.3 Subcomandos da CLI Administrativa (`servatorz`)

```bash
# Ciclo de vida de instâncias
servatorz instance list [--status running]
servatorz instance create <slug> --name "Chernarus #1" --mission dayzOffline.chernarusplus [--max-players 60]
servatorz instance inspect <slug> [--json]
servatorz instance start <slug>
servatorz instance stop <slug> [--warn-mins 5] [--force-after 90s]
servatorz instance restart <slug> [--reason "Manutenção programada"]
servatorz instance delete <slug> [--purge-files] --yes
servatorz instance logs <slug> [--type rpt|script|crash] [-f|--follow] [--lines 200]

# Gerenciamento de mods (Oficina Steam e Locais)
servatorz mod list <slug>
servatorz mod add <slug> <workshop_id> --type client|server|both [--order <n>] [--no-keys]
servatorz mod add-local <slug> <local_slug> --path <dir> --type server|client|both [--order <n>]
servatorz mod remove <slug> <workshop_id>
servatorz mod reorder <slug> --ids 1559212036,1564026768,1828439124
servatorz mod check [--slug <slug>]              # Consulta Steam Web API sem baixar
servatorz mod sync <slug> [--immediate]          # Enfileira atualização e aplica com restart seguro

# Backups e Persistência
servatorz backup create <slug> [--label pre_wipe]
servatorz backup list <slug>
servatorz backup restore <slug> <backup_id> --yes # Exige instância parada

# RCon e SteamCMD
servatorz rcon send <slug> "<comando>"           # Ex: servatorz rcon send inst_01 "players"
servatorz steam auth --user <steam_user>         # Fluxo interativo seguro para login + Steam Guard
servatorz steam queue list                       # Exibe jobs pendentes/em execução na fila FIFO
servatorz steam queue watch <job_id>             # Faz streaming de stdout/stderr do SteamCMD
```

### 6.4 Códigos de Saída Padronizados (*Exit Codes*)

| Código | Constante | Significado |
| :--- | :--- | :--- |
| `0` | `EXIT_OK` | Operação concluída com sucesso. |
| `1` | `EXIT_ERROR` | Erro interno ou falha inesperada. |
| `2` | `EXIT_USAGE` | Flags inválidas, argumentos ausentes ou erro de sintaxe CLI. |
| `3` | `EXIT_CONFIG` | Falha ao carregar `servatorz.toml`, variáveis `SERVATORZ_*` ou chave de criptografia ausente. |
| `4` | `EXIT_DAEMON_UNREACHABLE` | `servatorzd` offline ou falha de conexão com a API local/remota. |
| `5` | `EXIT_AUTH` | Token expirado, API Key inválida, MFA pendente ou permissão RBAC negada. |
| `6` | `EXIT_CONFLICT` | Recurso em conflito (slug duplicado, porta ocupada, instância já em execução). |
| `7` | `EXIT_STEAMCMD` | Falha no SteamCMD, Steam Guard requerido ou erro na Steam Web API. |
| `8` | `EXIT_SHUTDOWN_TIMEOUT` | Instância não respondeu ao `#shutdown` dentro do timeout de segurança. |

## 7. Variáveis de Ambiente Padronizadas (`SERVATORZ_*`)

### 7.1 Ordem de Precedência de Configuração

Todas as configurações do `servatorzd` e da CLI `servatorz` resolvem conflitos estritamente nesta ordem (da maior para a menor prioridade):

1. **Flags de linha de comando** (ex.: `--log-level debug`)
2. **Variáveis de ambiente** (`SERVATORZ_*`)
3. **Arquivo declarativo** (`${SERVATORZ_DATA_DIR}/config/servatorz.toml`)
4. **Valores padrão embutidos** (*built-in defaults*)

### 7.2 Catálogo de Variáveis de Ambiente

| Variável | Tipo | Padrão | Obrigatória | Sensível | Descrição |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Core e Diretórios** | | | | | |
| `SERVATORZ_ENV` | string | `production` | Não | Não | Ambiente de execução (`development` ou `production`). |
| `SERVATORZ_DATA_DIR` | path | `C:\ServatorZ` / `/var/lib/servatorz` | Não | Não | Diretório raiz de dados, banco, depósito e instâncias. |
| `SERVATORZ_CONFIG_FILE` | path | `${SERVATORZ_DATA_DIR}/config/servatorz.toml` | Não | Não | Caminho explícito para o arquivo de configuração. |
| `SERVATORZ_DB_PATH` | path | `${SERVATORZ_DATA_DIR}/data/servatorz.db` | Não | Não | Caminho do arquivo SQLite WAL. |
| `SERVATORZ_STEAMCMD_PATH` | path | `${SERVATORZ_DATA_DIR}/steamcmd/steamcmd.exe` | Não | Não | Caminho do binário do SteamCMD. |
| `SERVATORZ_DEPOT_DIR` | path | `${SERVATORZ_DATA_DIR}/depot` | Não | Não | Diretório do depósito compartilhado de mods da Oficina. |
| `SERVATORZ_INSTANCES_DIR` | path | `${SERVATORZ_DATA_DIR}/instances` | Não | Não | Diretório pai das instâncias isoladas. |
| **API, Rede e Portas** | | | | | |
| `SERVATORZ_API_BIND` | string | `127.0.0.1:8740` | Não | Não | Endereço/porta de escuta HTTP/WS do `servatorzd`. |
| `SERVATORZ_API_PUBLIC_URL` | url | *(vazio)* | Não | Não | URL pública externa (usada em CORS, cookies e links de alertas). |
| `SERVATORZ_CORS_ORIGINS` | csv | `http://localhost:5173` | Não | Não | Origens permitidas para o `servatorz-web`. |
| `SERVATORZ_TLS_CERT_FILE` | path | *(vazio)* | Não | Não | Certificado TLS (opcional quando não há proxy/túnel na frente). |
| `SERVATORZ_TLS_KEY_FILE` | path | *(vazio)* | Não | Sim | Chave privada TLS correspondente. |
| `SERVATORZ_PORT_BASE_GAME` | int | `2302` | Não | Não | Game Port inicial para alocação automática do Slot 0. |
| `SERVATORZ_PORT_BASE_QUERY` | int | `27016` | Não | Não | Steam Query Port inicial do Slot 0. |
| `SERVATORZ_PORT_BASE_RCON` | int | `2310` | Não | Não | BattlEye RCon Port inicial do Slot 0. |
| `SERVATORZ_PORT_STRIDE` | int | `100` | Não | Não | Incremento determinístico de portas entre slots de instâncias. |
| **Segurança e Criptografia** | | | | | |
| `SERVATORZ_MASTER_KEY` | hex(64) | *(nenhum)* | **Sim** | **Sim** | Chave mestra de 32 bytes (AES-256-GCM) para criptografar senhas RCon em repouso. |
| `SERVATORZ_JWT_SECRET` | string | *(nenhum)* | **Sim** | **Sim** | Segredo HMAC-SHA256 (mín. 32 bytes) para assinatura de tokens JWT. |
| `SERVATORZ_JWT_ACCESS_TTL` | duration | `15m` | Não | Não | Tempo de vida do Access Token JWT. |
| `SERVATORZ_JWT_REFRESH_TTL` | duration | `168h` | Não | Não | Tempo de vida do Refresh Token em cookie `HttpOnly`. |
| `SERVATORZ_CLI_API_KEY` | string | *(vazio)* | Não | **Sim** | Chave de autenticação usada pela CLI `servatorz` em acessos remotos/CI. |
| **SteamCMD e Workshop** | | | | | |
| `SERVATORZ_STEAM_USER` | string | *(vazio)* | Não\* | Não | Conta Steam proprietária do DayZ para download de mods (`AppID 221100`). |
| `SERVATORZ_STEAM_API_KEY` | string | *(vazio)* | Não | **Sim** | Chave opcional da Steam Web API para consultas ampliadas. |
| `SERVATORZ_MOD_CHECK_INTERVAL` | duration | `15m` | Não | Não | Intervalo do *watcher* em lote na Steam Web API. |
| `SERVATORZ_SERVER_CHECK_INTERVAL` | duration | `30m` | Não | Não | Intervalo de checagem de novo `buildid` do AppID `223350`. |
| **Watchdog, Backups e Observabilidade** | | | | | |
| `SERVATORZ_SHUTDOWN_TIMEOUT_SEC` | int | `90` | Não | Não | Tempo máximo de espera pelo `#shutdown` gracioso antes de forçar término. |
| `SERVATORZ_CRASH_LOOP_MAX` | int | `3` | Não | Não | Quedas consecutivas antes de pausar o *auto-restart* da instância. |
| `SERVATORZ_HEALTHCHECK_WINDOW_SEC` | int | `60` | Não | Não | Janela de inspeção inicial de `.RPT`, A2S e RCon após o boot. |
| `SERVATORZ_BACKUP_RETENTION_DEFAULT` | int | `15` | Não | Não | Quantidade padrão de snapshots de `storage_1/` mantidos por instância. |
| `SERVATORZ_DISCORD_WEBHOOK_URL` | url | *(vazio)* | Não | **Sim** | Webhook opcional para alertas de updates, *crash loops* e encerramentos anômalos. |
| `SERVATORZ_LOG_LEVEL` | string | `info` | Não | Não | Nível de log do daemon (`debug`, `info`, `warn`, `error`). |
| `SERVATORZ_LOG_FORMAT` | string | `json` | Não | Não | Formato de saída dos logs do daemon (`json` ou `console`). |

> \*`SERVATORZ_STEAM_USER` é obrigatória apenas quando há mods com `source = 'steam'`. A senha da conta Steam **nunca** deve ser armazenada em variável de ambiente; utilize o cache de sessão autenticado via `servatorz steam auth`.

### 7.3 Exemplo de Arquivo `.env.example`

```ini
# === Core ===
SERVATORZ_ENV=production
SERVATORZ_DATA_DIR=C:\ServatorZ
SERVATORZ_LOG_LEVEL=info
SERVATORZ_LOG_FORMAT=json

# === API & Rede (Zero-Trust Local Bind) ===
SERVATORZ_API_BIND=127.0.0.1:8740
SERVATORZ_API_PUBLIC_URL=https://servatorz.seudominio.com
SERVATORZ_CORS_ORIGINS=https://servatorz.seudominio.com
SERVATORZ_PORT_BASE_GAME=2302
SERVATORZ_PORT_BASE_QUERY=27016
SERVATORZ_PORT_BASE_RCON=2310
SERVATORZ_PORT_STRIDE=100

# === Segurança (Gerar com CSPRNG antes do primeiro boot) ===
SERVATORZ_MASTER_KEY=REPLACE_WITH_64_HEX_CHARS_32_BYTES
SERVATORZ_JWT_SECRET=REPLACE_WITH_MIN_32_BYTES_RANDOM_SECRET

# === Steam & Automação ===
SERVATORZ_STEAM_USER=seu_usuario_steam
SERVATORZ_MOD_CHECK_INTERVAL=15m
SERVATORZ_SERVER_CHECK_INTERVAL=30m
SERVATORZ_SHUTDOWN_TIMEOUT_SEC=90
SERVATORZ_CRASH_LOOP_MAX=3
SERVATORZ_BACKUP_RETENTION_DEFAULT=15
SERVATORZ_DISCORD_WEBHOOK_URL=
```

## 8. Modelagem de Dados

### 8.1 Esquema Relacional (`servatorz.db` — SQLite WAL)

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

-- Instâncias individuais de servidores DayZ
CREATE TABLE instances (
    id                  TEXT PRIMARY KEY,              -- Slug único (ex: "inst_chernarus_prod")
    name                TEXT NOT NULL,
    status              TEXT NOT NULL DEFAULT 'stopped', -- stopped | starting | running | stopping | updating | crashed
    desired_state       TEXT NOT NULL DEFAULT 'stopped', -- running | stopped (para auto-recovery)
    pid                 INTEGER,
    pid_started_at      INTEGER,                       -- Epoch ms para validação segura do processo

    -- Caminhos isolados
    root_path           TEXT NOT NULL UNIQUE,
    mission_folder      TEXT NOT NULL DEFAULT 'dayzOffline.chernarusplus',

    -- Rede (unicidade garantida pelo banco)
    game_port           INTEGER NOT NULL UNIQUE,
    query_port          INTEGER NOT NULL UNIQUE,
    rcon_port           INTEGER NOT NULL UNIQUE,
    rcon_password_enc   TEXT NOT NULL,                 -- Criptografado via AES-256-GCM (SERVATORZ_MASTER_KEY)

    -- Parâmetros de execução e recursos
    max_players         INTEGER NOT NULL DEFAULT 60,
    cpu_count           INTEGER DEFAULT 4,
    limit_fps           INTEGER DEFAULT 200,
    cpu_affinity_mask   TEXT,                          -- Ex: "0x0F"
    extra_cli_flags     TEXT DEFAULT '-dologs -adminlog -netlog -freezecheck',

    -- Políticas de automação
    server_build_id     TEXT,
    auto_update_server  INTEGER NOT NULL DEFAULT 0,    -- 0 = manual, 1 = automático
    auto_update_mods    INTEGER NOT NULL DEFAULT 1,
    update_mode         TEXT NOT NULL DEFAULT 'scheduled', -- immediate | scheduled | manual
    restart_cron        TEXT DEFAULT '0 */6 * * *',
    shutdown_warn_mins  INTEGER NOT NULL DEFAULT 10,
    backup_before_upd   INTEGER NOT NULL DEFAULT 1,
    backup_retention    INTEGER NOT NULL DEFAULT 15,

    created_at          DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at          DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- Catálogo centralizado de mods (Depósito Compartilhado)
CREATE TABLE mods (
    workshop_id         TEXT PRIMARY KEY,              -- ID Steam (ex: "1559212036") ou "local_<slug>"
    name                TEXT NOT NULL,
    source              TEXT NOT NULL DEFAULT 'steam', -- steam | local
    local_path          TEXT NOT NULL,
    size_bytes          INTEGER DEFAULT 0,
    local_updated_at    INTEGER DEFAULT 0,             -- Unix timestamp instalado no depot
    remote_updated_at   INTEGER DEFAULT 0,             -- Unix timestamp da Steam Web API
    bikey_files_json    TEXT DEFAULT '[]',             -- Cache dos .bikey encontrados
    last_checked_at     DATETIME
);

-- Relação N:N entre Instâncias e Mods (ordem e classificação)
CREATE TABLE instance_mods (
    instance_id         TEXT NOT NULL,
    workshop_id         TEXT NOT NULL,
    mod_type            TEXT NOT NULL CHECK (mod_type IN ('client', 'server', 'both')),
    load_order          INTEGER NOT NULL,              -- Ordem exata em -mod= e -serverMod=
    enabled             INTEGER NOT NULL DEFAULT 1,
    copy_keys           INTEGER NOT NULL DEFAULT 1,    -- Controla cópia de .bikey para server/keys/
    auto_update         INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (instance_id, workshop_id),
    FOREIGN KEY (instance_id) REFERENCES instances(id) ON DELETE CASCADE,
    FOREIGN KEY (workshop_id) REFERENCES mods(workshop_id) ON DELETE RESTRICT
);

CREATE INDEX idx_instance_mods_order ON instance_mods (instance_id, mod_type, load_order);

-- Fila serializada e histórico de deploys / atualizações
CREATE TABLE jobs (
    id                  TEXT PRIMARY KEY,
    instance_id         TEXT,                          -- NULL para jobs globais do Depot
    job_type            TEXT NOT NULL,                 -- deploy | update_server | update_mods | backup | restart
    status              TEXT NOT NULL DEFAULT 'queued', -- queued | running | completed | failed
    payload_json        TEXT,
    error_message       TEXT,
    started_at          DATETIME,
    finished_at         DATETIME,
    FOREIGN KEY (instance_id) REFERENCES instances(id) ON DELETE SET NULL
);

-- Registro imutável de auditoria administrativa
CREATE TABLE audit_logs (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_id            TEXT NOT NULL,                 -- Usuário ou API Key ID
    actor_ip            TEXT NOT NULL,
    instance_id         TEXT,
    action              TEXT NOT NULL,                 -- Ex: "instance.restart", "mod.reorder", "rcon.send"
    metadata_json       TEXT DEFAULT '{}',
    created_at          DATETIME DEFAULT CURRENT_TIMESTAMP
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
    "pid": 14820,
    "pid_started_at": 1795462100000,
    "server_build_id": "16492811"
  },
  "paths": {
    "root": "C:\\ServatorZ\\instances\\inst_chernarus_prod",
    "server_bin": "server\\DayZServer_x64.exe",
    "profiles": "profiles",
    "battleye": "battleye",
    "mission": "dayzOffline.chernarusplus"
  },
  "network": {
    "game_port": 2302,
    "query_port": 27016,
    "rcon_port": 2310,
    "rcon_bind_ip": "127.0.0.1"
  },
  "resources": {
    "max_players": 60,
    "cpu_count": 4,
    "limit_fps": 200,
    "cpu_affinity_mask": "0x0F",
    "extra_flags": ["-dologs", "-adminlog", "-netlog", "-freezecheck"]
  },
  "automation": {
    "auto_update_server": false,
    "auto_update_mods": true,
    "update_mode": "scheduled",
    "restart_cron": "0 */6 * * *",
    "shutdown_warning_minutes": 10,
    "backup_before_update": true,
    "backup_retention_count": 15
  },
  "mods": [
    {
      "workshop_id": "1559212036",
      "name": "CF",
      "source": "steam",
      "type": "client",
      "load_order": 1,
      "enabled": true,
      "copy_keys": true,
      "auto_update": true,
      "sync_status": "up_to_date",
      "local_updated_at": 1731004800,
      "remote_updated_at": 1731004800
    },
    {
      "workshop_id": "1564026768",
      "name": "Community-Online-Tools",
      "source": "steam",
      "type": "client",
      "load_order": 2,
      "enabled": true,
      "copy_keys": true,
      "auto_update": true,
      "sync_status": "update_available",
      "local_updated_at": 1730120000,
      "remote_updated_at": 1732400000
    },
    {
      "workshop_id": "local_server_tweaks",
      "name": "Server-Side Tuning Module",
      "source": "local",
      "type": "server",
      "load_order": 1,
      "enabled": true,
      "copy_keys": false,
      "auto_update": false,
      "sync_status": "local_managed"
    }
  ]
}
```

## 9. Regras e Invariantes para Agentes de IA (Implementation Guardrails)

Qualquer código gerado ou revisado para o projeto **ServatorZ** deve respeitar rigorosamente estas regras:

* **MUST (Obrigatório):**
  * Iniciar `DayZServer_x64.exe` em processo destacado (*detached*) e revalidar a tupla `(pid, pid_started_at, executable_path)` antes de enviar qualquer sinal ao SO.
  * Serializar todas as chamadas ao SteamCMD por meio de uma única Job Queue FIFO com Mutex.
  * Compilar argumentos em `configs/launch_params.txt` e iniciar a instância via `-par=`.
  * Executar `#lock` e `#shutdown` via BattlEye RCon antes de qualquer backup ou atualização, respeitando `SERVATORZ_SHUTDOWN_TIMEOUT_SEC`.
  * Ignorar mods com `source = 'local'` nas consultas à Steam Web API e nos jobs de download do SteamCMD.
  * Seguir estritamente a precedência `CLI Flags > SERVATORZ_* > servatorz.toml > Defaults` e mascarar todas as variáveis marcadas como sensíveis (`SERVATORZ_MASTER_KEY`, `SERVATORZ_JWT_SECRET`, `SERVATORZ_CLI_API_KEY`, `SERVATORZ_STEAM_API_KEY`, `SERVATORZ_DISCORD_WEBHOOK_URL`) em logs e saídas do `servatorzd doctor`.
  * Retornar os *Exit Codes* padronizados (`0` a `8`) na CLI `servatorz` e separar dados (`stdout`) de logs (`stderr`).
  * Registrar toda mutação administrativa na tabela `audit_logs`.
* **MUST NOT (Proibido):**
  * Nunca encerrar uma instância DayZ com `SIGKILL` ou `TerminateProcess` antes de esgotar o timeout de encerramento gracioso via RCon.
  * Nunca remover `dayz.bikey` durante a higienização da pasta `server/keys/`.
  * Nunca incluir mods `mod_type = 'server'` dentro de `-mod=` nem copiar suas chaves `.bikey` sem configuração explícita.
  * Nunca armazenar senha da conta Steam em arquivos de configuração ou variáveis de ambiente.
  * Nunca expor `RConIP 0.0.0.0` nem retornar `rcon_password_enc` ou senhas descriptografadas na API REST.
  * Nunca sobrescrever arquivos `.pbo` diretamente no `depot/` enquanto alguma instância estiver em execução utilizando aqueles arquivos.