---
trigger: always_on
---

# regra.md — Padrão de Engenharia ToxicLoopZ

## 1. Postura e Fluxo de Trabalho
- **Objetividade:** Sem rodeios e sem validação automática. Apontar riscos de segurança, gargalos de concorrência, acoplamento excessivo e suposições não verificadas.
- **Fatos vs. Inferências:** Não inventar endpoints, tabelas do `ord.db`, flags do SteamCMD ou comportamento do serviço Windows. Se faltar contexto de um arquivo, ler antes de propor alteração.
- **Fluxo Plan / Act / Audit:**
  - **Plan:** Mapear impacto em Backend (`ordd.exe` / `ord.exe`), Frontend (`web/`), Banco (`ord.db`) e Serviço Windows (`ToxicLoopZDaemon`) antes de editar código.
  - **Act:** Implementar mudanças cirúrgicas, mantendo compatibilidade retroativa com instâncias existentes.
  - **Audit:** Executar os portões reais de qualidade antes de encerrar:
    - Frontend: `npm --prefix web run typecheck`, `npm --prefix web run test` e `npm --prefix web run build`.
    - Backend: `gofmt -s -l .`, `golangci-lint run`, `go test -race ./...` e build `CGO_ENABLED=0` de `ordd.exe` e `ord.exe`.
- **Escopo:** Entregas organizadas por Change Request (`CR-00X`), sem prazos artificiais.

---

## 2. Arquitetura e Isolamento Operacional (ADR-01, ADR-03)
- **Dois binários Go puros (`CGO_ENABLED=0`):**
  - `ordd.exe` (`cmd/ordd`): daemon/serviço Windows (`NT SERVICE\ToxicLoopZDaemon`, nunca `LocalSystem`) + comandos administrativos offline (`migrate`, `doctor`, `auth`, `secrets`, `firewall`, `tls`).
  - `ord.exe` (`cmd/ord` → `internal/cli/ordcmd`): CLI operacional via Named Pipe (`\\.\pipe\ord`) ou HTTPS.
- **SPA embutida:** `web/embed.go` incorpora `web/dist` no `ordd.exe` (`//go:embed all:dist`). Sempre rodar `npm --prefix web run build` **antes** do `go build` de `ordd.exe`.
- **Isolamento de processos e proteção do host:** Processos `DayZServer_x64.exe` são desacoplados do ciclo de vida do daemon. **Nunca** encerrar `DayZServer_x64.exe`, reiniciar o serviço instalado em `C:\Program Files\ToxicLoopZ\` nem modificar `C:\ToxicLoopZ\instances\` ou `storage_*` sem autorização expressa do administrador.
- **Fronteira de responsabilidade:** Toda validação de permissão (RBAC/MFA), execução de processo, escrita em disco e acesso ao RCon pertence exclusivamente ao backend Go. O frontend é apenas camada de apresentação e controle.

---

## 3. Regras de Backend (Go / `ordd.exe` e `ord.exe`)
- **Tratamento de erros:** Nunca ignorar erros (`_`). Propagar sempre com contexto (`fmt.Errorf("acao: %w", err)`) e logar com clareza no daemon.
- **Concorrência e ciclo de vida:**
  - Todo loop em goroutine (supervisor, liveness, updates, SteamCMD, RCon, WebSockets) deve respeitar `context.Context` e `SERVICE_ACCEPT_PRESHUTDOWN` para encerramento limpo.
  - Proteger estado compartilhado com `sync.Mutex` / `sync.RWMutex` ou channels, e coordenar mutações concorrentes de instância via `store.InstanceLocks` (`TryLockExclusive` vs. `TryEnterMutation` → `409 Conflict`).
- **Execução de comandos externos (`steamcmd.exe` / `DayZServer_x64.exe`):**
  - Nunca montar comandos via shell (`cmd /C`) ou concatenação de string. Usar `exec.CommandContext(ctx, bin, args...)` com argumentos isolados e cancelamento/timeout explícito.
- **Central Economy e Escrita Atômica no Windows (ADR-07):**
  - Edições da Central Economy operam sobre o rascunho em `ord.db` com concorrência otimista (`draft_rev` → `409 Conflict`), edição cirúrgica preservando comentários/formatação (`internal/content/xmlpatch`) e bloqueio de arquivos estruturados no editor bruto (`ClassifyMissionConfig`).
  - Validar sintaxe (XML/JSON) antes de gravar. Em publicações na missão e em `configs\serverDZ.cfg`, escrever em temporário no mesmo diretório, chamar `f.Sync()` e promover via `MoveFileExW` (`MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH`), preservando sempre `storage_*`.
- **Orçamento de memória (`< 40 MB`, ADR-09):**
  - Arquivos grandes de missão (`mapgrouppos.xml`, `areaflags.map` de 75–84 MiB) devem ser processados via streaming (`xml.Decoder`) ou leitura posicional (`io.ReaderAt`) — nunca carregar o arquivo inteiro em RAM com `os.ReadFile`.

---

## 4. Regras de Banco de Dados e Auditoria (SQLite / `ord.db`, ADR-02, ADR-05)
- **Driver e Pools:** `modernc.org/sqlite` (Go puro), mantendo `journal_mode=WAL`, `foreign_keys=ON` e `busy_timeout`, respeitando a separação `Store.Write` (`MaxOpenConns=1`, transações serializadas via `Store.InTx`) e `Store.Read`.
- **Queries seguras e `sqlc`:** 100% queries parametrizadas, priorizando consultas tipadas em `internal/store/queries/` geradas pelo `sqlc` (`internal/store/dbq`). Concatenação de SQL é proibida.
- **Migrações:**
  - Toda alteração de schema entra via migração versionada em `internal/store/migrations/` e nunca pode destruir dados de instâncias já configuradas.
- **Auditoria e Configurações Dinâmicas:**
  - Mutações administrativas/sensíveis devem gravar em `audit_logs` mantendo íntegra a cadeia SHA-256 (`internal/audit`, verificada por `ordd doctor`) com `scrub` de campos sensíveis.
  - Políticas operacionais dinâmicas vivem em `daemon_settings` no `ord.db`; nunca reescrever `ord.toml` programaticamente.

---

## 5. Regras de Frontend (`web/` — React 19 + TypeScript + Vite)
- **Tipagem estrita:** Proibido `any` desnecessário; interfaces/types explícitos espelhando os structs JSON do Go.
- **Cliente API, Sessão em Memória e Semântica ADR-08 (`web/src/api.ts`):**
  - Centralizar chamadas HTTP/WebSocket em `api.ts` / hooks dedicados (nunca espalhar `fetch` solto em páginas/componentes).
  - `accessToken` vive exclusivamente em memória (sem `localStorage`/`sessionStorage`), respeitando `authEpoch` para descartar refreshes obsoletos após logout/troca de conta.
  - Diferenciar `401`/`403` real no refresh (encerra sessão) de `5xx`/erro de rede (`"unavailable"`, preserva sessão ativa), `409 Conflict` (conflito de `draft_rev`/lock) e `403` com exigência de TOTP (aciona modal `withOTP` preservando o formulário).
  - Tratar explicitamente estados de `loading`, `error` e `empty`, cuidar do ciclo de vida de `URL.createObjectURL` / `revokeObjectURL` nos mapas Leaflet (`useMapImageUrl`) e isolar relógios de 1 s (`useClockSecond`) para evitar re-renders globais.
- **Ações destrutivas:** Wipe, parada/shutdown de servidor, remoção em lote, troca de missão, alteração de senha/TOTP ou exclusão de instância exigem confirmação explícita na UI.

---

## 6. Segurança, RBAC e Acesso Remoto (ADR-04, ADR-05, ADR-06)
- **Matriz declarativa de RBAC + Step-Up MFA:**
  - Toda nova rota HTTP em `internal/api` **deve** ter política declarada em `internal/api/authz.go` (garantida por `TestEveryRouteHasPolicy`).
  - Operações sensíveis/destrutivas exigem step-up TOTP no cabeçalho `X-Ord-OTP` (API keys `ord_sk_...` nunca satisfazem MFA).
- **Sessão não persistente (CR-004):** Cookie `ord_refresh` estritamente de sessão (`HttpOnly`, `SameSite=Strict`, `Path=/api/auth`, **sem** `Max-Age`/`Expires`); no boot do `ordd`, revogar refresh tokens ativos e derivar segredo JWT efêmero.
- **WebSockets e Redação RBAC:** Autenticar WebSockets pelo 1º frame JSON `{type:"auth", token}` (nunca JWT em query string) e redigir IPs/GUIDs para perfis `Viewer`.
- **Zero vazamento de segredos:** Senhas (`password`, `admin_password`, `rcon_password`), segredos TOTP, chaves DPAPI (`master.key.dpapi`) e tokens nunca podem vazar em respostas da API, diffs, stdout ou logs (incluindo stream sanitizado do SteamCMD).
- **Exposição externa e Path Traversal:** Validar origem/cabeçalhos de segurança, manter rate limiting/lockout em login/TOTP e validar todo caminho recebido pela API contra o diretório base real (`CleanRelPath` + verificação de escapes por symlink/junction).

---

## 7. Documentação Oficial, Releases (`CR-00X`) e Git
- **Padrão visual de documentos (`ord-docs`):** Todo relatório, manual, especificação de `CR-00X` ou descritivo em PDF/HTML **deve** usar obrigatoriamente a skill `ord-docs` (identidade `ToxicLoopZ` · `DIE · Divisão ADM` · `by OrdepRoinuj` · `Powered by Gemi & Gravi`).
- **Unidade de entrega:** Toda feature ou bloco de melhoria entra via Change Request numerado (`CR-001`, `CR-002`, ..., `CR-00X`).
- **Tags de release:** Seguir o padrão semântico acoplado ao CR: `v0.<minor>.<patch>-cr<NNN>` (ex.: `v0.4.0-cr005`).
- **Critério de merge de um CR:**
  - [ ] Frontend passa em `npm --prefix web run typecheck`, `npm --prefix web run test` e `npm --prefix web run build`.
  - [ ] Backend passa em `gofmt -s -l .`, `golangci-lint run` e `go test -race ./...`, compilando `ordd.exe` (com `web/dist` atualizado) e `ord.exe` com `CGO_ENABLED=0`.
  - [ ] Novas rotas cobertas em `internal/api/authz.go` (`TestEveryRouteHasPolicy`) e migrações do `ord.db` testadas sobre banco existente e banco zerado.
  - [ ] Nenhum segredo, `.db` de produção, `master.key.dpapi` ou credencial local no diff do Git.
