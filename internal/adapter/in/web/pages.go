package web

import (
	"cmp"
	"net/http"
	"slices"
	"strings"

	"github.com/manab-pr/dolphin/internal/adapter/in/review"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// --- signing in and out ---

type signInData struct {
	Code, Next, Error string
	// SSO offers single sign-on.
	SSO bool
}

func (s *server) handleSignInPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// The code is not used here: link checkers and previews open links,
	// and must not use a one-time code up. The person presses Continue.
	s.render(w, r, http.StatusOK, "signin", nil, signInData{
		Code: q.Get("code"), Next: localPath(cmp.Or(q.Get("next"), homePath)), SSO: s.access.SSOEnabled(),
	})
}

func (s *server) handleSignIn(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return
	}
	s.signIn(w, r, strings.TrimSpace(r.PostFormValue("code")), localPath(r.PostFormValue("next")))
}

func (s *server) handleSignOut(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := s.access.RevokeToken(r.Context(), p, p.TokenID); err != nil {
		s.log.WarnContext(r.Context(), "could not revoke a web session on sign-out", "error", err)
	}
	s.clearCookie(w, r)
	http.Redirect(w, r, "/web/signin", http.StatusSeeOther)
}

// --- proposals ---

type proposalRow struct {
	Proposal domain.Proposal
	Project  string
	Proposer string
}

type proposalsData struct {
	Status   string
	Project  string
	Projects []domain.Project
	Rows     []proposalRow
	Statuses []string
	// Mine lists only the person's own proposals.
	Mine bool
}

// maxPerProject bounds the proposals listed for each project.
const maxPerProject = 100

func (s *server) handleProposals(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	data := proposalsData{
		Status:   cmp.Or(r.URL.Query().Get("status"), string(domain.ProposalPending)),
		Project:  r.URL.Query().Get("project"),
		Mine:     r.URL.Query().Get("by") == "me",
		Statuses: []string{"pending", "approved", "rejected", "withdrawn", "all"},
	}
	if !slices.Contains(data.Statuses, data.Status) {
		s.renderError(w, r, &me, domain.Invalidf(errmsg.WebStatusInvalid, data.Status))
		return
	}
	filter := domain.ProposalFilter{Limit: maxPerProject}
	if data.Status != "all" {
		filter.Status = domain.ProposalStatus(data.Status)
	}
	if data.Projects, err = s.access.ListProjects(ctx, p); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	names, err := s.names(r, p)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	for _, project := range data.Projects {
		if data.Project != "" && project.Slug != data.Project {
			continue
		}
		props, err := s.knowledge.ListProposals(ctx, p, project.Slug, filter)
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		for _, prop := range props {
			if data.Mine && prop.ProposedBy != p.UserID {
				continue
			}
			data.Rows = append(data.Rows, proposalRow{Proposal: prop, Project: project.Slug, Proposer: cmp.Or(names[prop.ProposedBy], "unknown")})
		}
	}
	slices.SortFunc(data.Rows, func(a, b proposalRow) int { return b.Proposal.ID.Compare(a.Proposal.ID) })
	s.render(w, r, http.StatusOK, "proposals", &me, data)
}

// names maps the org's user IDs to their names.
func (s *server) names(r *http.Request, p domain.Principal) (map[domain.ID]string, error) {
	users, err := s.access.ListUsers(r.Context(), p)
	if err != nil {
		return nil, err
	}
	names := make(map[domain.ID]string, len(users))
	for _, u := range users {
		names[u.ID] = u.Name
	}
	return names, nil
}

type diffLine struct {
	Class, Text string
}

type proposalData struct {
	View    knowledge.ProposalView
	Diff    []diffLine
	Mine    bool
	Done    string
	Error   string
	Note    string
	Reason  string
	Pending bool
}

func (s *server) handleProposal(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	s.showProposal(w, r, p, http.StatusOK, proposalData{Done: doneMessage(r.URL.Query().Get("done"))})
}

// showProposal renders a proposal, with data's message or error.
func (s *server) showProposal(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, data proposalData) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	id, err := domain.ParseID(r.PathValue("id"))
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	if data.View, err = s.knowledge.GetProposal(ctx, p, id); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	data.Diff = diffLines(review.ProposalDiff(data.View))
	data.Mine = data.View.Proposal.ProposedBy == p.UserID
	data.Pending = data.View.Proposal.Status == domain.ProposalPending
	s.render(w, r, status, "proposal", &me, data)
}

func (s *server) handleDecide(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	id, err := domain.ParseID(r.PathValue("id"))
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return
	}
	decision := r.PathValue("decision")
	note, reason := r.PostFormValue("note"), r.PostFormValue("reason")
	switch decision {
	case "approve":
		_, err = s.knowledge.Approve(ctx, p, id, strings.TrimSpace(note))
	case "reject":
		_, err = s.knowledge.Reject(ctx, p, id, strings.TrimSpace(reason))
	case "withdraw":
		_, err = s.knowledge.Withdraw(ctx, p, id)
	default:
		s.renderError(w, r, nil, domain.NotFoundf(errmsg.WebPageNotFound))
		return
	}
	if err != nil {
		// Show the proposal again with the refusal, keeping what was typed.
		s.showProposal(w, r, p, httpStatus(err), proposalData{Error: s.message(r, err), Note: note, Reason: reason})
		return
	}
	http.Redirect(w, r, "/web/proposals/"+id.String()+"?done="+decision, http.StatusSeeOther) //nolint:gosec // a path on this page, built from a parsed id and a fixed word
}

func doneMessage(decision string) string {
	switch decision {
	case "approve":
		return "Approved. The document is now canonical."
	case "reject":
		return "Rejected."
	case "withdraw":
		return "Withdrawn."
	case "propose":
		return "Proposed. It becomes part of the knowledge when an approver approves it."
	}
	return ""
}

// diffLines classifies a unified diff's lines for display.
func diffLines(diff string) []diffLine {
	lines := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	out := make([]diffLine, 0, len(lines))
	for _, l := range lines {
		class := "ctx"
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
			class = "file"
		case strings.HasPrefix(l, "@@"):
			class = "hunk"
		case strings.HasPrefix(l, "+"):
			class = "add"
		case strings.HasPrefix(l, "-"):
			class = "del"
		}
		out = append(out, diffLine{Class: class, Text: l})
	}
	return out
}
