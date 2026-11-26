package ordcmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
)

func modCmd(g *globals) *cobra.Command {
	m := &cobra.Command{Use: "mod", Short: "Mods das instancias e deposito versionado"}
	m.AddCommand(modListCmd(g), modAddCmd(g), modRemoveCmd(g), modReorderCmd(g), modPinCmd(g), modUnpinCmd(g),
		modVersionsCmd(g), modImportLocalCmd(g), modAttachLocalCmd(g), modCheckCmd(g), modSyncCmd(g))
	return m
}

func modListCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "list <slug>",
		Short: "Lista os mods da instancia",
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
			return g.emit(i.Mods, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "TIPO\tORDEM\tID\tNOME\tATIVA\tMAIS RECENTE\tESTADO\tCHAVES")
				for _, m := range i.Mods {
					fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\t%s\t%v\n", m.Type, m.LoadOrder, m.WorkshopID, m.Name,
						deref(m.ActiveVersion, "-"), deref(m.LatestVersion, "-"), m.SyncStatus, m.CopyKeys)
				}
				_ = tw.Flush()
			})
		},
	}
}

func modAddCmd(g *globals) *cobra.Command {
	var req api.AddMod
	var keys, noKeys, yes bool
	c := &cobra.Command{
		Use:   "add <slug> <workshop_id|url|local_<slug>>",
		Short: "Adiciona um mod (baixa pelo SteamCMD se ainda nao houver versao)",
		Args:  exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if keys && noKeys {
				return cli.Codef(cli.ExitUsage, "use --keys ou --no-keys, nao os dois")
			}
			if keys || noKeys {
				v := keys
				req.Keys = &v
			}
			req.Ref = args[1]
			cl, err := g.client()
			if err != nil {
				return err
			}
			if !strings.HasPrefix(req.Ref, "local_") {
				col, err := cl.Collection(cmd.Context(), req.Ref)
				if err != nil {
					return err
				}
				if col.IsCollection {
					return addCollection(cmd, g, cl, args[0], req, col.Items, yes)
				}
			}
			res, err := cl.AddMod(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			if res.JobID != "" {
				g.info("%s (%s) adicionado; download na fila (job %s). A versao entra no proximo start.", res.WorkshopID, res.Name, res.JobID)
			} else {
				g.info("%s (%s) adicionado com a versao %s; entra no proximo start.", res.WorkshopID, res.Name, deref(res.ActiveVersion, "-"))
			}
			return g.emit(res, func(w io.Writer) {})
		},
	}
	c.Flags().StringVar(&req.Type, "type", "", "mod (cliente, -mod=) ou servermod (-serverMod=)")
	c.Flags().IntVar(&req.Order, "order", 0, "posicao na ordem de carga (padrao: no fim)")
	c.Flags().BoolVar(&keys, "keys", false, "copia as .bikey do mod para server/keys")
	c.Flags().BoolVar(&noKeys, "no-keys", false, "nao copia as .bikey")
	c.Flags().BoolVar(&yes, "yes", false, "confirma a adicao de todos os itens de uma colecao")
	return c
}

func modRemoveCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <slug> <workshop_id>",
		Short: "Remove o mod da instancia (a versao fica no deposito ate o GC)",
		Args:  exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			if err := cl.RemoveMod(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			g.info("%s removido de %s; vale no proximo start", args[1], args[0])
			return nil
		},
	}
}

func modReorderCmd(g *globals) *cobra.Command {
	var req api.ReorderRequest
	var ids string
	c := &cobra.Command{
		Use:   "reorder <slug>",
		Short: "Define a ordem de carga completa de um tipo",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, id := range strings.Split(ids, ",") {
				if id = strings.TrimSpace(id); id != "" {
					req.IDs = append(req.IDs, id)
				}
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			i, err := cl.ReorderMods(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return g.emit(i.Mods, func(w io.Writer) { fmt.Fprintln(w, "ordem atualizada; vale no proximo start") })
		},
	}
	c.Flags().StringVar(&req.Type, "type", "", "mod ou servermod")
	c.Flags().StringVar(&ids, "ids", "", "IDs na nova ordem, separados por virgula")
	return c
}

func modPinCmd(g *globals) *cobra.Command {
	var version string
	c := &cobra.Command{
		Use:   "pin <slug> <workshop_id>",
		Short: "Fixa uma versao (sem --version: a ativa) e desliga a atualizacao automatica do mod",
		Args:  exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			v, err := cl.PinMod(cmd.Context(), args[0], args[1], version)
			if err != nil {
				return err
			}
			return g.emit(map[string]string{"workshop_id": args[1], "pinned_version": v}, func(w io.Writer) {
				fmt.Fprintf(w, "%s fixado em %s\n", args[1], v)
			})
		},
	}
	c.Flags().StringVar(&version, "version", "", "versao a fixar")
	return c
}

func modUnpinCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "unpin <slug> <workshop_id>",
		Short: "Libera o mod para a atualizacao automatica",
		Args:  exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			return cl.UnpinMod(cmd.Context(), args[0], args[1])
		},
	}
}

func modVersionsCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "versions <workshop_id>",
		Short: "Lista as versoes publicadas no deposito",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, err := g.client()
			if err != nil {
				return err
			}
			vs, err := cl.ModVersions(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.emit(vs, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "VERSAO\tTAMANHO\tCHAVES\tSTATUS\tINSTALADA")
				for _, v := range vs {
					fmt.Fprintf(tw, "%s\t%.1f MB\t%d\t%s\t%s\n", v.Version, float64(v.SizeBytes)/(1<<20), len(v.BiKeys), v.Status,
						time.UnixMilli(v.InstalledAt).Format("02/01/2006 15:04"))
				}
				_ = tw.Flush()
			})
		},
	}
}

func modImportLocalCmd(g *globals) *cobra.Command {
	var req api.LocalImport
	c := &cobra.Command{
		Use:   "import-local <local_slug>",
		Short: "Copia uma pasta para o deposito como local_<slug> (nova versao se o conteudo mudou)",
		Args:  exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req.Slug = args[0]
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.ImportLocal(cmd.Context(), req)
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) { fmt.Fprintf(w, "%s versao %s publicada\n", res.WorkshopID, res.Version) })
		},
	}
	c.Flags().StringVar(&req.Path, "path", "", "pasta do mod (absoluta)")
	c.Flags().StringVar(&req.Name, "name", "", "nome exibido")
	return c
}

func modAttachLocalCmd(g *globals) *cobra.Command {
	var req api.AddMod
	c := &cobra.Command{
		Use:   "attach-local <slug> <local_slug>",
		Short: "Vincula um mod local ja importado a instancia",
		Args:  exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req.Ref = args[1]
			if !strings.HasPrefix(req.Ref, "local_") {
				req.Ref = "local_" + req.Ref
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			res, err := cl.AddMod(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return g.emit(res, func(w io.Writer) {
				fmt.Fprintf(w, "%s vinculado (versao %s)\n", res.WorkshopID, deref(res.ActiveVersion, "-"))
			})
		},
	}
	c.Flags().StringVar(&req.Type, "type", "", "mod ou servermod")
	c.Flags().IntVar(&req.Order, "order", 0, "posicao na ordem de carga")
	return c
}

func steamAuthCmd(g *globals) *cobra.Command {
	var user string
	var pwStdin bool
	c := &cobra.Command{
		Use:   "auth",
		Short: "Login no SteamCMD com Steam Guard; grava a sessao em cache (a senha nunca e guardada)",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			reader := bufio.NewReader(g.io.In)
			readLine := func(prompt string, secret bool) (string, error) {
				if g.io.Interactive {
					fmt.Fprint(g.io.Err, prompt)
					if f, ok := g.io.In.(*os.File); ok && secret {
						s, err := cli.ReadSecret(f)
						fmt.Fprintln(g.io.Err)
						return s, err
					}
				}
				line, err := reader.ReadString('\n')
				if err != nil && line == "" {
					return "", err
				}
				return cli.TrimLine(line), nil
			}
			if !g.io.Interactive && !pwStdin {
				return cli.Codef(cli.ExitUsage, "sem terminal: use --password-stdin")
			}
			label := user
			if label == "" {
				label = "da conta de ORD_STEAM_USER"
			}
			pw, err := readLine("Senha Steam de "+label+": ", true)
			if err != nil || pw == "" {
				return cli.Codef(cli.ExitUsage, "senha nao informada")
			}
			cl, err := g.client()
			if err != nil {
				return err
			}
			req := api.SteamAuth{User: user, Password: pw}
			res, err := cl.SteamAuth(cmd.Context(), req)
			if err != nil {
				return err
			}
			if res.NeedGuard {
				code, err := readLine("Codigo do Steam Guard: ", false)
				if err != nil || code == "" {
					return cli.Codef(cli.ExitAuth, "codigo do Steam Guard nao informado")
				}
				req.GuardCode = code
				if res, err = cl.SteamAuth(cmd.Context(), req); err != nil {
					return err
				}
				if !res.OK {
					return cli.Codef(cli.ExitAuth, "o Steam recusou o codigo")
				}
			}
			g.info("sessao Steam de %s gravada no cache do SteamCMD", res.User)
			return g.emit(res, func(io.Writer) {})
		},
	}
	c.Flags().StringVar(&user, "user", "", "conta Steam (opcional: padrao ORD_STEAM_USER; outra conta e recusada sem tentar na Steam)")
	c.Flags().BoolVar(&pwStdin, "password-stdin", false, "le a senha (e, se pedido, o codigo) da entrada padrao")
	return c
}

// addCollection mostra os itens da colecao, pede confirmacao e adiciona na ordem da colecao.
func addCollection(cmd *cobra.Command, g *globals, cl *api.Client, inst string, req api.AddMod, items []mods.CollectionItem, yes bool) error {
	fmt.Fprintf(g.io.Err, "%s e uma colecao com %d itens:\n", req.Ref, len(items))
	for i, it := range items {
		fmt.Fprintf(g.io.Err, "  %2d. %s  %s  (%s)\n", i+1, it.WorkshopID, it.Name, it.Status)
	}
	if !yes {
		if !g.io.Interactive {
			return cli.Codef(cli.ExitUsage, "colecao: confirme com --yes em modo nao interativo")
		}
		fmt.Fprint(g.io.Err, "Adicionar todos como "+req.Type+"? [s/N] ")
		line, _ := bufio.NewReader(g.io.In).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(cli.TrimLine(line))); a != "s" && a != "sim" && a != "y" {
			return cli.Codef(cli.ExitUsage, "nada foi adicionado")
		}
	}
	var added []api.AddedMod
	for _, it := range items {
		if it.Status != "ok" {
			g.info("pulando %s (%s)", it.WorkshopID, it.Status)
			continue
		}
		r := req
		r.Ref, r.Order = it.WorkshopID, 0
		res, err := cl.AddMod(cmd.Context(), inst, r)
		if err != nil {
			if cli.Code(err) == cli.ExitConflict {
				g.info("%s ja esta na instancia; mantido", it.WorkshopID)
				continue
			}
			return err
		}
		added = append(added, res)
	}
	g.info("%d mod(s) da colecao adicionados; as versoes entram no proximo start", len(added))
	return g.emit(added, func(io.Writer) {})
}
