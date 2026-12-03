# HANDOFF — ToxicLoopZ

Estado consolidado do repositório na branch `main`, histórico recente de entregas, resultado atual do `ordd doctor` e próximos passos opcionais.

---

## 1. Estado Atual do Git (`main`)

- **Branch / Tags:** `main` (sincronizada até a tag `v0.4.0-cr005` em `a99a19d`, com entregas adicionais validadas no working tree aguardando revisão para commit).
- **Tags existentes:** `v0.1.0`, `v0.2.0-cr001`, `v0.3.0-cr002`, `v0.4.0-cr003`, `v0.4.0-cr004`, `v0.4.0-cr005`.
- **Últimos 15 commits na `main` (`git log --oneline -n 15`):**

```text
a99a19d feat(web): add subsystem operational policies UI and ADR-08 error handling in Services (slice 3)
b42b358 feat(api): expose GET/PUT /v1/service/config with RBAC, validation and audit (slice 2)
07e8200 feat(store,subsystems): add dynamic operational policies in daemon_settings (slice 1)
4084520 feat(validator): add deep links, draft item removal and proposed fix actions
2cff257 merge: SteamCMD queue schedule controls, forced check and live console
14d0d52 feat(api,updates): add SteamCMD schedule endpoints, forced check and read-only console WS
8e2f0d7 feat(web): add SteamCMD schedule controls, forced check and live console
067f785 feat(steamcmd): persist check intervals and add sanitized stream broker (slices 1-2)
2283602 merge: instance auto restart and entry password options
12142b2 feat(instance): add auto restart on boot and entry password field
17ad9fb merge: CR-004 Session Expiry on Browser Close and Host Reboot
5f3eb5b feat(web): keep session in memory, handle 401 expiry and rebuild embedded UI
12308fb feat(auth): make session cookie non-persistent and revoke sessions on daemon boot
5a1696c merge: CR-003 Exclusive Mission Directory Selector
060e399 feat(api,cli,ui): add exclusive mission selector endpoint, MFA/RBAC, CLI commands and isolated config card (CR-003 T-53/T-54)
```

---

## 2. Entregas Concluídas

### 2.1 Marcos Comitados na `main` (`v0.2.0-cr001` → `v0.4.0-cr005`)
- **CR-001 (`v0.2.0-cr001`):** Painel **Serviços** (`/ops/services`), reinício próprio destacado (`ordd restart-self --wait-pid` com DACL mínima no SCM), 5 subsistemas internos pausáveis em memória (`updates`, `steamcmd_worker`, `liveness` com MFA, `alerts`, `maintenance`), console ao vivo da instância via WebSocket (`ServerConsole`) com redação para `Viewer` e arquitetura anti-flicker de relógio (`useClockSecond` — T-44/T-45).
- **CR-002 (`v0.3.0-cr002`):** Economia Avançada da Central Economy — **Saúde da Economia** (`/content/:slug/health`), **Definições & *Find usages*** (`/content/:slug/definitions`), **Economy Core & *Type Splitter*** (`/content/:slug/economy-core`), **Configs da Missão** com bloqueio/redirecionamento determinístico (`ClassifyMissionConfig`, `/content/:slug/configs`), **Ambiente e Territórios** (`/content/:slug/territories`) e **Clima** com descrições didáticas inline e preview XML ao vivo (`/content/:slug/weather`).
- **CR-003 (`v0.4.0-cr003`):** Seletor exclusivo e seguro do diretório da missão (`GET /v1/instances/{id}/missions`, `PUT /v1/instances/{id}/config/mission` com `Admin+` e TOTP, CLI `ord instance config missions` / `set-mission`, coordenador `store.InstanceLocks`, patch léxico cirúrgico `patchServerDZTemplate`, bloqueio `409 Conflict` com rascunho CE ativo e preservação integral de `storage_1`).
- **CR-004 (`v0.4.0-cr004`):** Expiração de sessão ao fechar o navegador e no reinício do host/daemon (`access_token` apenas em RAM, cookie `ord_refresh` estritamente de sessão sem `Max-Age`/`Expires`, revogação de refresh tokens + derivação de chave JWT HS256 efêmera no boot e controle `authEpoch` no frontend).
- **Opções de Instância & Fila SteamCMD (`2283602`, `2cff257`):** Campo de senha de entrada (`password` com TOTP e mascaramento ADR-05) e `auto_restart` (migração `00005`); persistência de intervalos `mod_check_interval_sec` / `server_check_interval_sec`, verificação forçada (`POST /v1/updates/check`) e console SteamCMD somente leitura ao vivo via WebSocket sanitizado (`/ops/queue`).
- **Validador Interativo (`4084520`):** *Deep links* (`ProblemTarget`) para navegar direto do achado à tela/item correspondente, seleção e remoção em lote no rascunho com confirmação e aplicação atômica de correções propostas (`ApplyFixes` com `fixBatch` por nó).
- **Políticas Operacionais dos Subsistemas em 3 Fatias (`07e8200`, `b42b358`, `a99a19d` — `v0.4.0-cr005`):**
  1. Persistência dinâmica em `daemon_settings` (`00006_daemon_settings.sql`, `store.OperationalPolicies`) para `client_update_max_delay_sec`, `depot_keep_versions`, `log_retention_days`, `wipe_retention_days` e `steamcmd_retries` sem editar `ord.toml`.
  2. Endpoints `GET/PUT /v1/service/config` com validação estrita, RBAC (`Admin` leitura / `Owner` escrita) e auditoria `service.config.update` com diff completo.
  3. Seção dedicada em `/ops/services` com restauração individual/total, atalho para `/ops/queue` e tratamento de erros ADR-08.

### 2.2 Entregas Validadas no Working Tree (Aguardando Revisão para Commit)
- **Spike S-9 — Leitor Binário `areaflags.map` via `io.ReaderAt` (`internal/content/areaflags.go` + `health.go` / `health_test.go`):**
  - Validação little-endian estrita do arquivo (`24 + (W * H * (usage_bits + value_bits)) / 8`), empacotamento sub-byte LSB-first (`1/2/4` bits), mapeamento espacial `(x, z) -> row*W + col`, união semântica `proto | areaflags` em `containerEligible`, degradação graciosa e agregação em streaming por buckets mantendo o heap privado `< 40 MB` (T-46).
- **Ciclo de Vida de `ObjectURL` e Overlay Leaflet nos Mapas (`web/src/hooks/useMapImageUrl.ts`, `ContentMap.tsx`, `ContentTerritories.tsx` + testes Vitest):**
  - Cache apenas do `Blob` no React Query (`["map-image-blob", map]`, `structuralSharing: false`), criação/revogação isolada de `ObjectURL` por montagem em `useEffect` (eliminando `net::ERR_FILE_NOT_FOUND` ao sair e voltar das telas sem `F5`), invalidação após upload de nova imagem e correção da inicialização `fitBounds`/remoção do `L.rectangle` placeholder em `ContentMap.tsx`.
  - Frontend validado (`tsc -b`, **25 arquivos / 101 testes Vitest passando**, `vite build` em `web/dist`) e `.\ordd.exe` recompilado.
- **Documentação Oficial (`docs/`):**
  - Manual do Administrador em Markdown e PDF: `docs/ADMIN_MANUAL.md` e `docs/ADMIN_MANUAL.pdf`.
  - Manual Técnico em Markdown e PDF: `docs/TECHNICAL_MANUAL.md` e `docs/TECHNICAL_MANUAL.pdf`.

---

## 3. Status Atual do `ordd doctor`

Verificação real sobre `C:\ToxicLoopZ`:

- `migrations`: **`ok`** — banco `ord.db` atualizado (até `00006_daemon_settings.sql`).
- `audit_chain`: **`ok`** — cadeia de auditoria íntegra (`254` linhas verificadas).
- `steamcmd`: **`ok`** — `C:\ToxicLoopZ\steamcmd\steamcmd.exe` presente.
- `data_dir_acl`: **`ok`** — `C:\ToxicLoopZ` restrito a `Administrators`, `SYSTEM` e `NT SERVICE\ToxicLoopZDaemon`.
- `disk`: **`ok`** — `36.0%` livre em `C:\ToxicLoopZ` (`327.6 GB`).
- `junctions` (`chernarus_1` e `tst`): **`ok`** — `2` junctions corretas em `chernarus_1` e `1` junction correta em `tst`.
- Avisos operacionais esperados (`warn`):
  - `config_pending` (`chernarus_1`): mudanças de configuração aguardando próximo restart da instância.
  - `messages_xml` (`tst`): `db\messages.xml` contém `<shutdown>1` concorrendo com o `restart_cron`.
- *Nota de elevação:* `master_key` (`C:\ToxicLoopZ\config\master.key.dpapi`) e `subsystems_paused` (Named Pipe `\\.\pipe\ord`) exigem execução de `ordd.exe doctor` em **PowerShell elevado como Administrador** devido às ACLs restritas da instalação.
- *Nota de deploy:* o binário `.\ordd.exe` na raiz do repositório já contém as correções mais recentes; o serviço `ToxicLoopZDaemon` em `C:\Program Files\ToxicLoopZ\` **não** foi reiniciado automaticamente para preservar sessões e operação em curso (aplicar manualmente na janela de manutenção desejada).

---

## 4. Próximos Passos Opcionais

1. **Commit e Push da `main`:**
   - Revisar `git status` / `git diff` das entregas atuais (`areaflags.go` + `health.go`, `useMapImageUrl.ts` + `ContentMap.tsx`/`ContentTerritories.tsx`, `docs/ADMIN_MANUAL.*`, `docs/TECHNICAL_MANUAL.*`, `REPO_MAP.md` e `HANDOFF.md`), realizar o commit(s) correspondente(s) e executar `git push origin main`.
2. **Limpeza dos 3 Avisos de Lint em `internal/api/console*.go` (`golangci-lint run ./internal/api/...`):**
   - `internal/api/console.go:243` (`gosec` `G118`): garantir `fcancel()` em todos os fluxos após `context.WithCancel(connCtx)`.
   - `internal/api/console_test.go:231` e `internal/api/console_test.go:269` (`staticcheck` `QF1001`): simplificar `for !(...)` aplicando a lei de De Morgan.
3. **PWA Mobile (Opcional):**
   - Adicionar `manifest.webmanifest`, ícones dedicados e meta tags mobile em `web/index.html` para instalação rápida como app na tela inicial via HTTPS/Tailscale, mantendo a política de sessão não persistente (CR-004) e sem cachear respostas `/api/*` ou `/v1/*`.
