# ToxicLoopZ — Handoff Consolidado (Pré-`v1.0.0-beta`)

* **Data:** 2026-12-08
* **Versão / Tag Base:** `v1.0.0-alpha.3` + merges de identidade visual **OrdModding Dev Lab / ORD Modding** e cache-busting `?v=2` (`main` sincronizada com `origin/main`)
* **Stack:** Daemon e CLI em Go puro (`ordd.exe` e `ord.exe`, `CGO_ENABLED=0`) + SQLite (`ord.db` com Goose e `sqlc`) + Argon2id/TOTP + frontend React 19/TypeScript/Vite embutido em `web/dist` (ADR-01, ADR-02, ADR-04).
* **Ambiente Windows:** Serviço `ToxicLoopZDaemon` (`C:\Program Files\ToxicLoopZ\ordd.exe`), dados em `C:\ToxicLoopZ`, instâncias gerenciadas (`chernarus_1`, `tst`, etc.).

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
* **Identidade Visual & Cache-Busting (pré-`v1.0.0-beta`, `81861e1` → `9c73f35`):**
  * Substituição da identidade antiga pelo emblema circular **OrdModding Dev Lab** (`web/src/assets/logo-ordmodding.png` e `logo-ordmodding-256.png`) e marca institucional **ORD Modding** nos alertas Discord (`internal/alerts/alerts.go`), descrição do serviço Windows (`internal/service/service_windows.go`), CLI (`cmd/ordd/main.go`) e relatórios `ord-docs`.
  * Cache-busting `?v=2` em `web/index.html` e `web/public/manifest.webmanifest` para forçar atualização do ícone na Tela de Início do iOS/Android.

---

## 2. Status Validado em Campo

* **Exclusão em massa de mods (`/ops/depot`):** Validada nos 3 cenários reais — mod sem vínculo (exclusão direta), mod vinculado a instância parada (modal explícito com `force_unlink`) e mod vinculado a instância ativa (bloqueio `409` preservando `DayZServer_x64.exe`).
* **PWA no iPhone 15 (iOS standalone):** Instalação na Tela de Início com ícone atualizado (`?v=2`), ergonomia *touch* validada e exigência imediata de novo login após fechar o app pela multitarefa e reabrir.
* **Higiene das instâncias & Central Economy:** Limpeza de `<shutdown>` em `db/messages.xml`, consolidação de XMLs por mod e `ordd.exe doctor` 100% `ok`.
* **RBAC em produção:** Perfis `Viewer` (somente leitura com redação de IP/GUID) e `Moderator` (ciclo de vida e RCon sem mutações destrutivas/admin) validados.

---

## 3. Regras Invioláveis (Resumo Operacional)

1. **Isolamento de processos (ADR-03):** Parar/reiniciar `ToxicLoopZDaemon`, operar SteamCMD, manipular junctions ou editar configs **nunca** derruba `DayZServer_x64.exe` em execução.
2. **Zero segredos e auditoria íntegra (ADR-05):** Senhas, tokens, hashes, TOTP, credenciais Steam e `RConPassword` nunca entram em logs, auditoria, storage do navegador, WebSocket ou JSON; `audit.Verify` e `ordd doctor` devem permanecer íntegros.
3. **Rascunho, escrita atômica e proteção de persistência (ADR-07):** Mutações da Central Economy ocorrem primeiro em rascunho (`draft`) e só gravam em `mpmissions/` ao publicar com backup + escrita atômica (`MoveFileExW`); nunca apagar `storage_1/data/types.bin` automaticamente; nunca permitir marcar `syntax` como pendente.
4. **Semântica estrita de erro e RBAC (ADR-08):** Diferenciar `401`/`403` (*acesso restrito*), `409`/`412` (*conflito*) e `5xx`/rede (*serviço indisponível*); manter modo somente leitura para `Viewer`.
5. **Fluxo Git e SemVer:** Branches curtas a partir da `main`, nunca versionar binários (`ordd.exe`, `ord.exe`), integração via `git merge --no-ff` e tags anotadas SemVer.

---

## 4. Próximo Marco — Corte da `v1.0.0-beta`

1. Executar bateria completa de portões de qualidade (ADR-09):
   * Backend: `gofmt -s -l .`, `go vet ./...`, `golangci-lint run ./...`, `go test -race -count=1 ./...` (`CGO_ENABLED=1`).
   * Frontend: `npm --prefix web run typecheck`, `npm --prefix web run test` (`29` arquivos / `149` testes), `npm --prefix web run build`.
2. Compilar `ordd.exe` (com `web/dist` embutido) e `ord.exe` com `CGO_ENABLED=0` e `-ldflags "-X main.version=v1.0.0-beta"`.
3. Criar e publicar a tag anotada `v1.0.0-beta` na `main` e realizar deploy controlado em `C:\Program Files\ToxicLoopZ\` validado com `ordd.exe doctor`.
