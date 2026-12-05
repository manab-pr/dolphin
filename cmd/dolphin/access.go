package main

import (
	"fmt"
	"net/url"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

func (a *app) whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "whoami",
		Short:   "Show who the token belongs to",
		GroupID: groupAccess,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var me dto.Me
			if err := a.client.do(cmd.Context(), "GET", "/v1/me", nil, nil, &me); err != nil {
				return err
			}
			hub := "this machine (local mode)"
			if a.local == nil {
				hub = a.client.base
			}
			return a.printf("%s <%s> (user %s)\norg admin: %t\ntoken: %s %q\nhub: %s\n",
				me.User.Name, me.User.Email, me.User.ID, me.User.OrgAdmin, me.Token.Kind, me.Token.Label, hub)
		},
	}
}

func (a *app) projectsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "projects",
		Short:   "List your projects",
		GroupID: groupAccess,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var res dto.List[dto.Project]
			if err := a.client.do(cmd.Context(), "GET", "/v1/projects", nil, nil, &res); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Items))
			for _, p := range res.Items {
				rows = append(rows, []string{p.Slug, p.Name})
			}
			return a.table([]string{"PROJECT", "NAME"}, rows)
		},
	}
}

func (a *app) tokenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "token",
		Short:   "Issue, list and revoke tokens",
		GroupID: groupAccess,
	}
	cmd.AddCommand(a.tokenIssueCmd(), a.tokenListCmd(), a.tokenRevokeCmd())
	return cmd
}

// maxTokenDays matches the hub's limit.
const maxTokenDays = 3650

func (a *app) tokenIssueCmd() *cobra.Command {
	var req dto.IssueTokenRequest
	cmd := &cobra.Command{
		Use:   "issue",
		Short: "Issue a token; its secret is shown once",
		Example: `  dolphin token issue --kind agent --label "alice laptop codex" --project core --days 90
  dolphin token issue --kind human --label "bob laptop" --user <user-id> --days 90`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := oneOf("kind", req.Kind, "agent", "human"); err != nil {
				return err
			}
			if req.ExpiresInDays < 0 || req.ExpiresInDays > maxTokenDays {
				return fmt.Errorf(errmsg.DaysRange, maxTokenDays)
			}
			var res dto.Token
			if err := a.client.do(cmd.Context(), "POST", "/v1/tokens", nil, req, &res); err != nil {
				return err
			}
			return a.printf("Token %s created. Its secret is shown once; store it now:\n\n  %s\n", res.ID, res.Secret)
		},
	}
	f := cmd.Flags()
	f.StringVar(&req.Kind, "kind", "", "agent (for an AI agent) or human (for you)")
	f.StringVar(&req.Label, "label", "", `where the token will be used, for example "alice laptop codex"`)
	f.StringVar(&req.Project, "project", "", "limit the token to one project")
	f.IntVar(&req.ExpiresInDays, "days", 0, "lifetime in days; 0 means no expiry")
	f.StringVar(&req.UserID, "user", "", "issue for another user (org admins only)")
	_ = cmd.MarkFlagRequired("kind")
	_ = cmd.MarkFlagRequired("label")
	return cmd
}

func (a *app) tokenListCmd() *cobra.Command {
	var user string
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List your tokens, or someone else's (org admins)",
		Example: "  dolphin token list\n  dolphin token list --user alice@acme.com",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q := url.Values{}
			if user != "" {
				u, err := a.findUser(cmd.Context(), user)
				if err != nil {
					return err
				}
				q.Set("user", u.ID)
			}
			var res dto.List[dto.Token]
			if err := a.client.do(cmd.Context(), "GET", "/v1/tokens", q, nil, &res); err != nil {
				return err
			}
			when := func(t *time.Time) string {
				if t == nil {
					return "-"
				}
				return t.Local().Format(time.DateTime)
			}
			rows := make([][]string, 0, len(res.Items))
			for _, t := range res.Items {
				state := "active"
				if t.RevokedAt != nil {
					state = "revoked"
				} else if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
					state = "expired"
				}
				rows = append(rows, []string{t.ID, t.Kind, t.Label, state, when(t.ExpiresAt), when(t.LastUsedAt)})
			}
			return a.table([]string{"ID", "KIND", "LABEL", "STATE", "EXPIRES", "LAST USED"}, rows)
		},
	}
	cmd.Flags().StringVar(&user, "user", "", "list this user's tokens, by ID or email (org admins only)")
	return cmd
}

func (a *app) tokenRevokeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <token-id>",
		Short: "Revoke a token",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.client.do(cmd.Context(), "DELETE", "/v1/tokens/"+url.PathEscape(args[0]), nil, nil, nil); err != nil {
				return err
			}
			return a.printf("Revoked token %s.\n", args[0])
		},
	}
}
