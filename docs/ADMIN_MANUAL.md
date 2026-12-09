# Manual do Administrador — ToxicLoopZ

Guia operacional completo para administradores e operadores do **ToxicLoopZ** (ORD Modding) em servidores Windows dedicados de DayZ.

> **Console elevado:** Comandos marcados com 🛡 exigem um **PowerShell executado como Administrador**. O pipe local do daemon (`\\.\pipe\ord`) e o diretório de dados (`C:\ToxicLoopZ`) são restritos por ACL a `Administrators`, `SYSTEM` e à conta virtual `NT SERVICE\ToxicLoopZDaemon`.

---

## Sumário

1. [Visão Geral e Papéis (RBAC + MFA/TOTP)](#1-visão-geral-e-papéis-rbac--mfatotp)
2. [Regras de Ouro Operacionais](#2-regras-de-ouro-operacionais)
3. [Procedimentos Passo a Passo (PowerShell & Painel Web)](#3-procedimentos-passo-a-passo-powershell--painel-web)
4. [Playbook de Resolução de Problemas (Troubleshooting)](#4-playbook-de-resolução-de-problemas-troubleshooting)

---

## 1. Visão Geral e Papéis (RBAC + MFA/TOTP)

### 1.1 Arquitetura Operacional

O ToxicLoopZ opera a partir de dois executáveis Go independentes e sem dependências externas de runtime:

| Componente | Caminho Padrão | Função |
| :--- | :--- | :--- |
| **`ordd.exe`** | `C:\Program Files\ToxicLoopZ\ordd.exe` | Daemon principal registrado no Windows SCM como serviço **`ToxicLoopZDaemon`** (conta virtual `NT SERVICE\ToxicLoopZDaemon`). Supervisiona instâncias, gerencia a fila SteamCMD, expõe o Named Pipe local (`\\.\pipe\ord`) e serve a API HTTP + painel web React embutido (`web/dist`). |
| **`ord.exe`** | `C:\Program Files\ToxicLoopZ\ord.exe` | CLI administrativa do dia a dia. Conecta-se por padrão ao pipe local (`\\.\pipe\ord`) ou remotamente via HTTPS (`--api-url` + chave de API via variável de ambiente). |

Estrutura padrão do diretório de dados (`ORD_DATA_DIR = C:\ToxicLoopZ`):

| Caminho | Conteúdo |
| :--- | :--- |
| `C:\ToxicLoopZ\config\ord.toml` | Configuração estática opcional do daemon (bind HTTP, TLS, segredo base JWT, webhook Discord, padrões iniciais). |
| `C:\ToxicLoopZ\config\master.key.dpapi` | Chave mestra AES-256-GCM protegida pela DPAPI do Windows (cifra senhas RCon, senhas de `serverDZ.cfg` e segredos TOTP). |
| `C:\ToxicLoopZ\data\ord.db` | Banco SQLite em modo WAL com `synchronous(FULL)` (instâncias, revisões, rascunhos CE, fila de jobs, políticas operacionais e cadeia de auditoria híbrida SHA-256/`hmac-sha256:`). |
| `C:\ToxicLoopZ\depot\` | Depósito central versionado de mods do Workshop e mods locais (`local_<slug>`), compartilhado via *junctions* NTFS. |
| `C:\ToxicLoopZ\imports\` | Pasta dedicada e exclusiva para entrada de mods locais antes de acionar a importação pelo painel ou CLI. |
| `C:\ToxicLoopZ\instances\<slug>\` | Diretório isolado de cada instância (`server\`, `configs\serverDZ.cfg`, `profiles\`, `backups\`, `wipes\`). |
| `C:\ToxicLoopZ\maps\` | Imagens customizadas de mapas enviadas pelo painel (`<mapa>.png` / `.jpg` / `.webp`). |
| `C:\ToxicLoopZ\steamcmd\steamcmd.exe` | Instalação dedicada do SteamCMD. |
| `C:\ToxicLoopZ\logs\ordd.log` | Log estruturado rotacionado do daemon. |

---

### 1.2 Matriz de Papéis (RBAC)

Cada usuário pode possuir um **papel global** (válido em todo o painel e todas as instâncias) e/ou **papéis por instância** (restritos a um `<slug>` específico). O papel efetivo numa instância é o maior entre o global e o vínculo específico da instância.

| Papel | Escopo Típico | Permissões Principais |
| :--- | :--- | :--- |
| **`Viewer`** | Global ou Instância | Leitura de visão geral, instâncias, logs REST (`GET /v1/instances/{id}/logs`, inclusive `follow=1`) e console WebSocket em modo somente leitura com **redação automática de IPv4, IPv6 e GUIDs**, lista de jogadores (**sem** IP e GUID), jobs filtrados apenas às instâncias autorizadas, histórico/diff de configuração, backups/wipes e leitura completa do Editor de Conteúdo (Loot, Validador, Saúde da Economia, Definições, Economy Core, Clima, Territórios e Spawns). |
| **`Moderator`** | Global ou Instância | Tudo de `Viewer` + iniciar (`start`), parar graciosamente (`stop` sem `--force`) e reiniciar (`restart`) a instância; ver IP e GUID de jogadores; enviar comandos BattlEye RCon no console ao vivo; consultar atualizações de mods da instância (`POST /v1/instances/{id}/mods/check`). |
| **`Admin`** | Global ou Instância | Tudo de `Moderator` + editar configurações da instância e trocar missão (`set-mission`), criar/restaurar backups, executar `wipe`/`wipe-undo`, `cleanup`, `deploy` e `relink`, gerenciar mods da instância (`add`, `remove`, `reorder`, `pin`, `sync`), editar/validar/corrigir/publicar/reverter rascunhos da Central Economy. Com **Admin Global**: visualizar `/ops/audit` (`GET /v1/audit`, `GET /v1/audit/verify`), `/ops/services` (`GET /v1/service/status`, `GET /v1/service/config`), cancelar jobs da fila, rodar GC do depósito, gerenciar imagens/tamanhos de mapas e ajustar agendamento de checagens SteamCMD (`PUT /v1/updates/schedule`, `POST /v1/updates/check`). |
| **`Owner`** | Global | Controle total do servidor + criar e excluir instâncias (`POST /v1/instances`, `DELETE /v1/instances/{id}`), autenticar conta Steam (`POST /v1/steam/auth`), gerenciar usuários, papéis e API keys (`/v1/auth/*`), editar/restaurar políticas operacionais dos subsistemas (`PUT /v1/service/config`), pausar/retomar subsistemas internos e reiniciar/parar o próprio `ToxicLoopZDaemon` (`/ops/services`). |

---

### 1.3 Quando o Código MFA (TOTP) é Exigido

Em acessos remotos pelo painel web (cabeçalho `X-Ord-OTP`), ações críticas exigem validação de **step-up MFA (TOTP de 6 dígitos)**:

- **Ciclo de vida e destrutivas de instância:**
  - Excluir instância (`DELETE /v1/instances/{id}`) — `Owner` + TOTP.
  - Parada forçada (`POST /v1/instances/{id}/stop` com `force=true`) — `Moderator+` + TOTP.
  - Restaurar backup (`POST /v1/instances/{id}/backups/{bid}/restore`) — `Admin+` + TOTP.
  - Executar wipe ou desfazer wipe (`POST /v1/instances/{id}/wipe`, `POST /v1/instances/{id}/wipe-undo`) — `Admin+` + TOTP.
- **Configuração sensível da instância:**
  - Alterar `password` (senha de entrada), `admin_password` ou `rcon_password` em `POST /v1/instances/{id}/config` — `Admin+` + TOTP.
  - Trocar o diretório da missão ativa (`PUT /v1/instances/{id}/config/mission`) — `Admin+` + TOTP.
- **Identidade e acesso:**
  - Redefinir senha ou TOTP de outro usuário (`POST /v1/auth/users/{uid}/password`, `POST /v1/auth/users/{uid}/totp`) — `Owner` + TOTP.
  - Criar API key (`POST /v1/auth/keys`) — `Owner` + TOTP.
- **Serviço e subsistemas críticos:**
  - Reiniciar ou parar o serviço `ToxicLoopZDaemon` (`POST /v1/service/restart`, `POST /v1/service/stop`) — `Owner` + TOTP.
  - Pausar o subsistema de **Liveness e Memória** (`POST /v1/service/subsystems/liveness/stop`) — `Owner` + TOTP.

> **Observações sobre MFA:**
> - Comandos locais via Named Pipe (`ord.exe` em PowerShell elevado no próprio host) operam como `Owner` do sistema operacional e não solicitam TOTP.
> - **API keys** (`ord_sk_...`) não possuem TOTP vinculado e, por design, são **sempre bloqueadas** em qualquer rota que exija MFA.

---

## 2. Regras de Ouro Operacionais

### 2.1 Isolamento Estrito entre `ToxicLoopZDaemon` e `DayZServer_x64.exe`
- O `DayZServer_x64.exe` **não morre** quando o serviço `ToxicLoopZDaemon` é parado, atualizado ou reiniciado.
- Você pode atualizar `ordd.exe` e reiniciar `ToxicLoopZDaemon` com jogadores conectados sem derrubar nenhuma partida. Ao subir novamente, o daemon reconcilia os PIDs em execução, reconecta o broker BattlEye RCon e retoma o monitoramento automaticamente.
- No encerramento do serviço (`Stop`), o daemon impõe um prazo duro de **20 segundos** para concluir o fechamento limpo de `ord.db` e encerrar sem ficar preso em `STOP_PENDING`, mantendo `DayZServer_x64.exe` intacto. No reinício próprio (`restart-self`), o helper destacado aguarda a parada e reinicia o serviço numa janela de até **120 segundos**.
- Apenas um desligamento/reinício real do sistema operacional Windows aciona o evento `PRESHUTDOWN` do serviço para encerrar as instâncias de forma limpa (`#lock` + `#shutdown`), gravando `stop_reason = host_preshutdown` e **preservando `desired_state`** para que as instâncias voltem automaticamente quando o host religar (ao contrário de paradas manuais, que zeram `desired_state`).
- **Isolamento de ambiente e credenciais em processos filhos:** ao iniciar `DayZServer_x64.exe` ou `steamcmd.exe`, o daemon filtra automaticamente todas as variáveis de ambiente com prefixo `ORD_*`. Na autenticação Steam, a senha e o código Steam Guard são enviados exclusivamente via `stdin`, nunca expostos na linha de comando do processo.

### 2.2 Rascunho vs. Publicação na Central Economy e `types.bin`
- **Toda edição no Editor de Conteúdo acontece primeiro no rascunho (`draft` no `ord.db`)**, nunca alterando diretamente `mpmissions/` enquanto você edita.
- Ao clicar em **Publicar**:
  - Se a instância estiver **parada**, os arquivos são gravados atomicamente em `mpmissions/` imediatamente (com backup automático da revisão anterior).
  - Se a instância estiver **rodando**, o pacote fica agendado (`pending_publish`) para ser aplicado **no próximo boot**, ou você pode escolher **Publicar e reiniciar** (enviando avisos progressivos via RCon antes do `#shutdown`).
- **Comportamento de `storage_1/data/types.bin`:** o motor do DayZ persiste contadores e estado de economia em `storage_1/data/types.bin`. Mudanças em `types.xml` (como redução de `nominal` ou ajuste de `lifetime`/`restock`) **convergem gradualmente** conforme itens existentes no mapa expiram ou são coletados pelos jogadores. **Nunca apague `storage_1/data/types.bin` manualmente ou automaticamente** para "forçar" mudanças de loot — use apenas as ferramentas de edição/publicação e, quando intencionalmente desejado em fim de temporada, o comando oficial de `wipe`.

### 2.3 Sessão Não Persistente e Invalidação no Boot (CR-004)
- O `access_token` JWT vive **exclusivamente na memória RAM da aba do navegador** (nunca é salvo em `localStorage` ou `sessionStorage`).
- O `refresh_token` trafega apenas no cookie `ord_refresh` (`HttpOnly`, `SameSite=Strict`, `Path=/api/auth`, `Secure` sob HTTPS), emitido **sem `Max-Age` ou `Expires`**. Ao fechar completamente o navegador, a sessão encerra.
- Sempre que o `ToxicLoopZDaemon` inicia (ou o servidor Windows reinicia), o daemon **revoga todos os refresh tokens anteriores no banco** e deriva uma nova chave efêmera de assinatura JWT para aquele boot. Todos os operadores precisarão autenticar novamente após um reinício do daemon/host.

### 2.4 Acesso Remoto Seguro (Tailscale / Cloudflare Tunnel / HTTPS)
- **Nunca abra a porta da API HTTP (`8740`) nem portas RCon no roteador/NAT público.** O BattlEye RCon permanece sempre vinculado a `127.0.0.1` e protegido por regra explícita de bloqueio externo no Windows Firewall.
- **Opção A — Tailscale + MagicDNS:**
  1. Mantenha `api_bind = "127.0.0.1:8740"` em `C:\ToxicLoopZ\config\ord.toml`.
  2. Instale o **Tailscale** no servidor Windows e nos dispositivos dos administradores, ativando **MagicDNS** e certificados HTTPS na tailnet.
  3. Publique o loopback local apenas para sua tailnet com TLS automático:
     ```powershell
     tailscale serve --bg 8740
     ```
  4. Acesse pelo endereço HTTPS MagicDNS da máquina (`https://<nome-do-host>.<sua-tailnet>.ts.net`). Como a conexão chega via `127.0.0.1` com `X-Forwarded-Proto: https`, o `ordd` marca automaticamente o cookie `ord_refresh` como `Secure` e registra o IP real do cliente na auditoria.
- **Opção B — Cloudflare Tunnel (`cloudflared`) com Proxy Confiável:**
  - Quando o painel for exposto atrás de um Cloudflare Tunnel local, defina a variável de ambiente **`ORD_TRUSTED_PROXY=cloudflare`** no serviço `ToxicLoopZDaemon`.
  - Com essa flag ativa, o daemon resolve o IP real do cliente a partir do cabeçalho **`CF-Connecting-IP`** para registros de auditoria e rate-limit de login/TOTP, rejeitando falsificações de `X-Forwarded-For` vindas de origens não confiáveis. Sem `ORD_TRUSTED_PROXY=cloudflare`, cabeçalhos de proxy de clientes externos são ignorados.
- **Redação automática de logs para `Viewer`:** tanto o console WebSocket (`/api/instances/{id}/console/ws`) quanto o endpoint REST de leitura/streaming de logs (`GET /v1/instances/{id}/logs`, inclusive com `follow=1`) mascaram automaticamente **IPv4, IPv6 e GUIDs** linha a linha para qualquer papel inferior a `Moderator`.

---

## 3. Procedimentos Passo a Passo (PowerShell & Painel Web)

### 3.1 Diagnóstico Completo com `ordd.exe doctor` 🛡

Execute o diagnóstico sempre após instalações, atualizações, mudanças de pastas ou incidentes:

```powershell
& 'C:\Program Files\ToxicLoopZ\ordd.exe' doctor
```

Para saída estruturada JSON ou reparo seguro automático de *junctions* em instâncias paradas:

```powershell
& 'C:\Program Files\ToxicLoopZ\ordd.exe' doctor --json
& 'C:\Program Files\ToxicLoopZ\ordd.exe' doctor --fix
```

**Como interpretar os níveis retornados na coluna `NIVEL`:**

| Nível | Código de Saída | Significado e Ação Recomendada |
| :--- | :---: | :--- |
| **`ok`** | `0` | Verificação íntegra (`master_key` DPAPI, `migrations` em dia — 10 migrações até `00010_stop_reason.sql`, `audit_chain` íntegra na verificação híbrida SHA-256 histórico + novos registros assinados com `hmac-sha256:`, `data_dir_acl` restrita, `junctions` válidas, binários presentes). |
| **`fixed`** | `0` | Usado com `--fix`: problema seguro reparado na hora (ex.: *junctions* recriadas em instância parada). |
| **`warn`** | `0` | Atenção operacional sem queda imediata: disco com `< 10%` livre (`disk`), ACL aberta a usuários comuns (`data_dir_acl`), subsistema pausado em memória (`subsystems_paused`), `<shutdown>1` em `db/messages.xml` (`messages_xml`), boot consumindo `> 70%` do `ready_timeout` (`ready_timeout`), alterações pendentes de restart (`config_pending`), regra Allow genérica no Firewall sem bloqueio RCon (`firewall_generic`) ou *junctions* divergentes com instância rodando (serão recriadas no próximo boot). |
| **`error`** *(falha)* | `1` | Falha crítica que exige ação antes de operar: chave mestra ausente/ilegível (`master_key`), migrações pendentes (`migrations`), quebra na cadeia de auditoria (`audit_chain`), `DayZServer_x64.exe` ou `BEServer_x64.dll` ausente (`server_bin` / `battleye`), *junctions* quebradas com instância parada (`junctions`) ou instância travada em `crash_loop`. |

---

### 3.2 Atualização de `ordd.exe` / `ord.exe` e Reinício Seguro do Daemon 🛡

As instâncias `DayZServer_x64.exe` **continuam rodando normalmente** durante todo este procedimento:

```powershell
# 1. Pare apenas o servico do gerenciador (NAO para o DayZServer_x64.exe)
Stop-Service ToxicLoopZDaemon

# 2. Substitua os binarios em C:\Program Files\ToxicLoopZ\
Copy-Item -Force .\ordd.exe 'C:\Program Files\ToxicLoopZ\ordd.exe'
Copy-Item -Force .\ord.exe  'C:\Program Files\ToxicLoopZ\ord.exe'

# 3. Aplique eventuais migracoes novas no ord.db antes de subir (obrigatorio quando houver migracao nova; 10 migracoes ate 00010_stop_reason.sql)
& 'C:\Program Files\ToxicLoopZ\ordd.exe' migrate up

# (Opcional) Reaplicar de forma idempotente binPath, conta de servico, PRESHUTDOWN, recuperacao e DACL:
# & 'C:\Program Files\ToxicLoopZ\ordd.exe' service install

# 4. Inicie novamente o servico e valide a saude geral (incluindo audit_chain hibrida SHA-256/hmac-sha256:)
Start-Service ToxicLoopZDaemon
& 'C:\Program Files\ToxicLoopZ\ordd.exe' doctor
```

> **Pelo Painel Web (`/ops/services`):** Caso os binários já estejam atualizados (ou você queira apenas reiniciar o daemon para limpar subsistemas pausados), um `Owner` com TOTP pode clicar em **Reiniciar Serviço** em **Operação → Serviços**. O daemon devolve `202 Accepted`, aciona o helper destacado `restart-self` (janela de `120 s` com prazo duro de `20 s` no `Stop` do daemon) e reconecta automaticamente quando o novo PID assume.
>
> **Idempotência de `ordd.exe service install`:** executar `service install` quando o serviço `ToxicLoopZDaemon` já existe é seguro e não derruba `DayZServer_x64.exe`; o comando reaplica `binPath`, conta `NT SERVICE\ToxicLoopZDaemon`, suporte a `PRESHUTDOWN`, política de recuperação e DACL de serviço/diretórios.

---

### 3.3 Gestão de Instâncias pela CLI (`ord.exe`) 🛡

> **Dica Crítica — QuickEdit Mode no PowerShell / Console do Windows:**
> No Windows, se o *Modo de Edição Rápida* (*QuickEdit*) estiver habilitado numa janela de terminal e alguém clicar com o mouse dentro dela (selecionando texto), o Windows **congela a saída padrão** do processo ligado àquele console até que `Enter` ou `Esc` seja pressionado.
> - O `ToxicLoopZDaemon` executa `DayZServer_x64.exe` em background sem janela de console interativa, protegendo o servidor desse congelamento.
> - Ao acompanhar logs longos com `ord.exe instance logs <slug> -f` ou deploys com `--wait` via RDP, evite deixar texto selecionado na janela do PowerShell ou desative *QuickEdit* nas propriedades do terminal administrativo.

Comandos essenciais do ciclo de vida de uma instância (`<slug>`, ex.: `chernarus_1`):

> **Operações assíncronas e escopo de jobs:** `start`, `stop` e `restart` operam de forma assíncrona na API, retornando `202 Accepted` com o `job_id` correspondente para acompanhamento em tempo real sem travar requisições HTTP. Em `GET /v1/jobs` e na tela **Fila**, cada usuário enxerga apenas os jobs pertencentes às instâncias para as quais possui permissão.
>
> **Pré-checagem antes de atualizar ou reimplantar (`InstanceDetail`):** no painel web, antes de confirmar **Aplicar atualização** ou **Reimplantar**, o sistema abre um diálogo de pré-checagem (`GET /v1/instances/{id}/updates/precheck`) que valida:
> 1. **Fila SteamCMD:** se está livre, ocupada por outro download ou pausada;
> 2. **Saúde RCon:** status sanitizado da conexão BattlEye RCon (sem expor credenciais);
> 3. **Espaço livre em disco:** emite aviso quando o volume da instância possui menos de **5 GiB** livres.
>
> Se houver pendência crítica (como fila SteamCMD pausada ou ocupada), o botão de confirmação fica bloqueado para evitar parar a instância sem necessidade.

```powershell
# Inspecionar status, PID, portas, missao ativa, crashes e diagnostico do ultimo boot
ord.exe instance inspect chernarus_1

# Subir instancia (aguarda o BattlEye RCon aceitar login; tambem retoma de crash_loop)
ord.exe instance start chernarus_1

# Reiniciar com avisos progressivos aos jogadores (say -1), #lock e #shutdown
ord.exe instance restart chernarus_1 --reason "Manutencao programada" --warn-mins 10,5,1

# Parar graciosamente (#lock e #shutdown) com avisos previos
ord.exe instance stop chernarus_1 --warn-mins 5,1

# Parada com fallback forcado somente se o RCon nao encerrar apos o prazo minimo
ord.exe instance stop chernarus_1 --force --force-after 180s --yes

# Ler e acompanhar logs em tempo real (tipos: rpt, script, crash, adm)
ord.exe instance logs chernarus_1 --type rpt --lines 200 -f

# Limpar logs antigos, crash dumps e snapshots de wipe fora do prazo de retencao
ord.exe instance cleanup chernarus_1 --logs --dumps --wipes --dry-run
ord.exe instance cleanup chernarus_1 --logs --dumps --wipes

# Executar wipe reversivel (world = preserva players.db*; full = move todo o storage_1)
# Requer instancia parada
ord.exe instance wipe chernarus_1 --mode world --yes

# Desfazer o ultimo wipe (somente se a instancia AINDA NAO subiu apos o wipe)
ord.exe instance wipe-undo chernarus_1 --yes

# Reparar/atualizar os binarios do DayZ Server via SteamCMD app_update validate (instancia parada)
ord.exe instance deploy chernarus_1 --wait

# Recriar todas as junctions NTFS de mods habilitados a partir do banco (instancia parada)
ord.exe instance relink chernarus_1
```

---

### 3.4 Troca Segura e Exclusiva do Diretório da Missão (`mpmissions`)

A troca de missão altera exclusivamente `template = "<pasta>";` em `configs\serverDZ.cfg` e o vínculo da instância no banco, sem misturar alterações de outros parâmetros.

#### Regras e Salvaguardas
1. **Operação exclusiva:** na aba **Configuração** (`/ops/instances/:slug`), se houver alterações não salvas em outros campos (`hostname`, `max_players`, etc.), salve-as ou descarte-as antes de trocar a missão.
2. **Bloqueio por rascunho CE ativo (`409 Conflict`):** se houver qualquer arquivo em rascunho ou publicação pendente no Editor de Conteúdo, a troca é recusada até você **publicar** ou **descartar** o rascunho em `/content/:slug/publish`.
3. **Integridade visual:** a listagem inspeciona `server\mpmissions\` e exibe indicadores de presença para `init.c`, `cfgeconomycore.xml`, `db/types.xml` e `storage_1`.
4. **Preservação de `storage_1`:** a pasta `storage_1` (persistência de jogadores, bases, veículos e `types.bin`) pertence a cada pasta de missão e **nunca é movida, copiada ou apagada automaticamente** na troca.
5. **Efeito no próximo restart:** se a instância estiver rodando, a nova missão entra em vigor apenas no próximo restart (`config_pending_restart = true`).

#### Pelo Painel Web
1. Acesse **Operação → Instâncias → `<slug>` → aba Configuração**.
2. No cartão **Diretório da missão (`mpmissions`)**, selecione a pasta desejada e revise os selos (`init.c`, `cfgeconomycore.xml`, `db/types.xml`, `storage_1`).
3. Clique em **Trocar missão**, confirme no diálogo e informe o código **TOTP** quando solicitado.
4. Reinicie a instância na janela desejada para aplicar.

#### Pela CLI 🛡
```powershell
# 1. Listar pastas disponiveis em server\mpmissions\ e verificar se ha rascunho CE ativo
ord.exe instance config missions chernarus_1

# 2. Alterar exclusivamente a missao ativa
ord.exe instance config set-mission chernarus_1 empty.chernarusplus

# (Se estiver usando acesso remoto via --api-url, passe tambem --otp 123456)
```

---

### 3.5 Operação da Central Economy (Área Conteúdo)

No seletor superior de área, alterne para **Conteúdo** e escolha a instância `<slug>`. Todas as modificações gravam no **rascunho** e só vão para o disco em **Rascunho e publicação** (`/content/:slug/publish`) ou via `ord.exe content publish <slug>`.

1. **Validador Interativo (`/content/:slug/validate` e `ord.exe content validate <slug>`):**
   - Cruza toda a cadeia `cfgeconomycore.xml`, `types.xml`, `cfglimitsdefinition*.xml`, `events.xml`, `cfgeventspawns.xml`, `cfgspawnabletypes.xml` e `cfgrandompresets.xml`.
   - **Links diretos (*deep links*):** cada problema aponta diretamente para a tela e item correspondentes (ex.: abrir o item exato em Loot, Presets, Anexos, Eventos ou Spawns no mapa).
   - **Remoção em lote:** selecione referências órfãs, classes inexistentes ou `<type>` duplicados e remova-os em lote no rascunho após confirmação.
   - **Correções propostas (`ApplyFixes`):** aplique ajustes automáticos (como corrigir `min > nominal`, ajustar `cost` fora de `0..100`, importar/registrar XMLs de economia de mods em `cfgeconomycore.xml` ou cadastrar limites faltantes) individualmente ou em lote (`ord.exe content fix <slug> --all`), sempre no rascunho.
2. **Saúde da Economia (`/content/:slug/health`):**
   - Diagnóstico somente leitura que cruza os `<type>` efetivos com `mapgroupproto.xml`, `mapgrouppos.xml`, `areaflags.map`, `events.xml`, `cfgspawnabletypes.xml` e `cfgrandompresets.xml`.
   - Identifica **Loot morto (`dead`)** (itens com `nominal > 0` mas `0` pontos elegíveis no mapa/eventos), **Loot sobrecarregado (`overloaded`)** (`nominal` acima da capacidade real de pontos elegíveis), itens exclusivos de eventos dinâmicos, anexos/presets, *crafted* e inativos, além do cálculo de raridade (`muito_raro` a `abundante`).
3. **Definições & *Find usages* (`/content/:slug/definitions`):**
   - Gerencia `categories`, `usageflags`, `valueflags` e `tags` em `cfglimitsdefinition.xml` e grupos compostos `user` em `cfglimitsdefinitionuser.xml`.
   - Antes de renomear ou remover uma definição, use **Buscar usos (*Find usages*)** para inspecionar todas as ocorrências em arquivos de `types`, grupos `user` e `mapgroupproto.xml`, podendo propagar a renomeação/remoção atomicamente nos arquivos de rascunho.
4. **Economy Core & *Type Splitter* (`/content/:slug/economy-core`):**
   - Exibe `<rootclasses>` (com avisos didáticos sobre impacto de ocultação de entidades no motor) e todas as entradas `<ce folder="...">` de `cfgeconomycore.xml`, destacando duplicatas no mesmo arquivo e *overrides* entre arquivos da cadeia.
   - **Type Splitter & 1 XML por Mod:** consolida todos os `<type>` de um mod em **1 arquivo XML por mod** com nome editável (desativando o botão após mesclar no rascunho) e permite filtrar/mover/copiar classes de um `types.xml` monolítico registrando automaticamente em `cfgeconomycore.xml`.
   - **Itens Pendentes (Validador & Economy Core):** permite marcar achados não sintáticos como **Pendente** individualmente ou em lote (**Pendente semelhantes**) para liberar a publicação; erros de sintaxe XML/JSON (`syntax`) **nunca** podem ser adiados.
5. **Clima (`/content/:slug/weather`):**
   - Editor guiado de `cfgweather.xml` (*overcast*, *fog*, *rain*, *wind*, *storm* e *snowfall*) com explicações inline de cada parâmetro e pré-visualização XML ao vivo antes de salvar no rascunho.
6. **Configs da Missão (`/content/:slug/configs`) e Travas de Segurança do Editor:**
   - Permite editar arquivos secundários permitidos da pasta da missão com validação sintática estrita antes de gravar no rascunho.
   - **Travas de proteção do editor:** diretórios `storage_*` e `profiles` são sempre bloqueados; apenas extensões na *allowlist* (`.xml`, `.json`, `.c`, `.txt`) com codificação **UTF-8 válida** são aceitas; o tamanho máximo de arquivo é controlado por `content_max_file_mb` (**padrão: 50 MiB**).
   - Arquivos que já possuem editor estruturado próprio (como `db/types.xml`, `cfggameplay.json`, `cfgweather.xml`, `cfgeconomycore.xml`, `env/*_territories.xml`, etc.) são bloqueados no editor bruto e oferecem link direto para o editor correto.
7. **Spawns no Mapa (`/content/:slug/map`) e Ambiente e Territórios (`/content/:slug/territories`):**
   - Ambos utilizam coordenadas métricas DayZ (`CRS.Simple`: `X` = Leste/Oeste, `Z` = Sul/Norte).
   - Em **Spawns no Mapa**, um `Admin` global pode configurar o **lado do mundo (m)** (`world_size`) e clicar em **Enviar imagem / Trocar imagem** para enviar uma imagem quadrada do mapa inteiro (**PNG, JPEG ou WebP, até 32 MiB**, validada por *magic bytes* e gravada em streaming de forma atômica). A imagem fica salva localmente no servidor e passa a aparecer automaticamente tanto em **Spawns no Mapa** quanto em **Ambiente e Territórios**.
   - Em **Ambiente e Territórios**, filtre camadas por espécie/arquivo (`env/*_territories.xml`), inspecione raios `r` e densidades `smin`/`smax`/`dmin`/`dmax`, posicione zonas clicando no mapa e salve no rascunho.

---

### 3.6 Políticas Operacionais dos Subsistemas (`/ops/services`) e Fila SteamCMD (`/ops/queue`)

Em **Operação → Serviços** (`/ops/services`), perfis `Admin` e `Owner` visualizam o estado do `ToxicLoopZDaemon`, memória privada frente ao orçamento (`40 MB`), os 5 subsistemas internos (`updates`, `steamcmd_worker`, `liveness`, `alerts`, `maintenance`) e a seção **Políticas Operacionais dos Subsistemas**.

Apenas **`Owner`** pode editar ou restaurar as políticas operacionais, que entram em vigor **imediatamente em memória** e persistem em `daemon_settings` (`ord.db`) sem editar `ord.toml` e sem reiniciar o daemon:

| Política (`key`) | Subsistema | Padrão | Faixa Permitida | Efeito Operacional |
| :--- | :--- | :---: | :---: | :--- |
| `client_update_max_delay_sec` | `updates` | `1800` (30 min) | `0` ou `60..86400` | Janela máxima de espera para agrupar atualizações de mods/servidor antes de agendar restart (`0` = rollout imediato na checagem). |
| `depot_keep_versions` | `maintenance` | `2` | `1..20` | Quantidade de versões recentes mantidas por mod no depósito durante o Garbage Collector (`depot gc`). Versões em uso ativo por alguma instância nunca são apagadas. |
| `log_retention_days` | `maintenance` | `14` | `1..365` | Dias de retenção de logs históricos (`.RPT`, `.ADM`, `script_*.log`) na limpeza diária e em `ord instance cleanup --logs`. |
| `wipe_retention_days` | `maintenance` | `30` | `1..365` | Dias de retenção de snapshots em `wipes/` antes de expurgo na limpeza. |
| `steamcmd_retries` | `steamcmd_worker` | `3` | `0..10` | Número de retentativas automáticas do worker SteamCMD diante de falhas transitórias de rede/download. |

- Cada item indica se está usando o valor **`default`** (vindo do `ord.toml`/padrão) ou um **`override`** salvo no banco, permitindo **Restaurar padrão** individualmente ou **Restaurar tudo**.
- **Agendamento de checagens e Console SteamCMD:** na mesma tela há atalho direto para **Operação → Fila SteamCMD** (`/ops/queue`), onde perfis `Admin+` ajustam os intervalos de checagem periódica de mods e servidor (`mod_check_interval_sec` e `server_check_interval_sec`), disparam verificação imediata (`POST /v1/updates/check`) e acompanham a saída do SteamCMD ao vivo.

---

### 3.7 Depósito de Mods (`/ops/depot`), Exclusão em Massa, Migração Omega e `purge_files`

- **Exclusão individual e em massa de mods (`/ops/depot`):** perfis `Admin` global / `Owner` podem selecionar um ou mais mods no depósito e acionar **Excluir**:
  1. **Mod sem vínculo:** exclusão direta do diretório no depósito e do registro no banco.
  2. **Mod vinculado a instância parada:** exibe modal listando as instâncias afetadas exigindo confirmação explícita (`force_unlink=true`) para desvincular e remover.
  3. **Mod vinculado a instância rodando:** bloqueado com `409 Conflict`, preservando `DayZServer_x64.exe` intacto.
- **Operações de mods e junctions:** suporte a junctions físicas `@<NomeDoMod>`, ação **Recriar Links** (`POST /v1/instances/{id}/relink`) e **Reparar Mod** via SteamCMD (executado sob trava com a instância parada).
- **Importação de Mods Locais (regra obrigatória `<ORD_DATA_DIR>\imports\`):**
  - Por segurança, mods locais só podem ser importados a partir de subpastas estritamente contidas dentro de **`<ORD_DATA_DIR>\imports\`** (por exemplo, `C:\ToxicLoopZ\imports\MeuModLocal`).
  - **Passo a passo:**
    1. Copie a pasta do mod local (contendo `addons\` e eventuais `.bikey`) para dentro de `C:\ToxicLoopZ\imports\<NomeDoMod>`.
    2. Acione a importação pelo painel (`/ops/depot`) ou pela CLI informando o caminho dentro de `imports\`.
  - Qualquer tentativa de importar diretórios fora de `imports\` ou contendo *symlinks*/*junctions* apontando para fora dessa raiz é rejeitada com erro **`400 Bad Request`**.
- **Migração do Omega Manager e exclusão de instâncias:** em **Operação → Instâncias**, o assistente de migração inspeciona (`PreviewOmega`) e importa (`ImportOmega`, com TOTP) instâncias existentes sem expor credenciais. Ao excluir uma instância, a opção **`purge_files`** vem desmarcada por padrão e exige confirmação explícita + TOTP para remover a pasta física da instância (sem seguir *junctions* do depósito).

---

### 3.8 Uso Mobile como PWA (iOS/iPhone e Android)

- **Instalação na Tela de Início:** acesse o painel via HTTPS no Safari (iPhone/iOS → *Compartilhar → Adicionar à Tela de Início*) ou Chrome (Android → *Instalar aplicativo*). O app abre em modo `standalone` com tema escuro **OrdModding Dev Lab**, suporte a *safe areas* (notch e barra gestual), alvos de toque `>= 44px`, teclado numérico automático nos campos TOTP e console RCon adaptado ao teclado virtual.
- **Expiração de sessão ao fechar (iOS e Android):** ao fechar o PWA pela multitarefa e reabri-lo pelo ícone, o aplicativo exige novo login automaticamente (revogando o cookie de sessão em background) — nenhuma credencial ou token é salvo em `localStorage` ou `sessionStorage`. Para encerrar manualmente a qualquer momento, use o botão **Sair** no menu lateral.

---

## 4. Playbook de Resolução de Problemas (Troubleshooting)

### 4.1 Perda ou Quebra de *Junctions* NTFS em Mods (`junctions`)

- **Sintoma:** `ordd.exe doctor` acusa `error` (instância parada) ou `warn` (instância rodando) na verificação `junctions`, ou a instância falha no boot por não localizar `@<workshop_id>` dentro de `server\`.
- **Causas comuns:** mover ou renomear `C:\ToxicLoopZ` (`ORD_DATA_DIR`), restaurar pastas de instância por ferramentas de arquivo/ZIP que não preservam *reparse points* NTFS, ou apagar manualmente pastas `@<id>` em `server\`.
- **Recuperação passo a passo (PowerShell elevado 🛡):**
  ```powershell
  # 1. Diagnostique quais instancias apresentam junctions quebradas
  & 'C:\Program Files\ToxicLoopZ\ordd.exe' doctor

  # 2. Com a instancia parada, recrie todas as junctions a partir do estado do banco
  & 'C:\Program Files\ToxicLoopZ\ord.exe' instance relink <instancia>
  # (Alternativa para todas as instancias paradas de uma vez: ordd.exe doctor --fix)

  # 3. Confirme que todas as verificacoes voltaram para 'ok'
  & 'C:\Program Files\ToxicLoopZ\ordd.exe' doctor
  ```

---

### 4.2 Aviso `messages_xml` (`<shutdown>1</shutdown>` Concorrendo com `restart_cron`)

- **Sintoma:** `ordd.exe doctor` exibe `warn` em `messages_xml` informando que `server\mpmissions\<missao>\db\messages.xml` agenda desligamento pelo próprio servidor DayZ.
- **Causa:** entradas em `db/messages.xml` com `<shutdown>1</shutdown>` e `<deadline>` fazem o próprio motor do DayZ encerrar o processo por conta própria. Isso compete com o `restart_cron` do ToxicLoopZ, podendo desligar a partida fora do horário planejado, sem aplicar publicações pendentes de conteúdo/mods coordenadas pelo supervisor ou gerando contagem indevida de saída inesperada.
- **Resolução:**
  1. Deixe apenas o **ToxicLoopZ** gerenciar os reinícios agendados (`restart_cron` e `shutdown_warn_mins` na configuração da instância).
  2. Edite `db/messages.xml` (em **Conteúdo → Configs da Missão** ou publicando rascunho) removendo `<shutdown>1</shutdown>` (ou alterando para `0`) nas mensagens automáticas, publique a revisão e confira novamente com `ordd.exe doctor`.

---

### 4.3 Falha `Access is denied` ao Gravar Atomicamente `configs\serverDZ.cfg`

- **Sintoma:** Ao salvar configurações da instância ou trocar a missão (`set-mission`), a operação falha com erro de acesso negado (`Access is denied`) ao substituir `C:\ToxicLoopZ\instances\<slug>\configs\serverDZ.cfg`.
- **Causas comuns:**
  1. O arquivo `serverDZ.cfg` foi marcado manualmente com atributo **Somente Leitura (`ReadOnly`)** (prática antiga de administradores que editavam o arquivo manualmente, desnecessária no ToxicLoopZ).
  2. Permissões NTFS (ACL) herdadas incorretas após cópia manual de pastas por outro usuário do Windows, retirando permissão de modificação de `NT SERVICE\ToxicLoopZDaemon`.
  3. Interferência transitória de antivírus, agentes de backup em tempo real ou drivers/filtros de sistema de arquivos e clientes VPN instalados no host segurando lock no arquivo temporário `.serverDZ.cfg.*.tmp` durante o `MoveFileExW`.
- **Resolução passo a passo (PowerShell elevado 🛡):**
  ```powershell
  # 1. Remova o atributo ReadOnly caso tenha sido aplicado manualmente
  Attrib -R 'C:\ToxicLoopZ\instances\*\configs\serverDZ.cfg'

  # 2. Reaplique as ACLs oficiais em C:\ToxicLoopZ e em todas as pastas configs\ e battleye\
  #    (seguro executar com o servico instalado; nao derruba DayZServer_x64.exe)
  & 'C:\Program Files\ToxicLoopZ\ordd.exe' service install

  # 3. Verifique se ha algum software externo/filtro bloqueando a pasta e adicione exclusao
  #    de varredura em tempo real para C:\ToxicLoopZ\ se necessario, depois valide:
  & 'C:\Program Files\ToxicLoopZ\ordd.exe' doctor
  ```

---

### 4.4 Recuperação Local de Senha e TOTP (`ordd.exe auth`) 🛡

Se o `Owner` ou qualquer operador perder a senha ou o dispositivo autenticador TOTP, a recuperação é feita diretamente no console elevado do host Windows. Como o SQLite opera em modo WAL, **não é necessário parar o `ToxicLoopZDaemon` nem as instâncias DayZ**:

```powershell
# 1. Liste os usuarios cadastrados, papeis e status do TOTP (sem expor hashes ou segredos)
& 'C:\Program Files\ToxicLoopZ\ordd.exe' auth user-list

# 2. Redefina a senha do usuario (digitacao oculta no console + revoga sessoes/refresh tokens ativos dele)
& 'C:\Program Files\ToxicLoopZ\ordd.exe' auth reset-password <username>

# 3. Gere um novo segredo TOTP caso o autenticador tenha sido perdido
#    (a nova chave/URI otpauth:// e exibida apenas neste momento; cadastre-a imediatamente no app)
& 'C:\Program Files\ToxicLoopZ\ordd.exe' auth reset-totp <username>
```

Todas as três operações ficam registradas na cadeia de auditoria (`audit_logs` com `actor_type = local_cli`).

---

### 4.5 Códigos HTTP Operacionais no Painel e na API (`412`, `413` e `429`)

Ao operar o Editor de Conteúdo, uploads de mapas, console ao vivo ou streaming de logs, o daemon aplica proteções explícitas que podem retornar os códigos abaixo:

| Código | Causa Provável | Ação Recomendada |
| :---: | :--- | :--- |
| **`412 Precondition Failed`** | O rascunho da Central Economy (`draft_rev` / `If-Match`) foi alterado por outra aba ou operador desde que você abriu o arquivo. | Recarregue a página para obter a revisão mais recente do rascunho, revise as alterações e salve novamente. |
| **`413 Payload Too Large`** | O arquivo enviado ultrapassa o limite configurado (`content_max_file_mb`, padrão **50 MiB** para arquivos de conteúdo; **32 MiB** para imagens de mapa PNG/JPEG/WebP). | Reduza o tamanho do arquivo/imagem ou, no caso de arquivos legítimos da missão, ajuste `content_max_file_mb` em `ord.toml` antes de reenviar. |
| **`429 Too Many Requests`** | Foi atingido o teto simultâneo de conexões WebSocket (padrão: `8` por usuário / `16` por instância), streams de log `follow=1` (`4` por usuário / `8` por instância), uploads concorrentes (`4` simultâneos) ou o *rate-limit* de login/TOTP. | Feche abas extras com console/logs abertos ou aguarde alguns segundos antes de repetir o upload ou login. |
