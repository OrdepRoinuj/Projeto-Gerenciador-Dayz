<p align="center">
<img width="600" alt="ToxicLoopZ" src="https://github.com/user-attachments/assets/68241dd6-b071-47b5-b164-b2674f5d1f86" />

**Professional DayZ server manager for Windows — a single Go binary, built-in PWA web interface, process isolation, and a comprehensive Central Economy editor.**

![Version](https://img.shields.io/badge/version-v1.0.0--alpha.4-b91c1c?style=flat-square)
![Go](https://img.shields.io/badge/Go-CGO__ENABLED%3D0-00ADD8?style=flat-square&logo=go&logoColor=white)
![React](https://img.shields.io/badge/React%20%2B%20TypeScript-Vite%20PWA-61DAFB?style=flat-square&logo=react&logoColor=black)
![SQLite](https://img.shields.io/badge/SQLite-WAL%20%2B%20sqlc-003B57?style=flat-square&logo=sqlite&logoColor=white)
![Platform](https://img.shields.io/badge/Windows-Service%20%7C%20NTFS-0078D6?style=flat-square&logo=windows&logoColor=white)
![License](https://img.shields.io/badge/License-All%20rights%20reserved-334155?style=flat-square)

---

## About the Project

**ToxicLoopZ** is an operational management system for... ...content for **DayZ** dedicated servers in Windows environments. It combines a native service (`ToxicLoopZDaemon` / `ordd.exe`), a command-line tool (`ord.exe`), and a responsive web dashboard built directly into the executable—requiring no external web servers or additional databases.

Designed with a focus on **production stability, operational security, and low resource consumption**, ToxicLoopZ ensures that updates, daemon restarts, SteamCMD queue operations, or configuration edits never take down running `DayZServer_x64.exe` instances.

---

## Key Features

### Instance Operation and Lifecycle
* **Strict process isolation:** Stopping, updating, or restarting the `ToxicLoopZDaemon` service (`restart-self`) keeps all `DayZServer_x64.exe` processes active and online.
* **Asynchronous and resilient control:** `start`, `stop`, and `restart` operations are handled via a job queue (`202 Accepted`), with support for Windows `PRESHUTDOWN` (preserving the `desired_state` across host reboots) and a hard-timeout mechanism for the daemon to prevent it from getting stuck in a `STOP_PENDING` state.
* **Real-time monitoring and RCon:** Includes a persistent BattlEye RCon broker, A2S/liveness probes, console access, and log streaming (`RPT`/`ADM`) via WebSocket and HTTP (`follow=1`), as well as Discord alerts.
* **Secure instance configuration:** Atomic editing of `configs/serverDZ.cfg`, protected and exclusive selection of the mission directory (`mpmissions`), scheduled streaming backups with SHA-256 verification, reversible wipes, and an Omega Manager migration assistant. * **Integrated diagnostics (`ordd doctor`):** checks the master key (DPAPI), SQLite migrations, audit trail integrity, SteamCMD, ACLs, disk status, subsystems, NTFS junctions, and conflicts within `messages.xml`.

### Mod Management, Repository, and SteamCMD
* **Versioned repository using NTFS junctions:** centralized management of Steam Workshop and local mods via `@<ModName>` links; on-demand reconstruction (**Recreate Links** / `ord instance relink`); and individual or bulk removal, with safeguards against deletion while instances are active.
* **SteamCMD queue and safe repair:** batch downloads, a **Repair** (`validate`) mode with immutable publishing under supervisor lock, real-time console monitoring, and UI-based pre-checks before applying updates (SteamCMD queue status, RCon health, and available disk space).
* **Controlled import of local mods:** restricted exclusively to validated subdirectories within `<ORD_DATA_DIR>\imports\`, with protection against path traversal and external symlinks.

### Comprehensive Central Economy (CE) Editor
* **Secure draft-based workflow:** all edits occur within an isolated draft and are only deployed to `mpmissions/` upon publication. This includes pre-validation, unified diffs, versioned backups, and atomic write operations—ensuring that `storage_1/data/types.bin` is never automatically deleted. * **Streaming Economy Health:** Cross-references `types.xml`, `mapgroupproto.xml`, `mapgrouppos.xml`, `events.xml`, `cfgspawnabletypes.xml`, `cfgrandompresets.xml`, and `areaflags.map` (using binary reading via `io.ReaderAt`) while maintaining low memory usage; detects "dead" loot, over-saturation, and effective rarity.
* **Structured CE (Central Economy) Tools:** Interactive validator with auto-fix capabilities (using `xmlpatch` to preserve formatting and comments byte-for-byte) and a "pending tasks" flag system. Includes definitions (`cfglimitsdefinition*.xml`) with "Find Usages" functionality, management of `cfgeconomycore.xml` (plus a **Type Splitter**), weather configuration (`cfgweather.xml`), mission configs, loadouts, spawn points, and territories—all visualized on an interactive map (`Leaflet CRS.Simple`).

### Security, RBAC, Auditing, and Remote Access (PWA)
* **Authentication and MFA:** Passwords are secured using **Argon2id**; two-factor authentication (**TOTP**) is mandatory for critical or destructive actions. Web sessions are stored exclusively in memory (expiring upon closure).
---

## How It Works

```mermaid
flowchart TB
    subgraph CLIENTS["Access & Clients"]
        WEB["Web Dashboard (HTTPS)<br/>React/Vite embedded · Cloudflare Tunnel & Access"]
        CLI["Admin CLI (ord.exe)<br/>Named Pipe · Instance, config & mission commands"]
        REC["Local Recovery (ordd auth)<br/>user-list · reset-password · reset-totp · ordd doctor"]
        DISC["Discord Webhooks<br/>Operational alerts & daily audit chain anchor"]
    end

    subgraph GW["Security & Gateway (internal/api)"]
        AUTH["Auth & MFA (ADR-04)<br/>Argon2id · TOTP 6-digit · Session cookie revoked on boot"]
        RBAC["RBAC & Error Semantics<br/>Owner / Admin / Viewer · Strict 401/403 vs 409 vs 5xx"]
        WS["WebSocket Brokers<br/>Live RCon/Logs & SteamCMD console · IP & GUID redaction"]
    end

    subgraph CORE["Daemon Core (ordd.exe · ToxicLoopZDaemon)"]
        SUP["Instance Supervisor<br/>Readiness, A2S/RCon liveness, crash loop & restart-self"]
        CE["Central Economy Engine<br/>Draft -> Validate -> Diff -> Backup -> Atomic Publish"]
        MOD["SteamCMD & Mod Depot<br/>Job queue, versioned depot & NTFS junctions"]
        BKP["Backup & Maintenance<br/>Scheduled ZIP + SHA-256 backups, wipes & depot GC"]
    end

    subgraph HOSTS["Isolated Game Hosts (ADR-03)"]
        DAYZ["DayZServer_x64.exe<br/>Isolated OS processes · Stays online during daemon restarts"]
        RCON["BattlEye RCon & Steam A2S<br/>Persistent RCon broker & server health probes"]
        MISS["mpmissions/ & configs/<br/>Atomic serverDZ.cfg, types.xml & cfgeconomycore.xml"]
    end

    subgraph STORE["Local Storage & Audit (C:\\ToxicLoopZ)"]
        DB["SQLite WAL (ord.db) & Hash-Chained Audit<br/>Goose + sqlc · InstanceLocks · audit_logs (audit.Verify)<br/>Zero secret leakage (ADR-05)"]
    end

    WEB & CLI & REC -- "HTTPS / WS / Named Pipe" --> GW
    GW -- "RBAC & MFA checked" --> CORE
    SUP & RCON -. "Isolated control (no crash on restart)" .-> DAYZ
    CORE -- "Isolated control & health probes" --> HOSTS
    CE & MOD -- "Atomic patch & NTFS junctions" --> MISS
    CORE <--> DB
    CORE -- "Alert payloads & audit anchor" --> DISC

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

## Compilation and Verification (Development)

**Requirements:** Go 1.24+, Node.js 20+, `golangci-lint`, `sqlc`, and a Windows environment (with `gcc` via WinLibs for running the `-race` detector).

```powershell
# 1. Frontend build and tests (generates web/dist, which is embedded into ordd.exe)
npm --prefix web run typecheck
npm --prefix web run test
npm --prefix web run build

# 2. Static analysis and Go tests with the race detector enabled
go vet ./...
golangci-lint run ./...
$env:CGO_ENABLED="1"; go test -race -count=1 ./...; Remove-Item Env:CGO_ENABLED

# 3. Compiling the final binaries (pure Go)
$tag = "v1.0.0-alpha.4"
$env:CGO_ENABLED="0"
go build -ldflags "-X main.version=$tag" -o .\bin\ordd.exe .\cmd\ordd
go build -ldflags "-X main.version=$tag" -o .\bin\ord.exe .\cmd\ord
Remove-Item Env:CGO_ENABLED
````
## Credits

* **Conception, Architecture, and Development:** **OrdepRoinuj** — **Ord Modding**<img width="76" height="76" alt="logo_cabecalho" src="https://github.com/user-attachments/assets/e83f69c6-9eb7-4382-bfb8-9fdb69105140" />
* **Open-Source Ecosystem and Libraries:** Built upon community projects such as [Go](https://go.dev/), [React](https://react.dev/), [TypeScript](https://www.typescriptlang.org/), [Vite](https://vite.dev/), [SQLite](https://www.sqlite.org/), [sqlc](https://sqlc.dev/), [Goose](https://github.com/pressly/goose), [Leaflet](https://leafletjs.com/), and [coder/websocket](https://github.com/coder/websocket).
* **Clean-Room Governance and Trademark Notice:**
* The Central Economy module was developed from scratch following *clean-room* guidelines, with no copying of code, text, or assets from third-party tools. 
* **DayZ®** and **Bohemia Interactive®** are registered trademarks of Bohemia Interactive a.s. **Steam®** and **SteamCMD** are registered trademarks of Valve Corporation. **ToxicLoopZ** is an independent project and has no affiliation with, sponsorship from, or official endorsement by Bohemia Interactive or Valve Corporation.