# Especificação Arquitetural: DayZ Server Manager (Multi-Instância)

> **Propósito deste documento:** Especificação técnica canônica (Source of Truth) para planejamento, desenvolvimento e auditoria assistida por IA de um sistema de gerenciamento local e remoto de servidores dedicados DayZ (SteamCMD).

---

## 1. Visão Geral e Princípios Arquiteturais

O sistema adota a separação estrita entre o **Plano de Controle Remoto** (Interface Web) e o **Plano de Execução Local** (Agente Daemon na máquina Bare Metal ou VPS dedicada).

### 1.1 Stack Tecnológica Recomendada
* **Agente Local (Daemon):** **Go (Golang)** — binário único compilado, consumo inferior a 40 MB de RAM, concorrência nativa (goroutines) para gerenciar filas do SteamCMD, sockets UDP e *streaming* de logs. *(Alternativa viável: Node.js com TypeScript para unificação de linguagem).*
* **Interface Web (Control Plane):** SPA responsiva em **React + TypeScript** (ou Vue 3) comunicando-se via API REST (CRUD e comandos) e **WebSockets (WSS)** (console em tempo real, saída do SteamCMD e telemetria de CPU/RAM/jogadores).
* **Banco de Dados Local:** **SQLite em modo WAL** (*Write-Ahead Logging*) embarcado no Agente, eliminando a necessidade de um SGBD externo no host de jogos.

### 1.2 Requisitos Não-Funcionais Críticos
1. **Sobrevivência a reinícios do Agente:** Os processos do DayZ não podem encerrar quando o Agente é atualizado ou reiniciado.
2. **Isolamento completo por instância:** Falhas, atualizações de binários, saves e configurações de uma instância não podem afetar outras instâncias no mesmo host.
3. **Integridade de persistência:** Nenhum processo DayZ deve ser encerrado abruptamente antes de tentar desligamento gracioso via RCon.
4. **Deduplicação de armazenamento:** Mods da Oficina Steam devem ser baixados uma única vez em um depósito central e vinculados às instâncias via links simbólicos/junctions.

---

## 2. Arquitetura do Agente Local e Comunicação Segura

### 2.1 Gerenciamento Desacoplado de Subprocessos
O Agente gerencia `DayZServer_x64.exe` (Windows) ou o binário Linux utilizando **supervisão desacoplada**:

* **Execução Destacada (*Detached*):** Cada servidor é iniciado em um grupo de processos independente do processo pai. Ao iniciar, o Agente persiste no SQLite a tupla `(pid, pid_started_at, executable_path)`. Se o Agente reiniciar, ele revalida essa tupla no SO e retoma o monitoramento sem derrubar os servidores ativos.
* **Isolamento de Recursos:** Aplicação de afinidade de CPU (*CPU Affinity Mask* do SO) combinada aos parâmetros `-cpuCount=` e `-limitFPS=` por instância para evitar que picos de IA ou *spawn* de loot degradem o *tick rate* de servidores vizinhos.
* **Três Canais de Observabilidade:**
  1. **BattlEye RCon (UDP):** Envio de comandos (`say -1`, `#lock`, `#shutdown`, `players`) e leitura de chat/eventos administrativos.
  2. **Steam Query Protocol (A2S UDP):** Coleta leve de status online, contagem de jogadores, mapa ativo e fila de espera.
  3. **File Watchers (`fsnotify`):** Monitoramento contínuo em modo *tail* de `*.RPT`, `script_*.log` e `crash_*.log` no diretório `profiles/`, com transmissão em tempo real via WebSocket.
* **Fila Serializada do SteamCMD (Mutex):** Todas as operações de download/atualização passam por uma **Job Queue FIFO com trava exclusiva**. Executar múltiplas instâncias simultâneas do SteamCMD no mesmo diretório corrompe o manifesto da Oficina (`appworkshop_221100.acf`). A saída (`stdout`/`stderr`) de cada job é transmitida em tempo real para a UI.

### 2.2 Comunicação Segura (Interface Web Remota <-> Agente Local)
* **Modelo Zero-Trust com Túnel de Saída (Padrão para Bare Metal / NAT / CGNAT):**
  * O Agente escuta estritamente em `127.0.0.1`.
  * Estabelece conexão criptografada **de saída** via **Cloudflare Tunnel (`cloudflared`)**, **Tailscale** ou *Relay Server* próprio usando WebSocket sobre mTLS.
  * Nenhuma porta administrativa HTTP/API é exposta no firewall local; apenas as portas UDP de jogo/query do DayZ ficam abertas ao público.
* **Modelo Direto com Proxy Reverso (Alternativa para VPS Dedicada):**
  * **Caddy** ou **Nginx** realiza terminação TLS 1.3 na porta `443` com proxy reverso para o Agente local, protegido por *rate limiting* e mitigação de força bruta.
* **Autenticação, Autorização e Auditoria:**
  * **JWT** de curta duração (15 minutos) + **Refresh Token** em cookie `HttpOnly`, `Secure`, `SameSite=Strict`.
  * **MFA (TOTP)** obrigatório para ações destrutivas (exclusão de instância, *wipe* de persistência).
  * **RBAC por instância:** Perfis `Owner`, `Admin`, `Moderator` e `Viewer`.
  * **Audit Log imutável:** Registro obrigatório de usuário, timestamp, IP de origem, instância alvo e ação/comando executado.

---

## 3. Orquestração de Multi-Instâncias

### 3.1 Estrutura de Diretórios e Depósito Central de Mods
Binários do servidor (`AppID 223350`), perfis, configurações e persistência ficam isolados por instância (permitindo versões distintas entre *Staging* e *Produção*), enquanto os mods (`AppID 221100`) ficam centralizados em `depot/` e são mapeados via **NTFS Junctions** (`mklink /J` no Windows) ou **Symlinks** (Linux).

```text
/dayz-manager/
├── agent/
│   ├── manager-daemon.exe          # Binário principal do Agente Local
│   ├── manager.db                  # Banco SQLite (modo WAL)
│   └── certs/                      # Certificados TLS / mTLS
├── steamcmd/
│   └── steamcmd.exe                # Instalação única do SteamCMD
├── depot/                          # Depósito central compartilhado de Workshop
│   ├── staging/                    # Área temporária para download sem travar .pbo em uso
│   └── steamapps/
│       └── workshop/
│           └── content/221100/
│               ├── 1559212036/     # Ex: CF
│               └── 1564026768/     # Ex: Community-Online-Tools
└── instances/
    ├── inst_chernarus_prod/
    │   ├── server/                 # Binários dedicados isolados (AppID 223350)
    │   │   ├── DayZServer_x64.exe
    │   │   ├── keys/               # Higienizada automaticamente (.bikey)
    │   │   ├── mpmissions/         # Contém storage_1/ (persistência isolada)
    │   │   ├── @1559212036 -> ../../depot/.../1559212036 (Junction/Symlink)
    │   │   └── @1564026768 -> ../../depot/.../1564026768 (Junction/Symlink)
    │   ├── profiles/               # Logs (.RPT) e configurações JSON de mods
    │   ├── battleye/               # BEServer_x64.cfg (isolado via -BEpath)
    │   ├── configs/
    │   │   ├── serverDZ.cfg
    │   │   └── launch_params.txt   # Arquivo -par= (evita limite de caracteres do CLI)
    │   └── backups/                # Snapshots pré-update de storage_1/
    └── inst_deerisle_staging/
        └── ...
```

### 3.2 Alocação Determinística de Portas de Rede
O motor do DayZ utiliza portas UDP adjacentes à porta principal (`port`, `port + 1`, `port + 2`). O Agente aloca blocos espaçados (incremento de `+100` ou `+10` por slot) e valida disponibilidade de socket no SO antes do boot:

| Slot | Game Port (`-port`) | Steam Query (`steamQueryPort`) | BattlEye RCon (`RConPort`) | Política de Rede / Firewall |
| :--- | :--- | :--- | :--- | :--- |
| **Instância 0** | `2302` | `27016` | `2310` | UDP público em Game/Query; RCon restrito a `127.0.0.1` |
| **Instância 1** | `2402` | `27026` | `2410` | UDP público em Game/Query; RCon restrito a `127.0.0.1` |
| **Instância 2** | `2502` | `27036` | `2510` | UDP público em Game/Query; RCon restrito a `127.0.0.1` |

* **Segurança de RCon:** Sempre configurar `RConIP 127.0.0.1` no `BEServer_x64.cfg`. Toda interação remota deve passar pela API autenticada do Agente.
* **Rotação do BattlEye:** O servidor DayZ renomeia `BEServer_x64.cfg` para `BEServer_x64_active_XXXX.cfg` ao iniciar. Antes de cada boot, o Agente deve remover arquivos `_active_` órfãos e regerar `BEServer_x64.cfg` a partir do banco, passando `-BEpath="<caminho_absoluto>\battleye"`.

### 3.3 Parâmetros de Inicialização, Classificação de Mods e Chaves `.bikey`
* **Arquivo `-par=`:** Para contornar o limite de tamanho de linha de comando do Windows, os links de mods usam o padrão curto `@<workshop_id>` e todos os argumentos são gravados em `configs/launch_params.txt`. O comando final executado pelo SO é apenas:
  `DayZServer_x64.exe -par="<caminho_absoluto>\configs\launch_params.txt"`
* **Classificação de Mods:**
  * `client` ou `both` -> adicionados em `-mod=@id1;@id2;...` ordenados estritamente por `load_order ASC`.
  * `server` -> adicionados exclusivamente em `-serverMod=@id3;@id4;...` ordenados por `load_order ASC` (não exigidos pelo cliente).
* **Sincronização Limpa de `.bikey`:** Em todo boot ou atualização:
  1. Limpar `server/keys/` preservando obrigatoriamente `dayz.bikey`.
  2. Para cada mod habilitado com `mod_type IN ('client', 'both')` e `copy_keys = 1`, varrer diretórios `Keys/` e `Key/` (case-insensitive) e copiar os `.bikey` encontrados para `server/keys/`.

---

## 4. Fluxos de Deploy e Atualização Automática

### 4.1 Detecção Leve de Atualizações
* **Mods (Steam Web API):** Um *scheduler* executa a cada 10–15 minutos uma única chamada `POST` em lote para `https://api.steampowered.com/ISteamRemoteStorage/GetPublishedFileDetails/v1/` com todos os `workshop_id` ativos de `source = 'steam'`. Compara `time_updated` remoto com `local_updated_at` no SQLite. Só aciona o SteamCMD se houver divergência.
* **Servidor DayZ (AppID `223350`):** Cronjob periódico consulta `buildid` via `steamcmd +login anonymous +app_info_print 223350 +quit` e compara com `appmanifest_223350.acf` da instância.
* **Autenticação SteamCMD para Workshop:** Baixar mods do DayZ (`221100`) requer conta Steam proprietária do jogo (login anônimo falha). O Agente mantém o cache de sessão do SteamCMD e disponibiliza prompt interativo via WebSocket para inserção de código Steam Guard em caso de expiração.

### 4.2 Pipeline de Atualização Segura (Anti-Corrupção de Saves)
1. **Detecção e Enfileiramento:** Divergência detectada. Se `update_mode = 'scheduled'`, aguarda janela do `restart_cron`; se `'immediate'` ou acionamento manual, entra na Job Queue FIFO do SteamCMD.
2. **Pré-Download em Staging (Zero Downtime Inicial):** Com o servidor online, o SteamCMD baixa os mods atualizados para `depot/staging/` (`workshop_download_item 221100 <id> validate`), evitando colisão de *file lock* em arquivos `.pbo` em leitura.
3. **Avisos e Bloqueio de Entrada (RCon):** Dispara avisos globais (`say -1`) conforme `shutdown_warning_minutes` (ex.: 10m, 5m, 1m). A 60s do encerramento envia `#lock`; nos últimos 10s desconecta jogadores remanescentes para forçar serialização imediata no `players.db`.
4. **Encerramento Gracioso com Watchdog:** Envia `#shutdown` via RCon e aguarda término limpo do PID (permitindo descarga completa de `storage_1/`). Apenas após *timeout* de segurança (ex.: 90 segundos) aplica encerramento forçado e emite alerta crítico de shutdown anômalo.
5. **Snapshot Automático de Persistência:** Com o processo encerrado e sem *locks*, compacta `mpmissions/<mission>/storage_1/` em `backups/pre_update_<timestamp>.zip`, respeitando política de retenção (`backup_retention_count`).
6. **Aplicação, Promoção e Chaves:**
   * Se houver update de binário: executa `app_update 223350` na pasta `server/` da instância.
   * Promove os mods de `depot/staging/` para `depot/steamapps/workshop/content/221100/`.
   * Recria Junctions/Symlinks na pasta `server/` conforme `load_order`.
   * Higieniza `server/keys/` e copia `.bikey` atualizados.
   * Regera `configs/launch_params.txt` e `battleye/BEServer_x64.cfg`.
7. **Inicialização e Health Check Pós-Boot:** Sobe o processo destacado, inspeciona logs `.RPT` nos primeiros 60 segundos procurando erros fatais (*Missing addon*, erro de sintaxe XML) e confirma disponibilidade via A2S e RCon. Em caso de *crash loop* (3 quedas consecutivas), pausa o *auto-restart* e dispara alerta (UI/Webhook Discord).

### 4.3 Fluxo de Deploy de Nova Instância (Do Zero)
1. Validar nome, slug único e missão selecionada.
2. Reservar o próximo bloco livre de portas (`game_port`, `query_port`, `rcon_port`) em transação SQLite.
3. Provisionar a árvore de diretórios isolada (`server/`, `profiles/`, `battleye/`, `configs/`, `backups/`).
4. Enfileirar job `deploy` na fila do SteamCMD: `app_update 223350 validate` direcionado à pasta `server/` da nova instância.
5. Gerar `serverDZ.cfg`, `BEServer_x64.cfg` (com senha forte gerada e salva criptografada) e `launch_params.txt` a partir de templates parametrizados.
6. Atualizar status para `stopped` e disponibilizar a instância para adição de mods e inicialização.

---

## 5. Modelagem de Dados

### 5.1 Esquema Relacional (SQLite - Modo WAL)

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

-- Instâncias individuais de servidores DayZ
CREATE TABLE instances (
    id                  TEXT PRIMARY KEY,              -- UUID v4 ou slug (ex: "inst_chernarus_prod")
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
    rcon_password_enc   TEXT NOT NULL,                 -- Criptografado em repouso (AES-256-GCM)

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
    bikey_files_json    TEXT DEFAULT '[]',             -- Lista em cache dos .bikey encontrados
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
```

### 5.2 Contrato JSON Canônico (API REST e Exportação de Instância)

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
    "root": "C:\\dayz-manager\\instances\\inst_chernarus_prod",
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

---

## 6. Regras e Invariantes para Agentes de IA (Implementation Guardrails)

Ao implementar qualquer módulo deste sistema, respeite estritamente as seguintes invariantes:

* **MUST (Obrigatório):**
  * Utilizar `exec` destacado (process group independente) para iniciar `DayZServer_x64.exe` e validar `pid` + `pid_started_at` antes de enviar sinais ao SO.
  * Serializar todas as chamadas ao `steamcmd` por meio de fila única com Mutex.
  * Gerar `configs/launch_params.txt` e iniciar o servidor usando `-par=` em vez de concatenar dezenas de mods diretamente no shell.
  * Executar `#lock` e `#shutdown` via BattlEye RCon antes de qualquer operação de update ou reinício, aguardando saída limpa do processo antes do backup de `storage_1/`.
  * Ignorar mods com `source = 'local'` durante consultas à Steam Web API e execuções do SteamCMD.
  * Armazenar `rcon_password_enc` criptografado com AES-256-GCM e nunca retornar senhas em texto claro nas respostas da API REST.
* **MUST NOT (Proibido):**
  * Nunca encerrar o servidor DayZ diretamente com `SIGKILL` / `TerminateProcess` sem antes esgotar o timeout do shutdown gracioso via RCon.
  * Nunca remover `dayz.bikey` durante a rotina de limpeza da pasta `server/keys/`.
  * Nunca incluir mods com `mod_type = 'server'` dentro do parâmetro `-mod=` nem copiar suas chaves `.bikey` sem instrução explícita.
  * Nunca expor a porta RCon em `0.0.0.0` por padrão.
  * Nunca realizar *overwrite* direto de mods no `depot/` enquanto uma instância estiver em execução usando aqueles arquivos `.pbo`.