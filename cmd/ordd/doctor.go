package main

import (
	"context"
	"encoding/json"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/doctor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

func newDoctor(load loader, asJSON *bool) *cobra.Command {
	var fix bool
	c := &cobra.Command{
		Use:   "doctor",
		Short: "Verifica chave mestra, banco, auditoria, SteamCMD, disco, junctions, portas e conflitos",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := load(cmd)
			if err != nil {
				return err
			}
			st, err := store.Open(cmd.Context(), cfg.DBPath)
			if err != nil {
				return cli.WithCode(cli.ExitConfig, err)
			}
			defer func() { _ = st.Close() }()
			fs := doctor.Run(cmd.Context(), cfg, st, doctor.Options{
				Fix:              fix,
				PausedSubsystems: queryPausedSubsystems,
			})
			if *asJSON {
				if err := json.NewEncoder(cmd.OutOrStdout()).Encode(fs); err != nil {
					return err
				}
			} else {
				tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "NIVEL\tVERIFICACAO\tINSTANCIA\tDETALHE")
				for _, f := range fs {
					inst := f.Instance
					if inst == "" {
						inst = "-"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Level, f.Check, inst, f.Message)
				}
				_ = tw.Flush()
			}
			if doctor.HasErrors(fs) {
				return cli.Codef(cli.ExitError, "o doctor encontrou erros")
			}
			return nil
		},
	}
	c.Flags().BoolVar(&fix, "fix", false, "corrige o que for seguro (recria junctions de instancias paradas)")
	return c
}

func queryPausedSubsystems(ctx context.Context) ([]string, error) {
	cl, err := api.NewClient("")
	if err != nil {
		return nil, err
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	st, err := cl.ServiceStatus(qctx)
	if err != nil {
		return nil, err
	}
	var paused []string
	for _, s := range st.Subsystems {
		if s.Status == "stopped" {
			paused = append(paused, s.ID)
		}
	}
	return paused, nil
}
