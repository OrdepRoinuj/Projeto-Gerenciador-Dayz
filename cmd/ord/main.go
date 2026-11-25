// Comando ord: a CLI administrativa do ToxicLoopZ. Fala com o ordd pelo Named Pipe \\.\pipe\ordd.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli/ordcmd"
)

var (
	version = "dev"
	commit  = "none"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := ordcmd.New(fmt.Sprintf("%s (%s)", version, commit), ordcmd.StdIO()).ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ord:", err)
	}
	os.Exit(cli.Code(err))
}
