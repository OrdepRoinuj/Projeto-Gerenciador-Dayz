package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/firewall"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/service"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

func newFirewall(load loader) *cobra.Command {
	fw := &cobra.Command{Use: "firewall", Short: "Regras do Windows Firewall das instancias"}
	var dryRun bool
	sync := &cobra.Command{
		Use:   "sync",
		Short: "Alinha as regras Allow (P, P+2, query) e Block (RCon) as portas do banco e remove as de instancias excluidas. Requer console elevado",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load(cmd)
			if err != nil {
				return err
			}
			n, err := firewallSync(cmd.Context(), cfg, dryRun, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			if !dryRun {
				fmt.Fprintf(cmd.ErrOrStderr(), "regras de %d instancia(s) aplicadas\n", n)
			}
			return nil
		},
	}
	sync.Flags().BoolVar(&dryRun, "dry-run", false, "so mostra os comandos netsh")
	fw.AddCommand(sync)
	return fw
}

// firewallSync alinha as regras das instancias do banco (usado por "firewall sync" e por
// "service install"). Devolve quantas instancias foram tratadas; sem banco, nada a fazer.
func firewallSync(ctx context.Context, cfg *config.Config, dryRun bool, out io.Writer) (int, error) {
	if !dryRun && !firewall.Elevated() {
		return 0, cli.WithCode(cli.ExitPrecondition, firewall.ErrNotElevated)
	}
	if _, err := os.Stat(cfg.DBPath); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return 0, cli.WithCode(cli.ExitConfig, err)
	}
	defer func() { _ = st.Close() }()
	insts, err := st.R.ListInstances(ctx)
	if err != nil {
		return 0, err
	}
	ids, err := st.R.ListDeletedInstanceIDs(ctx)
	if err != nil {
		return 0, err
	}
	var deleted []string
	for _, id := range ids {
		if id != nil {
			deleted = append(deleted, *id)
		}
	}
	lines, err := firewall.Sync(ctx, insts, deleted, firewall.Netsh, dryRun)
	if err == nil {
		// painel web: so com ORD_API_BIND fora do loopback, e so a partir da rede local (spec 15.6)
		var api *firewall.Rule
		if cfg.JWTSecret != "" {
			exe, xerr := service.Executable()
			if xerr != nil {
				return 0, xerr
			}
			r, ok, aerr := firewall.APIRule(cfg.APIBind, exe)
			if aerr != nil {
				return 0, cli.WithCode(cli.ExitConfig, aerr)
			}
			if ok {
				api = &r
			}
		}
		more, serr := firewall.SyncAPI(ctx, api, firewall.Netsh, dryRun)
		lines, err = append(lines, more...), serr
	}
	for _, l := range lines {
		fmt.Fprintln(out, l)
	}
	if err != nil {
		if errors.Is(err, firewall.ErrNotElevated) {
			return 0, cli.WithCode(cli.ExitPrecondition, err)
		}
		return 0, err
	}
	return len(insts), nil
}
