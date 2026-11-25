// Comando ord: a CLI administrativa do ToxicLoopZ. Fala com o ordd pelo Named Pipe \\.\pipe\ordd;
// os subcomandos (spec §6.3) entram junto com a API do daemon.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

var (
	version = "dev"
	commit  = "none"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	root := &cobra.Command{
		Use:           "ord",
		Short:         "CLI administrativa do ToxicLoopZ",
		Version:       fmt.Sprintf("%s (%s)", version, commit),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	err := root.ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ord:", err)
	}
	os.Exit(cli.Code(err))
}
