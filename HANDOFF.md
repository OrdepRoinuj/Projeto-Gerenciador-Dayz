# ToxicLoopZ — Handoff Consolidado (`v1.0.0-alpha.4` — Pós-Auditoria)

* **Data:** 2026-12-09
* **Versão / Tag Atual:** `v1.0.0-alpha.4` (`f06390f`, `main` sincronizada com `origin/main`)
* **Stack:** Daemon e CLI em Go puro (`ordd.exe` e `ord.exe`, `CGO_ENABLED=0`, compilados com `-ldflags "-X main.version=v1.0.0-alpha.4"`) + SQLite (`ord.db` com Goose e `sqlc`, 10 migrações aplicadas até `00010_stop_reason.sql`) + Argon2id/TOTP + frontend React 19/TypeScript/Vite embutido em `web/dist` (ADR-01, ADR-02, ADR-04).
* **Ambiente Windows:** Serviço `ToxicLoopZDaemon` em execução (`C:\Program Files\ToxicLoopZ\ordd.exe`), dados em `C:\ToxicLoopZ`, `ordd.exe doctor` 100% verde e processos `DayZServer_x64.exe` isolados do ciclo de vida do daemon (ADR-03).

---

## 1. Linha do Tempo e Tags SemVer Consolidadas

### Fundação e CRs Principais (`v0.1.0` a `v0.4.0-cr005`)
* **Fundação (`v0.1.0`) e CR-001 (`v0.2.0-cr001`):** Gestão do serviço Windows e dos 5 subsistemas internos, `restart-self` sem derrubar `DayZServer_x64.exe`, console RCon/logs em tempo real via WebSocket, RBAC e MFA/TOTP.
* **CR-002 (`v0.3.0-cr002` — Central Economy / F3.2):** Resolução completa da cadeia `cfgeconomycore.xml` (*last-wins*), `WorldSize` expandido para 40 mapas, regras e autofix do Validador (T-49), Saúde da Economia em *streaming* com heap `< 40 MB` (T-46), Definições com *Find usages* e gravação atômica `saveBatch` (T-47), Economy Core + Type Splitter (T-48), Configs da Missão + Clima (T-50) e Territórios sobre Leaflet (`CRS.Simple`).
* **CR-003 (`v0.4.0-cr003`):** Seleção segura e exclusiva da pasta de missão (`mpmissions`) com TOTP obrigatório, lock exclusivo por instância e escrita atômica em `configs/serverDZ.cfg` sem interromper `DayZServer_x64.exe` (T-51 a T-54).
* **CR-004 (`v0.4.0-cr004`):** Expiração de sessão no fechamento do navegador e reinício do host (cookie de sessão `ord_refresh` sem `Max-Age`/`Expires`, revogação de *refresh tokens* no boot do daemon, token apenas em memória no frontend e semântica estrita `401`/`403` vs. `5xx`/rede).
* **CR-005 (`v0.4.0-cr005`):** Opções de instância (`auto_restart` on/off via migração `00005` e campo mascarado **Senha de entrada** com TOTP abaixo de `hostname`), políticas operacionais dinâmicas (`GET/PUT /v1/service/config`), Spike S-9 (`areaflags.map` via `io.ReaderAt`) e manuais oficiais em `docs/`.

### Evoluções Operacionais e Série `v1.0.0-alpha`
* **`v1.0.0-alpha` (`038897b`):**
  * Migração do Omega Manager (`PreviewOmega`/`ImportOmega` com TOTP), console SteamCMD ao vivo (`/api/steamcmd/console/ws`), agendamento configurável (`00006_daemon_settings.sql` + `GET/PUT /v1/updates/schedule`) e verificação forçada (`POST /v1/updates/check`).
  * Junctions físicas `@<NomeDoMod>`, ação **Recriar Links** (`POST /v1/instances/{id}/relink`), opção explícita `purge_files` (com TOTP) na exclusão de instâncias, consolidação de 1 XML por mod no Economy Core e regras pendentes em lote (`00007_validator_pending_rules.sql`, `defer_group`, nunca para `syntax`).
  * Exibição da versão via `/v1/health` + `-ldflags "-X main.version=..."`, assinatura `Powered by Gemi & Gravi` no Login e na sidebar, e `golangci-lint run ./...` zerado (`0 issues`).
* **`v1.0.0-alpha.1` (`e86ec3c`):** Exclusão individual e em massa de mods no Depósito (`/ops/depot`, `DELETE /v1/mods/{mod}` e `POST /v1/mods/delete-batch`) com desvinculação condicional para instâncias paradas e bloqueio `409 Conflict` para instâncias ativas.
* **`v1.0.0-alpha.2` (`524c506`):** Instalabilidade PWA (`manifest.webmanifest` com `crossorigin="use-credentials"`, ícones PNG, Service Worker `sw.js` estritamente estático com `NetworkOnly` para `/v1/*` e `/api/*`) e ergonomia *touch* mobile (`< 768px`, drawer com fechamento automático, `safe-area-inset-*`, alvos `>= 44px`, TOTP numérico `inputMode="numeric"` + `autoComplete="one-time-code"` + `pattern="[0-9]*"` e console RCon `100dvh`).
* **`v1.0.0-alpha.3` (`f67308b`):** Expiração automática de sessão ao fechar e reabrir o PWA em modo `standalone` (iOS Safari / iPhone 15 e Android WebAPK) via detecção `isStandalonePWA()` + flag booleana não sensível `ord_pwa_session` em `sessionStorage` + `POST /api/auth/logout` silencioso no boot sem flag (preservando ADR-05 e CR-004).
* **Identidade Visual & Cache-Busting (`81861e1` → `9c73f35`):** Emblema circular **OrdModding Dev Lab** (`web/src/assets/logo-ordmodding.png` e `logo-ordmodding-256.png`), marca institucional **ORD Modding** (alertas Discord, serviço Windows, CLI e relatórios `ord-docs`) e cache-busting `?v=2` em `web/index.html` e `web/public/manifest.webmanifest`.
* **`v1.0.0-alpha.4` (`f06390f` — Endurecimento Completo da Auditoria C1–C11 e M1–M4):** Conclusão de todas as ondas de hardening de segurança, durabilidade, ciclo de vida, concorrência, performance e pré-checagens operacionais detalhadas na seção 2.

---

## 2. Endurecimento Completo da Auditoria (100% Concluído — C1–C11 e M1–M4)

### Críticos (C1–C11 — Ondas 1 a 3: `8027ce0`, `f7db241`, `262ae32`)
* **Segurança de acesso e conteúdo (Onda 1 — C3, C7, C8):** Resolução segura de IP real via Cloudflare Tunnel (`ORD_TRUSTED_PROXY=cloudflare`), rate limiting/lockout reforçado em autenticação e TOTP (`internal/auth/ratelimit.go`), e blindagem do editor de conteúdo (`storage_*` e `profiles` bloqueados, allowlist de extensões e validação UTF-8).
* **Durabilidade e persistência (Onda 2 — C5, C6, C11):** SQLite endurecido com `synchronous(FULL)` + WAL, rastreamento transacional do estado de wipes (`00008_wipes_status.sql`), hardening de backup/restore e proteções contra remoção concorrente de mods/junctions.
* **Ciclo de vida assíncrono e isolamento (Onda 3 — C1, C2, C4, C9, C10):** Operações `start`/`stop`/`restart` assíncronas retornando `202 Accepted` + `job_id`, migração `00009_pending_mission_folder.sql` para aplicação segura de troca de missão pendente, tratamento de `PRESHUTDOWN` do host, redação e limites em RCon/WebSocket, Job Object Windows para `steamcmd.exe` (`internal/steamcmd/job_windows.go`) e bloqueio quando a fila SteamCMD está ocupada ou pausada.

### Onda M1 — Segurança e RBAC (`039a657`)
* Máscara linha a linha nos logs REST (`GET /v1/instances/{id}/logs`) para papéis inferiores a `Moderator`.
* Ambiente filtrado (`proc.FilteredEnv`) removendo variáveis `ORD_*` no spawn de `DayZServer_x64.exe` e `steamcmd.exe`.
* Envio da senha Steam e código Steam Guard exclusivamente via `stdin` (`Runner.RunLogin`), nunca por argumentos de linha de comando.
* Restrição de `ImportLocal` para subpastas estritamente contidas em `<ORD_DATA_DIR>\imports\`.
* Cadeia de auditoria híbrida assinada com `hmac-sha256:` (chave derivada da `master_key` via HKDF), mantendo compatibilidade retroativa na verificação de registros históricos SHA-256.
* Limite de conexões WebSocket por principal e por instância (`internal/api/ws_limit.go`).
* Filtro de escopo por instância em `GET /v1/jobs`.

### Onda M3 — Performance SQLite, Streaming e Timeouts HTTP (`6b499b2`)
* Pool de leitura SQLite fixado em `4` conexões com `cache_size(-1024)`, `journal_size_limit(67108864)`, `PRAGMA optimize` no shutdown e `PRAGMA wal_checkpoint(TRUNCATE)` na manutenção diária.
* Parser XML em streaming (`xml.NewDecoder`) + cache em memória por SHA-256 + `singleflight` por instância para leitura de `*types*.xml` de mods (`internal/content/catalog.go`).
* Cálculo de SHA-256 de backups em fluxo via `io.MultiWriter` + `f.Sync()` antes da promoção.
* `ReadHeaderTimeout` (10 s) e `ReadTimeout` (30 s) no `http.Server`, com limpeza de deadline para WebSockets/streams e teto concorrente para `follow=1`.

### Onda M2 — Concorrência e Serviço Windows (`b122d23`)
* Migração `00010_stop_reason.sql` (`stop_reason`) preservando `desired_state` das instâncias após `PRESHUTDOWN` do host.
* `windows.ComposeCommandLine` + janela de `120 s` no `restart-self` + prazo duro de `20 s` no `Stop` do daemon.
* `service install` idempotente reaplicando `binPath`, conta de serviço (`NT SERVICE\ToxicLoopZDaemon`), `PRESHUTDOWN` e DACL.
* Reparo de mods protegido sob `Sup.WithStopped` (`RelinkLocked`).

### Onda M4 — Uploads Brutos e Pré-Checagens de Update (`f06390f`)
* Upload bruto (`application/octet-stream` + `If-Match`) sob `http.MaxBytesReader` (50 MiB) e semáforo de concorrência (`429 Too Many Requests`).
* Gravação em streaming de imagem de mapa (`CreateTemp` + `Sync` + rename atômico em `internal/content/maps.go`).
* Endpoint `GET /v1/instances/{id}/updates/precheck` reportando fila SteamCMD, saúde RCon sanitizada e espaço livre em disco (`internal/api/disk_windows.go` / `disk_other.go`).
* Modal `UpdatePrecheckDialog` em `web/src/pages/InstanceDetail.tsx` exibindo pré-checagens antes de confirmar atualizações.

---

## 3. Portões de Qualidade Atuais (`v1.0.0-alpha.4`)

* **Backend Go:**
  * `golangci-lint run ./...` → `0 issues`
  * `go test -race -count=1 ./...` → 100% verde
  * Build `CGO_ENABLED=0` de `ordd.exe` (com `web/dist` embutido) e `ord.exe` com `-ldflags "-X main.version=v1.0.0-alpha.4"`
* **Frontend (`web/`):**
  * `npm --prefix web run typecheck` → 100% verde
  * `npm --prefix web run test` → `31` arquivos / `161` testes passando
  * `npm --prefix web run build` → 100% verde
* **Ambiente operacional:**
  * 10 migrações SQLite aplicadas (`00001_init.sql` até `00010_stop_reason.sql`), `ordd.exe doctor` 100% `ok` e `ToxicLoopZDaemon` operacional com `DayZServer_x64.exe` isolado.

---

## 4. Status Validado em Campo

* **Exclusão em massa de mods (`/ops/depot`):** Validada nos 3 cenários reais — mod sem vínculo (exclusão direta), mod vinculado a instância parada (modal explícito com `force_unlink`) e mod vinculado a instância ativa (bloqueio `409` preservando `DayZServer_x64.exe`).
* **PWA no iPhone 15 (iOS standalone):** Instalação na Tela de Início com ícone atualizado (`?v=2`), ergonomia *touch* validada e exigência imediata de novo login após fechar o app pela multitarefa e reabrir.
* **Higiene das instâncias & Central Economy:** Limpeza de `<shutdown>` em `db/messages.xml`, consolidação de XMLs por mod e `ordd.exe doctor` 100% `ok`.
* **RBAC em produção:** Perfis `Viewer` (somente leitura com redação de IP/GUID inclusive nos logs REST) e `Moderator` (ciclo de vida e RCon sem mutações destrutivas/admin) validados.

---

## 5. Regras Invioláveis (Resumo Operacional)

1. **Isolamento de processos (ADR-03):** Parar/reiniciar `ToxicLoopZDaemon`, operar SteamCMD, manipular junctions ou editar configs **nunca** derruba `DayZServer_x64.exe` em execução.
2. **Zero segredos e auditoria íntegra (ADR-05):** Senhas, tokens, hashes, TOTP, credenciais Steam e `RConPassword` nunca entram em logs, auditoria, storage do navegador, WebSocket ou JSON; `audit.Verify` (cadeia híbrida SHA-256 + `hmac-sha256:`) e `ordd doctor` devem permanecer íntegros.
3. **Rascunho, escrita atômica e proteção de persistência (ADR-07):** Mutações da Central Economy ocorrem primeiro em rascunho (`draft`) e só gravam em `mpmissions/` ao publicar com backup + escrita atômica (`MoveFileExW`); nunca apagar `storage_1/data/types.bin` automaticamente; nunca permitir marcar `syntax` como pendente.
4. **Semântica estrita de erro e RBAC (ADR-08):** Diferenciar `401`/`403` (*acesso restrito*), `409`/`412` (*conflito*), `429` (*limite de concorrência/rate limit*) e `5xx`/rede (*serviço indisponível*); manter modo somente leitura para `Viewer`.
5. **Fluxo Git e SemVer:** Branches curtas a partir da `main`, nunca versionar binários (`ordd.exe`, `ord.exe`), integração via `git merge --no-ff` e tags anotadas SemVer.

---

## 6. Próximos Passos Sugeridos

1. **Estabilização em campo da `v1.0.0-alpha.4`:** Monitorar operação real (uploads brutos, pré-checagens de update, `PRESHUTDOWN` / `stop_reason`, limites de WebSocket/follow e manutenção SQLite WAL) antes da promoção para `v1.0.0-beta`.
2. **Sincronização opcional dos manuais em `docs/`:** Atualizar `docs/ADMIN_MANUAL.md` / `.pdf` e `docs/TECHNICAL_MANUAL.md` / `.pdf` (no padrão `ord-docs`) refletindo as ondas C1–C11 e M1–M4.
3. **Avaliação de itens opcionais de backlog:** Avaliar conveniência e prioridade de itens fora do caminho crítico de hardening (ex.: Spike S-10) antes ou após o corte da `v1.0.0-beta`.
