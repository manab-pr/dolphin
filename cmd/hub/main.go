// Command hub runs the dolphin context hub.
//
//	hub serve       run the HTTP server
//	hub migrate     apply pending schema migrations and exit
//	hub bootstrap   create the first org, its admin and the admin's token
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/bootstrap"
)

const usage = `usage: hub <command>

commands:
  serve       run the HTTP server
  migrate     apply pending schema migrations and exit
  bootstrap   create the first org, its admin and the admin's token

Configuration comes from DOLPHIN_* environment variables; see .env.example.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "hub:", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return flag.ErrHelp
	}
	command, args := args[0], args[1:]
	switch command {
	case "serve", "migrate", "bootstrap":
	case "help", "-h", "--help":
		_, err := fmt.Fprint(stdout, usage)
		return err
	default:
		_, _ = fmt.Fprint(stderr, usage)
		return fmt.Errorf("unknown command %q", command)
	}

	// Parse flags before touching the database so that -h works anywhere.
	var in access.BootstrapInput
	if command == "bootstrap" {
		flags := flag.NewFlagSet("hub bootstrap", flag.ContinueOnError)
		flags.SetOutput(stderr)
		flags.StringVar(&in.OrgSlug, "org-slug", "", "short identifier for the org, for example acme (required)")
		flags.StringVar(&in.OrgName, "org-name", "", "display name of the org (required)")
		flags.StringVar(&in.Email, "email", "", "email address of the first admin (required)")
		flags.StringVar(&in.Name, "name", "", "name of the first admin (required)")
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() > 0 {
			return fmt.Errorf("unexpected argument %q", flags.Arg(0))
		}
	} else if len(args) > 0 {
		return fmt.Errorf("%s takes no arguments, got %q", command, args[0])
	}

	cfg, err := bootstrap.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	log := bootstrap.NewLogger(cfg, stderr)
	app, err := bootstrap.New(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer app.Close()

	switch command {
	case "serve":
		return app.Serve(ctx)
	case "migrate":
		return app.Migrate(ctx)
	default:
		return runBootstrap(ctx, app, in, stdout)
	}
}

func runBootstrap(ctx context.Context, app *bootstrap.App, in access.BootstrapInput, stdout io.Writer) error {
	// Bootstrap usually runs before the first serve, so make sure the
	// schema exists.
	if err := app.Migrate(ctx); err != nil {
		return err
	}
	res, err := app.Access.Bootstrap(ctx, in)
	if err != nil {
		return err
	}
	// The secret cannot be shown again, so a failed write is an error.
	_, err = fmt.Fprintf(stdout, `Created org %q with admin %s.

Admin token (shown once, store it now):

  %s

Use it as:  Authorization: Bearer <token>
`, res.Org.Slug, res.User.Email, res.Secret)
	return err
}
