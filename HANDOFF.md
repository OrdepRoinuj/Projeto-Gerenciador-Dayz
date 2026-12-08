# ToxicLoopZ — Handoff Completo (Pós-5 Fatias: Lote SteamCMD & Mods/Junctions)

- **Data:** 2026-12-07
- **Stack e Ambiente:** Daemon/CLI em Go (`ordd.exe` e `ord.exe` + SQLite `ord.db` + Argon2id/TOTP) e frontend React/TypeScript/Vite embutido em `web/dist`, rodando no Windows como serviço `ToxicLoopZDaemon` (`C:\Program Files\ToxicLoopZ\`, dados em `C:\ToxicLoopZ`, instâncias `chernarus_1` e `tst`).
- **Base Anterior:** `main` até `v0.4.0-cr005` (`2283602`) e `Spike S-9` (`a99a19d`), com `CR-001` a `CR-004`, Validador Interativo, Políticas Operacionais dos Subsistemas, `Spike S-9` (`areaflags.map` via `io.ReaderAt`), correção do ciclo de vida `ObjectURL`/Leaflet e manuais em `docs/` já consolidados.

## Premissas Invioláveis
1. **Isolamento de processos (ADR-03):** Reiniciar ou parar `ToxicLoopZDaemon` (`ordd.exe`), operar a fila SteamCMD, manipular junctions NTFS ou aplicar alterações de mods nunca deve encerrar ou reiniciar processos `DayZServer_x64.exe` já em execução.
2. **Zero vazamento de segredos e integridade de auditoria (ADR-05):** Credenciais Steam, senhas, códigos Steam Guard, hashes, segredos TOTP ou tokens nunca entram em `audit_logs`, logs, `StreamBroker`/WebSocket ou respostas JSON; `audit.Verify` deve permanecer íntegro.
3. **Semântica estrita de erro na UI (ADR-08):** Manter distinção visual clara entre `401`/`403` (*acesso restrito*), conflitos (`409`/`412`) e falhas de rede / `5xx` (*serviço indisponível*), preservando rascunhos em caso de erro.
4. **Sem seletor de diretórios do host na UI e integridade de `mpmissions/`:** Inclusão de mod local usa caminho absoluto validado no backend (`validateLocalSourcePath`) sem navegador de pastas do servidor na UI, e arquivos em `mpmissions/` não são tocados fora das operações previstas.

## Entregas das 5 Fatias (Lote SteamCMD & Mods/Junctions)
1. **Fatia 1 — Lote de downloads SteamCMD (`internal/jobs`, `internal/steamcmd`, `internal/mods`, `cmd/ordd`, `fakesteamcmd`):**
- Agrupa jobs `download_mod` elegíveis (`queued`) da mesma faixa de prioridade e `job_type` sem atravessar `deploy` ou `update_server`, respeitando `q.paused.Load()`, limite `DefaultMaxBatch = 20` e deduplicação por `workshop_id`.
- Faz claim atômico (`StartJob`) com re-leitura pós-claim (`GetJob`) para capturar promoção a `repair = true`, publica `KindCmd` sanitizado no `StreamBroker` sem vazar segredos e atualiza progresso/conclusão por item (`Progress`/`Finish`), preservando itens `running` no shutdown sem encerrar `DayZServer_x64.exe`.
- Publica imediatamente os itens íntegros do lote, isola falhas parciais e executa fallback individual via `Download` apenas para itens não confirmados/falhos (sem fallback em erro fatal de sessão/espaço ou cancelamento de contexto).
2. **Fatia 2 — Junctions físicas `@<NomeDoMod>` em `server\` (`internal/depot`, `internal/store`, `internal/supervisor`, `internal/doctor`):**
- Resolve nomes físicos `@<NomeDoMod>` via `depot.ResolveLinkNames` (substituindo espaços por `_` — Opção A, sanitizando caracteres proibidos/reservados do Windows, aplicando limite de 64 caracteres e resolvendo colisões case-insensitive com sufixo `_<workshop_id>`), mantendo todas as referências internas por `workshop_id`.
- Atualiza `-mod=` e `-serverMod=` no boot do supervisor, migra junctions legadas `@<ID>` apontando para `depot/mods` apenas em instâncias paradas e ajusta o `doctor` (`Warn` em instâncias ativas sem tocar em `DayZServer_x64.exe`; `Error` + migração em instâncias paradas).
3. **Fatia 3 — API de Jobs enriquecida e `PUT /v1/instances/{id}/mods` (`internal/api`, `internal/mods`, `internal/store`):**
- Expõe `workshop_id` e `repair` (`omitempty`) em `api.Job` para `job_type == "download_mod"` sem vazar segredos.
- Implementa `Manager.ApplyInstanceMods` e a rota `PUT /v1/instances/{id}/mods` (`inst(auth.RoleAdmin)` em `authz.go`, validada por `TestEveryRouteHasPolicy`), aplicando atomicamente adições, remoções, `enabled`, `mod_type`, `load_order` em 2 fases (`NegateAllInstanceLoadOrders`), `pinned_version` e `MarkConfigPending` sem interromper `DayZServer_x64.exe`, com auditoria (`mod.apply`) e revisão em `config_revisions`.
4. **Fatia 4 — Frontend `Depot.tsx` e `Queue.tsx` (`web/src/api.ts`, `web/src/format.ts`, `web/src/pages/Depot.tsx`, `web/src/pages/Queue.tsx`):**
- Adiciona `workshopItemUrl(workshopId, source)` para gerar link externo seguro do Steam Workshop apenas quando `source !== "local"` e o ID for numérico válido.
- Exibe status dinâmico (`Atualizando…` / `Reparando…`) enquanto houver job ativo na fila `steamcmd` e limpa automaticamente o indicador ao atingir estado terminal, além de exibir `reparar mod` e `@<workshop_id>` em `Queue.tsx` e manter a semântica de erro ADR-08.
5. **Fatia 5 — Frontend `InstanceDetail.tsx` (`web/src/api.ts`, `web/src/pages/InstanceDetail.tsx`):**
- Implementa rascunho de mods com **Aplicar** (`PUT /v1/instances/{id}/mods`) e **Descartar**, controle de `enabled`, preservação do rascunho em erro, bloqueio de **Recriar Links** com alterações pendentes e aviso explícito de que `DayZServer_x64.exe` ativo não é encerrado e que as mudanças valem no próximo restart (`config_pending_restart`).
- Remove o campo manual de `slug` na aba Mods da instância e deriva automaticamente `local_<slug>` a partir do nome/caminho informado (sem seletor de diretórios do host), além de exibir o link do Workshop apenas para mods não locais.

## Próximos Passos Operacionais e Backlog
- **Commit, deploy e diagnóstico:** Revisar `git status`, commitar as alterações das 5 fatias, atualizar `C:\Program Files\ToxicLoopZ\ordd.exe` (e `ord.exe` quando aplicável) via `ToxicLoopZDaemon` mantendo `DayZServer_x64.exe` isolado e executar `ordd.exe doctor` para confirmar `audit_chain` íntegra.
- **Higiene e backlog opcional:** Avaliar limpeza dos 3 avisos pré-existentes de `golangci-lint` (`internal/api/console.go:243` e `internal/api/console_test.go:231,269`), revisão do aviso residual em `db/messages.xml` quando aplicável e evolução PWA mobile.
