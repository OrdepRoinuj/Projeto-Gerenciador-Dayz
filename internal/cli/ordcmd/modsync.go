package ordcmd

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
)

// modCheckCmd e "ord mod check [--slug]": consulta a Steam Web API sem baixar (spec §6.3).
func modCheckCmd(g *globals) *cobra.Command {
	var slug string
	c := &cobra.Command{
		Use:   "check",
		Short: "Consulta a Steam Web API sem baixar (todos os mods em uso, ou os de --slug)",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			cs, err := cl.CheckMods(cmd.Context(), slug)
			if err != nil {
				return err
			}
			return g.emit(cs, func(w io.Writer) { printChecks(w, cs, slug != "") })
		},
	}
	c.Flags().StringVar(&slug, "slug", "", "so os mods desta instancia (com a versao ativa e o que muda no proximo boot)")
	return c
}

func printChecks(w io.Writer, cs []updates.ModCheck, withInstance bool) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	head := []string{"ID", "NOME", "WORKSHOP", "NO DEPOSITO"}
	if withInstance {
		head = append(head, "ATIVA")
	}
	fmt.Fprintln(tw, strings.Join(append(head, "SITUACAO"), "\t"))
	for _, m := range cs {
		remote := m.RemoteStatus
		if m.RemoteStatus == "ok" {
			remote = time.Unix(m.RemoteUpdated, 0).Format("2006-01-02 15:04")
		}
		row := []string{m.WorkshopID, m.Name, remote, orDash(m.LatestLocal)}
		if withInstance {
			row = append(row, orDash(m.Active))
		}
		fmt.Fprintln(tw, strings.Join(append(row, checkState(m)), "\t"))
	}
	_ = tw.Flush()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// checkState resume a situacao de um mod em portugues.
func checkState(m updates.ModCheck) string {
	var parts []string
	switch {
	case m.RemoteStatus != "ok":
		parts = append(parts, "Workshop "+m.RemoteStatus+" (a versao local continua)")
	case m.Download:
		parts = append(parts, "versao nova no Workshop")
	}
	if m.Pinned != "" {
		parts = append(parts, "fixado em "+m.Pinned)
	} else if m.Apply {
		parts = append(parts, "entra no proximo boot")
	}
	if len(parts) == 0 {
		return "atualizado"
	}
	return strings.Join(parts, "; ")
}

// modSyncCmd e "ord mod sync <slug> [--immediate]": baixa e aplica com restart seguro (spec §6.3).
func modSyncCmd(g *globals) *cobra.Command {
	var immediate bool
	c := &cobra.Command{
		Use:   "sync <slug>",
		Short: "Baixa as versoes novas dos mods e aplica com restart seguro",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.SyncMods(cmd.Context(), args[0], immediate)
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) { printSync(w, res) })
		},
	}
	c.Flags().BoolVar(&immediate, "immediate", false, "reinicia sem os avisos progressivos (so #lock e #shutdown)")
	return c
}

func printSync(w io.Writer, res updates.SyncResult) {
	for _, mod := range sortedStrKeys(res.Downloads) {
		fmt.Fprintf(w, "download de %s enfileirado (job %s)\n", mod, res.Downloads[mod])
	}
	for _, mod := range sortedStrKeys(res.Skipped) {
		fmt.Fprintf(w, "%s ignorado: %s\n", mod, res.Skipped[mod])
	}
	if len(res.Apply) > 0 {
		fmt.Fprintf(w, "mudam de versao: %s\n", strings.Join(res.Apply, ", "))
	}
	fmt.Fprintln(w, res.Message)
	if res.Restart && !res.Immediate {
		fmt.Fprintln(w, "o restart usa os avisos da instancia (shutdown_warn_mins); acompanhe com 'ord steam queue list'")
	}
}

func sortedStrKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
