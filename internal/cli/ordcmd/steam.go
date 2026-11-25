package ordcmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

func createCmd(g *globals) *cobra.Command {
	var req api.CreateInstance
	var pwStdin, wait bool
	c := &cobra.Command{
		Use:   "create <slug>",
		Short: "Cria a instancia, reserva as portas e enfileira o deploy pelo SteamCMD",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req.ID = args[0]
			if strings.TrimSpace(req.Name) == "" {
				return cli.Codef(cli.ExitUsage, "--name e obrigatorio")
			}
			if pwStdin {
				line, err := bufio.NewReader(g.io.In).ReadString('\n')
				if err != nil && line == "" {
					return cli.Codef(cli.ExitUsage, "--admin-password-stdin: nada lido da entrada")
				}
				req.AdminPassword = strings.TrimRight(line, "\r\n")
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			ref, err := cl.CreateInstance(cmd.Context(), req)
			if err != nil {
				return err
			}
			if req.AdminPassword == "" {
				g.info("aviso: senha de admin gerada aleatoriamente e guardada cifrada; ela nao e exibida")
			}
			g.info("instancia %s criada; deploy na fila do SteamCMD (job %s)", ref.InstanceID, ref.JobID)
			if wait {
				return watchJob(cmd.Context(), g, cl, ref.JobID)
			}
			return g.emit(ref, func(w io.Writer) { fmt.Fprintf(w, "acompanhe com: ord steam queue watch %s\n", ref.JobID) })
		},
	}
	f := c.Flags()
	f.StringVar(&req.Name, "name", "", "nome exibido (hostname inicial)")
	f.StringVar(&req.Map, "map", "", "mapa, ex.: chernarusplus, enoch, sakhal")
	f.StringVar(&req.Template, "template", "", "missao vanilla de origem (padrao: dayzOffline.<map>)")
	f.StringVar(&req.Branch, "branch", "stable", "stable ou experimental")
	f.IntVar(&req.MaxPlayers, "max-players", 60, "maxPlayers")
	f.BoolVar(&pwStdin, "admin-password-stdin", false, "le a senha de admin (passwordAdmin) da primeira linha da entrada")
	f.BoolVar(&wait, "wait", false, "espera o deploy terminar mostrando o progresso")
	return c
}

func deployCmd(g *globals) *cobra.Command {
	var wait bool
	c := &cobra.Command{
		Use:   "deploy <slug>",
		Short: "Reexecuta o app_update validate de uma instancia parada (reparo ou deploy que falhou)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			ref, err := cl.Deploy(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			g.info("deploy de %s enfileirado como urgente (job %s)", args[0], ref.JobID)
			if wait {
				return watchJob(cmd.Context(), g, cl, ref.JobID)
			}
			return g.emit(ref, func(w io.Writer) { fmt.Fprintf(w, "acompanhe com: ord steam queue watch %s\n", ref.JobID) })
		},
	}
	c.Flags().BoolVar(&wait, "wait", false, "espera o deploy terminar")
	return c
}

func steamCmd(g *globals) *cobra.Command {
	steam := &cobra.Command{Use: "steam", Short: "SteamCMD e sua fila"}
	queue := &cobra.Command{Use: "queue", Short: "Fila global do SteamCMD"}

	var limit int
	list := &cobra.Command{
		Use:   "list",
		Short: "Lista os jobs recentes da fila",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			jobs, err := cl.ListJobs(cmd.Context(), "steamcmd", limit)
			if err != nil {
				return err
			}
			return g.emit(jobs, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "JOB\tTIPO\tINSTANCIA\tSTATUS\tPROGRESSO\tURGENTE\tCRIADO\tERRO")
				for _, j := range jobs {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%v\t%s\t%s\n", j.ID, j.Type, deref(j.InstanceID, "-"), j.Status,
						pct(j.ProgressPct), j.Priority == 1, time.UnixMilli(j.CreatedAt).Format("02/01 15:04"), deref(j.Error, ""))
				}
				_ = tw.Flush()
			})
		},
	}
	list.Flags().IntVar(&limit, "limit", 20, "quantidade de jobs")

	watch := &cobra.Command{
		Use:   "watch <job_id>",
		Short: "Acompanha um job ate terminar",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			return watchJob(cmd.Context(), g, cl, args[0])
		},
	}
	cancel := &cobra.Command{
		Use:   "cancel <job_id>",
		Short: "Cancela um job que ainda esta na fila (queued)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			j, err := cl.CancelJob(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(j, func(w io.Writer) { fmt.Fprintf(w, "job %s cancelado\n", j.ID) })
		},
	}
	queue.AddCommand(list, watch, cancel)
	steam.AddCommand(queue, steamAuthCmd(g))
	return steam
}

// watchJob acompanha o job por polling e devolve exit 7 se ele falhar (spec §6.4).
func watchJob(ctx context.Context, g *globals, cl *api.Client, id string) error {
	last := ""
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		j, err := cl.GetJob(ctx, id)
		if err != nil {
			return err
		}
		state := j.Status + " " + pct(j.ProgressPct)
		if state != last {
			g.info("job %s: %s", id, state)
			last = state
		}
		switch j.Status {
		case "completed":
			return g.emit(j, func(w io.Writer) { fmt.Fprintf(w, "job %s concluido\n", id) })
		case "cancelled":
			return cli.Codef(cli.ExitPrecondition, "job %s foi cancelado", id)
		case "failed":
			msg := deref(j.Error, "falhou")
			if msg == "steam_guard_required" {
				msg += ": a sessao do SteamCMD expirou; rode 'ord steam auth --user <conta>'"
			}
			return cli.Codef(cli.ExitSteamCMD, "job %s falhou: %s", id, msg)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func deref(s *string, def string) string {
	if s == nil {
		return def
	}
	return *s
}

func pct(p *int64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%d%%", *p)
}
