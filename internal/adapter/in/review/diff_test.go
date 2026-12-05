package review

import (
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestProposalDiffOfANewDocumentIsAllAdditions(t *testing.T) {
	d := ProposalDiff(knowledge.ProposalView{Proposal: domain.Proposal{
		Kind:     domain.ProposeCreate,
		Document: domain.Document{Path: "a.md", Title: "A", Type: domain.DocDecision, Body: "line one\n\nline two\n"},
	}})
	for line := range strings.SplitSeq(strings.TrimSpace(d), "\n") {
		if !strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "@@") {
			t.Errorf("unexpected context line %q in\n%s", line, d)
		}
	}
	if !strings.Contains(d, "@@ -0,0 +1,") {
		t.Errorf("hunk header is wrong:\n%s", d)
	}
}
