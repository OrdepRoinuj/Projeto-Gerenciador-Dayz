package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

// newSecrets: chave mestra (spec 3.6). "init" cria o arquivo da DPAPI (gerando a chave ou migrando
// a atual); "rotate-master-key" recifra os segredos do banco com uma chave nova; "export" grava
// uma copia de seguranca da chave num arquivo.
func newSecrets(load loader) *cobra.Command {
	s := &cobra.Command{Use: "secrets", Short: "Chave mestra: DPAPI e rotacao"}

	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Protege a chave mestra pela DPAPI em <ORD_DATA_DIR>/config/master.key.dpapi (gera uma nova ou migra a atual)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load(cmd)
			if err != nil {
				return err
			}
			return secretsInit(cmd, cfg)
		},
	}

	var resume, yes bool
	rotate := &cobra.Command{
		Use:   "rotate-master-key",
		Short: "Gera uma chave nova e recifra todos os segredos do banco numa transacao (daemon parado)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load(cmd)
			if err != nil {
				return err
			}
			return secretsRotate(cmd, cfg, resume, yes)
		},
	}
	rotate.Flags().BoolVar(&resume, "resume", false, "conclui ou desfaz uma rotacao interrompida")
	rotate.Flags().BoolVar(&yes, "yes", false, "confirma a rotacao")

	var out string
	var exportYes bool
	export := &cobra.Command{
		Use:   "export --out <arquivo> --yes",
		Short: "Copia de seguranca da chave mestra num arquivo (para guardar fora do servidor)",
		Long: "Grava a chave mestra em hex num arquivo novo, com a mesma ACL restrita da chave. A DPAPI so abre a chave\n" +
			"neste computador: guarde a copia fora do servidor (cofre de senhas, midia offline). Restaurar em outro\n" +
			"computador: ORD_MASTER_KEY_FILE=<copia> e 'ordd secrets init', depois apague a copia de la.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load(cmd)
			if err != nil {
				return err
			}
			return secretsExport(cmd, cfg, out, exportYes)
		},
	}
	export.Flags().StringVar(&out, "out", "", "arquivo novo que recebe a chave (nunca sobrescreve)")
	export.Flags().BoolVar(&exportYes, "yes", false, "confirma: o arquivo da acesso a todos os segredos do banco")
	s.AddCommand(initCmd, rotate, export)
	return s
}

// secretsExport grava a chave mestra num arquivo novo. Nunca na saida padrao: a chave ficaria no
// historico do terminal e em logs de quem captura a saida.
func secretsExport(cmd *cobra.Command, cfg *config.Config, out string, yes bool) error {
	if out == "" {
		return cli.Codef(cli.ExitUsage, "informe o arquivo com --out (a chave nunca vai para a tela)")
	}
	if !yes {
		return cli.Codef(cli.ExitUsage, "o arquivo da acesso a todos os segredos do banco: confirme com --yes")
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return cli.WithCode(cli.ExitUsage, err)
	}
	if _, err := os.Stat(abs); err == nil {
		return cli.Codef(cli.ExitConflict, "%s ja existe: escolha um arquivo novo", abs)
	}
	key, src, err := secrets.Load(secrets.SourcesFor(cfg.DataDir, cfg.MasterKeyFile, cfg.MasterKey))
	if err != nil {
		if errors.Is(err, secrets.ErrRotationPending) {
			return cli.WithCode(cli.ExitConflict, err)
		}
		return cli.WithCode(cli.ExitConfig, err)
	}
	if err := secrets.WriteKey(secrets.Source{Kind: secrets.SourceFile, Path: abs}, key); err != nil {
		return err
	}
	recordSecrets(cmd, cfg, "secrets.export", map[string]any{"from": src.Kind, "path": abs})
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "chave mestra (%s) copiada para %s\n", src.Kind, abs)
	fmt.Fprintln(w, "guarde a copia FORA do servidor e apague-a daqui; ela abre todas as senhas do banco")
	fmt.Fprintln(w, "restaurar noutro computador: ORD_MASTER_KEY_FILE=<copia> e 'ordd secrets init'")
	return nil
}

func secretsInit(cmd *cobra.Command, cfg *config.Config) error {
	if !secrets.DPAPIAvailable {
		return cli.Codef(cli.ExitPrecondition, "a DPAPI so existe no Windows; no Linux use LoadCredential (ordd service install) ou ORD_MASTER_KEY_FILE")
	}
	w := cmd.OutOrStdout()
	dpapi := secrets.Source{Kind: secrets.SourceDPAPI, Path: secrets.DPAPIPath(cfg.DataDir)}
	if _, err := os.Stat(dpapi.Path); err == nil {
		return cli.Codef(cli.ExitConflict, "%s ja existe: a chave ja esta protegida (para trocar, use rotate-master-key)", dpapi.Path)
	}
	if _, err := os.Stat(dpapi.Path + secrets.PendingSuffix); err == nil {
		return cli.WithCode(cli.ExitConflict, secrets.ErrRotationPending)
	}

	current, src, err := secrets.Load(secrets.Sources{KeyFile: cfg.MasterKeyFile, KeyHex: cfg.MasterKey})
	switch {
	case err == nil:
		// ja ha uma chave em uso: migra a mesma chave, senao os segredos do banco se perdem
		if err := checkOpens(cmd.Context(), cfg, current); err != nil {
			return err
		}
		if err := secrets.WriteKey(dpapi, current); err != nil {
			return err
		}
		fmt.Fprintf(w, "chave atual (%s) protegida pela DPAPI em %s\n", src.Kind, dpapi.Path)
		fmt.Fprintln(w, "depois de conferir com 'ordd doctor', tire ORD_MASTER_KEY_FILE/ORD_MASTER_KEY da configuracao e apague o arquivo antigo")
	case errors.Is(err, secrets.ErrNoKey):
		if n, err := countEncrypted(cmd.Context(), cfg); err != nil {
			return err
		} else if n > 0 {
			return cli.Codef(cli.ExitPrecondition, "o banco tem %d segredo(s) cifrado(s) e nenhuma chave foi encontrada: configure a chave atual (ORD_MASTER_KEY_FILE) e rode de novo para migra-la; uma chave nova os perderia", n)
		}
		key, err := secrets.GenerateKey()
		if err != nil {
			return err
		}
		if err := secrets.WriteKey(dpapi, key); err != nil {
			return err
		}
		fmt.Fprintf(w, "chave mestra nova gerada e protegida pela DPAPI em %s\n", dpapi.Path)
	default:
		return cli.WithCode(cli.ExitConfig, err)
	}

	// confere lendo de volta pelo mesmo caminho que o daemon usa
	if _, gotSrc, err := secrets.Load(secrets.SourcesFor(cfg.DataDir, "", "")); err != nil || gotSrc.Kind != secrets.SourceDPAPI {
		return fmt.Errorf("secrets: a chave gravada nao abriu de volta: %w", err)
	}
	recordSecrets(cmd, cfg, "secrets.init", map[string]any{"source": "dpapi"})
	fmt.Fprintln(w, "so Administrators, SYSTEM, o dono do arquivo e NT SERVICE\\ToxicLoopZDaemon (leitura) acessam o arquivo; ele so abre neste computador")
	return nil
}

func secretsRotate(cmd *cobra.Command, cfg *config.Config, resume, yes bool) error {
	ctx := cmd.Context()
	if daemonRunning(ctx) {
		return cli.Codef(cli.ExitPrecondition, "o ordd esta rodando e guarda a chave atual na memoria: pare o servico antes (as instancias continuam rodando)")
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return cli.WithCode(cli.ExitConfig, err)
	}
	defer func() { _ = st.Close() }()
	w := cmd.OutOrStdout()

	if resume {
		src, ok := pendingSource(cfg)
		if !ok {
			return cli.Codef(cli.ExitPrecondition, "nao ha rotacao interrompida")
		}
		msg, err := secrets.ResumeRotation(ctx, st.Write, src)
		if err != nil {
			return err
		}
		recordSecretsStore(ctx, st, cfg, "secrets.rotate_resume", map[string]any{"result": msg})
		fmt.Fprintf(w, "rotacao %s\n", msg)
		return nil
	}

	key, src, err := secrets.Load(secrets.SourcesFor(cfg.DataDir, cfg.MasterKeyFile, cfg.MasterKey))
	if err != nil {
		if errors.Is(err, secrets.ErrRotationPending) {
			return cli.WithCode(cli.ExitConflict, err)
		}
		return cli.WithCode(cli.ExitConfig, err)
	}
	if !yes {
		return cli.Codef(cli.ExitUsage, "a rotacao recifra todos os segredos do banco: confirme com --yes (faca um backup do ord.db antes)")
	}
	n, err := secrets.Rotate(ctx, st.Write, src, key)
	if err != nil {
		return err
	}
	recordSecretsStore(ctx, st, cfg, "secrets.rotate_master_key", map[string]any{"source": src.Kind, "values": n})
	fmt.Fprintf(w, "chave mestra trocada (%s); %d segredo(s) recifrado(s)\n", src.Kind, n)
	return nil
}

// pendingSource acha a fonte que tem uma rotacao pela metade.
func pendingSource(cfg *config.Config) (secrets.Source, bool) {
	for _, s := range []secrets.Source{
		{Kind: secrets.SourceDPAPI, Path: secrets.DPAPIPath(cfg.DataDir)},
		{Kind: secrets.SourceFile, Path: cfg.MasterKeyFile},
	} {
		if s.Path == "" {
			continue
		}
		if _, err := os.Stat(s.Path + secrets.PendingSuffix); err == nil {
			return s, true
		}
	}
	return secrets.Source{}, false
}

// daemonRunning informa se a API local do ordd responde (variavel para os testes trocarem: um
// ordd de desenvolvimento rodando na maquina nao pode mudar o resultado deles).
var daemonRunning = func(ctx context.Context) bool {
	c, err := api.NewClient("pipe:" + api.DefaultPipe)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err = c.Health(ctx)
	return err == nil
}

func openStoreIfExists(ctx context.Context, cfg *config.Config) (*store.Store, error) {
	if _, err := os.Stat(cfg.DBPath); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return nil, cli.WithCode(cli.ExitConfig, err)
	}
	return st, nil
}

func countEncrypted(ctx context.Context, cfg *config.Config) (int, error) {
	st, err := openStoreIfExists(ctx, cfg)
	if err != nil || st == nil {
		return 0, err
	}
	defer func() { _ = st.Close() }()
	return secrets.CountEncrypted(ctx, st.Write)
}

// checkOpens garante que a chave a migrar e a que abre o banco.
func checkOpens(ctx context.Context, cfg *config.Config, key []byte) error {
	st, err := openStoreIfExists(ctx, cfg)
	if err != nil || st == nil {
		return err
	}
	defer func() { _ = st.Close() }()
	ok, n, err := secrets.Opens(ctx, st.Write, key)
	if err != nil {
		return err
	}
	if !ok {
		return cli.Codef(cli.ExitPrecondition, "a chave configurada nao abre os %d segredo(s) do banco; nada foi gravado", n)
	}
	return nil
}

func osActor() string {
	for _, k := range []string{"USERNAME", "USER"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return "console"
}

func recordSecretsStore(ctx context.Context, st *store.Store, cfg *config.Config, action string, meta map[string]any) {
	var auditKey []byte
	if cfg != nil {
		if key, _, err := secrets.Load(secrets.SourcesFor(cfg.DataDir, cfg.MasterKeyFile, cfg.MasterKey)); err == nil {
			auditKey, _ = audit.DeriveKey(key)
		}
	}
	_ = audit.NewWithKey(st, auditKey).Record(ctx, audit.Entry{ActorType: audit.ActorLocalCLI, ActorID: osActor(), ActorIP: "local",
		Action: action, Result: audit.ResultSuccess, Metadata: meta})
}

func recordSecrets(cmd *cobra.Command, cfg *config.Config, action string, meta map[string]any) {
	st, err := openStoreIfExists(cmd.Context(), cfg)
	if err != nil || st == nil {
		return
	}
	defer func() { _ = st.Close() }()
	recordSecretsStore(cmd.Context(), st, cfg, action, meta)
}
