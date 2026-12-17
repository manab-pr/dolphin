// Package knowledge holds the use cases for canonical knowledge: reading
// approved documents, proposing changes, reviewing them, and keeping the
// search index and proposal records in step with the knowledge history.
package knowledge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Deps are the ports the knowledge use cases need.
type Deps struct {
	Tx        port.Transactor
	Access    *access.Service
	Orgs      port.OrgRepo
	Users     port.UserRepo
	Projects  port.ProjectRepo
	Store     port.KnowledgeStore
	Index     port.SearchIndex
	Proposals port.ProposalRepo
	Notes     port.NoteStore
	Flags     port.FlagStore
	Locker    port.Locker
	Clock     port.Clock
	Logger    *slog.Logger
	// Changed, when set, is called after the search index changes, so
	// that what depends on it, such as embeddings, can catch up. It must
	// not block.
	Changed func()
	// Notifier, when set, is told when a proposal is made or decided.
	Notifier port.Notifier
	// AllowSecrets turns off the refusal of text that looks as if it
	// holds a credential.
	AllowSecrets bool
}

// Service implements the knowledge use cases.
type Service struct {
	d Deps
}

// NewService returns the knowledge use cases wired to their ports.
func NewService(d Deps) *Service {
	if d.Changed == nil {
		d.Changed = func() {}
	}
	return &Service{d: d}
}

// lockKey names the lock that serialises every change to an org's
// knowledge history and proposal decisions.
func lockKey(orgID domain.ID) string { return "knowledge:" + orgID.String() }

// --- reading ---

// DocumentRef selects a document by ID or by path.
type DocumentRef struct {
	ID   *domain.ID
	Path string
}

// DocumentView is a document and the knowledge revision it was read at.
type DocumentView struct {
	Document domain.Document
	Revision string
	// Flag is set when code the document describes was reported as
	// changed since it was last checked. Only for the current version.
	Flag *domain.DocumentFlag
}

// GetDocument returns an approved document. With an empty revision it
// returns the current version; otherwise the version at that revision.
func (s *Service) GetDocument(ctx context.Context, p domain.Principal, projectSlug string, ref DocumentRef, revision string) (DocumentView, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return DocumentView{}, err
	}
	if (ref.ID == nil) == (ref.Path == "") {
		return DocumentView{}, domain.Invalidf(errmsg.DocumentRefRequired)
	}
	describe := ref.Path
	if ref.ID != nil {
		describe = ref.ID.String()
	}

	var view DocumentView
	if revision == "" {
		var doc domain.Document
		if ref.ID != nil {
			doc, err = s.d.Index.DocumentByID(ctx, project.ID, *ref.ID)
		} else {
			doc, err = s.d.Index.DocumentByPath(ctx, project.ID, ref.Path)
		}
		if errors.Is(err, domain.ErrNotFound) {
			return DocumentView{}, domain.NotFoundf(errmsg.DocumentNotFound, describe, project.Slug)
		}
		if err != nil {
			return DocumentView{}, fmt.Errorf("read document: %w", err)
		}
		rev, err := s.d.Index.IndexedRevision(ctx, p.OrgID)
		if err != nil {
			return DocumentView{}, fmt.Errorf("read index revision: %w", err)
		}
		flag, err := s.flagOf(ctx, project.ID, doc.ID)
		if err != nil {
			return DocumentView{}, err
		}
		view = DocumentView{Document: doc, Revision: rev, Flag: flag}
	} else {
		if err := s.revisionOfProject(ctx, project, revision); err != nil {
			return DocumentView{}, domain.NotFoundf(errmsg.DocumentNotFoundAt, describe, project.Slug, revision)
		}
		docs, err := s.d.Store.Documents(ctx, p.OrgID, revision)
		if err != nil {
			return DocumentView{}, err
		}
		i := slices.IndexFunc(docs, func(d domain.Document) bool {
			return d.Project == project.Slug && ((ref.ID != nil && d.ID == *ref.ID) || (ref.ID == nil && d.Path == ref.Path))
		})
		if i < 0 {
			return DocumentView{}, domain.NotFoundf(errmsg.DocumentNotFoundAt, describe, project.Slug, revision)
		}
		view = DocumentView{Document: docs[i], Revision: revision}
	}
	err = s.d.Access.Record(ctx, p, "document.read", &project.ID, "document", view.Document.ID.String(),
		map[string]string{"revision": view.Revision})
	if err != nil {
		return DocumentView{}, err
	}
	return view, nil
}

// revisionOfProject checks that a revision is in the org's history and was
// made while the project existed. Documents are kept by project slug, so
// without this an earlier, deleted project's documents could be read
// through a new project that reuses its slug.
func (s *Service) revisionOfProject(ctx context.Context, project domain.Project, revision string) error {
	commits, err := s.d.Store.Log(ctx, project.OrgID, "")
	if err != nil {
		return fmt.Errorf("read knowledge log: %w", err)
	}
	i := slices.IndexFunc(commits, func(c domain.KnowledgeCommit) bool { return c.Revision == revision })
	// Commit times are kept to the second.
	if i < 0 || commits[i].At.Before(project.CreatedAt.Truncate(time.Second)) {
		return domain.ErrNotFound
	}
	return nil
}

// ListDocuments lists a project's approved documents, without bodies, and
// the revision they reflect.
func (s *Service) ListDocuments(ctx context.Context, p domain.Principal, projectSlug string, filter domain.DocumentFilter) ([]domain.Document, string, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return nil, "", err
	}
	docs, err := s.d.Index.ListDocuments(ctx, project.ID, filter)
	if err != nil {
		return nil, "", fmt.Errorf("list documents: %w", err)
	}
	rev, err := s.d.Index.IndexedRevision(ctx, p.OrgID)
	if err != nil {
		return nil, "", fmt.Errorf("read index revision: %w", err)
	}
	if err := s.recordAgentRead(ctx, p, "document.list", project, "project", project.Slug, len(docs)); err != nil {
		return nil, "", err
	}
	return docs, rev, nil
}

// recordAgentRead audits a listing, or the reading of a proposal, by an
// agent, so that everything an agent was shown is in the audit log. count
// is how many things it was shown. A person's are not recorded: the web
// page lists on every view, and that would bury the events that matter.
func (s *Service) recordAgentRead(ctx context.Context, p domain.Principal, action string, project domain.Project, targetType, targetID string, count int) error {
	if p.TokenKind != domain.TokenAgent {
		return nil
	}
	return s.d.Access.Record(ctx, p, action, &project.ID, targetType, targetID, map[string]string{"results": strconv.Itoa(count)})
}

// History returns the approved changes to a document, oldest first.
func (s *Service) History(ctx context.Context, p domain.Principal, projectSlug string, docID domain.ID) ([]domain.Proposal, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return nil, err
	}
	all, err := s.d.Proposals.ApprovedProposalsForDocument(ctx, docID)
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	history := slices.DeleteFunc(all, func(pr domain.Proposal) bool { return pr.ProjectID != project.ID })
	if len(history) == 0 {
		return nil, domain.NotFoundf(errmsg.DocumentNotFound, docID, project.Slug)
	}
	if err := s.recordAgentRead(ctx, p, "document.history", project, "document", docID.String(), len(history)); err != nil {
		return nil, err
	}
	return history, nil
}

// --- proposals ---

// ProposeInput describes a proposed change. For an update, empty fields
// keep their current value: Tags nil keeps the tags, Pinned nil keeps the
// pin, and an empty Body keeps the body.
type ProposeInput struct {
	Project string
	Kind    domain.ProposalKind
	// DocumentID and BaseVersion are required for an update or a delete.
	// BaseVersion is the version the change was made against, as returned
	// when the document was read.
	DocumentID  *domain.ID
	BaseVersion string
	Path        string
	Title       string
	Type        domain.DocType
	Owner       string
	Tags        []string
	Pinned      *bool
	// ReviewBy is the day to check the document again by, as YYYY-MM-DD.
	// Empty keeps what an updated document has; NoReviewBy removes it.
	ReviewBy string
	// CodePaths are the places in the code the document describes. Nil
	// keeps what an updated document has; an empty list removes them.
	CodePaths []string
	Body      string
	Rationale string
	// FromNote, when set, marks the proposal as promoting that note. The
	// note is marked promoted when the proposal is approved.
	FromNote *domain.ID
	// MoreNotes are further notes the proposal promotes, for a document
	// made from several. The first stands in for FromNote when that is
	// not set.
	MoreNotes []domain.ID
}

// NoReviewBy, as a proposal's ReviewBy, removes the day from a document.
const NoReviewBy = "none"

// MaxNotesPerProposal is the most notes one proposal promotes.
const MaxNotesPerProposal = 50

// Propose records a change for an approver to review. Agents and people
// with the contributor role may propose.
func (s *Service) Propose(ctx context.Context, p domain.Principal, in ProposeInput) (domain.Proposal, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, in.Project, domain.RoleContributor)
	if err != nil {
		return domain.Proposal{}, err
	}
	if len(in.Rationale) > domain.MaxRationaleLen {
		return domain.Proposal{}, domain.Invalidf(errmsg.RationaleTooLong, domain.MaxRationaleLen)
	}
	if err := domain.ValidateText("rationale", in.Rationale); err != nil {
		return domain.Proposal{}, err
	}
	var fromNotes []domain.ID
	if in.FromNote != nil {
		fromNotes = append(fromNotes, *in.FromNote)
	}
	for _, id := range in.MoreNotes {
		if !slices.Contains(fromNotes, id) {
			fromNotes = append(fromNotes, id)
		}
	}
	if len(fromNotes) > MaxNotesPerProposal {
		return domain.Proposal{}, domain.Invalidf(errmsg.TooManyNotes, MaxNotesPerProposal)
	}
	for _, id := range fromNotes {
		note, err := s.d.Notes.NoteByID(ctx, id)
		if err != nil || note.ProjectID != project.ID {
			return domain.Proposal{}, domain.NotFoundf(errmsg.NoteNotFound, id, project.Slug)
		}
		if note.Status != domain.NoteActive {
			return domain.Proposal{}, domain.Conflictf(errmsg.NoteNotActive, note.ID, note.Status)
		}
	}
	proposer, err := s.d.Users.UserByID(ctx, p.UserID)
	if err != nil {
		return domain.Proposal{}, fmt.Errorf("look up proposer: %w", err)
	}

	prop := domain.Proposal{
		ID: domain.NewID(), OrgID: p.OrgID, ProjectID: project.ID, Kind: in.Kind, Rationale: in.Rationale,
		ProposedBy: p.UserID, ProposedTokenID: p.TokenID, ProposedTokenKind: p.TokenKind,
		CreatedAt: s.d.Clock.Now(), Status: domain.ProposalPending,
	}
	if len(fromNotes) > 0 {
		prop.SourceNoteID = &fromNotes[0]
		prop.MoreNoteIDs = slices.Clone(fromNotes[1:])
		if len(prop.MoreNoteIDs) == 0 {
			prop.MoreNoteIDs = nil
		}
	}
	switch in.Kind {
	case domain.ProposeCreate:
		if in.DocumentID != nil || in.BaseVersion != "" {
			return domain.Proposal{}, domain.Invalidf(errmsg.CreateWithID)
		}
		doc := domain.Document{
			ID: domain.NewID(), Project: project.Slug, Path: in.Path, Title: in.Title, Type: in.Type,
			Owner: cmpOr(in.Owner, proposer.Email), Tags: in.Tags, Pinned: in.Pinned != nil && *in.Pinned, Body: in.Body,
		}
		if in.ReviewBy != NoReviewBy {
			doc.ReviewBy = in.ReviewBy
		}
		doc.CodePaths = in.CodePaths
		if err := domain.ValidateDocument(&doc); err != nil {
			return domain.Proposal{}, err
		}
		if err := s.pathFree(ctx, project, doc.Path); err != nil {
			return domain.Proposal{}, err
		}
		prop.Document = doc

	case domain.ProposeUpdate, domain.ProposeDelete:
		if in.DocumentID == nil || in.BaseVersion == "" {
			return domain.Proposal{}, domain.Invalidf(errmsg.NeedsBase, in.Kind)
		}
		current, err := s.d.Index.DocumentByID(ctx, project.ID, *in.DocumentID)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Proposal{}, domain.NotFoundf(errmsg.DocumentNotFound, *in.DocumentID, project.Slug)
		}
		if err != nil {
			return domain.Proposal{}, fmt.Errorf("read document: %w", err)
		}
		if current.Version != in.BaseVersion {
			return domain.Proposal{}, errStale(current)
		}
		prop.BaseVersion, prop.BasePath = current.Version, current.Path
		prop.Document = current
		if in.Kind == domain.ProposeUpdate {
			doc, err := applyUpdate(current, in)
			if err != nil {
				return domain.Proposal{}, err
			}
			if doc.Path != current.Path {
				if err := s.pathFree(ctx, project, doc.Path); err != nil {
					return domain.Proposal{}, err
				}
			}
			prop.Document = doc
		}
		prop.Document.Version = ""

	default:
		return domain.Proposal{}, domain.Invalidf(errmsg.InvalidAction)
	}
	if err := s.refuseSecrets(prop, in.Kind == domain.ProposeUpdate && in.Body == ""); err != nil {
		return domain.Proposal{}, s.d.Access.Deny(ctx, p, "proposal.create", &project.ID, "project", project.Slug, err)
	}

	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Proposals.CreateProposal(ctx, prop); err != nil {
			return fmt.Errorf("save proposal: %w", err)
		}
		return s.d.Access.Record(ctx, p, "proposal.create", &project.ID, "proposal", prop.ID.String(),
			map[string]string{"kind": string(prop.Kind), "document": prop.Document.ID.String(), "path": prop.Document.Path})
	})
	if err != nil {
		return domain.Proposal{}, err
	}
	prop.Document.Project = project.Slug
	s.notify(port.ProposalProposed, project, prop, domain.Person{Name: proposer.Name, Email: proposer.Email})
	return prop, nil
}

// notify tells the notifier, if there is one, what happened to a proposal.
func (s *Service) notify(kind port.ProposalEventKind, project domain.Project, prop domain.Proposal, actor domain.Person) {
	if s.d.Notifier == nil {
		return
	}
	prop.Document.Project = project.Slug
	s.d.Notifier.Notify(port.ProposalEvent{Kind: kind, Project: project.Slug, Proposal: prop, Actor: actor})
}

// notifyDecision is notify for the caller's decision. Looking the caller up
// can fail; the decision stands, so that only skips the notice.
func (s *Service) notifyDecision(ctx context.Context, kind port.ProposalEventKind, p domain.Principal, project domain.Project, prop domain.Proposal) {
	if s.d.Notifier == nil {
		return
	}
	actor, err := s.person(ctx, p.UserID)
	if err != nil {
		s.d.Logger.WarnContext(ctx, "no notice sent for a proposal decision", "proposal", prop.ID, "error", err)
		return
	}
	s.notify(kind, project, prop, actor)
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// applyUpdate overlays the given fields on the current document.
func applyUpdate(current domain.Document, in ProposeInput) (domain.Document, error) {
	doc := current
	doc.Tags, doc.CodePaths = slices.Clone(current.Tags), slices.Clone(current.CodePaths)
	if in.Path != "" {
		doc.Path = in.Path
	}
	if in.Title != "" {
		doc.Title = in.Title
	}
	if in.Type != "" {
		doc.Type = in.Type
	}
	if in.Owner != "" {
		doc.Owner = in.Owner
	}
	if in.Tags != nil {
		doc.Tags = in.Tags
	}
	if in.Pinned != nil {
		doc.Pinned = *in.Pinned
	}
	if in.CodePaths != nil {
		doc.CodePaths = in.CodePaths
	}
	switch in.ReviewBy {
	case "":
	case NoReviewBy:
		doc.ReviewBy = ""
	default:
		doc.ReviewBy = in.ReviewBy
	}
	if in.Body != "" {
		doc.Body = in.Body
	}
	if err := domain.ValidateDocument(&doc); err != nil {
		return domain.Document{}, err
	}
	if sameContent(doc, current) {
		return domain.Document{}, domain.Invalidf(errmsg.UpdateChangesNothing)
	}
	return doc, nil
}

func sameContent(a, b domain.Document) bool {
	return a.Path == b.Path && a.Title == b.Title && a.Type == b.Type && a.Owner == b.Owner &&
		slices.Equal(a.Tags, b.Tags) && a.Pinned == b.Pinned && a.ReviewBy == b.ReviewBy && slices.Equal(a.CodePaths, b.CodePaths) &&
		strings.TrimRight(a.Body, "\n") == strings.TrimRight(b.Body, "\n")
}

func errStale(current domain.Document) error {
	return domain.Conflictf(errmsg.DocumentChanged,
		current.ID, current.Version)
}

// pathFree checks that no current document uses the path.
func (s *Service) pathFree(ctx context.Context, project domain.Project, path string) error {
	_, err := s.d.Index.DocumentByPath(ctx, project.ID, path)
	if err == nil {
		return domain.Conflictf(errmsg.PathTaken, path, project.Slug)
	}
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	return fmt.Errorf("check path: %w", err)
}

// ProposalView is a proposal with the current version of its document, for
// review.
type ProposalView struct {
	Proposal domain.Proposal
	// Current is the document as it is now, or nil for a create or a
	// document that no longer exists.
	Current *domain.Document
	// Proposer is who proposed the change. Reviewer is who approved or
	// rejected it, or nil while it is pending or after a withdrawal.
	Proposer domain.Person
	Reviewer *domain.Person
}

// GetProposal returns a proposal for review.
func (s *Service) GetProposal(ctx context.Context, p domain.Principal, id domain.ID) (ProposalView, error) {
	prop, project, err := s.loadProposal(ctx, p, id, domain.RoleReader)
	if err != nil {
		return ProposalView{}, err
	}
	view := ProposalView{Proposal: prop}
	if view.Proposer, err = s.person(ctx, prop.ProposedBy); err != nil {
		return ProposalView{}, err
	}
	if prop.ReviewedBy != nil {
		reviewer, err := s.person(ctx, *prop.ReviewedBy)
		if err != nil {
			return ProposalView{}, err
		}
		view.Reviewer = &reviewer
	}
	if prop.Kind != domain.ProposeCreate || prop.Status == domain.ProposalApproved {
		doc, err := s.d.Index.DocumentByID(ctx, project.ID, prop.Document.ID)
		switch {
		case err == nil:
			view.Current = &doc
		case !errors.Is(err, domain.ErrNotFound):
			return ProposalView{}, fmt.Errorf("read document: %w", err)
		}
	}
	if err := s.recordAgentRead(ctx, p, "proposal.read", project, "proposal", prop.ID.String(), 1); err != nil {
		return ProposalView{}, err
	}
	return view, nil
}

// person returns a user's name and email.
func (s *Service) person(ctx context.Context, id domain.ID) (domain.Person, error) {
	u, err := s.d.Users.UserByID(ctx, id)
	if err != nil {
		return domain.Person{}, fmt.Errorf("look up user %s: %w", id, err)
	}
	return domain.Person{Name: u.Name, Email: u.Email}, nil
}

const (
	defaultListLimit = 50
	maxListLimit     = 200
)

// ListProposals lists a project's proposals, newest first.
func (s *Service) ListProposals(ctx context.Context, p domain.Principal, projectSlug string, filter domain.ProposalFilter) ([]domain.Proposal, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return nil, err
	}
	if filter.Limit < 0 {
		return nil, domain.Invalidf(errmsg.LimitNegative)
	}
	filter.Limit = min(cmpOrInt(filter.Limit, defaultListLimit), maxListLimit)
	props, err := s.d.Proposals.ListProposals(ctx, project.ID, filter)
	if err != nil {
		return nil, err
	}
	if err := s.recordAgentRead(ctx, p, "proposal.list", project, "project", project.Slug, len(props)); err != nil {
		return nil, err
	}
	return props, nil
}

func cmpOrInt(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

// loadProposal loads a proposal of the caller's org and checks the caller's
// role in its project. A proposal in another org looks like it does not
// exist.
func (s *Service) loadProposal(ctx context.Context, p domain.Principal, id domain.ID, role domain.Role) (domain.Proposal, domain.Project, error) {
	prop, err := s.d.Proposals.ProposalByID(ctx, id)
	if err == nil && prop.OrgID != p.OrgID {
		err = domain.ErrNotFound
	}
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Proposal{}, domain.Project{}, domain.NotFoundf(errmsg.ProposalNotFound, id)
	}
	if err != nil {
		return domain.Proposal{}, domain.Project{}, fmt.Errorf("read proposal: %w", err)
	}
	project, err := s.d.Access.AuthorizeProject(ctx, p, prop.Document.Project, role)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Proposal{}, domain.Project{}, domain.NotFoundf(errmsg.ProposalNotFound, id)
		}
		return domain.Proposal{}, domain.Project{}, err
	}
	return prop, project, nil
}

// Approve commits a proposal to the knowledge history. It needs a human
// token with the approver role. Unless the project allows it, the proposer
// cannot approve their own change.
func (s *Service) Approve(ctx context.Context, p domain.Principal, id domain.ID, note string) (domain.Proposal, error) {
	const action = "proposal.approve"
	if !p.Human() {
		return domain.Proposal{}, s.d.Access.Deny(ctx, p, action, nil, "proposal", id.String(), access.ErrHumanOnly)
	}
	if len(note) > domain.MaxRationaleLen {
		return domain.Proposal{}, domain.Invalidf(errmsg.ReviewNoteTooLong, domain.MaxRationaleLen)
	}
	if err := domain.ValidateText("review note", note); err != nil {
		return domain.Proposal{}, err
	}
	prop, project, err := s.loadProposal(ctx, p, id, domain.RoleApprover)
	if err != nil {
		return domain.Proposal{}, err
	}
	if project.RequireDistinctApprover && prop.ProposedBy == p.UserID {
		return domain.Proposal{}, s.d.Access.Deny(ctx, p, action, &project.ID, "proposal", id.String(),
			domain.Forbiddenf(errmsg.SelfApproval))
	}

	unlock, err := s.d.Locker.Lock(ctx, lockKey(p.OrgID))
	if err != nil {
		return domain.Proposal{}, fmt.Errorf("wait for knowledge lock: %w", err)
	}
	defer unlock()

	// Bring records in step with the history first, so that a proposal
	// committed before a crash is not committed twice.
	if err := s.reconcileLocked(ctx, p.OrgID); err != nil {
		return domain.Proposal{}, err
	}
	prop, err = s.d.Proposals.ProposalByID(ctx, id)
	if err != nil {
		return domain.Proposal{}, fmt.Errorf("read proposal: %w", err)
	}
	if prop.Status != domain.ProposalPending {
		return domain.Proposal{}, domain.Conflictf(errmsg.ProposalNotPending, id, prop.Status)
	}

	head, err := s.d.Store.Head(ctx, p.OrgID)
	if err != nil {
		return domain.Proposal{}, fmt.Errorf("read knowledge head: %w", err)
	}
	docs, err := s.d.Store.Documents(ctx, p.OrgID, head)
	if err != nil {
		return domain.Proposal{}, fmt.Errorf("read knowledge: %w", err)
	}
	change, err := s.buildChange(ctx, p, prop, project, head, docs)
	if err != nil {
		return domain.Proposal{}, err
	}
	// Again here, for a proposal made before the hub looked, or while the
	// check was off. Approving writes the text into the history for good.
	unchanged := slices.ContainsFunc(docs, func(d domain.Document) bool {
		return d.ID == prop.Document.ID && strings.TrimRight(d.Body, "\n") == strings.TrimRight(prop.Document.Body, "\n")
	})
	if err := s.refuseSecrets(prop, unchanged); err != nil {
		return domain.Proposal{}, s.d.Access.Deny(ctx, p, action, &project.ID, "proposal", id.String(), err)
	}
	rev, err := s.d.Store.Commit(ctx, p.OrgID, change)
	if err != nil {
		return domain.Proposal{}, fmt.Errorf("commit proposal: %w", err)
	}

	decision := domain.ProposalDecision{
		Status: domain.ProposalApproved, ReviewedBy: &p.UserID, ReviewNote: note, CommitRevision: rev, At: change.At,
	}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.recordApproval(ctx, p, prop, decision, nil); err != nil {
			return err
		}
		return s.reindex(ctx, p.OrgID, rev)
	})
	if err != nil {
		// The change is in the history; the reconciler records it later.
		return domain.Proposal{}, fmt.Errorf("proposal %s was committed as %s but recording it failed; it will be reconciled: %w", id, rev, err)
	}
	s.d.Changed()
	prop.Status, prop.ReviewedBy, prop.ReviewNote, prop.CommitRevision, prop.DecidedAt = decision.Status, decision.ReviewedBy, note, rev, &decision.At
	s.notifyDecision(ctx, port.ProposalApproved, p, project, prop)
	return prop, nil
}

// buildChange checks the proposal against the current knowledge and turns
// it into a change to commit.
func (s *Service) buildChange(ctx context.Context, p domain.Principal, prop domain.Proposal, project domain.Project, head string, docs []domain.Document) (port.KnowledgeChange, error) {
	inProject := func(match func(domain.Document) bool) *domain.Document {
		i := slices.IndexFunc(docs, func(d domain.Document) bool { return d.Project == project.Slug && match(d) })
		if i < 0 {
			return nil
		}
		return &docs[i]
	}
	doc := prop.Document
	doc.Project = project.Slug
	if other := inProject(func(d domain.Document) bool { return d.Path == doc.Path && d.ID != doc.ID }); other != nil {
		return port.KnowledgeChange{}, domain.Conflictf(errmsg.PathTakenNow, doc.Path)
	}

	proposer, err := s.d.Users.UserByID(ctx, prop.ProposedBy)
	if err != nil {
		return port.KnowledgeChange{}, fmt.Errorf("look up proposer: %w", err)
	}
	approver, err := s.d.Users.UserByID(ctx, p.UserID)
	if err != nil {
		return port.KnowledgeChange{}, fmt.Errorf("look up approver: %w", err)
	}
	change := port.KnowledgeChange{
		Parent:     head,
		Author:     domain.Person{Name: proposer.Name, Email: proposer.Email},
		Committer:  domain.Person{Name: approver.Name, Email: approver.Email},
		At:         s.d.Clock.Now(),
		Subject:    fmt.Sprintf("%s %s/%s: %s", prop.Kind, project.Slug, doc.Path, doc.Title),
		Body:       prop.Rationale,
		ProposalID: prop.ID,
		ReviewerID: p.UserID,
	}

	current := inProject(func(d domain.Document) bool { return d.ID == doc.ID })
	switch prop.Kind {
	case domain.ProposeCreate:
		if slices.ContainsFunc(docs, func(d domain.Document) bool { return d.ID == doc.ID }) {
			return port.KnowledgeChange{}, domain.Conflictf(errmsg.DocumentExists, doc.ID)
		}
		change.Put = []domain.Document{doc}
	case domain.ProposeUpdate, domain.ProposeDelete:
		if current == nil {
			return port.KnowledgeChange{}, domain.Conflictf(errmsg.DocumentGone, doc.ID)
		}
		if current.Version != prop.BaseVersion || current.Path != prop.BasePath {
			return port.KnowledgeChange{}, errStale(*current)
		}
		if prop.Kind == domain.ProposeDelete {
			change.Remove = []port.DocumentPath{{Project: project.Slug, Path: current.Path}}
			break
		}
		change.Put = []domain.Document{doc}
		if doc.Path != current.Path {
			change.Remove = []port.DocumentPath{{Project: project.Slug, Path: current.Path}}
		}
	}
	return change, nil
}

// recordApproval marks a proposal approved, promotes its source note and
// writes the audit event. extra is added to the audit detail.
func (s *Service) recordApproval(ctx context.Context, p domain.Principal, prop domain.Proposal, d domain.ProposalDecision, extra map[string]string) error {
	if err := s.d.Proposals.DecideProposal(ctx, prop.ID, d); err != nil {
		return fmt.Errorf("record approval: %w", err)
	}
	if err := s.clearFlag(ctx, prop); err != nil {
		return err
	}
	promoted := slices.Clone(prop.MoreNoteIDs)
	if prop.SourceNoteID != nil {
		promoted = append(promoted, *prop.SourceNoteID)
	}
	for _, id := range promoted {
		err := s.d.Notes.SetNoteStatus(ctx, id, domain.NotePromoted, p.UserID, d.At)
		// A note dismissed meanwhile stays dismissed.
		if err != nil && !errors.Is(err, domain.ErrConflict) && !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("promote note: %w", err)
		}
	}
	detail := map[string]string{"commit": d.CommitRevision, "kind": string(prop.Kind), "document": prop.Document.ID.String()}
	for k, v := range extra {
		detail[k] = v
	}
	return s.d.Access.Record(ctx, p, "proposal.approve", &prop.ProjectID, "proposal", prop.ID.String(), detail)
}

// Reject closes a proposal without changing knowledge. It needs a human
// token with the approver role and a reason.
func (s *Service) Reject(ctx context.Context, p domain.Principal, id domain.ID, reason string) (domain.Proposal, error) {
	const action = "proposal.reject"
	if !p.Human() {
		return domain.Proposal{}, s.d.Access.Deny(ctx, p, action, nil, "proposal", id.String(), access.ErrHumanOnly)
	}
	if strings.TrimSpace(reason) == "" {
		return domain.Proposal{}, domain.Invalidf(errmsg.RejectNeedsReason)
	}
	if len(reason) > domain.MaxRationaleLen {
		return domain.Proposal{}, domain.Invalidf(errmsg.ReasonTooLong, domain.MaxRationaleLen)
	}
	if err := domain.ValidateText("reason", reason); err != nil {
		return domain.Proposal{}, err
	}
	prop, project, err := s.loadProposal(ctx, p, id, domain.RoleApprover)
	if err != nil {
		return domain.Proposal{}, err
	}
	return s.close(ctx, p, prop, project, action, domain.ProposalRejected, reason)
}

// Withdraw closes the caller's own pending proposal. It needs a human
// token, or the very token that made the proposal: an agent may take back
// what it proposed, but not what its person or their other agents did.
func (s *Service) Withdraw(ctx context.Context, p domain.Principal, id domain.ID) (domain.Proposal, error) {
	prop, project, err := s.loadProposal(ctx, p, id, domain.RoleReader)
	if err != nil {
		return domain.Proposal{}, err
	}
	if prop.ProposedBy != p.UserID {
		return domain.Proposal{}, s.d.Access.Deny(ctx, p, "proposal.withdraw", &project.ID, "proposal", id.String(),
			domain.Forbiddenf(errmsg.ProposerOnly))
	}
	if !p.Human() && prop.ProposedTokenID != p.TokenID {
		return domain.Proposal{}, s.d.Access.Deny(ctx, p, "proposal.withdraw", &project.ID, "proposal", id.String(),
			domain.Forbiddenf(errmsg.WithdrawOtherToken))
	}
	return s.close(ctx, p, prop, project, "proposal.withdraw", domain.ProposalWithdrawn, "")
}

// close records a rejection or withdrawal. It takes the knowledge lock so
// that it cannot interleave with an approval of the same proposal.
func (s *Service) close(ctx context.Context, p domain.Principal, prop domain.Proposal, project domain.Project, action string, status domain.ProposalStatus, note string) (domain.Proposal, error) {
	unlock, err := s.d.Locker.Lock(ctx, lockKey(p.OrgID))
	if err != nil {
		return domain.Proposal{}, fmt.Errorf("wait for knowledge lock: %w", err)
	}
	defer unlock()
	if err := s.reconcileLocked(ctx, p.OrgID); err != nil {
		return domain.Proposal{}, err
	}
	d := domain.ProposalDecision{Status: status, ReviewedBy: &p.UserID, ReviewNote: note, At: s.d.Clock.Now()}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Proposals.DecideProposal(ctx, prop.ID, d); err != nil {
			return err
		}
		return s.d.Access.Record(ctx, p, action, &project.ID, "proposal", prop.ID.String(), nil)
	})
	if err != nil {
		return domain.Proposal{}, err
	}
	prop.Status, prop.ReviewedBy, prop.ReviewNote, prop.DecidedAt = status, d.ReviewedBy, note, &d.At
	kind := port.ProposalRejected
	if status == domain.ProposalWithdrawn {
		kind = port.ProposalWithdrawn
	}
	s.notifyDecision(ctx, kind, p, project, prop)
	return prop, nil
}

// --- deleting a project ---

// DeletedProject is what DeleteProject removed.
type DeletedProject struct {
	Project domain.Project
	// Documents is how many approved documents the project had.
	Documents int
	// Purged reports that the history no longer holds them either.
	Purged bool
}

// DeleteProject deletes a project and everything in it: a commit removes
// its documents from the knowledge (earlier revisions in the history keep
// them), and its proposals, notes, members, and the tokens and invites
// limited to it are deleted. The audit log keeps the project's events.
// It needs an org admin with a human token not limited to one project.
//
// With purge, the history is written again without the project's
// documents, for content that must not be kept, such as a secret or
// something a person asked to have erased. That also removes what an
// earlier project with the same slug left in the history. Every revision
// from the first that held such a document gets a new name, so citations
// of those revisions, in any project, stop resolving.
func (s *Service) DeleteProject(ctx context.Context, p domain.Principal, projectSlug string, purge bool) (DeletedProject, error) {
	const action = "project.delete"
	if _, err := s.d.Access.AuthorizeOrgWide(ctx, p, action, projectSlug); err != nil {
		return DeletedProject{}, err
	}

	unlock, err := s.d.Locker.Lock(ctx, lockKey(p.OrgID))
	if err != nil {
		return DeletedProject{}, fmt.Errorf("wait for knowledge lock: %w", err)
	}
	defer unlock()
	if err := s.reconcileLocked(ctx, p.OrgID); err != nil {
		return DeletedProject{}, err
	}
	if err := s.d.Access.RequireRecentSignIn(ctx, p, action, nil, "project", projectSlug); err != nil {
		return DeletedProject{}, err
	}
	// Look again under the lock, in case it was deleted meanwhile.
	project, err := s.d.Access.AuthorizeOrgWide(ctx, p, action, projectSlug)
	if err != nil {
		return DeletedProject{}, err
	}

	head, err := s.d.Store.Head(ctx, p.OrgID)
	if err != nil {
		return DeletedProject{}, fmt.Errorf("read knowledge head: %w", err)
	}
	docs, err := s.d.Store.Documents(ctx, p.OrgID, head)
	if err != nil {
		return DeletedProject{}, fmt.Errorf("read knowledge: %w", err)
	}
	var remove []port.DocumentPath
	for _, d := range docs {
		if d.Project == project.Slug {
			remove = append(remove, port.DocumentPath{Project: project.Slug, Path: d.Path})
		}
	}
	// Remove the documents from the knowledge first: if the hub stops
	// before the records are deleted, deleting the project again finishes
	// the job, and a new project with the same slug never sees them.
	rev := head
	switch {
	case purge:
		// Purging again after a stop finishes the job too.
		if rev, err = s.d.Store.Purge(ctx, p.OrgID, project.Slug); err != nil {
			return DeletedProject{}, fmt.Errorf("purge the project's documents: %w", err)
		}
	case len(remove) > 0:
		me, err := s.person(ctx, p.UserID)
		if err != nil {
			return DeletedProject{}, err
		}
		rev, err = s.d.Store.Commit(ctx, p.OrgID, port.KnowledgeChange{
			Parent: head, Remove: remove, Author: me, Committer: me, At: s.d.Clock.Now(),
			Subject: fmt.Sprintf("Delete project %s", project.Slug),
		})
		if err != nil {
			return DeletedProject{}, fmt.Errorf("remove the project's documents: %w", err)
		}
	}

	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Projects.DeleteProject(ctx, project.ID); err != nil {
			return fmt.Errorf("delete project: %w", err)
		}
		if rev != head {
			if purge {
				// The other projects' approvals are in commits with new names.
				commits, err := s.d.Store.Log(ctx, p.OrgID, "")
				if err != nil {
					return fmt.Errorf("read knowledge log: %w", err)
				}
				if err := s.renameRevisions(ctx, p.OrgID, commits); err != nil {
					return err
				}
			}
			if err := s.reindex(ctx, p.OrgID, rev); err != nil {
				return err
			}
		}
		return s.d.Access.Record(ctx, p, action, &project.ID, "project", project.Slug,
			map[string]string{"documents": strconv.Itoa(len(remove)), "commit": rev, "purged": strconv.FormatBool(purge)})
	})
	if err != nil {
		return DeletedProject{}, err
	}
	s.d.Changed()
	return DeletedProject{Project: project, Documents: len(remove), Purged: purge}, nil
}

// renameRevisions gives each approved proposal the revision its commit has
// now. A purge writes the history again, which renames commits; the
// proposal each one names says which is which.
func (s *Service) renameRevisions(ctx context.Context, orgID domain.ID, commits []domain.KnowledgeCommit) error {
	for _, c := range commits {
		if c.ProposalID == nil {
			continue
		}
		prop, err := s.d.Proposals.ProposalByID(ctx, *c.ProposalID)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read proposal: %w", err)
		}
		if prop.OrgID != orgID || prop.Status != domain.ProposalApproved || prop.CommitRevision == c.Revision {
			continue
		}
		if err := s.d.Proposals.SetProposalRevision(ctx, prop.ID, c.Revision); err != nil {
			return fmt.Errorf("rename the revision of proposal %s: %w", prop.ID, err)
		}
	}
	return nil
}

// --- reconciliation ---

// ReconcileAll brings every org's records and index in step with its
// knowledge history. The hub runs it at startup and periodically.
func (s *Service) ReconcileAll(ctx context.Context) error {
	orgs, err := s.d.Orgs.ListOrgs(ctx)
	if err != nil {
		return fmt.Errorf("list orgs: %w", err)
	}
	var errs []error
	for _, org := range orgs {
		if err := s.Reconcile(ctx, org.ID); err != nil {
			errs = append(errs, fmt.Errorf("org %s: %w", org.Slug, err))
		}
	}
	return errors.Join(errs...)
}

// Reconcile brings one org's records and index in step with its history.
func (s *Service) Reconcile(ctx context.Context, orgID domain.ID) error {
	unlock, err := s.d.Locker.Lock(ctx, lockKey(orgID))
	if err != nil {
		return fmt.Errorf("wait for knowledge lock: %w", err)
	}
	defer unlock()
	return s.reconcileLocked(ctx, orgID)
}

// reconcileLocked does the work of Reconcile. The caller holds the lock.
//
// Every approval commit names its proposal. Any such proposal still
// pending was committed but not recorded, for example because the hub
// stopped in between, so it is recorded now. Then the index is rebuilt
// from the head.
func (s *Service) reconcileLocked(ctx context.Context, orgID domain.ID) error {
	head, err := s.d.Store.Head(ctx, orgID)
	if err != nil {
		return fmt.Errorf("read knowledge head: %w", err)
	}
	indexed, err := s.d.Index.IndexedRevision(ctx, orgID)
	if err != nil {
		return fmt.Errorf("read index revision: %w", err)
	}
	if head == indexed {
		return nil
	}
	commits, err := s.d.Store.Log(ctx, orgID, indexed)
	if err != nil {
		return fmt.Errorf("read knowledge log: %w", err)
	}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		for _, c := range commits {
			if c.ProposalID == nil {
				continue
			}
			prop, err := s.d.Proposals.ProposalByID(ctx, *c.ProposalID)
			if errors.Is(err, domain.ErrNotFound) || (err == nil && prop.OrgID != orgID) {
				s.d.Logger.WarnContext(ctx, "knowledge commit names an unknown proposal",
					"org", orgID, "commit", c.Revision, "proposal", *c.ProposalID)
				continue
			}
			if err != nil {
				return fmt.Errorf("read proposal: %w", err)
			}
			switch prop.Status {
			case domain.ProposalApproved:
				// A purge that stopped before its records were updated
				// left the commit under a new name.
				if prop.CommitRevision != c.Revision {
					if err := s.d.Proposals.SetProposalRevision(ctx, prop.ID, c.Revision); err != nil {
						return fmt.Errorf("rename the revision of proposal %s: %w", prop.ID, err)
					}
				}
				continue
			case domain.ProposalPending:
			default:
				s.d.Logger.ErrorContext(ctx, "knowledge commit names a proposal that was not approved",
					"org", orgID, "commit", c.Revision, "proposal", prop.ID, "status", prop.Status)
				continue
			}
			var reviewer domain.ID
			if c.ReviewerID != nil {
				reviewer = *c.ReviewerID
			}
			actor := domain.Principal{UserID: reviewer, OrgID: orgID, TokenKind: domain.TokenHuman}
			d := domain.ProposalDecision{
				Status: domain.ProposalApproved, ReviewedBy: c.ReviewerID, CommitRevision: c.Revision, At: c.At,
			}
			if err := s.recordApproval(ctx, actor, prop, d, map[string]string{"recovered": "true"}); err != nil {
				return err
			}
			s.d.Logger.InfoContext(ctx, "recorded an approval found in the knowledge history",
				"org", orgID, "proposal", prop.ID, "commit", c.Revision)
		}
		return s.reindex(ctx, orgID, head)
	})
	if err != nil {
		return err
	}
	s.d.Changed()
	return nil
}

// reindex rebuilds the org's search index from the knowledge at revision.
func (s *Service) reindex(ctx context.Context, orgID domain.ID, revision string) error {
	docs, err := s.d.Store.Documents(ctx, orgID, revision)
	if err != nil {
		return fmt.Errorf("read knowledge: %w", err)
	}
	projects, err := s.d.Projects.ProjectsByOrg(ctx, orgID)
	if err != nil {
		return fmt.Errorf("list projects: %w", err)
	}
	ids := map[string]domain.ID{}
	for _, project := range projects {
		ids[project.Slug] = project.ID
	}
	indexed := make([]port.IndexedDocument, 0, len(docs))
	for _, doc := range docs {
		projectID, ok := ids[doc.Project]
		if !ok {
			s.d.Logger.WarnContext(ctx, "knowledge has a document for an unknown project; not indexing it",
				"org", orgID, "project", doc.Project, "path", doc.Path)
			continue
		}
		indexed = append(indexed, port.IndexedDocument{Document: doc, ProjectID: projectID, Chunks: domain.ChunkDocument(doc.Body)})
	}
	if err := s.d.Index.ReplaceDocuments(ctx, orgID, revision, indexed); err != nil {
		return fmt.Errorf("replace index: %w", err)
	}
	return nil
}

// refuseSecrets refuses a proposal whose text looks as if it holds a
// credential. sameBody says that the document's text is the one already
// approved, which is then not looked at again: a document must stay
// changeable in its other fields even when the check dislikes its text.
func (s *Service) refuseSecrets(prop domain.Proposal, sameBody bool) error {
	if s.d.AllowSecrets {
		return nil
	}
	if err := domain.RefuseSecrets("rationale", prop.Rationale); err != nil {
		return err
	}
	// A deletion brings no title or text of its own, only its reason.
	if prop.Kind == domain.ProposeDelete {
		return nil
	}
	if err := domain.RefuseSecrets("title", prop.Document.Title); err != nil {
		return err
	}
	if sameBody {
		return nil
	}
	return domain.RefuseSecrets("text of the document", prop.Document.Body)
}
