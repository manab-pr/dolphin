// Command dolphin is the command-line client for the context hub. It talks
// to the hub's REST API with a token, so it works from any machine that can
// reach the hub.
//
// Configuration, each overridable by a flag:
//
//	DOLPHIN_URL      the hub's address (--url; default http://localhost:8080)
//	DOLPHIN_TOKEN    your token (--token)
//	DOLPHIN_PROJECT  the project to use (--project)
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := newRootCmd(os.Getenv).ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dolphin:", err)
		os.Exit(1)
	}
}
