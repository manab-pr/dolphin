// Command hub runs the dolphin context hub.
//
//	hub serve       run the HTTP server
//	hub migrate     apply pending schema migrations and exit
//	hub bootstrap   create the first org, its admin and the admin's token
//	hub embeddings  embed new knowledge and notes now
//	hub healthcheck check that the hub in this container answers
//
// Configuration comes from DOLPHIN_* environment variables; see .env.example.
package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	root.AddCommand(serveCmd(), migrateCmd(), bootstrapCmd(), inviteCmd(), embeddingsCmd(), healthcheckCmd())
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

// inviteCmd lets an org admin back in who can no longer log in. Like
// bootstrap, it runs only where the hub runs, never over the network.
func inviteCmd() *cobra.Command {
	var orgSlug, email string
	cmd := &cobra.Command{
		Use:   "invite",
		Short: "Give an org admin who cannot log in a new one-time invite code",
		Long: `invite prints a new one-time invite code for an org admin, for example
when every token of theirs has expired. They run dolphin login with it,
within 7 days. It runs where the hub runs: with Kubernetes,
kubectl exec dolphin-0 -- hub invite ...`,
		Example: `  hub invite --org-slug acme --email lead@acme.com`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withApp(cmd, func(ctx context.Context, app *bootstrap.App) error {
				code, err := app.Access.OperatorInvite(ctx, orgSlug, email)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), `Invite code for %s (works once, within 7 days):

  %s

They run: dolphin login <hub-url>   and enter the code.
`, email, code)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&orgSlug, "org-slug", "", "the org")
	cmd.Flags().StringVar(&email, "email", "", "the org admin's email address")
	_ = cmd.MarkFlagRequired("org-slug")
	_ = cmd.MarkFlagRequired("email")
	return cmd
}

// healthcheckCmd asks the hub on this machine whether it is up. Container
// health checks use it, since the image has no shell or curl.
func healthcheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "healthcheck",
		Short: "Exit 0 if the hub on this machine answers its health check",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			addr := bootstrap.HTTPAddr(os.Getenv)
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return fmt.Errorf("listen address %q: %w", addr, err)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", port)+"/healthz", nil)
			if err != nil {
				return err
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return err
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("health check answered %s", resp.Status)
			}
			return nil
		},
	}
}
