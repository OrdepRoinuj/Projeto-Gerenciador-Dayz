// Package ordcmd monta a arvore de comandos do ord (spec §6.1, §6.3).
// instance list|inspect|start|stop|relink|create|deploy e steam queue list|watch|cancel.
package ordcmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// IO agrupa os canais do comando; Interactive diz se ha um terminal para confirmacoes.
type IO struct {
	In          io.Reader
	Out, Err    io.Writer
	OutIsTTY    bool
	Interactive bool
}

// StdIO detecta os canais reais do processo.
func StdIO() IO {
	return IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr, OutIsTTY: isTTY(os.Stdout), Interactive: isTTY(os.Stdin)}
}

func isTTY(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

type globals struct {
	apiURL string
	json   bool
	quiet  bool
	io     IO
}

// structured diz se a saida deve ser JSON: --json ou stdout redirecionado (spec §6.1).
func (g *globals) structured() bool { return g.json || !g.io.OutIsTTY }

func (g *globals) client() (*api.Client, error) { return api.NewClient(g.apiURL) }

func (g *globals) info(format string, a ...any) {
	if !g.quiet {
		fmt.Fprintf(g.io.Err, format+"\n", a...)
	}
}

func (g *globals) emit(v any, human func(io.Writer)) error {
	if g.structured() {
		enc := json.NewEncoder(g.io.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	human(g.io.Out)
	return nil
}

// New monta o comando raiz do ord.
func New(version string, stdio IO) *cobra.Command {
	g := &globals{io: stdio}
	root := &cobra.Command{
		Use:           "ord",
		Short:         "CLI administrativa do ToxicLoopZ",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(stdio.Out)
	root.SetErr(stdio.Err)
	root.SetIn(stdio.In)
	pf := root.PersistentFlags()
	pf.StringVar(&g.apiURL, "api-url", "", `endpoint do daemon: pipe local (padrao), "pipe:<nome>" ou https://host para acesso remoto com a API key em ORD_CLI_API_KEY`)
	pf.BoolVar(&g.json, "json", false, "saida em JSON")
	pf.BoolVarP(&g.quiet, "quiet", "q", false, "sem mensagens de progresso")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cli.WithCode(cli.ExitUsage, err) })

	inst := &cobra.Command{Use: "instance", Short: "Ciclo de vida de instancias"}
	inst.AddCommand(listCmd(g), inspectCmd(g), startCmd(g), stopCmd(g), relinkCmd(g), createCmd(g), deployCmd(g), restartCmd(g), wipeCmd(g), wipeUndoCmd(g), deleteCmd(g), cleanupCmd(g), configCmd(g), logsCmd(g))
	root.AddCommand(inst, steamCmd(g), modCmd(g), depotCmd(g), backupCmd(g), rconCmd(g), contentCmd(g))
	return root
}

func exactArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(n)(cmd, args); err != nil {
			return cli.WithCode(cli.ExitUsage, err)
		}
		return nil
	}
}

func listCmd(g *globals) *cobra.Command {
	var status string
	c := &cobra.Command{
		Use:   "list",
		Short: "Lista as instancias",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			list, err := cl.ListInstances(cmd.Context())
			if err != nil {
				return err
			}
			if status != "" {
				filtered := list[:0]
				for _, i := range list {
					if i.Runtime.Status == status {
						filtered = append(filtered, i)
					}
				}
				list = filtered
			}
			return g.emit(list, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "SLUG\tSTATUS\tDESEJADO\tJOGO\tQUERY\tRCON\tCRASHES\tPID")
				for _, i := range list {
					pid := "-"
					if i.Runtime.PID != nil {
						pid = fmt.Sprint(*i.Runtime.PID)
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%d\t%s\n", i.ID, i.Runtime.Status, i.Runtime.DesiredState,
						i.Network.GamePort, i.Network.QueryPort, i.Network.RConPort, i.Runtime.CrashCount, pid)
				}
				_ = tw.Flush()
			})
		},
	}
	c.Flags().StringVar(&status, "status", "", "filtra por status (ex.: running)")
	return c
}

func inspectCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "inspect <slug>",
		Short: "Mostra os detalhes de uma instancia",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			i, err := cl.GetInstance(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(i, func(w io.Writer) { printInstance(w, i) })
		},
	}
}

func printInstance(w io.Writer, i api.Instance) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(k string, v any) { fmt.Fprintf(tw, "%s\t%v\n", k, v) }
	row("Instancia", fmt.Sprintf("%s (%s)", i.ID, i.Name))
	row("Status", fmt.Sprintf("%s (desejado: %s)", i.Runtime.Status, i.Runtime.DesiredState))
	if i.Runtime.PID != nil {
		row("PID", *i.Runtime.PID)
	}
	row("Crashes", i.Runtime.CrashCount)
	if i.Runtime.RestartPaused {
		row("Reinicio automatico", "PAUSADO (use ord instance start para retomar)")
	}
	if i.Runtime.LastReadyMs != nil {
		row("Ultimo boot ate pronto", (time.Duration(*i.Runtime.LastReadyMs) * time.Millisecond).Round(time.Second))
	}
	row("Portas", fmt.Sprintf("jogo %d, query %d, rcon %s:%d (slot %d)", i.Network.GamePort, i.Network.QueryPort,
		i.Network.RConBindIP, i.Network.RConPort, i.Network.PortSlot))
	row("Hostname", i.ServerCfg.Hostname)
	row("Raiz", i.Paths.Root)
	row("Missao", fmt.Sprintf("%s (de %s)", i.Paths.MissionFolder, i.Paths.MissionTemplate))
	row("Recursos", fmt.Sprintf("-cpuCount=%d -limitFPS=%d %s", i.Resources.CPUCount, i.Resources.LimitFPS, strings.Join(i.Resources.ExtraFlags, " ")))
	row("Mods", len(i.Mods))
	if i.Runtime.ConfigPendingRestart {
		row("Alteracoes", "PENDENTES DE RESTART (veja 'ord instance config diff')")
	}
	_ = tw.Flush()

	if len(i.Runtime.LastBootFailure) > 0 && string(i.Runtime.LastBootFailure) != "null" {
		var d struct {
			Code     string   `json:"code"`
			Message  string   `json:"message"`
			Hint     string   `json:"hint"`
			LogLines []string `json:"log_lines"`
		}
		if json.Unmarshal(i.Runtime.LastBootFailure, &d) == nil {
			fmt.Fprintf(w, "\nUltima falha de boot: %s\n  %s\n", d.Code, d.Message)
			if d.Hint != "" {
				fmt.Fprintf(w, "  Sugestao: %s\n", d.Hint)
			}
			if len(d.LogLines) > 0 {
				fmt.Fprintln(w, "  Linhas do log (classificacao heuristica):")
				for _, l := range d.LogLines {
					fmt.Fprintf(w, "    %s\n", l)
				}
			}
		}
	}
}

func startCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "start <slug>",
		Short: "Sobe a instancia e espera ficar pronta (tambem tira de crash_loop)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			g.info("subindo %s; o servidor so conta como pronto quando o RCon aceita login (pode levar minutos)...", args[0])
			t0 := time.Now()
			i, err := cl.Start(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			g.info("%s pronta em %s", args[0], time.Since(t0).Round(time.Second))
			return g.emit(i, func(w io.Writer) { printInstance(w, i) })
		},
	}
}

func stopCmd(g *globals) *cobra.Command {
	var force, yes bool
	var warn string
	var forceAfter time.Duration
	c := &cobra.Command{
		Use:   "stop <slug>",
		Short: "Para a instancia com #lock e #shutdown",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := args[0]
			if force && !yes {
				if !g.io.Interactive {
					return cli.Codef(cli.ExitUsage, "--force e destrutivo: confirme com --yes em modo nao interativo")
				}
				fmt.Fprintf(g.io.Err, "--force encerra %s a forca se o RCon nao responder (risco para a persistencia).\nDigite o slug para confirmar: ", slug)
				line, _ := bufio.NewReader(g.io.In).ReadString('\n')
				if strings.TrimSpace(cli.TrimLine(line)) != slug {
					return cli.Codef(cli.ExitUsage, "confirmacao nao confere; nada foi feito")
				}
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			g.info("parando %s (#lock, #shutdown)...", slug)
			req := api.StopRequest{Force: force}
			if forceAfter < 0 {
				return cli.Codef(cli.ExitUsage, "--force-after negativo")
			}
			// o minimo (ORD_SHUTDOWN_TIMEOUT_SEC) e conferido no daemon, que conhece a configuracao
			req.ForceAfterSec = int(forceAfter.Round(time.Second) / time.Second)
			if warn != "" {
				mins, err := parseMins(warn)
				if err != nil {
					return err
				}
				req.WarnMins = mins
			}
			i, err := cl.StopWith(cmd.Context(), slug, req)
			if err != nil {
				return err
			}
			g.info("%s parada", slug)
			return g.emit(i, func(w io.Writer) { printInstance(w, i) })
		},
	}
	c.Flags().BoolVar(&force, "force", false, "encerra a forca se o RCon estiver indisponivel (auditado)")
	c.Flags().BoolVar(&yes, "yes", false, "confirma operacoes destrutivas sem perguntar")
	c.Flags().StringVar(&warn, "warn-mins", "", "avisos em minutos antes do #shutdown, ex.: 10,5,1")
	c.Flags().DurationVar(&forceAfter, "force-after", 0, "espera ate esse tempo depois do #shutdown antes de encerrar a forca (minimo ORD_SHUTDOWN_TIMEOUT_SEC), ex.: 180s")
	return c
}

func relinkCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "relink <slug>",
		Short: "Recria as junctions de mods a partir do banco (instancia parada)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.Relink(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				if len(res.Changes) == 0 && len(res.Pending) == 0 {
					fmt.Fprintln(w, "nenhum mod habilitado")
					return
				}
				if len(res.Changes) > 0 {
					tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
					fmt.Fprintln(tw, "ACAO\tLINK\tALVO")
					for _, c := range res.Changes {
						fmt.Fprintf(tw, "%s\t%s\t%s\n", c.Action, c.Link, c.Target)
					}
					_ = tw.Flush()
				}
				for _, p := range res.Pending {
					fmt.Fprintf(w, "pendente\t@%s\t%s\n", p.WorkshopID, p.Reason)
				}
			})
		},
	}
}
