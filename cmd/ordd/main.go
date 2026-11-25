// Comando ordd: o daemon do ToxicLoopZ. Nesta primeira fatia so expoe as migracoes do banco;
// run, service, doctor, secrets e firewall entram nas proximas (spec §6.2).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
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

type globals struct {
	dataDir string
	dbPath  string
	json    bool
}

// defaultDataDir segue a spec §1/§7.2: C:\ToxicLoopZ no Windows, /var/lib/toxicloopz no Linux.
func defaultDataDir() string {
	if v := os.Getenv("ORD_DATA_DIR"); v != "" {
		return v
	}
	if runtime.GOOS == "windows" {
		return `C:\ToxicLoopZ`
	}
	return "/var/lib/toxicloopz"
}

// resolveDB aplica a precedencia flag > ORD_DB_PATH > ${dataDir}/data/ord.db.
// TODO(F1, internal/config): substituir por viper com ord.toml (spec §7.1).
func (g *globals) resolveDB() string {
	if g.dbPath != "" {
		return g.dbPath
	}
	if v := os.Getenv("ORD_DB_PATH"); v != "" {
		return v
	}
	return filepath.Join(g.dataDir, "data", "ord.db")
}

func newRoot(out io.Writer) *cobra.Command {
	g := &globals{}
	root := &cobra.Command{
		Use:           "ordd",
		Short:         "Daemon do ToxicLoopZ (gerenciador de servidores DayZ da Divisao ADM do DIE)",
		Version:       fmt.Sprintf("%s (%s)", version, commit),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(out)
	root.PersistentFlags().StringVar(&g.dataDir, "data-dir", defaultDataDir(), "raiz de dados (ORD_DATA_DIR)")
	root.PersistentFlags().StringVar(&g.dbPath, "db", "", "caminho do ord.db (padrao: ORD_DB_PATH ou <data-dir>/data/ord.db)")
	root.PersistentFlags().BoolVar(&g.json, "json", false, "saida em JSON")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cli.WithCode(cli.ExitUsage, err) })

	root.AddCommand(newMigrate(g))
	return root
}

func newMigrate(g *globals) *cobra.Command {
	m := &cobra.Command{Use: "migrate", Short: "Migracoes do banco ord.db"}

	m.AddCommand(&cobra.Command{
		Use:   "up",
		Short: "Aplica as migracoes pendentes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := store.Open(cmd.Context(), g.resolveDB())
			if err != nil {
				return cli.WithCode(cli.ExitConfig, err)
			}
			defer func() { _ = s.Close() }()
			res, err := s.Migrate(cmd.Context())
			if err != nil {
				return err
			}
			if g.json {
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
			s, err := store.Open(cmd.Context(), g.resolveDB())
			if err != nil {
				return cli.WithCode(cli.ExitConfig, err)
			}
			defer func() { _ = s.Close() }()
			st, err := s.Status(cmd.Context())
			if err != nil {
				return err
			}
			if g.json {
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
