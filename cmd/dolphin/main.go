// Command dolphin is the command-line client for the context hub. It talks
// to the hub's REST API with a token, so it works from any machine that can
// reach the hub.
//
// Configuration, each overridable by a flag:
//
//	DOLPHIN_URL      the team hub's address (--url); without it, local mode
//	DOLPHIN_TOKEN    your token for the hub (--token)
//	DOLPHIN_PROJECT  the project to use (--project)
//	DOLPHIN_HOME     local mode's directory (--home; default ~/.dolphin)
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/manab-pr/dolphin/internal/domain"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	root, a := newRoot(os.Getenv, osSystem(os.Getenv))
	err := root.ExecuteContext(ctx)
	a.close()
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dolphin:", domain.SafeText(err.Error()))
		os.Exit(1)
	}
}
