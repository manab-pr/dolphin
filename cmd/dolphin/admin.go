package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

func (a *app) usersCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "users",
		Short:   "List the org's users; add, disable or enable one (org admins)",
		GroupID: groupAdmin,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var res dto.List[dto.User]
			if err := a.client.do(cmd.Context(), "GET", "/v1/users", nil, nil, &res); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Items))
			for _, u := range res.Items {
				admin, status := "", "active"
				if u.OrgAdmin {
					admin = "org admin"
				}
				if u.DisabledAt != nil {
					status = "disabled"
				}
				rows = append(rows, []string{u.ID, u.Email, u.Name, status, admin})
			}
			return a.table([]string{"ID", "EMAIL", "NAME", "STATUS", ""}, rows)
		},
	}
	var req dto.CreateUserRequest
	add := &cobra.Command{
		Use:     "add",
		Short:   "Add a user to the org",
		Example: `  dolphin users add --email alice@acme.com --name "Alice"`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var u dto.User
			if err := a.client.do(cmd.Context(), "POST", "/v1/users", nil, req, &u); err != nil {
				return err
			}
			return a.printf("Added %s <%s> as user %s.\n", u.Name, u.Email, u.ID)
		},
	}
	add.Flags().StringVar(&req.Email, "email", "", "the user's email address")
	add.Flags().StringVar(&req.Name, "name", "", "the user's name")
	add.Flags().BoolVar(&req.OrgAdmin, "org-admin", false, "make the user an org admin")
	_ = add.MarkFlagRequired("email")
	_ = add.MarkFlagRequired("name")
	disable := &cobra.Command{
		Use:   "disable <user-id|email>",
		Short: "Cut someone off: their tokens stop working and they cannot log in",
		Long: `disable cuts someone off at once, for when they leave or a machine is
lost. Every token of theirs, their agents' included, is revoked, and they
cannot log in again with an invite, a sign-in link or single sign-on.
What they wrote stays. ` + "`dolphin users enable`" + ` lets them log in again,
with new tokens. You cannot disable yourself.`,
		Example: `  dolphin users disable alice@acme.com`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := a.findUser(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			var res dto.DisabledUser
			if err := a.client.do(cmd.Context(), "POST", "/v1/users/"+url.PathEscape(u.ID)+"/disable", nil, nil, &res); err != nil {
				return err
			}
			return a.printf("Disabled %s <%s> and revoked %d of their tokens.\n", res.User.Name, res.User.Email, res.TokensRevoked)
		},
	}
	enable := &cobra.Command{
		Use:   "enable <user-id|email>",
		Short: "Let a disabled user log in again",
		Long: `enable lets a disabled user log in again. Their old tokens stay revoked:
they log in afresh with an invite or single sign-on, and run
` + "`dolphin connect`" + ` again for their agents.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := a.findUser(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			var res dto.User
			if err := a.client.do(cmd.Context(), "POST", "/v1/users/"+url.PathEscape(u.ID)+"/enable", nil, nil, &res); err != nil {
				return err
			}
			return a.printf("Enabled %s <%s>. They can log in again, with an invite or single sign-on.\n", res.Name, res.Email)
		},
	}
	cmd.AddCommand(add, disable, enable)
	return cmd
}

// findUser finds a user of the org by ID or email address.
func (a *app) findUser(ctx context.Context, ref string) (dto.User, error) {
	var res dto.List[dto.User]
	if err := a.client.do(ctx, "GET", "/v1/users", nil, nil, &res); err != nil {
		return dto.User{}, err
	}
	for _, u := range res.Items {
		if u.ID == ref || strings.EqualFold(u.Email, strings.TrimSpace(ref)) {
			return u, nil
		}
	}
	return dto.User{}, fmt.Errorf(errmsg.UserRefNotFound, ref)
}

func (a *app) projectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "project",
		Short:   "Create projects and manage their members",
		GroupID: groupAdmin,
	}
	var create dto.CreateProjectRequest
	createCmd := &cobra.Command{
		Use:     "create <slug>",
		Short:   "Create a project (org admins)",
		Example: `  dolphin project create core --name "Core platform"`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			create.Slug = args[0]
			var p dto.Project
			if err := a.client.do(cmd.Context(), "POST", "/v1/projects", nil, create, &p); err != nil {
				return err
			}
			return a.printf("Created project %s (%s).\n", p.Slug, p.Name)
		},
	}
	createCmd.Flags().StringVar(&create.Name, "name", "", "display name")
	createCmd.Flags().BoolVar(&create.AllowSelfApproval, "allow-self-approval", false, "let an approver approve their own proposals (for a single maintainer)")
	_ = createCmd.MarkFlagRequired("name")

	members := &cobra.Command{
		Use:   "members",
		Short: "List a project's members",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			var res dto.List[dto.Member]
			if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/members"), nil, nil, &res); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Items))
			for _, m := range res.Items {
				rows = append(rows, []string{m.UserID, m.Role, m.CreatedAt.Local().Format(time.DateOnly)})
			}
			return a.table([]string{"USER", "ROLE", "SINCE"}, rows)
		},
	}

	var role dto.SetMemberRequest
	setMember := &cobra.Command{
		Use:     "add-member <user-id>",
		Short:   "Give a user a role in the project, or change it",
		Example: `  dolphin project add-member <user-id> --role contributor -p core`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := oneOf("role", role.Role, "reader", "contributor", "approver", "admin"); err != nil {
				return err
			}
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			var m dto.Member
			if err := a.client.do(cmd.Context(), "PUT", projectPath(project, "/members/"+url.PathEscape(args[0])), nil, role, &m); err != nil {
				return err
			}
			return a.printf("User %s is now %s in %s.\n", m.UserID, m.Role, project)
		},
	}
	setMember.Flags().StringVar(&role.Role, "role", "", "reader, contributor, approver or admin")
	_ = setMember.MarkFlagRequired("role")

	removeMember := &cobra.Command{
		Use:   "remove-member <user-id>",
		Short: "Remove a user from the project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			if err := a.client.do(cmd.Context(), "DELETE", projectPath(project, "/members/"+url.PathEscape(args[0])), nil, nil, nil); err != nil {
				return err
			}
			return a.printf("Removed user %s from %s.\n", args[0], project)
		},
	}
	cmd.AddCommand(createCmd, members, setMember, removeMember)
	return cmd
}
