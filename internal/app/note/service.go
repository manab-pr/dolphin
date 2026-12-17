// Package note holds the use cases for notes: unverified facts that
// developers and agents share at once, before anyone has reviewed them.
package note

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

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
	// MaxPerHour, when set, is how many notes one token may add in an
	// hour.
	MaxPerHour int
	// AllowSecrets turns off the refusal of notes that look as if they
	// hold a credential.
	AllowSecrets bool
}

// Service implements the note use cases.
type Service struct {
	d Deps
	// quota makes counting a token's notes and adding one a single step,
	// so notes added at the same moment cannot each see room for one
	// more. The hub is one process, so a lock here is enough.
	quota sync.Mutex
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
	now := s.d.Clock.Now()
	if s.d.MaxPerHour > 0 {
		s.quota.Lock()
		defer s.quota.Unlock()
		// Notes reach every agent of the project unreviewed, so one token
		// that floods them, by mistake or on purpose, is held back.
		count, err := s.d.Notes.CountNotesByToken(ctx, p.TokenID, now.Add(-time.Hour))
		if err != nil {
			return domain.Note{}, fmt.Errorf("count notes: %w", err)
		}
		if count >= s.d.MaxPerHour {
			refusal := domain.Conflictf(errmsg.NotesPerHourReached, s.d.MaxPerHour)
			return domain.Note{}, s.d.Access.Deny(ctx, p, "note.add", &project.ID, "project", project.Slug, refusal)
		}
	}
	if !s.d.AllowSecrets {
		if err := domain.RefuseSecrets("note", text); err != nil {
			return domain.Note{}, s.d.Access.Deny(ctx, p, "note.add", &project.ID, "project", project.Slug, err)
		}
	}
	n := domain.Note{
		ID: domain.NewID(), OrgID: p.OrgID, ProjectID: project.ID, AuthorID: p.UserID, TokenID: p.TokenID,
		TokenKind: p.TokenKind, TokenLabel: p.Label, Text: text, Tags: tags, Status: domain.NoteActive,
		CreatedAt: now,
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
	notes, err := s.d.Notes.ListNotes(ctx, project.ID, filter)
	if err != nil {
		return nil, err
	}
	// What an agent was shown is in the audit log. A person's listing is
	// not: the web page lists on every view.
	if p.TokenKind == domain.TokenAgent {
		detail := map[string]string{"results": strconv.Itoa(len(notes))}
		if err := s.d.Access.Record(ctx, p, "note.list", &project.ID, "project", project.Slug, detail); err != nil {
			return nil, err
		}
	}
	return notes, nil
}

// Dismiss marks a note as wrong or no longer useful, so agents stop seeing
// it. Its author may dismiss it; anyone else needs a human token with the
// approver role.
func (s *Service) Dismiss(ctx context.Context, p domain.Principal, projectSlug string, id domain.ID, reason string) (domain.Note, error) {
	const action = "note.dismiss"
	project, n, err := s.mayDismiss(ctx, p, projectSlug, id)
	if err != nil {
		return domain.Note{}, err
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

// mayDismiss finds a note of the project and checks that the caller may
// dismiss it: its author, or a human with the approver role.
func (s *Service) mayDismiss(ctx context.Context, p domain.Principal, projectSlug string, id domain.ID) (domain.Project, domain.Note, error) {
	const action = "note.dismiss"
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return domain.Project{}, domain.Note{}, err
	}
	n, err := s.d.Notes.NoteByID(ctx, id)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && n.ProjectID != project.ID) {
		return domain.Project{}, domain.Note{}, domain.NotFoundf(errmsg.NoteNotFound, id, project.Slug)
	}
	if err != nil {
		return domain.Project{}, domain.Note{}, fmt.Errorf("read note: %w", err)
	}
	if n.AuthorID != p.UserID {
		if !p.Human() {
			return domain.Project{}, domain.Note{}, s.d.Access.Deny(ctx, p, action, &project.ID, "note", id.String(), access.ErrHumanOnly)
		}
		if _, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleApprover); err != nil {
			return domain.Project{}, domain.Note{}, err
		}
	}
	return project, n, nil
}

// MaxDismissMany is the most notes one call dismisses.
const MaxDismissMany = 200

// DismissMany dismisses several notes with one reason, by the rules of
// Dismiss for each, and returns how many it dismissed. It first checks
// every note, and dismisses none if the caller may not dismiss one of them
// or one is not in the project. Notes that are no longer active are left
// as they are and not counted: the list the caller chose from may be old.
func (s *Service) DismissMany(ctx context.Context, p domain.Principal, projectSlug string, ids []domain.ID, reason string) (int, error) {
	ids = slices.Compact(slices.SortedFunc(slices.Values(ids), domain.ID.Compare))
	if len(ids) == 0 {
		return 0, domain.Invalidf(errmsg.NoNotesGiven)
	}
	if len(ids) > MaxDismissMany {
		return 0, domain.Invalidf(errmsg.TooManyNotes, MaxDismissMany)
	}
	var active []domain.ID
	for _, id := range ids {
		_, n, err := s.mayDismiss(ctx, p, projectSlug, id)
		if err != nil {
			return 0, err
		}
		if n.Status == domain.NoteActive {
			active = append(active, id)
		}
	}
	for i, id := range active {
		if _, err := s.Dismiss(ctx, p, projectSlug, id, reason); err != nil {
			return i, err
		}
	}
	return len(active), nil
}
