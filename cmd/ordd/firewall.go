package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/firewall"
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
			if !dryRun && !firewall.Elevated() {
				return cli.WithCode(cli.ExitPrecondition, firewall.ErrNotElevated)
			}
			st, err := store.Open(cmd.Context(), cfg.DBPath)
			if err != nil {
				return cli.WithCode(cli.ExitConfig, err)
			}
			defer func() { _ = st.Close() }()
			insts, err := st.R.ListInstances(cmd.Context())
			if err != nil {
				return err
			}
			ids, err := st.R.ListDeletedInstanceIDs(cmd.Context())
			if err != nil {
				return err
			}
			var deleted []string
			for _, id := range ids {
				if id != nil {
					deleted = append(deleted, *id)
				}
			}
			lines, err := firewall.Sync(cmd.Context(), insts, deleted, firewall.Netsh, dryRun)
			for _, l := range lines {
				fmt.Fprintln(cmd.OutOrStdout(), l)
			}
			if err != nil {
				if errors.Is(err, firewall.ErrNotElevated) {
					return cli.WithCode(cli.ExitPrecondition, err)
				}
				return err
			}
			if !dryRun {
				fmt.Fprintf(cmd.ErrOrStderr(), "regras de %d instancia(s) aplicadas\n", len(insts))
			}
			return nil
		},
	}
	sync.Flags().BoolVar(&dryRun, "dry-run", false, "so mostra os comandos netsh")
	fw.AddCommand(sync)
	return fw
}
