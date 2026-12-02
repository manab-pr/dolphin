package main

import (
	"net/url"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

func person(p dto.Person) string {
	if p.Email == "" {
		return "unknown"
	}
	return p.Name + " <" + p.Email + ">"
}

func proposalPath(id, action string) string {
	return "/v1/proposals/" + url.PathEscape(id) + action
}

func (a *app) proposalsCmd() *cobra.Command {
	var status string
	cmd := &cobra.Command{
		Use:     "proposals",
		Short:   "List proposals",
		GroupID: groupReview,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := oneOf("status", status, "pending", "approved", "rejected", "withdrawn", "all"); err != nil {
				return err
			}
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			q := url.Values{}
			if status != "all" {
				q.Set("status", status)
			}
			var res dto.List[dto.Proposal]
			if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/proposals"), q, nil, &res); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Items))
			for _, pr := range res.Items {
				rows = append(rows, []string{pr.ID, pr.Status, pr.Action, pr.Document.Path, pr.ProposedVia, pr.CreatedAt.Local().Format(time.DateTime)})
			}
			return a.table([]string{"ID", "STATUS", "ACTION", "PATH", "VIA", "CREATED"}, rows)
		},
	}
	cmd.Flags().StringVar(&status, "status", "pending", "pending, approved, rejected, withdrawn or all")
	return cmd
}

func (a *app) reviewCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "review <proposal-id>",
		Short:   "Show a proposal and its diff",
		GroupID: groupReview,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var pr dto.ProposalView
			if err := a.client.do(cmd.Context(), "GET", proposalPath(args[0], ""), nil, nil, &pr); err != nil {
				return err
			}
			_ = a.printf("Proposal %s: %s %s in %s\nstatus: %s\nproposed by: %s via %s token, %s\n",
				pr.ID, pr.Action, pr.Document.Path, pr.Project, pr.Status, person(pr.Proposer), pr.ProposedVia,
				pr.CreatedAt.Local().Format(time.DateTime))
			if pr.Reviewer != nil && pr.DecidedAt != nil {
				_ = a.printf("%s by: %s, %s\n", pr.Status, person(*pr.Reviewer), pr.DecidedAt.Local().Format(time.DateTime))
			}
			if pr.Rationale != "" {
				_ = a.printf("rationale: %s\n", pr.Rationale)
			}
			if pr.ReviewNote != "" {
				_ = a.printf("review note: %s\n", pr.ReviewNote)
			}
			if pr.Commit != "" {
				_ = a.printf("commit: %s\n", pr.Commit)
			}
			return a.printf("\n%s", pr.Diff)
		},
	}
}

func (a *app) approveCmd() *cobra.Command {
	var req dto.ApproveRequest
	cmd := &cobra.Command{
		Use:     "approve <proposal-id>",
		Short:   "Approve a proposal; it becomes canonical",
		GroupID: groupReview,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var pr dto.Proposal
			if err := a.client.do(cmd.Context(), "POST", proposalPath(args[0], "/approve"), nil, req, &pr); err != nil {
				return err
			}
			return a.printf("Approved. %s is now canonical at commit %s.\n", pr.Document.Path, pr.Commit)
		},
	}
	cmd.Flags().StringVar(&req.Note, "note", "", "a note for the record")
	return cmd
}

func (a *app) rejectCmd() *cobra.Command {
	var req dto.RejectRequest
	cmd := &cobra.Command{
		Use:     "reject <proposal-id>",
		Short:   "Reject a proposal",
		GroupID: groupReview,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.client.do(cmd.Context(), "POST", proposalPath(args[0], "/reject"), nil, req, nil); err != nil {
				return err
			}
			return a.printf("Rejected.\n")
		},
	}
	cmd.Flags().StringVar(&req.Reason, "reason", "", "why it is rejected; the proposer reads it")
	_ = cmd.MarkFlagRequired("reason")
	return cmd
}

func (a *app) withdrawCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "withdraw <proposal-id>",
		Short:   "Withdraw your own proposal",
		GroupID: groupReview,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.client.do(cmd.Context(), "POST", proposalPath(args[0], "/withdraw"), nil, nil, nil); err != nil {
				return err
			}
			return a.printf("Withdrawn.\n")
		},
	}
}
