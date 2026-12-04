package main

import (
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// defaultInviteDays and maxInviteDays match the hub's.
const (
	defaultInviteDays = 7
	maxInviteDays     = 30
)

func (a *app) invitesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "invites",
		Short:   "List invites, or invite someone (org admins)",
		GroupID: groupAdmin,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.requireHub(); err != nil {
				return err
			}
			var res dto.List[dto.Invite]
			if err := a.client.do(cmd.Context(), "GET", "/v1/invites", nil, nil, &res); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Items))
			for _, i := range res.Items {
				rows = append(rows, []string{i.ID, i.Email, inviteGrant(i), i.State, i.ExpiresAt.Local().Format(time.DateTime)})
			}
			return a.table([]string{"ID", "EMAIL", "GIVES", "STATE", "EXPIRES"}, rows)
		},
	}
	cmd.AddCommand(a.invitesAddCmd(), a.invitesRevokeCmd())
	return cmd
}

func (a *app) invitesAddCmd() *cobra.Command {
	var req dto.CreateInviteRequest
	cmd := &cobra.Command{
		Use:   "add <email>",
		Short: "Invite someone; the code is shown once",
		Long: `add creates an invite code for one person. They run ` + "`dolphin login`" + ` with
it to get a token of their own; it works once, within --days.

Invite someone who is already a user to let them sign in on another
machine, or again after their token expired; --name is then not needed.
A role in the invite never lowers the role they already have.`,
		Example: `  dolphin invites add alice@acme.com --name "Alice" -p core --role contributor
  dolphin invites add bob@acme.com      # bob is a user already, and signs in again`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.requireHub(); err != nil {
				return err
			}
			if req.ExpiresInDays < 1 || req.ExpiresInDays > maxInviteDays {
				return fmt.Errorf(errmsg.InviteLifetime, maxInviteDays)
			}
			req.Email = args[0]
			// Only an explicit -p gives a membership; DOLPHIN_PROJECT is a
			// default for other commands.
			if cmd.Flags().Changed("project") {
				req.Project = a.project
				if req.Role == "" {
					req.Role = "contributor"
				}
			}
			if req.Role != "" {
				if err := oneOf("role", req.Role, "reader", "contributor", "approver", "admin"); err != nil {
					return err
				}
			}
			var inv dto.Invite
			if err := a.client.do(cmd.Context(), "POST", "/v1/invites", nil, req, &inv); err != nil {
				return err
			}
			gives := ""
			if g := inviteGrant(inv); g != "" {
				gives = " (" + g + ")"
			}
			return a.printf(`Invited %s <%s>%s. The code works once, until %s,
and is shown only now. Send them:

  dolphin login %s
  invite code: %s
`, inv.Name, inv.Email, gives, inv.ExpiresAt.Local().Format("2006-01-02 15:04"), a.client.base, inv.Code)
		},
	}
	f := cmd.Flags()
	f.StringVar(&req.Name, "name", "", "their name; needed if they are not a user yet")
	f.StringVar(&req.Role, "role", "", "their role in the project given with -p: reader, contributor (default), approver or admin")
	f.BoolVar(&req.OrgAdmin, "org-admin", false, "make them an org admin")
	f.IntVar(&req.ExpiresInDays, "days", defaultInviteDays, "how many days the code works")
	return cmd
}

func (a *app) invitesRevokeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <invite-id>",
		Short: "Stop an unused invite from working",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.requireHub(); err != nil {
				return err
			}
			if err := a.client.do(cmd.Context(), "DELETE", "/v1/invites/"+url.PathEscape(args[0]), nil, nil, nil); err != nil {
				return err
			}
			return a.printf("Revoked invite %s.\n", args[0])
		},
	}
}

// requireHub refuses commands that only make sense with a team hub.
func (a *app) requireHub() error {
	if a.local != nil {
		return errors.New(errmsg.InvitesNeedHub)
	}
	return nil
}

// inviteGrant describes what an invite gives besides a login.
func inviteGrant(i dto.Invite) string {
	switch {
	case i.OrgAdmin && i.Project != "":
		return fmt.Sprintf("org admin, %s in %s", i.Role, i.Project)
	case i.OrgAdmin:
		return "org admin"
	case i.Project != "":
		return fmt.Sprintf("%s in %s", i.Role, i.Project)
	}
	return ""
}
