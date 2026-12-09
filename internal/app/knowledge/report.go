package knowledge

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Report says how a project's knowledge was used over some days: which
// documents were read and which were not, and what was searched for and
// not found.
type Report struct {
	Days  int
	Since time.Time
	// Documents are the approved documents, those never read first, then
	// the ones read longest ago.
	Documents []DocumentUsage
	// Misses are the searches that found no section, the most frequent
	// first.
	Misses []SearchMiss
	// Searches and Contexts count the searches and the context bundles.
	Searches, Contexts int
	// Truncated reports that there were more events than the report
	// reads, so its counts are of the most recent ones only.
	Truncated bool
}

// DocumentUsage is how one document was used.
type DocumentUsage struct {
	// Document is without its body.
	Document domain.Document
	// Reads counts the times the document, or a section of it, was given
	// to someone: read by itself, in a context bundle, or as a search
	// result. AgentReads are those with an agent token.
	Reads, AgentReads int
	LastReadAt        *time.Time
	// LastChangedAt is when a change to it was last approved, if the hub
	// still knows.
	LastChangedAt *time.Time
	// Flag is set when code the document describes was reported as
	// changed since it was last checked.
	Flag *domain.DocumentFlag
}

// SearchMiss is a search that found nothing. Query is in lower case with
// single spaces, so that two spellings of one search count together.
type SearchMiss struct {
	Query  string
	Count  int
	LastAt time.Time
}

const (
	defaultReportDays = 30
	maxReportDays     = 365
	// maxReportEvents bounds the audit events one report reads.
	maxReportEvents = 50000
	maxReportMisses = 50
)

// Usage reports how a project's knowledge was used in the last days (30
// when zero). It is made from the audit log, so it reaches back only as
// far as the log is kept. Approvers only: it shows what people and their
// agents searched for.
func (s *Service) Usage(ctx context.Context, p domain.Principal, projectSlug string, days int) (Report, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleApprover)
	if err != nil {
		return Report{}, err
	}
	if days < 0 || days > maxReportDays {
		return Report{}, domain.Invalidf(errmsg.ReportDays, maxReportDays)
	}
	days = cmp.Or(days, defaultReportDays)
	rep := Report{Days: days, Since: s.d.Clock.Now().Add(-time.Duration(days) * 24 * time.Hour)}

	docs, err := s.d.Index.ListDocuments(ctx, project.ID, domain.DocumentFilter{})
	if err != nil {
		return Report{}, fmt.Errorf("list documents: %w", err)
	}
	flags, err := s.projectFlags(ctx, project.ID)
	if err != nil {
		return Report{}, err
	}
	usage := make(map[string]*DocumentUsage, len(docs))
	rep.Documents = make([]DocumentUsage, len(docs))
	for i, d := range docs {
		d.Body = ""
		rep.Documents[i].Document = d
		rep.Documents[i].Flag = flags[d.ID]
		usage[d.ID.String()] = &rep.Documents[i]
	}

	approved, err := s.d.Proposals.ListProposals(ctx, project.ID, domain.ProposalFilter{Status: domain.ProposalApproved, Limit: 1000})
	if err != nil {
		return Report{}, fmt.Errorf("list proposals: %w", err)
	}
	for _, prop := range approved { // newest first
		if u := usage[prop.Document.ID.String()]; u != nil && u.LastChangedAt == nil {
			u.LastChangedAt = prop.DecidedAt
		}
	}

	events, truncated, err := s.d.Access.ProjectEvents(ctx, p.OrgID, project.ID,
		[]string{"document.read", "knowledge.search", "context.get"}, rep.Since, maxReportEvents)
	if err != nil {
		return Report{}, fmt.Errorf("read the audit log: %w", err)
	}
	rep.Truncated = truncated
	misses := map[string]*SearchMiss{}
	for _, e := range events { // newest first
		if e.Outcome != domain.AuditOK {
			continue
		}
		read := strings.Fields(e.Detail[assembly.DetailDocs])
		switch e.Action {
		case "document.read":
			read = []string{e.TargetID}
		case "context.get":
			rep.Contexts++
		case "knowledge.search":
			rep.Searches++
			// Searches from before the hub counted results say nothing.
			if e.Detail["results"] == "0" {
				key := strings.Join(strings.Fields(strings.ToLower(e.Detail["query"])), " ")
				if m := misses[key]; m != nil {
					m.Count++
				} else {
					misses[key] = &SearchMiss{Query: key, Count: 1, LastAt: e.OccurredAt}
				}
			}
		}
		for _, id := range read {
			u := usage[id]
			if u == nil {
				continue // deleted since
			}
			u.Reads++
			if e.TokenKind == domain.TokenAgent {
				u.AgentReads++
			}
			if u.LastReadAt == nil {
				u.LastReadAt = new(e.OccurredAt)
			}
		}
	}
	for _, m := range misses {
		rep.Misses = append(rep.Misses, *m)
	}
	slices.SortFunc(rep.Misses, func(a, b SearchMiss) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), b.LastAt.Compare(a.LastAt), cmp.Compare(a.Query, b.Query))
	})
	rep.Misses = rep.Misses[:min(len(rep.Misses), maxReportMisses)]
	slices.SortStableFunc(rep.Documents, func(a, b DocumentUsage) int {
		switch {
		case a.LastReadAt == nil && b.LastReadAt == nil:
			return cmp.Compare(a.Document.Path, b.Document.Path)
		case a.LastReadAt == nil:
			return -1
		case b.LastReadAt == nil:
			return 1
		}
		return cmp.Or(a.LastReadAt.Compare(*b.LastReadAt), cmp.Compare(a.Document.Path, b.Document.Path))
	})
	return rep, nil
}
