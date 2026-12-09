package main

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

func (a *app) notesCmd() *cobra.Command {
	var status string
	var limit int
	var duplicates bool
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
			if duplicates {
				groups, err := a.duplicateNotes(cmd.Context(), project)
				if err != nil {
					return err
				}
				if len(groups) == 0 {
					return a.printf("No note repeats another.\n")
				}
				for _, g := range groups {
					if err := a.printf("%d times: %s\n", len(g), strings.Join(strings.Fields(g[0].Text), " ")); err != nil {
						return err
					}
					for i, n := range g {
						keep := "would be dismissed"
						if i == 0 {
							keep = "stays"
						}
						if err := a.printf("   %s  %s  %s %s  (%s)\n", n.ID, n.CreatedAt.Local().Format(time.DateOnly), n.Via, n.Label, keep); err != nil {
							return err
						}
					}
				}
				return a.printf("\nDismiss the repeats with:\n\n  dolphin dismiss --duplicates\n")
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
	cmd.Flags().BoolVar(&duplicates, "duplicates", false, "show the active notes that say the same thing, in groups")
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
	var reason string
	var duplicates bool
	cmd := &cobra.Command{
		Use:   "dismiss [note-id]...",
		Short: "Dismiss notes that are wrong, stale or said twice",
		Long: `Dismiss one or more notes, so that agents stop seeing them. You may
dismiss your own notes; an approver may dismiss anyone's.

With --duplicates and no note named, dismiss the active notes that repeat
an earlier one: the same text but for case, spacing and punctuation at the
ends. The earliest of each stays.`,
		Example: `  dolphin dismiss 01a2... 01a3... --reason "the staging reset was removed"
  dolphin notes --duplicates     # see them first
  dolphin dismiss --duplicates`,
		GroupID: groupNotes,
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			switch {
			case duplicates && len(args) > 0:
				return errors.New(errmsg.DismissDuplicatesOrIDs)
			case duplicates:
				groups, err := a.duplicateNotes(ctx, project)
				if err != nil {
					return err
				}
				for _, g := range groups {
					for _, n := range g[1:] {
						args = append(args, n.ID)
					}
				}
				if len(args) == 0 {
					return a.printf("No note repeats another.\n")
				}
				reason = cmp.Or(reason, "says the same as an earlier note")
			case len(args) == 0:
				return errors.New(errmsg.DismissNothing)
			}
			if len(args) == 1 {
				// The one call every hub has.
				req := dto.DismissNoteRequest{Reason: reason}
				if err := a.client.do(ctx, "POST", projectPath(project, "/notes/"+url.PathEscape(args[0])+"/dismiss"), nil, req, nil); err != nil {
					return err
				}
				return a.printf("Dismissed.\n")
			}
			total := 0
			for chunk := range slices.Chunk(args, 200) {
				var res dto.DismissedNotes
				err := a.client.do(ctx, "POST", projectPath(project, "/notes/dismiss"), nil, dto.DismissNotesRequest{IDs: chunk, Reason: reason}, &res)
				if err != nil {
					if total > 0 {
						_ = a.printf("Dismissed %d before this failed.\n", total)
					}
					return err
				}
				total += res.Dismissed
			}
			return a.printf("Dismissed %d notes.\n", total)
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why")
	cmd.Flags().BoolVar(&duplicates, "duplicates", false, "dismiss the active notes that repeat an earlier one")
	return cmd
}

// maxNotesRead bounds the notes a command reads to find duplicates.
const maxNotesRead = 2000

// duplicateNotes returns the project's active notes that say the same
// thing, in groups of two or more, each oldest first.
func (a *app) duplicateNotes(ctx context.Context, project string) ([][]dto.Note, error) {
	var all []dto.Note
	q := url.Values{"status": {"active"}, "limit": {"200"}}
	for len(all) < maxNotesRead {
		var page dto.List[dto.Note]
		if err := a.client.do(ctx, "GET", projectPath(project, "/notes"), q, nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if len(page.Items) < 200 {
			break
		}
		q.Set("before", page.Items[len(page.Items)-1].ID)
	}
	slices.Reverse(all) // oldest first
	byKey := map[string][]dto.Note{}
	var order []string
	for _, n := range all {
		key := domain.NoteKey(n.Text)
		if len(byKey[key]) == 0 {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], n)
	}
	var groups [][]dto.Note
	for _, key := range order {
		if len(byKey[key]) > 1 {
			groups = append(groups, byKey[key])
		}
	}
	return groups, nil
}
