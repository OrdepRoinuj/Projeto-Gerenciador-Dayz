package ordcmd

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// parseMins le "10,5,1".
func parseMins(s string) ([]int, error) {
	var out []int
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 120 {
			return nil, cli.Codef(cli.ExitUsage, "--warn-mins invalido: %q (use minutos, ex.: 10,5,1)", s)
		}
		out = append(out, n)
	}
	return out, nil
}

func restartCmd(g *globals) *cobra.Command {
	var reason, warn string
	c := &cobra.Command{
		Use:   "restart <slug>",
		Short: "Reinicia com avisos (say -1), #lock e #shutdown; aplica versoes novas de mods no boot",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := api.RestartRequest{Reason: reason}
			if cmd.Flags().Changed("warn-mins") {
				mins, err := parseMins(warn)
				if err != nil {
					return err
				}
				req.WarnMins = &mins
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			g.info("reiniciando %s (avisos, #lock, #shutdown, boot)...", args[0])
			i, err := cl.Restart(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return g.emit(i, func(w io.Writer) { printInstance(w, i) })
		},
	}
	c.Flags().StringVar(&reason, "reason", "", "motivo mostrado aos jogadores e na auditoria")
	c.Flags().StringVar(&warn, "warn-mins", "", "avisos em minutos (padrao: shutdown_warn_mins da instancia; vazio = sem avisos)")
	return c
}

func depotCmd(g *globals) *cobra.Command {
	d := &cobra.Command{Use: "depot", Short: "Deposito versionado de mods"}
	status := &cobra.Command{
		Use:   "status",
		Short: "Uso de disco por mod e versao",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			vs, err := cl.DepotStatus(cmd.Context())
			if err != nil {
				return err
			}
			return g.emit(vs, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ID\tNOME\tVERSAO\tTAMANHO\tUSADA POR\tGC")
				var total, collect int64
				for _, v := range vs {
					total += v.SizeBytes
					if v.Collect {
						collect += v.SizeBytes
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%.1f MB\t%s\t%v\n", v.WorkshopID, v.Name, v.Version, float64(v.SizeBytes)/(1<<20),
						strings.Join(v.UsedBy, ","), v.Collect)
				}
				_ = tw.Flush()
				fmt.Fprintf(w, "total %.1f MB; o GC liberaria %.1f MB\n", float64(total)/(1<<20), float64(collect)/(1<<20))
			})
		},
	}
	var dryRun, yes bool
	gc := &cobra.Command{
		Use:   "gc",
		Short: "Remove versoes sem uso fora das ORD_DEPOT_KEEP_VERSIONS mais recentes",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !dryRun && !yes {
				return cli.Codef(cli.ExitUsage, "depot gc apaga arquivos: confirme com --yes (ou veja antes com --dry-run)")
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			vs, err := cl.DepotGC(cmd.Context(), dryRun)
			if err != nil {
				return err
			}
			verb := "removida"
			if dryRun {
				verb = "seria removida"
			}
			return g.emit(vs, func(w io.Writer) {
				for _, v := range vs {
					fmt.Fprintf(w, "%s %s %s (%.1f MB)\n", v.WorkshopID, v.Version, verb, float64(v.SizeBytes)/(1<<20))
				}
				if len(vs) == 0 {
					fmt.Fprintln(w, "nada a coletar")
				}
			})
		},
	}
	gc.Flags().BoolVar(&dryRun, "dry-run", false, "so lista")
	gc.Flags().BoolVar(&yes, "yes", false, "confirma a remocao")
	d.AddCommand(status, gc)
	return d
}
