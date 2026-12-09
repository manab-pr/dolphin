// Package review renders proposals for people to review, for the REST API
// and the web page alike.
package review

import (
	"fmt"
	"strings"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

// ProposalDiff renders the change a proposal makes as a unified diff, for
// review.
func ProposalDiff(v knowledge.ProposalView) string {
	prop := v.Proposal
	var before, after string
	fromName, toName := "(none)", "(none)"
	switch prop.Kind {
	case domain.ProposeCreate:
		after, toName = renderForDiff(prop.Document), prop.Document.Path
	case domain.ProposeUpdate:
		after, toName = renderForDiff(prop.Document), prop.Document.Path
		fromName = prop.BasePath
		if v.Current != nil && prop.Status == domain.ProposalPending {
			before = renderForDiff(*v.Current)
		}
	case domain.ProposeDelete:
		before, fromName = renderForDiff(prop.Document), prop.Document.Path
	}
	if prop.Kind == domain.ProposeUpdate && before == "" {
		return "(the version this proposal was based on is no longer current; the proposed document is shown in full)\n" + after
	}
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A: diffLines(before), B: diffLines(after), FromFile: fromName, ToFile: toName, Context: 3,
	})
	if err != nil {
		return after
	}
	return diff
}

// diffLines splits text into lines that keep their newline. Empty text has
// no lines, so a new document diffs as pure additions.
func diffLines(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func renderForDiff(d domain.Document) string {
	var b strings.Builder
	fmt.Fprintf(&b, "title: %s\ntype: %s\nowner: %s\ntags: %s\npinned: %t\n", d.Title, d.Type, d.Owner, strings.Join(d.Tags, ", "), d.Pinned)
	// Only when set, so that documents without the day diff as before.
	if d.ReviewBy != "" {
		fmt.Fprintf(&b, "review by: %s\n", d.ReviewBy)
	}
	if len(d.CodePaths) > 0 {
		fmt.Fprintf(&b, "code paths: %s\n", strings.Join(d.CodePaths, ", "))
	}
	b.WriteString("\n")
	b.WriteString(strings.TrimRight(d.Body, "\n"))
	b.WriteString("\n")
	return b.String()
}
