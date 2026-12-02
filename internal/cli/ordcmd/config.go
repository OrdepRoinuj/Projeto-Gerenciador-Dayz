package ordcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

func configCmd(g *globals) *cobra.Command {
	c := &cobra.Command{Use: "config", Short: "Configuracao da instancia (vale no proximo boot) e historico"}

	get := &cobra.Command{
		Use:   "get <slug> [chave]",
		Short: "Mostra a configuracao (sem segredos)",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return cli.Codef(cli.ExitUsage, "uso: config get <slug> [chave]")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			v, err := cl.GetConfig(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if len(args) == 2 {
				flat := flatten(v.Snapshot)
				val, ok := flat[args[1]]
				if !ok {
					return cli.Codef(cli.ExitUsage, "chave %q desconhecida", args[1])
				}
				return g.emit(map[string]any{args[1]: val}, func(w io.Writer) { fmt.Fprintln(w, val) })
			}
			return g.emit(v, func(w io.Writer) {
				flat := flatten(v.Snapshot)
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				for _, k := range sortedKeys(flat) {
					fmt.Fprintf(tw, "%s\t%v\n", k, flat[k])
				}
				_ = tw.Flush()
				if v.PendingRestart {
					fmt.Fprintln(w, "\nha alteracoes pendentes de restart")
				}
			})
		},
	}

	var reason string
	set := &cobra.Command{
		Use:   "set <slug> <chave=valor>...",
		Short: "Altera a configuracao (so no banco; vale no proximo boot)",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return cli.Codef(cli.ExitUsage, "uso: config set <slug> chave=valor [chave=valor...]")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.SetConfig(cmd.Context(), args[0], api.ConfigSet{Set: args[1:], Reason: reason})
			if err != nil {
				return err
			}
			msg := fmt.Sprintf("revisao %d gravada", res.Rev)
			if res.PendingRestart {
				msg += "; a instancia esta rodando: a mudanca vale no proximo restart"
			}
			g.info("%s", msg)
			for _, w := range res.Warnings {
				g.info("aviso: %s", w)
			}
			return g.emit(res, func(io.Writer) {})
		},
	}
	set.Flags().StringVar(&reason, "reason", "", "motivo registrado no historico")

	history := &cobra.Command{
		Use:   "history <slug>",
		Short: "Lista as revisoes de configuracao",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			revs, err := cl.ConfigHistory(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(revs, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "REV\tQUANDO\tQUEM\tMOTIVO")
				for _, r := range revs {
					reason := deref(r.Reason, "")
					if r.RestoredFromRev != nil {
						reason = strings.TrimSpace(reason + fmt.Sprintf(" (restaurada da %d)", *r.RestoredFromRev))
					}
					fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", r.Rev, time.UnixMilli(r.CreatedAt).Format("02/01/2006 15:04"), r.CreatedBy, reason)
				}
				_ = tw.Flush()
			})
		},
	}

	diff := &cobra.Command{
		Use:   "diff <slug> <rev> [<rev2>]",
		Short: "Diff do serverDZ.cfg e da linha de comando gerados (senhas mascaradas); sem rev2 compara com o atual",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 || len(args) > 3 {
				return cli.Codef(cli.ExitUsage, "uso: config diff <slug> <rev> [<rev2>]")
			}
			for _, a := range args[1:] {
				if _, err := strconv.ParseInt(a, 10, 64); err != nil {
					return cli.Codef(cli.ExitUsage, "revisao invalida %q", a)
				}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			q := url.Values{"rev": {args[1]}}
			if len(args) == 3 {
				q.Set("rev2", args[2])
			}
			return cl.Text(cmd.Context(), "/v1/instances/"+args[0]+"/config/diff?"+q.Encode(), g.io.Out)
		},
	}

	restore := &cobra.Command{
		Use:   "restore <slug> <rev>",
		Short: "Cria uma revisao nova igual a <rev> (preserva as senhas atuais)",
		Args:  exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			rev, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return cli.Codef(cli.ExitUsage, "revisao invalida %q", args[1])
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.ConfigRestore(cmd.Context(), args[0], rev)
			if err != nil {
				return err
			}
			g.info("revisao %d restaurada como revisao %d", rev, res.Rev)
			for _, w := range res.Warnings {
				g.info("aviso: %s", w)
			}
			return g.emit(res, func(io.Writer) {})
		},
	}

	missions := &cobra.Command{
		Use:   "missions <slug>",
		Short: "Lista as pastas de missao disponiveis em server/mpmissions/",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			view, err := cl.ListMissions(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(view, func(w io.Writer) {
				fmt.Fprintf(w, "Missao ativa: %s\n", view.Current)
				if view.HasContentDraft {
					fmt.Fprintln(w, "Aviso: ha rascunho ativo no Editor de Conteudo (troca de missao bloqueada ate publicar ou descartar).")
				}
				if len(view.Missions) == 0 {
					fmt.Fprintln(w, "nenhuma pasta de missao encontrada em server/mpmissions/")
					return
				}
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ATIVA\tPASTA\tINIT.C\tECONOMY_CORE\tTYPES.XML\tSTORAGE_1")
				yn := func(b bool) string {
					if b {
						return "sim"
					}
					return "nao"
				}
				for _, m := range view.Missions {
					mark := ""
					if m.Name == view.Current {
						mark = "*"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", mark, m.Name, yn(m.HasInit), yn(m.HasEconomyCore), yn(m.HasTypes), yn(m.HasStorage))
				}
				_ = tw.Flush()
			})
		},
	}

	var missionOTP string
	setMission := &cobra.Command{
		Use:   "set-mission <slug> <pasta>",
		Short: "Altera exclusivamente o diretorio da missao ativa (sem outros parametros; vale no proximo restart)",
		Args:  exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.Contains(args[1], "=") {
				return cli.Codef(cli.ExitUsage, "uso exclusivo: informe apenas o nome da pasta de missao (sem chave=valor)")
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.SetMission(cmd.Context(), args[0], args[1], missionOTP)
			if err != nil {
				return err
			}
			if !res.Changed {
				g.info("instancia %s ja esta usando a missao %s (nenhuma alteracao)", args[0], res.Mission)
			} else {
				msg := fmt.Sprintf("missao de %s alterada: %s -> %s (revisao %d)", args[0], res.PreviousMission, res.Mission, res.Rev)
				if res.PendingRestart {
					msg += "; a instancia esta rodando: a mudanca vale no proximo restart"
				}
				g.info("%s", msg)
				g.info("aviso: storage_1 permanece na pasta anterior (%s) e nao e movido nem apagado automaticamente", res.PreviousMission)
			}
			return g.emit(res, func(io.Writer) {})
		},
	}
	setMission.Flags().StringVar(&missionOTP, "otp", "", "codigo TOTP para autenticacao MFA (quando exigido)")

	c.AddCommand(get, set, history, diff, restore, missions, setMission)
	return c
}

// flatten transforma o snapshot em chave -> valor com os mesmos nomes de "config set".
func flatten(s any) map[string]any {
	b, _ := json.Marshal(s)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	out := map[string]any{}
	for _, sec := range []string{"instance", "server_cfg", "secrets"} {
		if sub, ok := m[sec].(map[string]any); ok {
			for k, v := range sub {
				if k == "extra" {
					if em, ok := v.(map[string]any); ok {
						for ek, ev := range em {
							out["extra."+ek] = ev
						}
					}
					continue
				}
				out[k] = v
			}
		}
	}
	out["mods"] = len(asSlice(m["mods"]))
	return out
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func sortedKeys(m map[string]any) []string {
	k := make([]string, 0, len(m))
	for key := range m {
		k = append(k, key)
	}
	for i := 1; i < len(k); i++ {
		for j := i; j > 0 && k[j] < k[j-1]; j-- {
			k[j], k[j-1] = k[j-1], k[j]
		}
	}
	return k
}

func rconCmd(g *globals) *cobra.Command {
	r := &cobra.Command{Use: "rcon", Short: "BattlEye RCon"}
	r.AddCommand(&cobra.Command{
		Use:   "send <slug> <comando>",
		Short: "Envia um comando RCon (ex.: players, say -1 mensagem, #kick 3)",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return cli.Codef(cli.ExitUsage, "uso: rcon send <slug> <comando>")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			out, err := cl.RCon(cmd.Context(), args[0], strings.Join(args[1:], " "))
			if err != nil {
				return err
			}
			return g.emit(api.RConResponse{Output: out}, func(w io.Writer) { fmt.Fprintln(w, out) })
		},
	})
	return r
}

func logsCmd(g *globals) *cobra.Command {
	var kind string
	var follow bool
	var lines int
	c := &cobra.Command{
		Use:   "logs <slug>",
		Short: "Mostra o log da instancia (rpt, script, crash, adm); -f acompanha, inclusive apos restarts",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			q := url.Values{"type": {kind}, "lines": {strconv.Itoa(lines)}}
			if follow {
				q.Set("follow", "1")
			}
			return cl.Text(cmd.Context(), "/v1/instances/"+args[0]+"/logs?"+q.Encode(), g.io.Out)
		},
	}
	c.Flags().StringVar(&kind, "type", "rpt", "rpt, script, crash ou adm")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "acompanha o log (Ctrl+C para sair)")
	c.Flags().IntVar(&lines, "lines", 200, "linhas iniciais")
	return c
}
