package web

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// --- home ---

type projectCard struct {
	Project   domain.Project
	Documents int
	// Pending is how many proposals wait for a decision.
	Pending int
	// OldNotes, Overdue and Flagged are what else waits: active notes
	// older than oldNoteAge, documents past their review date, and
	// documents whose code changed.
	OldNotes, Overdue, Flagged int
}

// oldNoteAge is how old a note is before the home page counts it as
// waiting. It is the digest's default.
const oldNoteAge = 14 * 24 * time.Hour

type homeData struct {
	Projects []projectCard
	// Waiting is how many proposals by others wait for a decision; Mine,
	// how many of the person's own do.
	Waiting, Mine int
	OrgAdmin      bool
	// NoProject is how many people wait for an org admin to add them to
	// a project.
	NoProject int
	// Agents is how many agent tokens of the person's are in use.
	Agents int
	// OtherSessions is how many other browsers the person is signed in
	// with.
	OtherSessions int
}

func (s *server) handleHome(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	data := homeData{OrgAdmin: p.OrgAdmin}
	projects, err := s.access.ListProjects(ctx, p)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	waits, err := s.knowledge.Pending(ctx, p, oldNoteAge)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	for _, project := range projects {
		docs, _, err := s.knowledge.ListDocuments(ctx, p, project.Slug, domain.DocumentFilter{})
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		pending, err := s.knowledge.ListProposals(ctx, p, project.Slug,
			domain.ProposalFilter{Status: domain.ProposalPending, Limit: maxPerProject})
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		for _, prop := range pending {
			if prop.ProposedBy == p.UserID {
				data.Mine++
			} else {
				data.Waiting++
			}
		}
		wait := waits[project.Slug]
		data.Projects = append(data.Projects, projectCard{
			Project: project, Documents: len(docs), Pending: len(pending),
			OldNotes: wait.Notes, Overdue: wait.Overdue, Flagged: wait.Flagged,
		})
	}
	if p.OrgWide() {
		users, err := s.access.ListUsers(ctx, p)
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		waiting, err := s.waiting(r, p, users, projects)
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		data.NoProject = len(waiting)
	}
	tokens, err := s.access.ListUserTokens(ctx, p, p.UserID)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	now := time.Now()
	for _, t := range tokens {
		switch {
		case !t.Usable(now):
		case t.Kind == domain.TokenAgent:
			data.Agents++
		case t.Session && t.ID != p.TokenID:
			data.OtherSessions++
		}
	}
	s.render(w, r, http.StatusOK, "home", &me, data)
}

// --- a project's documents ---

type docGroup struct {
	Type domain.DocType
	Docs []domain.Document
}

type projectData struct {
	Project domain.Project
	Groups  []docGroup
	Count   int
	// Query is what was searched for, and Hits what it found.
	Query    string
	Searched bool
	Hits     []port.ChunkHit
	// CanSearch is false on a hub without a search service.
	CanSearch bool
}

// docTypes is the order documents are listed in.
var docTypes = []domain.DocType{
	domain.DocArchitecture, domain.DocDecision, domain.DocConvention, domain.DocRunbook, domain.DocReference,
}

// maxSearchHits bounds a search's results on the page.
const maxSearchHits = 20

func (s *server) handleProject(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	project, err := s.access.AuthorizeProject(ctx, p, r.PathValue("project"), domain.RoleReader)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	data := projectData{Project: project, Query: strings.TrimSpace(r.URL.Query().Get("q")), CanSearch: s.assembly != nil}
	if data.Query != "" && s.assembly != nil {
		res, err := s.assembly.Search(ctx, p, project.Slug, data.Query, maxSearchHits, false)
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		data.Searched, data.Hits = true, res.Sections
		s.render(w, r, http.StatusOK, "project", &me, data)
		return
	}
	docs, _, err := s.knowledge.ListDocuments(ctx, p, project.Slug, domain.DocumentFilter{})
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	data.Count = len(docs)
	// Pinned documents first: they are what every agent is given.
	slices.SortStableFunc(docs, func(a, b domain.Document) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Path, b.Path)
	})
	for _, t := range docTypes {
		group := docGroup{Type: t}
		for _, d := range docs {
			if d.Type == t {
				group.Docs = append(group.Docs, d)
			}
		}
		if len(group.Docs) > 0 {
			data.Groups = append(data.Groups, group)
		}
	}
	s.render(w, r, http.StatusOK, "project", &me, data)
}

// --- one document ---

type documentData struct {
	View    knowledge.DocumentView
	Blocks  []block
	History []historyRow
	// Overdue: the document is past its review-by day.
	Overdue bool
	Done    string
}

type historyRow struct {
	Proposal domain.Proposal
	Proposer string
	Reviewer string
}

func (s *server) handleDocument(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	project := r.PathValue("project")
	var data documentData
	if r.URL.Query().Get("done") == "reviewed" {
		data.Done = "Marked as still right."
	}
	if data.View, err = s.knowledge.GetDocument(ctx, p, project, knowledge.DocumentRef{Path: r.PathValue("path")}, ""); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	data.Blocks = blocks(data.View.Document.Body)
	if by := data.View.Document.ReviewBy; by != "" {
		data.Overdue = by < time.Now().UTC().Format(time.DateOnly)
	}
	// The page already shows the title; a document that opens with it
	// would say it twice.
	if len(data.Blocks) > 0 && data.Blocks[0].Kind == "h" && data.Blocks[0].Text == data.View.Document.Title {
		data.Blocks = data.Blocks[1:]
	}
	history, err := s.knowledge.History(ctx, p, project, data.View.Document.ID)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	names, err := s.names(r, p)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	// Newest change first.
	for _, prop := range slices.Backward(history) {
		row := historyRow{Proposal: prop, Proposer: cmp.Or(names[prop.ProposedBy], "unknown")}
		if prop.ReviewedBy != nil {
			row.Reviewer = cmp.Or(names[*prop.ReviewedBy], "unknown")
		}
		data.History = append(data.History, row)
	}
	s.render(w, r, http.StatusOK, "document", &me, data)
}

// handleReviewed says a flagged document is still right. The use case
// lets approvers only.
func (s *server) handleReviewed(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return
	}
	doc, err := s.knowledge.MarkReviewed(r.Context(), p, r.PathValue("project"), knowledge.DocumentRef{Path: r.PostFormValue("doc")})
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	http.Redirect(w, r, "/web/projects/"+doc.Project+"/docs/"+doc.Path+"?done=reviewed", http.StatusSeeOther) //nolint:gosec // both come from the document just read
}
