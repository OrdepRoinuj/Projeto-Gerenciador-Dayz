package ordcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
)

// contentCmd e o ciclo de publicacao do Editor de Conteudo (spec §13.7). As telas ricas ficam no
// ord-web; a CLI cobre validacao, diff, publicacao e reversao, uteis para automacao e CI.
func contentCmd(g *globals) *cobra.Command {
	c := &cobra.Command{Use: "content", Short: "Rascunho, validacao e publicacao do conteudo da missao [F3]"}

	status := &cobra.Command{
		Use:   "status <slug>",
		Short: "Arquivos no rascunho, conflitos e publicacao pendente",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			st, err := cl.ContentStatus(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(st, func(w io.Writer) {
				fmt.Fprintf(w, "rascunho rev %d · %s\n", st.DraftRev, statusText(st.Status))
				if len(st.Files) == 0 {
					fmt.Fprintln(w, "nenhum arquivo no rascunho")
					return
				}
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ARQUIVO\tTAMANHO\tPOR\tQUANDO")
				for _, f := range st.Files {
					size := fmt.Sprintf("%d B", f.Size)
					if f.Size < 0 {
						size = "remocao"
					} else if f.BaseSHA == nil {
						size += " (novo)"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Path, size, f.UpdatedBy, time.UnixMilli(f.UpdatedAt).Format("02/01 15:04"))
				}
				_ = tw.Flush()
			})
		},
	}

	validate := &cobra.Command{
		Use:   "validate <slug>",
		Short: "Validacao completa do rascunho sobre o disco (exit 9 com erros)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			ps, err := cl.ContentValidate(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := g.emit(ps, func(w io.Writer) { printProblems(w, ps) }); err != nil {
				return err
			}
			for _, p := range ps {
				if p.Severity == "error" {
					return cli.Codef(cli.ExitPrecondition, "o rascunho tem erros de validacao")
				}
			}
			return nil
		},
	}

	diffCmd := &cobra.Command{
		Use:   "diff <slug> [arquivo]",
		Short: "Diff rascunho x disco (com conflito, tambem base x disco)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			var files []string
			if len(args) == 2 {
				files = []string{args[1]}
			} else {
				st, err := cl.ContentStatus(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				for _, f := range st.Files {
					files = append(files, f.Path)
				}
			}
			var out []content.ThreeWay
			for _, f := range files {
				tw, err := cl.ContentDiff(cmd.Context(), args[0], f)
				if err != nil {
					return err
				}
				out = append(out, tw)
			}
			return g.emit(out, func(w io.Writer) {
				for _, tw := range out {
					if tw.Conflict {
						fmt.Fprintf(w, "CONFLITO em %s: o disco mudou depois que a edicao comecou\n", tw.Path)
						fmt.Fprint(w, tw.BaseToDisk)
					}
					fmt.Fprint(w, tw.DiskToDraft)
				}
			})
		},
	}

	var restart bool
	publish := &cobra.Command{
		Use:   "publish <slug>",
		Short: "Publica o rascunho (rodando: no proximo boot, ou ja com --restart e avisos)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.ContentPublish(cmd.Context(), args[0], restart)
			if err != nil {
				var re *api.RemoteError
				if errors.As(err, &re) && json.Unmarshal(re.Details, &res) == nil {
					if g.structured() {
						_ = g.emit(res, nil) // problemas e conflitos tambem no JSON
					} else {
						printProblems(g.io.Err, res.Problems)
						for _, c := range res.Conflicts {
							fmt.Fprintf(g.io.Err, "conflito: %s (veja 'ord content diff %s %s')\n", c, args[0], c)
						}
					}
				}
				return err
			}
			return g.emit(res, func(w io.Writer) {
				switch {
				case res.Pending:
					fmt.Fprintf(w, "instancia rodando: %d arquivo(s) serao aplicados no proximo boot (use --restart para aplicar agora)\n", len(res.Files))
				case res.Restarted:
					fmt.Fprintf(w, "publicado com restart: lote %s (%d arquivo(s))\n", res.BatchID, len(res.Files))
				default:
					fmt.Fprintf(w, "publicado: lote %s (%d arquivo(s))\n", res.BatchID, len(res.Files))
				}
				printProblems(w, res.Problems)
			})
		},
	}
	publish.Flags().BoolVar(&restart, "restart", false, "publicar e reiniciar com aviso (confere conflitos antes de parar)")

	var yes bool
	discard := &cobra.Command{
		Use:   "discard <slug>",
		Short: "Descarta o rascunho inteiro",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := confirmDestructive(g, yes, args[0], "descartar o rascunho de conteudo"); err != nil {
				return err
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			if err := cl.ContentDiscard(cmd.Context(), args[0]); err != nil {
				return err
			}
			return g.emit(map[string]bool{"discarded": true}, func(w io.Writer) { fmt.Fprintln(w, "rascunho descartado") })
		},
	}
	discard.Flags().BoolVar(&yes, "yes", false, "confirma sem perguntar")

	history := &cobra.Command{
		Use:   "history <slug> [arquivo]",
		Short: "Publicacoes, com revision_id e batch_id",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			rel := ""
			if len(args) == 2 {
				rel = args[1]
			}
			h, err := cl.ContentHistory(cmd.Context(), args[0], rel)
			if err != nil {
				return err
			}
			return g.emit(h, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "QUANDO\tARQUIVO\tREVISAO\tLOTE\tGATILHO\tSTATUS\tPOR")
				for _, r := range h {
					p := r.Path
					if r.Removed {
						p += " (removido)"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", time.UnixMilli(r.PublishedAt).Format("02/01 15:04"), p, r.ID, r.BatchID, r.Trigger, r.Status, r.PublishedBy)
				}
				_ = tw.Flush()
			})
		},
	}

	var batch string
	revert := &cobra.Command{
		Use:   "revert <slug> (<revision_id> | --batch <batch_id>)",
		Short: "Cria um rascunho com o conteudo anterior (passa pela validacao e publicacao)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := api.ContentRevert{BatchID: batch}
			if len(args) == 2 {
				req.RevisionID = args[1]
			}
			if (req.RevisionID == "") == (req.BatchID == "") {
				return cli.Codef(cli.ExitUsage, "informe uma revision_id ou --batch <batch_id>")
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.ContentRevert(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				fmt.Fprintf(w, "rascunho rev %d com o conteudo anterior de: %v\nrevise com 'ord content diff %s' e publique com 'ord content publish %s'\n", res.DraftRev, res.Files, args[0], args[0])
			})
		},
	}
	revert.Flags().StringVar(&batch, "batch", "", "reverte o lote inteiro (atomico)")

	var all bool
	fix := &cobra.Command{
		Use:   "fix <slug> [fix_id...]",
		Short: "Aplica correcoes do validador ao rascunho (nunca ao disco); --all aplica todas",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			ids := args[1:]
			if all {
				ps, err := cl.ContentValidate(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				for _, p := range ps {
					if p.Fix != nil {
						ids = append(ids, p.Fix.ID)
					}
				}
			}
			if len(ids) == 0 {
				return cli.Codef(cli.ExitUsage, "nenhuma correcao informada (use --all ou os ids de 'ord content validate')")
			}
			st, err := cl.ContentStatus(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			res, err := cl.ContentFix(cmd.Context(), args[0], api.ContentFix{FixIDs: ids, DraftRev: st.DraftRev})
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				fmt.Fprintf(w, "%d correcao(oes) no rascunho (rev %d): %v\nrevise com 'ord content diff %s'\n", len(ids), res.DraftRev, res.Files, args[0])
			})
		},
	}
	fix.Flags().BoolVar(&all, "all", false, "aplica todas as correcoes propostas")

	c.AddCommand(status, validate, diffCmd, publish, discard, history, revert, fix)
	return c
}

func statusText(s string) string {
	switch s {
	case "pending_publish":
		return "publicacao pendente (proximo boot)"
	case "conflict":
		return "CONFLITO: o disco mudou depois que a edicao comecou"
	}
	return "editando"
}

func printProblems(w io.Writer, ps []content.Problem) {
	for _, p := range ps {
		loc := p.Path
		if p.Line > 0 {
			loc = fmt.Sprintf("%s:%d", p.Path, p.Line)
		}
		sev := "erro"
		if p.Severity != "error" {
			sev = "aviso"
		}
		fmt.Fprintf(w, "%s: %s: %s\n", sev, loc, p.Message)
		if p.Fix != nil {
			fmt.Fprintf(w, "    correcao: %s  (ord content fix <slug> %s)\n", p.Fix.Description, p.Fix.ID)
		}
	}
}
