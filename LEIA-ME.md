<p align="center">
<img width="600"   alt="ToxicLoopZ" src="https://github.com/user-attachments/assets/68241dd6-b071-47b5-b164-b2674f5d1f86" />

**Gerenciador profissional de servidores DayZ para Windows — binário único em Go, interface web PWA embutida, isolamento de processos e editor completo da Central Economy.**

![Versão](https://img.shields.io/badge/vers%C3%A3o-v1.0.0--alpha.4-b91c1c?style=flat-square)
![Go](https://img.shields.io/badge/Go-CGO__ENABLED%3D0-00ADD8?style=flat-square&logo=go&logoColor=white)
![React](https://img.shields.io/badge/React%20%2B%20TypeScript-Vite%20PWA-61DAFB?style=flat-square&logo=react&logoColor=black)
![SQLite](https://img.shields.io/badge/SQLite-WAL%20%2B%20sqlc-003B57?style=flat-square&logo=sqlite&logoColor=white)
![Plataforma](https://img.shields.io/badge/Windows-Service%20%7C%20NTFS-0078D6?style=flat-square&logo=windows&logoColor=white)
![Licença](https://img.shields.io/badge/Licen%C3%A7a-Todos%20os%20direitos%20reservados-334155?style=flat-square)

---

## Sobre o Projeto

O **ToxicLoopZ** é um sistema de gerenciamento operacional e de conteúdo para servidores dedicados de **DayZ** em ambientes Windows. Ele combina um serviço nativo (`ToxicLoopZDaemon` / `ordd.exe`), uma ferramenta de linha de comando (`ord.exe`) e um painel web responsivo embutido diretamente no executável — sem exigir servidores web externos ou bancos de dados adicionais.

Projetado com foco em **estabilidade de produção, segurança operacional e baixo consumo de recursos**, o ToxicLoopZ garante que atualizações, reinícios do daemon, operações na fila do SteamCMD ou edições de configuração nunca derrubem instâncias `DayZServer_x64.exe` em execução.

---

## Principais Funcionalidades

### Operação e Ciclo de Vida de Instâncias
* **Isolamento estrito de processos:** parar, atualizar ou reiniciar o serviço `ToxicLoopZDaemon` (`restart-self`) mantém todos os processos `DayZServer_x64.exe` ativos online.
* **Controle assíncrono e resiliente:** operações de `start`, `stop` e `restart` executam via fila de jobs (`202 Accepted`), com suporte a `PRESHUTDOWN` do Windows (preservando `desired_state` no reboot do host) e prazo duro de encerramento do daemon para evitar travamentos em `STOP_PENDING`.
* **Monitoramento e RCon em tempo real:** broker BattlEye RCon persistente, sondas A2S/liveness, console e stream de logs (`RPT`/`ADM`) via WebSocket e HTTP (`follow=1`), além de alertas via Discord.
* **Configuração segura de instâncias:** edição atômica de `configs/serverDZ.cfg`, seleção exclusiva e protegida do diretório de missão (`mpmissions`), backups agendados em streaming com verificação SHA-256, wipes reversíveis e assistente de migração do Omega Manager.
* **Diagnóstico integrado (`ordd doctor`):** verifica chave mestra (DPAPI), migrações SQLite, integridade da cadeia de auditoria, SteamCMD, ACLs, disco, subsistemas, *junctions* NTFS e conflitos em `messages.xml`.

### Gestão de Mods, Depósito e SteamCMD
* **Depósito versionado com *junctions* NTFS:** gerenciamento centralizado de mods do Steam Workshop e mods locais com links `@<NomeDoMod>`, reconstrução sob demanda (**Recriar Links** / `ord instance relink`) e remoção individual ou em massa com proteção contra exclusão em instâncias ativas.
* **Fila SteamCMD e reparo seguro:** downloads em lote, modo **Reparar** (`validate`) com publicação imutável sob trava do supervisor, console de acompanhamento em tempo real e pré-checagens na UI antes de aplicar atualizações (status da fila SteamCMD, saúde RCon e espaço livre em disco).
* **Importação controlada de mods locais:** restrita exclusivamente a subdiretórios validados dentro de `<ORD_DATA_DIR>\imports\`, com proteção contra *path traversal* e *symlinks* externos.

### Editor Completo da Central Economy (CE)
* **Fluxo seguro em rascunho (*draft*):** todas as edições ocorrem em rascunho isolado e só chegam a `mpmissions/` na publicação, com validação prévia, diff unificado, backup versionado e escrita atômica — sem nunca apagar `storage_1/data/types.bin` automaticamente.
* **Saúde da Economia em *streaming*:** cruza `types.xml`, `mapgroupproto.xml`, `mapgrouppos.xml`, `events.xml`, `cfgspawnabletypes.xml`, `cfgrandompresets.xml` e `areaflags.map` (leitura binária via `io.ReaderAt`) mantendo baixo consumo de memória, detectando loot morto, sobrecarga e raridade efetiva.
* **Ferramentas estruturadas de CE:** Validador interativo com autofix (`xmlpatch` preservando formatação e comentários byte a byte) e marcação de pendentes, Definições (`cfglimitsdefinition*.xml`) com *Find usages*, gestão de `cfgeconomycore.xml` + **Type Splitter**, Clima (`cfgweather.xml`), Configs da Missão, Loadouts, Spawns e Territórios sobre mapa interativo (`Leaflet CRS.Simple`).

### Segurança, RBAC, Auditoria e Acesso Remoto (PWA)
* **Autenticação e MFA:** senhas protegidas com **Argon2id**, autenticação em dois fatores (**TOTP**) obrigatória para ações críticas/destrutivas e sessões web mantidas apenas em memória (expiram ao fechar o navegador ou reiniciar o daemon).
* **RBAC granular:** papéis `Viewer`, `Moderator`, `Admin` e `Owner` com escopo global e por instância, filtro de visibilidade de jobs e redação automática de IPv4, IPv6 e GUIDs para `Viewer` no console WebSocket e nos logs REST.
* **Auditoria à prova de adulteração:** tabela `audit_logs` encadeada e assinada com **HMAC-SHA256** (chave derivada da `master_key` via HKDF), validada por `audit.Verify` e `ordd doctor`, com política estrita de zero vazamento de segredos.
* **Endurecimento de host e rede:** variáveis `ORD_*` filtradas do ambiente de processos filhos, credenciais Steam enviadas apenas via `stdin`, suporte nativo a **Cloudflare Tunnel** (`ORD_TRUSTED_PROXY=cloudflare`) + **Cloudflare Access**, timeouts HTTP e limites concorrentes para WebSockets, `follow=1` e uploads em streaming.
* **PWA instalável:** interface *Tactical Dark & Crimson* otimizada para desktop e dispositivos móveis (Android/iOS), com Service Worker que faz cache apenas de assets estáticos (nunca de rotas de API ou tokens).

---

## Arquitetura e Stack

| Componente | Tecnologia / Implementação |
| :--- | :--- |
| **Daemon e CLI** | Go (`ordd.exe`, `ord.exe`, build puro `CGO_ENABLED=0`) |
| **Interface Web** | React, TypeScript, Vite, Leaflet (`web/dist` embutido em `ordd.exe`) |
| **Persistência** | SQLite em modo WAL (`synchronous=FULL`, migrações Goose, queries `sqlc`) |
| **Serviço Windows** | Windows SCM (`ToxicLoopZDaemon`), DPAPI, ACLs NTFS e *junctions* |
| **Segurança** | Argon2id, TOTP (RFC 6238), HMAC-SHA256 (HKDF), RBAC por rota |

---

## Documentação

A documentação completa de operação, arquitetura e manutenção está organizada no repositório:

* **[Manual do Administrador](docs/ADMIN_MANUAL.md)** — instalação, operação diária, papéis RBAC, pré-checagens, importação de mods locais, `ordd doctor`, Cloudflare Tunnel e *troubleshooting*.
* **[Manual Técnico](docs/TECHNICAL_MANUAL.md)** — arquitetura detalhada, ADRs (ADR-01 a ADR-09), esquema de migrações, invariantes de segurança/concorrência, leitor binário `areaflags.map` e portões de qualidade.
* **[Mapa do Repositório](REPO_MAP.md)** — índice de pacotes Go (`cmd/`, `internal/`) e módulos do frontend (`web/src/`).
* **[Status e Handoff](HANDOFF.md)** — histórico consolidado de entregas, validações e estado atual da release.

---

## Como Funciona

```mermaid
flowchart TB
    subgraph CLIENTS["Acesso e Clientes"]
        WEB["Painel Web (HTTPS)<br/>React/Vite embutido · Cloudflare Tunnel e Access"]
        CLI["CLI Administrativa (ord.exe)<br/>Named Pipe · Comandos de instância, config e missão"]
        REC["Recuperação Local (ordd auth)<br/>user-list · reset-password · reset-totp · ordd doctor"]
        DISC["Webhooks do Discord<br/>Alertas operacionais e âncora diária da auditoria"]
    end

    subgraph GW["Segurança e Gateway (internal/api)"]
        AUTH["Auth e MFA (ADR-04)<br/>Argon2id · TOTP 6 dígitos · Cookie revogado no boot"]
        RBAC["RBAC e Semântica de Erros<br/>Owner / Admin / Viewer · 401/403 vs 409 vs 5xx"]
        WS["Brokers WebSocket<br/>RCon/Logs e console SteamCMD · Redação de IP e GUID"]
    end

    subgraph CORE["Núcleo do Daemon (ordd.exe · ToxicLoopZDaemon)"]
        SUP["Supervisor de Instâncias<br/>Readiness, liveness A2S/RCon, crash loop e restart-self"]
        CE["Motor da Central Economy<br/>Rascunho -> Validação -> Diff -> Backup -> Publicação Atômica"]
        MOD["SteamCMD e Depósito de Mods<br/>Fila de jobs, depósito versionado e NTFS junctions"]
        BKP["Backup e Manutenção<br/>Backups ZIP + SHA-256 agendados, wipes e GC do depósito"]
    end

    subgraph HOSTS["Servidores Isolados (ADR-03)"]
        DAYZ["DayZServer_x64.exe<br/>Processos isolados · Segue online no restart do daemon"]
        RCON["BattlEye RCon e Steam A2S<br/>Broker RCon persistente e sondas de saúde"]
        MISS["mpmissions/ e configs/<br/>Escrita atômica de serverDZ.cfg, types.xml e cfgeconomycore.xml"]
    end

    subgraph STORE["Armazenamento Local e Auditoria (C:\\ToxicLoopZ)"]
        DB["SQLite WAL (ord.db) e Auditoria Encadeada<br/>Goose + sqlc · InstanceLocks · audit_logs (audit.Verify)<br/>Zero vazamento de segredos (ADR-05)"]
    end

    WEB & CLI & REC -- "HTTPS / WS / Named Pipe" --> GW
    GW -- "RBAC e MFA validados" --> CORE
    CORE -- "Controle isolado e sondas de saúde" --> HOSTS
    CE & MOD -- "Patch atômico e NTFS junctions" --> MISS
    CORE <--> DB
    CORE -- "Alertas e âncora de auditoria" --> DISC

    classDef client fill:#26262c,stroke:#5a5a64,color:#ececf1,stroke-width:1.5px;
    classDef gw fill:#30291a,stroke:#e0b341,color:#ececf1,stroke-width:1.5px;
    classDef core fill:#1e2f23,stroke:#4caf50,color:#ececf1,stroke-width:1.5px;
    classDef host fill:#331e1e,stroke:#e05252,color:#ececf1,stroke-width:1.5px;
    classDef store fill:#1c2536,stroke:#4b7bec,color:#ececf1,stroke-width:1.5px;

    class WEB,CLI,REC,DISC client;
    class AUTH,RBAC,WS gw;
    class SUP,CE,MOD,BKP core;
    class DAYZ,RCON,MISS host;
    class DB store;
```

---

## Compilação e Verificação (Desenvolvimento)

**Requisitos:** Go 1.24+, Node.js 20+, `golangci-lint`, `sqlc` e ambiente Windows (com `gcc` via WinLibs para execução do detector `-race`).

```powershell
# 1. Build e testes do frontend (gera web/dist embutido no ordd.exe)
npm --prefix web run typecheck
npm --prefix web run test
npm --prefix web run build

# 2. Análise estática e testes Go com detector de concorrência
go vet ./...
golangci-lint run ./...
$env:CGO_ENABLED="1"; go test -race -count=1 ./...; Remove-Item Env:CGO_ENABLED

# 3. Compilação dos binários finais (Go puro)
$tag = "v1.0.0-alpha.4"
$env:CGO_ENABLED="0"
go build -ldflags "-X main.version=$tag" -o .\bin\ordd.exe .\cmd\ordd
go build -ldflags "-X main.version=$tag" -o .\bin\ord.exe .\cmd\ord
Remove-Item Env:CGO_ENABLED
````
## Créditos

* **Idealização, Arquitetura e Desenvolvimento:** **OrdepRoinuj** — **Ord Modding**<img width="76" height="76" alt="logo_cabecalho" src="https://github.com/user-attachments/assets/e83f69c6-9eb7-4382-bfb8-9fdb69105140" />
* **Ecossistema e Bibliotecas Open-Source:** construído sobre projetos da comunidade como [Go](https://go.dev/), [React](https://react.dev/), [TypeScript](https://www.typescriptlang.org/), [Vite](https://vite.dev/), [SQLite](https://www.sqlite.org/), [sqlc](https://sqlc.dev/), [Goose](https://github.com/pressly/goose), [Leaflet](https://leafletjs.com/) e [coder/websocket](https://github.com/coder/websocket).
* **Governança Clean-Room e Aviso de Marcas:**
  * O módulo de Central Economy foi desenvolvido do zero sob diretrizes *clean-room*, sem cópia de código, textos ou assets de ferramentas de terceiros.
  * **DayZ®** e **Bohemia Interactive®** são marcas registradas da Bohemia Interactive a.s. **Steam®** e **SteamCMD** são marcas registradas da Valve Corporation. O **ToxicLoopZ** é um projeto independente e não possui afiliação, patrocínio ou endosso oficial da Bohemia Interactive ou da Valve Corporation.
