// Comando ordd: o daemon do ToxicLoopZ (spec §6.2).
// Nesta fatia: "run" (reconciliacao + monitoramento das instancias) e "migrate".
// service, doctor, secrets, firewall e o Named Pipe entram nas proximas.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor"
)

// Preenchidos via -ldflags pelo GoReleaser.
var (
	version = "dev"
	commit  = "none"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := newRoot(os.Stdout).ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ordd:", err)
	}
	os.Exit(cli.Code(err))
}

func newRoot(out io.Writer) *cobra.Command {
	var asJSON bool
	root := &cobra.Command{
		Use:           "ordd",
		Short:         "Daemon do ToxicLoopZ (gerenciador de servidores DayZ da Divisao ADM do DIE)",
		Version:       fmt.Sprintf("%s (%s)", version, commit),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(out)
	config.RegisterFlags(root.PersistentFlags())
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "saida em JSON")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cli.WithCode(cli.ExitUsage, err) })

	load := func(cmd *cobra.Command) (*config.Config, error) {
		c, err := config.Load(cmd.Flags(), nil)
		if err != nil {
			return nil, cli.WithCode(cli.ExitConfig, err)
		}
		return c, nil
	}
	root.AddCommand(newRun(load), newMigrate(load, &asJSON))
	return root
}

type loader func(*cobra.Command) (*config.Config, error)

func newLogger(c *config.Config, w io.Writer) *slog.Logger {
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(c.LogLevel))
	opts := &slog.HandlerOptions{Level: lvl}
	if c.LogFormat == "console" {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}

func newRun(load loader) *cobra.Command {
	return &cobra.Command{
		Use:   "run",
		Short: "Roda o daemon em primeiro plano (usado pelo SCM)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			// TODO(F1): logs/ordd.log com lumberjack e servico Windows (svc) com PRESHUTDOWN.
			log := newLogger(c, cmd.ErrOrStderr())

			key, err := secrets.LoadKey(c.MasterKeyFile, c.MasterKey)
			if err != nil {
				return cli.WithCode(cli.ExitConfig, err)
			}
			box, err := secrets.NewBox(key)
			if err != nil {
				return cli.WithCode(cli.ExitConfig, err)
			}

			ctx := cmd.Context()
			st, err := store.Open(ctx, c.DBPath)
			if err != nil {
				return cli.WithCode(cli.ExitConfig, err)
			}
			defer func() { _ = st.Close() }()
			pending, err := pendingMigrations(ctx, st)
			if err != nil {
				return err
			}
			if pending > 0 {
				return cli.Codef(cli.ExitConfig, "%d migracao(oes) pendente(s): rode 'ordd migrate up' antes", pending)
			}

			log.Info("ordd iniciando", "version", version, "data_dir", c.DataDir, "db", c.DBPath, "env", c.Env)
			sup := supervisor.New(supervisor.Options{Config: c, Store: st, Box: box, Logger: log})
			err = sup.Run(ctx)
			log.Info("ordd encerrado; as instancias continuam rodando")
			if err != nil && !errors.Is(err, context.Canceled) {
				return err
			}
			return nil
		},
	}
}

func pendingMigrations(ctx context.Context, st *store.Store) (int, error) {
	status, err := st.Status(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range status {
		if !m.Applied {
			n++
		}
	}
	return n, nil
}

func newMigrate(load loader, asJSON *bool) *cobra.Command {
	m := &cobra.Command{Use: "migrate", Short: "Migracoes do banco ord.db"}
	open := func(cmd *cobra.Command) (*store.Store, error) {
		c, err := load(cmd)
		if err != nil {
			return nil, err
		}
		s, err := store.Open(cmd.Context(), c.DBPath)
		if err != nil {
			return nil, cli.WithCode(cli.ExitConfig, err)
		}
		return s, nil
	}

	m.AddCommand(&cobra.Command{
		Use:   "up",
		Short: "Aplica as migracoes pendentes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			res, err := s.Migrate(cmd.Context())
			if err != nil {
				return err
			}
			if *asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(res)
			}
			if len(res) == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "banco ja esta atualizado")
				return nil
			}
			for _, r := range res {
				fmt.Fprintf(cmd.OutOrStdout(), "aplicada %05d %s (%s)\n", r.Version, r.Source, r.Duration.Round(time.Millisecond))
			}
			return nil
		},
	})

	m.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Lista as migracoes e se ja foram aplicadas",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := open(cmd)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			st, err := s.Status(cmd.Context())
			if err != nil {
				return err
			}
			if *asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(st)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "VERSAO\tARQUIVO\tAPLICADA\tEM")
			for _, x := range st {
				when := "-"
				if x.Applied {
					when = x.AppliedAt.Local().Format(time.DateTime)
				}
				fmt.Fprintf(tw, "%05d\t%s\t%t\t%s\n", x.Version, x.Source, x.Applied, when)
			}
			return tw.Flush()
		},
	})
	return m
}
