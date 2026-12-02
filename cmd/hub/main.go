// Command hub runs the dolphin context hub.
//
//	hub serve       run the HTTP server
//	hub migrate     apply pending schema migrations and exit
//	hub bootstrap   create the first org, its admin and the admin's token
//	hub memory      manage the copy of notes in Mem0
//
// Configuration comes from DOLPHIN_* environment variables; see .env.example.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/bootstrap"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := newRootCmd().ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "hub:", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "hub",
		Short: "The dolphin context hub",
		Long: `hub serves the team's shared, governed engineering context to people and
AI agents.

Configuration comes from DOLPHIN_* environment variables; see .env.example.`,
		Version:       bootstrap.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(serveCmd(), migrateCmd(), bootstrapCmd(), memoryCmd())
	return root
}

// withApp loads the configuration, starts the application and runs fn.
func withApp(cmd *cobra.Command, fn func(ctx context.Context, app *bootstrap.App) error) error {
	cfg, err := bootstrap.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	log := bootstrap.NewLogger(cfg, cmd.ErrOrStderr())
	app, err := bootstrap.New(cmd.Context(), cfg, log)
	if err != nil {
		return err
	}
	defer app.Close()
	return fn(cmd.Context(), app)
}

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP server (REST API and MCP)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withApp(cmd, func(ctx context.Context, app *bootstrap.App) error { return app.Serve(ctx) })
		},
	}
}

func migrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "Apply pending schema migrations and exit",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withApp(cmd, func(ctx context.Context, app *bootstrap.App) error { return app.Migrate(ctx) })
		},
	}
}

func bootstrapCmd() *cobra.Command {
	var in access.BootstrapInput
	cmd := &cobra.Command{
		Use:     "bootstrap",
		Short:   "Create the first org, its admin and the admin's token",
		Example: `  hub bootstrap --org-slug acme --org-name "Acme" --email lead@acme.com --name "Lead"`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withApp(cmd, func(ctx context.Context, app *bootstrap.App) error {
				// Bootstrap usually runs before the first serve, so make sure
				// the schema exists.
				if err := app.Migrate(ctx); err != nil {
					return err
				}
				res, err := app.Access.Bootstrap(ctx, in)
				if err != nil {
					return err
				}
				// The secret cannot be shown again, so a failed write is an error.
				_, err = fmt.Fprintf(cmd.OutOrStdout(), `Created org %q with admin %s.

Admin token (shown once, store it now):

  %s

Use it as:  Authorization: Bearer <token>
`, res.Org.Slug, res.User.Email, res.Secret)
				return err
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&in.OrgSlug, "org-slug", "", "short identifier for the org, for example acme")
	f.StringVar(&in.OrgName, "org-name", "", "display name of the org")
	f.StringVar(&in.Email, "email", "", "email address of the first admin")
	f.StringVar(&in.Name, "name", "", "name of the first admin")
	for _, name := range []string{"org-slug", "org-name", "email", "name"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
