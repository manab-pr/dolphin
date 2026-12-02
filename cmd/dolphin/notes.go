package main

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

func (a *app) notesCmd() *cobra.Command {
	var status string
	var limit int
	cmd := &cobra.Command{
		Use:     "notes",
		Short:   "List notes",
		GroupID: groupNotes,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := oneOf("status", status, "active", "dismissed", "promoted", "all"); err != nil {
				return err
			}
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			q := url.Values{"limit": {strconv.Itoa(limit)}}
			if status != "all" {
				q.Set("status", status)
			}
			var res dto.List[dto.Note]
			if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/notes"), q, nil, &res); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Items))
			for _, n := range res.Items {
				text := strings.Join(strings.Fields(n.Text), " ")
				if r := []rune(text); len(r) > 80 {
					text = string(r[:77]) + "..."
				}
				rows = append(rows, []string{n.ID, n.Status, n.Via + " " + n.Label, n.CreatedAt.Local().Format(time.DateOnly), text})
			}
			return a.table([]string{"ID", "STATUS", "VIA", "DATE", "TEXT"}, rows)
		},
	}
	cmd.Flags().StringVar(&status, "status", "active", "active, dismissed, promoted or all")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many")
	return cmd
}

func (a *app) noteCmd() *cobra.Command {
	var req dto.AddNoteRequest
	cmd := &cobra.Command{
		Use:     "note <text>...",
		Short:   "Share a note with everyone's agents (unverified until promoted)",
		Example: `  dolphin note "The staging DB resets every Sunday 02:00 UTC" --tags staging`,
		GroupID: groupNotes,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			req.Text = strings.Join(args, " ")
			var n dto.Note
			if err := a.client.do(cmd.Context(), "POST", projectPath(project, "/notes"), nil, req, &n); err != nil {
				return err
			}
			return a.printf("Saved note %s.\n", n.ID)
		},
	}
	cmd.Flags().StringSliceVar(&req.Tags, "tags", nil, "comma-separated tags")
	return cmd
}

func (a *app) dismissCmd() *cobra.Command {
	var req dto.DismissNoteRequest
	cmd := &cobra.Command{
		Use:     "dismiss <note-id>",
		Short:   "Dismiss a note that is wrong or stale",
		GroupID: groupNotes,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			if err := a.client.do(cmd.Context(), "POST", projectPath(project, "/notes/"+url.PathEscape(args[0])+"/dismiss"), nil, req, nil); err != nil {
				return err
			}
			return a.printf("Dismissed.\n")
		},
	}
	cmd.Flags().StringVar(&req.Reason, "reason", "", "why")
	return cmd
}
