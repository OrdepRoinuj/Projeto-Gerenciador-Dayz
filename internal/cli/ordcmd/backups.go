package ordcmd

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// confirmDestructive exige --yes fora de TTY, ou que o operador digite o slug (spec §6.1).
func confirmDestructive(g *globals, yes bool, slug, what string) error {
	if yes {
		return nil
	}
	if !g.io.Interactive {
		return cli.Codef(cli.ExitUsage, "%s e destrutivo: confirme com --yes em modo nao interativo", what)
	}
	fmt.Fprintf(g.io.Err, "%s em %s. Digite o slug para confirmar: ", what, slug)
	line, _ := bufio.NewReader(g.io.In).ReadString('\n')
	if strings.TrimSpace(cli.TrimLine(line)) != slug {
		return cli.Codef(cli.ExitUsage, "confirmacao nao confere; nada foi feito")
	}
	return nil
}

func mb(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }

func backupCmd(g *globals) *cobra.Command {
	b := &cobra.Command{Use: "backup", Short: "Backups da missao, persistencia e configs"}

	var req api.BackupRequest
	create := &cobra.Command{
		Use:   "create <slug>",
		Short: "Cria um backup (consistente com a instancia parada; --online = best_effort)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.CreateBackup(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				fmt.Fprintf(w, "backup %s (%s, %d arquivos, %s) em %s\n", res.ID, res.Consistency, res.Files, mb(res.SizeBytes), res.Path)
				if res.Skipped > 0 {
					fmt.Fprintf(w, "aviso: %d arquivo(s) em uso ficaram de fora\n", res.Skipped)
				}
			})
		},
	}
	create.Flags().StringVar(&req.Label, "label", "", "rotulo livre, ex.: pre_wipe")
	create.Flags().BoolVar(&req.Online, "online", false, "com a instancia rodando (best_effort: storage pode estar em escrita)")

	list := &cobra.Command{
		Use:   "list <slug>",
		Short: "Lista os backups",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			items, err := cl.ListBackups(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(items, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ID\tTIPO\tCONSISTENCIA\tTAMANHO\tCRIADO\tROTULO")
				for _, b := range items {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", b.ID, b.Kind, b.Consistency, mb(b.SizeBytes),
						time.UnixMilli(b.CreatedAt).Format("02/01/2006 15:04"), deref(b.Label, ""))
				}
				_ = tw.Flush()
			})
		},
	}

	var yes bool
	restore := &cobra.Command{
		Use:   "restore <slug> <backup_id>",
		Short: "Restaura um backup (instancia parada; cria um pre_restore antes)",
		Args:  exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := confirmDestructive(g, yes, args[0], "restaurar o backup "+args[1]+" sobrescreve a missao e a persistencia"); err != nil {
				return err
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			pre, err := cl.RestoreBackup(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return g.emit(pre, func(w io.Writer) {
				fmt.Fprintf(w, "backup %s restaurado; o estado anterior ficou no backup %s (pre_restore)\n", args[1], pre.ID)
			})
		},
	}
	restore.Flags().BoolVar(&yes, "yes", false, "confirma sem perguntar")
	b.AddCommand(create, list, restore)
	return b
}

func wipeCmd(g *globals) *cobra.Command {
	var mode string
	var yes bool
	c := &cobra.Command{
		Use:   "wipe <slug>",
		Short: "Move a persistencia para wipes/ (full: tudo; world: mantem players.db*). Reversivel",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if mode != "full" && mode != "world" {
				return cli.Codef(cli.ExitUsage, "--mode precisa ser full ou world")
			}
			if err := confirmDestructive(g, yes, args[0], "wipe "+mode); err != nil {
				return err
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.Wipe(cmd.Context(), args[0], mode)
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				fmt.Fprintf(w, "wipe %s feito; persistencia movida para %s (%s). Desfaca com 'ord instance wipe-undo %s' antes do proximo start.\n",
					res.Mode, res.Path, mb(res.SizeBytes), args[0])
			})
		},
	}
	c.Flags().StringVar(&mode, "mode", "", "full ou world")
	c.Flags().BoolVar(&yes, "yes", false, "confirma sem perguntar")
	return c
}

func wipeUndoCmd(g *globals) *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:   "wipe-undo <slug>",
		Short: "Desfaz o ultimo wipe (so se a instancia nao subiu depois dele)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := confirmDestructive(g, yes, args[0], "desfazer o ultimo wipe"); err != nil {
				return err
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.WipeUndo(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				fmt.Fprintf(w, "wipe %s desfeito; persistencia de volta em %s\n", res.ID, res.StorageRelPath)
			})
		},
	}
	c.Flags().BoolVar(&yes, "yes", false, "confirma sem perguntar")
	return c
}

func deleteCmd(g *globals) *cobra.Command {
	var purge, yes bool
	c := &cobra.Command{
		Use:   "delete <slug>",
		Short: "Exclui a instancia (parada). --purge-files apaga a pasta; o deposito de mods nunca e tocado",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			what := "excluir a instancia (configs, mods vinculados, backups e historico no banco)"
			if purge {
				what = "excluir a instancia e APAGAR a pasta dela (missao, persistencia, backups)"
			}
			if err := confirmDestructive(g, yes, args[0], what); err != nil {
				return err
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.DeleteInstance(cmd.Context(), args[0], purge)
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				if res.Purged {
					fmt.Fprintf(w, "instancia %s excluida; pasta %s apagada\n", res.ID, res.Root)
				} else {
					fmt.Fprintf(w, "instancia %s excluida; os arquivos continuam em %s\n", res.ID, res.Root)
				}
				if res.Cancelled > 0 {
					fmt.Fprintf(w, "%d job(s) na fila cancelado(s)\n", res.Cancelled)
				}
				fmt.Fprintln(w, "rode 'ordd firewall sync' (console elevado) para remover as regras de firewall dela")
			})
		},
	}
	c.Flags().BoolVar(&purge, "purge-files", false, "apaga tambem a pasta da instancia (dentro de ORD_INSTANCES_DIR)")
	c.Flags().BoolVar(&yes, "yes", false, "confirma sem perguntar")
	return c
}

func cleanupCmd(g *globals) *cobra.Command {
	var req api.CleanupRequest
	c := &cobra.Command{
		Use:   "cleanup <slug>",
		Short: "Remove logs antigos, crash dumps e snapshots de wipe fora da retencao",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.Cleanup(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				verb := "removido"
				if req.DryRun {
					verb = "seria removido"
				}
				for _, it := range res.Items {
					fmt.Fprintf(w, "%-6s %s %s (%s)\n", it.Category, it.Path, verb, mb(it.Size))
				}
				fmt.Fprintf(w, "%d item(ns), %s liberado(s)\n", len(res.Items), mb(res.Freed))
				for _, s := range res.Skipped {
					fmt.Fprintf(w, "em uso, mantido: %s\n", s)
				}
			})
		},
	}
	c.Flags().BoolVar(&req.Logs, "logs", false, "logs (*.RPT, *.ADM, script_*.log) fora de ORD_LOG_RETENTION_DAYS")
	c.Flags().BoolVar(&req.Dumps, "dumps", false, "crash dumps (*.mdmp, *.bidmp, crash_*.log)")
	c.Flags().BoolVar(&req.Wipes, "wipes", false, "snapshots de wipe fora de ORD_WIPE_RETENTION_DAYS")
	c.Flags().BoolVar(&req.DryRun, "dry-run", false, "so lista")
	return c
}
