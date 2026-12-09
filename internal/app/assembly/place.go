package assembly

import (
	"context"
	"fmt"

	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Placement is a document a note may belong in.
type Placement struct {
	// Document is without its body.
	Document domain.Document
	// Heading is the section of it closest to the note; empty for the
	// text before the first heading.
	Heading string
}

// maxPlacements is the most documents Place suggests.
const maxPlacements = 3

// Place suggests the approved documents an active note may belong in:
// those with the sections closest to what the note says, the closest
// first. None means the note is about something no document covers.
//
// For contributors, who may propose the change. It is recorded as
// note.place and not as a search, so that it does not count in the
// project's usage as something a person looked for.
func (s *Service) Place(ctx context.Context, p domain.Principal, projectSlug string, noteID domain.ID) (domain.Note, []Placement, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleContributor)
	if err != nil {
		return domain.Note{}, nil, err
	}
	note, err := s.d.Notes.NoteByID(ctx, noteID)
	if err != nil || note.ProjectID != project.ID {
		return domain.Note{}, nil, domain.NotFoundf(errmsg.NoteNotFound, noteID, project.Slug)
	}
	if note.Status != domain.NoteActive {
		return domain.Note{}, nil, domain.Conflictf(errmsg.NoteNotActive, note.ID, note.Status)
	}
	hits, err := s.findSections(ctx, project.ID, s.newQuery(ctx, note.Text), defaultSearchLimit)
	if err != nil {
		return domain.Note{}, nil, err
	}
	var places []Placement
	seen := map[domain.ID]bool{}
	for _, h := range hits { // the closest first
		if seen[h.Document.ID] || len(places) == maxPlacements {
			continue
		}
		seen[h.Document.ID] = true
		places = append(places, Placement{Document: h.Document, Heading: h.Chunk.Heading})
	}
	err = s.d.Access.Record(ctx, p, "note.place", &project.ID, "note", note.ID.String(),
		map[string]string{"results": fmt.Sprint(len(places))})
	if err != nil {
		return domain.Note{}, nil, err
	}
	return note, places, nil
}
