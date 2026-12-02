package main

import (
	"net/url"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

func (a *app) usersCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "users",
		Short:   "List the org's users, or add one (org admins)",
		GroupID: groupAdmin,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var res dto.List[dto.User]
			if err := a.client.do(cmd.Context(), "GET", "/v1/users", nil, nil, &res); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Items))
			for _, u := range res.Items {
				admin := ""
				if u.OrgAdmin {
					admin = "org admin"
				}
				rows = append(rows, []string{u.ID, u.Email, u.Name, admin})
			}
			return a.table([]string{"ID", "EMAIL", "NAME", ""}, rows)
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
	cmd.AddCommand(add)
	return cmd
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
