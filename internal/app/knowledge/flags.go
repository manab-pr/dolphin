package knowledge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

const (
	// maxChangedPaths is the most changed files one report names.
	maxChangedPaths = 5000
	maxChangedPath  = 1000
	maxChangeRef    = 300
)

// CodeChange is a report that files of the code changed.
type CodeChange struct {
	// Paths are the changed files, relative to the root of their
	// repository, as git diff --name-only prints them.
	Paths []string
	// Ref says which change it was: a commit, or a link to it. Optional.
	Ref string
}

// ReportCodeChange flags the project's documents whose code paths cover
// one of the changed files, and returns them. A flag stays until a change
// to the document is approved, or an approver says it is still right.
//
// For contributors, and so for the token a build runs with. It only
// marks documents for people to look at; it changes none.
func (s *Service) ReportCodeChange(ctx context.Context, p domain.Principal, projectSlug string, in CodeChange) ([]domain.Document, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleContributor)
	if err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(in.Ref)
	if len(ref) > maxChangeRef {
		return nil, domain.Invalidf(errmsg.ChangeRefTooLong, maxChangeRef)
	}
	if err := domain.ValidateText("ref", ref); err != nil {
		return nil, err
	}
	var files []string
	for _, f := range in.Paths {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		if len(f) > maxChangedPath {
			return nil, domain.Invalidf(errmsg.ChangedPathTooLong, maxChangedPath)
		}
		if err := domain.ValidateText("path", f); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		return nil, domain.Invalidf(errmsg.ChangedPathsEmpty)
	}
	if len(files) > maxChangedPaths {
		return nil, domain.Invalidf(errmsg.ChangedPathsTooMany, maxChangedPaths)
	}
	docs, err := s.d.Index.ListDocuments(ctx, project.ID, domain.DocumentFilter{})
	if err != nil {
		return nil, fmt.Errorf("list documents: %w", err)
	}
	now := s.d.Clock.Now()
	var flagged []domain.Document
	for _, d := range docs {
		var matched []string
		for _, f := range files {
			if len(matched) == domain.MaxFlagPaths {
				break
			}
			for _, pattern := range d.CodePaths {
				if domain.MatchCodePath(pattern, f) {
					matched = append(matched, f)
					break
				}
			}
		}
		if len(matched) == 0 {
			continue
		}
		flag := domain.DocumentFlag{DocumentID: d.ID, ProjectID: project.ID, FlaggedAt: now, Ref: ref, Paths: matched}
		if err := s.d.Flags.SetFlag(ctx, flag); err != nil {
			return nil, fmt.Errorf("flag document: %w", err)
		}
		flagged = append(flagged, d)
	}
	err = s.d.Access.Record(ctx, p, "code.change", &project.ID, "project", project.Slug,
		map[string]string{"ref": ref, "files": fmt.Sprint(len(files)), "flagged": fmt.Sprint(len(flagged))})
	if err != nil {
		return nil, err
	}
	return flagged, nil
}

// MarkReviewed says that a document is still right after its code
// changed, and removes its flag. For approvers.
func (s *Service) MarkReviewed(ctx context.Context, p domain.Principal, projectSlug string, ref DocumentRef) (domain.Document, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleApprover)
	if err != nil {
		return domain.Document{}, err
	}
	if !p.Human() {
		return domain.Document{}, s.d.Access.Deny(ctx, p, "document.reviewed", &project.ID, "project", project.Slug, access.ErrHumanOnly)
	}
	view, err := s.GetDocument(ctx, p, projectSlug, ref, "")
	if err != nil {
		return domain.Document{}, err
	}
	had, err := s.d.Flags.ClearFlag(ctx, project.ID, view.Document.ID)
	if err != nil {
		return domain.Document{}, fmt.Errorf("clear flag: %w", err)
	}
	if !had {
		return domain.Document{}, domain.Conflictf(errmsg.DocumentNotFlagged, view.Document.Path)
	}
	err = s.d.Access.Record(ctx, p, "document.reviewed", &project.ID, "document", view.Document.ID.String(),
		map[string]string{"path": view.Document.Path})
	return view.Document, err
}

// flagOf returns a document's flag, or nil.
func (s *Service) flagOf(ctx context.Context, projectID, docID domain.ID) (*domain.DocumentFlag, error) {
	flags, err := s.projectFlags(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return flags[docID], nil
}

// projectFlags returns a project's flags by document.
func (s *Service) projectFlags(ctx context.Context, projectID domain.ID) (map[domain.ID]*domain.DocumentFlag, error) {
	flags, err := s.d.Flags.ListFlags(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("list flags: %w", err)
	}
	out := make(map[domain.ID]*domain.DocumentFlag, len(flags))
	for i := range flags {
		out[flags[i].DocumentID] = &flags[i]
	}
	return out, nil
}

// clearFlag removes a document's flag after a change to it was approved.
func (s *Service) clearFlag(ctx context.Context, prop domain.Proposal) error {
	if prop.Kind == domain.ProposeCreate {
		return nil
	}
	if _, err := s.d.Flags.ClearFlag(ctx, prop.ProjectID, prop.Document.ID); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("clear flag: %w", err)
	}
	return nil
}
