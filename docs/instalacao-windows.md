# ToxicLoopZ no Windows: instalação

Guia da Divisão ADM do DIE para instalar o ToxicLoopZ (`ordd`, o daemon, e `ord`, a CLI) num servidor Windows. Os detalhes de cada regra estão na spec (`ToxicLoopZ-SPEC.md`). Este guia é o caminho prático.

> **Console elevado.** Os passos marcados com 🛡 precisam de um PowerShell aberto como Administrador. A CLI `ord` também roda elevada: o pipe local do daemon só aceita Administrators, SYSTEM e a conta do serviço.

## 1. Requisitos

* Windows 10/11 ou Windows Server 2019+, 64 bits.
* Espaço em disco: cerca de 3 GB por instalação do DayZ Server, mais os mods. As instâncias compartilham o depósito de mods, mas cada uma tem a sua cópia do servidor.
* Uma conta Steam **dedicada** que possua o DayZ, para baixar o servidor e os mods do Workshop. A senha e o código do Steam Guard só passam pela memória no login (`ord steam auth`) e nunca são gravados.
* Saída para a internet (Steam e Workshop). As portas UDP das instâncias são abertas pelo próprio ToxicLoopZ no Windows Firewall (passo 7).

## 2. Arquivos

1. Baixe `toxicloopz_<versão>_windows_amd64.zip` da página de releases do projeto e confira o SHA-256 com o `checksums.txt` da mesma release:

   ```powershell
   Get-FileHash .\toxicloopz_*_windows_amd64.zip -Algorithm SHA256
   ```

2. Extraia `ordd.exe` e `ord.exe` numa pasta só deles, por exemplo `C:\Program Files\ToxicLoopZ\`, e coloque essa pasta no `PATH` do sistema.
3. Baixe o SteamCMD do site oficial da Valve e extraia em `C:\ToxicLoopZ\steamcmd\`. O ToxicLoopZ procura `C:\ToxicLoopZ\steamcmd\steamcmd.exe` por padrão (`ORD_STEAMCMD_PATH` muda o caminho).

Pastas padrão (`ORD_DATA_DIR` muda a raiz):

| Pasta | Conteúdo |
| :--- | :--- |
| `C:\ToxicLoopZ\config\` | `ord.toml` e a chave mestra (`master.key.dpapi`) |
| `C:\ToxicLoopZ\data\` | banco `ord.db` |
| `C:\ToxicLoopZ\depot\` | mods versionados |
| `C:\ToxicLoopZ\instances\` | uma pasta por instância |
| `C:\ToxicLoopZ\logs\` | `ordd.log` |

## 3. Configuração (opcional)

Sem `ord.toml` valem os padrões. Para mudar algo, crie `C:\ToxicLoopZ\config\ord.toml` com as chaves em minúsculas e sem o prefixo `ORD_`. Exemplo:

```toml
shutdown_timeout_sec = 120
# API web (ord-web): sem jwt_secret a API HTTP nao sobe, so o pipe local
jwt_secret = "troque-por-pelo-menos-32-caracteres-aleatorios"
api_bind = "127.0.0.1:8740"
# discord_webhook_url = "https://discord.com/api/webhooks/..."
```

O `ord.toml` pode conter segredos (`jwt_secret`, `discord_webhook_url`). Até o passo 6 a pasta `C:\ToxicLoopZ` herda as permissões da raiz do `C:`, que deixam qualquer usuário local ler e alterar arquivos. O `service install` (passo 6) a restringe a Administradores, SYSTEM e ao serviço. Grave segredos no `ord.toml` só depois dele.

## 4. Banco 🛡

```powershell
ordd migrate up
```

Rode de novo a cada atualização do ToxicLoopZ (passo 10): o daemon não sobe com migrações pendentes.

## 5. Chave mestra 🛡

```powershell
ordd secrets init
```

* Gera a chave que cifra as senhas RCon, as senhas do `serverDZ.cfg` e os segredos TOTP.
* A chave fica em `C:\ToxicLoopZ\config\master.key.dpapi`, protegida pela DPAPI do Windows. Só Administrators, SYSTEM, quem rodou o comando e o serviço (só leitura) acessam o arquivo.
* **A chave só abre neste computador.** Se você já usava `ORD_MASTER_KEY_FILE` ou `ORD_MASTER_KEY`, o `init` migra essa mesma chave. Depois de conferir com `ordd doctor`, tire a variável da configuração e apague o arquivo antigo.
* Trocar a chave mais tarde: pare o serviço e rode `ordd secrets rotate-master-key --yes`. Faça um backup do `ord.db` antes. **Depois de trocar, exporte a cópia de novo**, porque a antiga não abre mais nada.
* **Faça agora a cópia de segurança da chave:**

  ```powershell
  ordd secrets export --out E:\chave-toxicloopz.txt --yes
  ```

  Ela vai só para o arquivo, nunca para a tela, e o comando fica auditado. Guarde a cópia **fora do servidor** (cofre de senhas, pendrive guardado) e apague-a do servidor: quem tem esse arquivo abre todas as senhas do banco.

## 6. Serviço 🛡

```powershell
ordd service install
Start-Service ToxicLoopZDaemon
ordd service status
```

O `service install`:

* registra o serviço `ToxicLoopZDaemon` com início automático, na conta virtual `NT SERVICE\ToxicLoopZDaemon` (nunca LocalSystem);
* configura o PRESHUTDOWN, para desligar as instâncias com segurança quando o Windows reinicia;
* aplica a **DACL mínima de `restart-self`** no objeto do serviço (`SERVICE_START | SERVICE_STOP | SERVICE_QUERY_STATUS` para `NT SERVICE\ToxicLoopZDaemon`, preservando `SYSTEM` e `Administrators`), permitindo que o painel web (`/ops/services`) reinicie o próprio serviço sem elevar privilégios globais;
* **restringe `C:\ToxicLoopZ`** (e as pastas configuradas fora dela) a Administradores, SYSTEM e ao serviço, tirando o acesso de Usuários e Usuários autenticados, e reaplica a ACL restrita nas pastas com senhas das instâncias. Os logs passam a ser lidos só num console elevado;
* cria as regras de firewall das instâncias que já existem.

Ele recusa a instalação se não houver chave mestra (passo 5).

Parar ou reiniciar o serviço (`ordd service restart` ou pela tela **Serviços** `/ops/services` com `Owner` + MFA) **não derruba as instâncias**: elas continuam rodando e o daemon retoma o monitoramento quando volta.

Rodar `ordd service install` de novo, com o serviço já instalado, funciona como reparo: reaplica a DACL mínima de `restart-self`, as permissões das pastas e o firewall. O `ordd doctor` avisa (`data_dir_acl`) se a pasta de dados estiver aberta a contas comuns e (`subsystems_paused`) se algum subsistema interno estiver pausado em memória.

## 7. Firewall 🛡

Depois de criar ou excluir instâncias (passo 9):

```powershell
ordd firewall sync
```

Ele abre só as portas UDP do jogo de cada instância, amarradas ao `DayZServer_x64.exe` dela, e bloqueia a porta RCon de fora. O RCon só escuta em `127.0.0.1`.

## 8. Usuários da web (se usar o `ord-web`) 🛡

```powershell
ordd auth init-owner --username seu_usuario
```

* A senha é pedida no console. O comando mostra a URI `otpauth://` do TOTP: cole no app autenticador. O QR também aparece na web, em Minha conta.
* Outros usuários: `ordd auth user-add --username nome` seguido de `ordd auth role nome admin|moderator|viewer [--instance <slug>]`.
* A web abre em `http://127.0.0.1:8740`, só nesta máquina.

### Acesso pela rede local (HTTPS) 🛡

1. Gere o certificado. Ele mostra a impressão digital SHA-256: guarde-a para o passo 4.

   ```powershell
   ordd tls self-signed
   ```

2. No `ord.toml`, use aspas **simples** nos caminhos do Windows, porque em aspas duplas o TOML lê `\` como escape:

   ```toml
   api_bind = "0.0.0.0:8740"
   tls_cert_file = 'C:\ToxicLoopZ\config\tls\cert.pem'
   tls_key_file = 'C:\ToxicLoopZ\config\tls\key.pem'
   ```

3. `Restart-Service ToxicLoopZDaemon` e depois `ordd firewall sync`. A regra `ToxicLoopZ painel web` abre a porta só para o `ordd.exe` e **só para a rede local** (`remoteip=localsubnet`).
4. Em outro PC ou no celular da rede, abra `https://<IP desta máquina>:8740`. O navegador avisa que o certificado não é de uma autoridade conhecida: confira a impressão digital nos detalhes do certificado antes de aceitar.

Para acesso **pela internet**, não abra a porta no roteador: use um túnel (Cloudflare Tunnel, Tailscale) ou um proxy com certificado público apontando para `127.0.0.1:8740` (spec §3.4).

## 9. Primeira instância 🛡

```powershell
ord steam auth --user sua_conta_steam
ord instance create chernarus_1 --name "DIE Chernarus #1" --map chernarusplus --wait
ordd firewall sync
ord instance start chernarus_1
ord instance inspect chernarus_1
```

* `steam auth` faz o login uma vez, com o Steam Guard. A sessão fica no cache do SteamCMD.
* `create` baixa o DayZ Server (cerca de 3 GB) e clona a missão vanilla para `ord.chernarusplus`.
* Mods: `ord mod add chernarus_1 <id ou link do Workshop> --type mod`. Depois, `ord mod check --slug chernarus_1` e `ord mod sync chernarus_1`.

Confira tudo com:

```powershell
ordd doctor
```

## 10. Atualizar o ToxicLoopZ 🛡

```powershell
Stop-Service ToxicLoopZDaemon
# troque ordd.exe e ord.exe pelos da versao nova
ordd migrate up
Start-Service ToxicLoopZDaemon
ordd doctor
```

As instâncias continuam no ar durante a troca.

## 11. Backup e recuperação

* **Diário:** as instâncias têm backup próprio (`ord backup create <slug>`, `backup_cron`).
* **O próprio ToxicLoopZ:** copie `C:\ToxicLoopZ\data\ord.db` e `C:\ToxicLoopZ\config\` com o serviço parado (ou use o backup do Windows).
* **Limite da DPAPI:** o `master.key.dpapi` não abre em outro computador.
* **Restaurar noutro computador com a cópia da chave (passo 5):**

  ```powershell
  ordd migrate up
  $env:ORD_MASTER_KEY_FILE = 'E:\chave-toxicloopz.txt'
  ordd secrets init
  Remove-Item Env:ORD_MASTER_KEY_FILE
  ordd doctor
  ```

  Restaure antes o `ord.db` e a pasta `config\`, sem o `master.key.dpapi` antigo. O `init` confere que a cópia abre os segredos do banco e a protege pela DPAPI do computador novo. Depois, tire a cópia do servidor de novo.
* **Sem a cópia da chave:** o banco restaurado abre, mas os segredos cifrados não. Nesse caso:
  * Redefina as senhas de cada instância: `ord instance config set <slug> rcon_password=<nova> admin_password=<nova> [password=<nova>]`. Elas valem no próximo boot. Limpe o histórico do PowerShell depois, porque a senha fica na linha de comando.
  * Os usuários da web recadastram o TOTP.

## 12. Remover 🛡

```powershell
ordd service uninstall
```

* As instâncias continuam rodando. Pare cada uma antes (`ord instance stop <slug>`) se for remover tudo.
* `ord instance delete <slug> --purge-files --yes` apaga uma instância.
* As regras de firewall de instâncias excluídas saem no próximo `ordd firewall sync`.
