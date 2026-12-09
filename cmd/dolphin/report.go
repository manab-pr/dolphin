package main

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

func (a *app) reportCmd() *cobra.Command {
	var days, unchanged int
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Show which documents are not read, and which searches found nothing",
		Long: `Show how a project's knowledge was used: the documents nobody and no
agent read in the last --days, the documents not changed for --unchanged
days, the documents whose code changed, the documents past their review date, and the searches that found nothing, which is what agents look for
and the project does not have.

A document counts as read when it was opened, came in a context bundle, or
was a search result. The report is made from the hub's audit log, so it
reaches back only as far as that is kept. For approvers: it shows what
people and their agents searched for.`,
		GroupID: groupReview,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			q := url.Values{}
			if days > 0 {
				q.Set("days", strconv.Itoa(days))
			}
			var rep dto.UsageReport
			if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/usage"), q, nil, &rep); err != nil {
				return err
			}
			if err := a.printf("Last %d days: %d context bundles and %d searches over %d documents.\n",
				rep.Days, rep.Contexts, rep.Searches, len(rep.Documents)); err != nil {
				return err
			}
			if rep.Truncated {
				if err := a.printf("There was more activity than one report reads; the counts are of the most recent part.\n"); err != nil {
					return err
				}
			}
			date := func(t *time.Time) string {
				if t == nil {
					return "-"
				}
				return t.Format(time.DateOnly)
			}
			var due, changed, unread, old [][]string
			today := time.Now().UTC().Format(time.DateOnly)
			cutoff := time.Now().Add(-time.Duration(unchanged) * 24 * time.Hour)
			for _, d := range rep.Documents {
				if d.Document.ReviewBy != "" && d.Document.ReviewBy < today {
					due = append(due, []string{d.Document.Path, d.Document.Title, d.Document.ReviewBy, d.Document.Owner, strconv.Itoa(d.Reads)})
				}
				if f := d.Flag; f != nil {
					changed = append(changed, []string{d.Document.Path, d.Document.Title, f.FlaggedAt.UTC().Format(time.DateOnly), d.Document.Owner, strings.Join(f.Paths, ", ")})
				}
				if d.Reads == 0 {
					unread = append(unread, []string{d.Document.Path, d.Document.Title, date(d.LastChangedAt)})
				}
				if d.LastChangedAt != nil && d.LastChangedAt.Before(cutoff) {
					old = append(old, []string{d.Document.Path, d.Document.Title, date(d.LastChangedAt), strconv.Itoa(d.Reads)})
				}
			}
			if len(due) > 0 {
				slices.SortStableFunc(due, func(a, b []string) int { return cmp.Compare(a[2], b[2]) })
				if err := a.printf("\nPast their review date (%d):\n", len(due)); err != nil {
					return err
				}
				if err := a.table([]string{"PATH", "TITLE", "REVIEW BY", "OWNER", "READS"}, due); err != nil {
					return err
				}
			}
			if len(changed) > 0 {
				if err := a.printf("\nTheir code changed (%d):\n", len(changed)); err != nil {
					return err
				}
				if err := a.table([]string{"PATH", "TITLE", "SINCE", "OWNER", "CHANGED"}, changed); err != nil {
					return err
				}
			}
			if err := a.printf("\nNot read (%d):\n", len(unread)); err != nil {
				return err
			}
			if len(unread) > 0 {
				if err := a.table([]string{"PATH", "TITLE", "LAST CHANGED"}, unread); err != nil {
					return err
				}
			}
			if err := a.printf("\nNot changed for %d days (%d):\n", unchanged, len(old)); err != nil {
				return err
			}
			if len(old) > 0 {
				if err := a.table([]string{"PATH", "TITLE", "LAST CHANGED", "READS"}, old); err != nil {
					return err
				}
			}
			if err := a.printf("\nSearches that found nothing (%d):\n", len(rep.Misses)); err != nil {
				return err
			}
			rows := make([][]string, 0, len(rep.Misses))
			for _, m := range rep.Misses {
				rows = append(rows, []string{strconv.Itoa(m.Count), m.LastAt.Format(time.DateOnly), m.Query})
			}
			if len(rows) > 0 {
				return a.table([]string{"TIMES", "LAST", "QUERY"}, rows)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&days, "days", 0, "how far back to look, up to 365 (default 30)")
	cmd.Flags().IntVar(&unchanged, "unchanged", 180, "list documents not changed for this many days")
	return cmd
}
