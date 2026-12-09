// Package note holds the use cases for notes: unverified facts that
// developers and agents share at once, before anyone has reviewed them.
package note

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Deps are the ports the note use cases need.
type Deps struct {
	Tx     port.Transactor
	Access *access.Service
	Notes  port.NoteStore
	Clock  port.Clock
	Logger *slog.Logger
	// Changed, when set, is called after a note is added or stops being
	// active, so that what depends on notes, such as embeddings, can catch
	// up. It must not block.
	Changed func()
}

// Service implements the note use cases.
type Service struct {
	d Deps
}

// NewService returns the note use cases wired to their ports.
func NewService(d Deps) *Service {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Changed == nil {
		d.Changed = func() {}
	}
	return &Service{d: d}
}

// Add records a note in a project. It needs the contributor role.
func (s *Service) Add(ctx context.Context, p domain.Principal, projectSlug, text string, tags []string) (domain.Note, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleContributor)
	if err != nil {
		return domain.Note{}, err
	}
	text = strings.TrimSpace(text)
	if err := domain.ValidateBody("note", text, domain.MaxNoteLen); err != nil {
		return domain.Note{}, err
	}
	tags, err = domain.NormalizeTags(tags)
	if err != nil {
		return domain.Note{}, err
	}
	n := domain.Note{
		ID: domain.NewID(), OrgID: p.OrgID, ProjectID: project.ID, AuthorID: p.UserID, TokenID: p.TokenID,
		TokenKind: p.TokenKind, TokenLabel: p.Label, Text: text, Tags: tags, Status: domain.NoteActive,
		CreatedAt: s.d.Clock.Now(),
	}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Notes.CreateNote(ctx, n); err != nil {
			return fmt.Errorf("save note: %w", err)
		}
		return s.d.Access.Record(ctx, p, "note.add", &project.ID, "note", n.ID.String(), nil)
	})
	if err != nil {
		return domain.Note{}, err
	}
	s.d.Changed()
	return n, nil
}

const (
	defaultListLimit = 50
	maxListLimit     = 200
)

// List lists a project's notes, newest first.
func (s *Service) List(ctx context.Context, p domain.Principal, projectSlug string, filter domain.NoteFilter) ([]domain.Note, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return nil, err
	}
	if filter.Limit < 0 {
		return nil, domain.Invalidf(errmsg.LimitNegative)
	}
	if filter.Limit == 0 {
		filter.Limit = defaultListLimit
	}
	filter.Limit = min(filter.Limit, maxListLimit)
	return s.d.Notes.ListNotes(ctx, project.ID, filter)
}

// Dismiss marks a note as wrong or no longer useful, so agents stop seeing
// it. Its author may dismiss it; anyone else needs a human token with the
// approver role.
func (s *Service) Dismiss(ctx context.Context, p domain.Principal, projectSlug string, id domain.ID, reason string) (domain.Note, error) {
	const action = "note.dismiss"
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return domain.Note{}, err
	}
	n, err := s.d.Notes.NoteByID(ctx, id)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && n.ProjectID != project.ID) {
		return domain.Note{}, domain.NotFoundf(errmsg.NoteNotFound, id, project.Slug)
	}
	if err != nil {
		return domain.Note{}, fmt.Errorf("read note: %w", err)
	}
	if n.AuthorID != p.UserID {
		if !p.Human() {
			return domain.Note{}, s.d.Access.Deny(ctx, p, action, &project.ID, "note", id.String(), access.ErrHumanOnly)
		}
		if _, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleApprover); err != nil {
			return domain.Note{}, err
		}
	}
	if len(reason) > domain.MaxRationaleLen {
		return domain.Note{}, domain.Invalidf(errmsg.ReasonTooLong, domain.MaxRationaleLen)
	}
	if err := domain.ValidateText("reason", reason); err != nil {
		return domain.Note{}, err
	}
	now := s.d.Clock.Now()
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Notes.SetNoteStatus(ctx, id, domain.NoteDismissed, p.UserID, now); err != nil {
			return err
		}
		return s.d.Access.Record(ctx, p, action, &project.ID, "note", id.String(), map[string]string{"reason": reason})
	})
	if err != nil {
		return domain.Note{}, err
	}
	n.Status, n.StatusChangedBy, n.StatusChangedAt = domain.NoteDismissed, &p.UserID, &now
	s.d.Changed()
	return n, nil
}
