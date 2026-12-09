package knowledge

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// maxDigestCount is the most proposals or notes of one project the
// digest counts.
const maxDigestCount = 1000

// PendingDigest says what waits for people in every project of the hub:
// proposals not yet decided, active notes older than noteAge, and
// documents past their review-by day. Projects
// where nothing waits are left out.
//
// It is for the hub itself, which sends it to where notices go, and
// checks no caller: it gives counts and dates, and nothing of what the
// proposals and notes say.
func (s *Service) PendingDigest(ctx context.Context, noteAge time.Duration) (port.Digest, error) {
	d := port.Digest{NoteAge: noteAge}
	orgs, err := s.d.Orgs.ListOrgs(ctx)
	if err != nil {
		return port.Digest{}, fmt.Errorf("list orgs: %w", err)
	}
	cutoff := s.d.Clock.Now().Add(-noteAge)
	today := s.d.Clock.Now().UTC().Format(time.DateOnly)
	for _, org := range orgs {
		projects, err := s.d.Projects.ProjectsByOrg(ctx, org.ID)
		if err != nil {
			return port.Digest{}, fmt.Errorf("list projects: %w", err)
		}
		for _, project := range projects {
			item := port.ProjectDigest{Project: project.Slug}
			// Newest first, so the last one read is the oldest.
			filter := domain.ProposalFilter{Status: domain.ProposalPending, Limit: 200}
			for item.Proposals < maxDigestCount {
				page, err := s.d.Proposals.ListProposals(ctx, project.ID, filter)
				if err != nil {
					return port.Digest{}, fmt.Errorf("list proposals: %w", err)
				}
				if len(page) == 0 {
					break
				}
				item.Proposals += len(page)
				item.OldestProposal = page[len(page)-1].CreatedAt
				if len(page) < filter.Limit {
					break
				}
				filter.Before = &page[len(page)-1].ID
			}
			notes := domain.NoteFilter{Status: domain.NoteActive, Limit: 200}
			read := 0
			for read < maxDigestCount {
				page, err := s.d.Notes.ListNotes(ctx, project.ID, notes)
				if err != nil {
					return port.Digest{}, fmt.Errorf("list notes: %w", err)
				}
				for _, n := range page {
					if n.CreatedAt.Before(cutoff) {
						item.Notes++
					}
				}
				read += len(page)
				if len(page) < notes.Limit {
					break
				}
				notes.Before = &page[len(page)-1].ID
			}
			item.More = item.Proposals >= maxDigestCount || read >= maxDigestCount
			docs, err := s.d.Index.ListDocuments(ctx, project.ID, domain.DocumentFilter{})
			if err != nil {
				return port.Digest{}, fmt.Errorf("list documents: %w", err)
			}
			for _, doc := range docs {
				if doc.ReviewBy != "" && doc.ReviewBy < today {
					item.Overdue++
				}
			}
			flags, err := s.projectFlags(ctx, project.ID)
			if err != nil {
				return port.Digest{}, err
			}
			for _, doc := range docs {
				if flags[doc.ID] != nil {
					item.Flagged++
				}
			}
			if item.Proposals > 0 || item.Notes > 0 || item.Overdue > 0 || item.Flagged > 0 {
				d.Projects = append(d.Projects, item)
			}
		}
	}
	// The projects where proposals wait longest come first.
	slices.SortStableFunc(d.Projects, func(a, b port.ProjectDigest) int {
		switch {
		case a.Proposals > 0 && b.Proposals > 0:
			return cmp.Or(a.OldestProposal.Compare(b.OldestProposal), cmp.Compare(a.Project, b.Project))
		case a.Proposals > 0:
			return -1
		case b.Proposals > 0:
			return 1
		}
		return cmp.Or(cmp.Compare(b.Notes, a.Notes), cmp.Compare(a.Project, b.Project))
	})
	return d, nil
}
