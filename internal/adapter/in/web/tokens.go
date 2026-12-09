package web

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

type tokenRow struct {
	Token   domain.Token
	Project string
	// Current marks the session the person is looking at the page with.
	Current bool
}

type tokensData struct {
	// Agents and Sessions are the tokens in use; Past, the latest that
	// were revoked or have expired.
	Agents, Sessions, Past []tokenRow
	Projects               []domain.Project
	Lifetimes              []int
	Error                  string
	Done                   string
	// Label, Project and Days are what was typed, to show again after an error.
	Label, Project string
	Days           int
	// Secret is a token that was just made. It is shown this once.
	Secret  string
	Created *domain.Token
	// MCPURL is the address agents connect to.
	MCPURL string
}

// tokenLifetimes are the lifetimes offered for a new agent token, in days;
// 0 is no expiry.
var tokenLifetimes = []int{30, 90, 365, 0}

// maxPastTokens bounds the revoked and expired tokens listed.
const maxPastTokens = 20

func (s *server) handleTokens(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	done := ""
	if r.URL.Query().Get("done") == "revoke" {
		done = "Revoked. Whatever used that token can no longer reach the hub."
	}
	s.showTokens(w, r, p, http.StatusOK, tokensData{Done: done, Days: 90})
}

// showTokens renders the person's tokens, with data's message, error or
// new secret.
func (s *server) showTokens(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, data tokensData) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	tokens, err := s.access.ListUserTokens(ctx, p, p.UserID)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	if data.Projects, err = s.access.ListProjects(ctx, p); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	slugs := make(map[domain.ID]string, len(data.Projects))
	for _, project := range data.Projects {
		slugs[project.ID] = project.Slug
	}
	slices.SortFunc(tokens, func(a, b domain.Token) int { return b.ID.Compare(a.ID) })
	now := time.Now()
	for _, t := range tokens {
		row := tokenRow{Token: t, Current: t.ID == p.TokenID}
		if t.ProjectID != nil {
			row.Project = slugs[*t.ProjectID]
		}
		switch {
		case !t.Usable(now):
			if len(data.Past) < maxPastTokens {
				data.Past = append(data.Past, row)
			}
		case t.Kind == domain.TokenAgent:
			data.Agents = append(data.Agents, row)
		default:
			data.Sessions = append(data.Sessions, row)
		}
	}
	data.Lifetimes = tokenLifetimes
	data.MCPURL = s.hubURL(r) + "/mcp"
	s.render(w, r, status, "tokens", &me, data)
}

// handleCreateToken makes an agent token for the person and shows its
// secret once. The page makes agent tokens only: a human token can issue
// others and approve, and belongs to a sign-in.
func (s *server) handleCreateToken(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return
	}
	data := tokensData{Label: strings.TrimSpace(r.PostFormValue("label")), Project: r.PostFormValue("project")}
	days, err := strconv.Atoi(r.PostFormValue("days"))
	if err != nil || !slices.Contains(tokenLifetimes, days) {
		data.Days, data.Error = 90, errmsg.WebLifetimeInvalid
		s.showTokens(w, r, p, http.StatusBadRequest, data)
		return
	}
	data.Days = days
	token, secret, err := s.access.IssueToken(r.Context(), p, access.IssueTokenInput{
		Kind: domain.TokenAgent, Label: data.Label, ProjectSlug: data.Project, TTL: time.Duration(days) * 24 * time.Hour,
	})
	if err != nil {
		data.Error = s.message(r, err)
		s.showTokens(w, r, p, httpStatus(err), data)
		return
	}
	// Shown in this response only, which is never cached; a redirect
	// would have to carry the secret in an address.
	s.showTokens(w, r, p, http.StatusOK, tokensData{Secret: secret, Created: &token, Days: 90})
}

// handleSignOutEverywhere ends every web page session of the person, this
// one included. CLI logins and agents go on working.
func (s *server) handleSignOutEverywhere(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	tokens, err := s.access.ListUserTokens(ctx, p, p.UserID)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	now := time.Now()
	// This session last: it is what allows revoking the others.
	slices.SortStableFunc(tokens, func(a, b domain.Token) int { return btoi(a.ID == p.TokenID) - btoi(b.ID == p.TokenID) })
	for _, t := range tokens {
		if !t.Session || !t.Usable(now) {
			continue
		}
		if err := s.access.RevokeToken(ctx, p, t.ID); err != nil {
			s.renderError(w, r, nil, err)
			return
		}
	}
	s.clearCookie(w, r)
	http.Redirect(w, r, "/web/signin", http.StatusSeeOther)
}

func (s *server) handleRevokeToken(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	id, err := domain.ParseID(r.PathValue("id"))
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	// Signing out ends the session one is using.
	if id == p.TokenID {
		s.showTokens(w, r, p, http.StatusBadRequest, tokensData{Error: errmsg.WebRevokeOwnSession, Days: 90})
		return
	}
	// The page is for one's own tokens, also for an org admin.
	tokens, err := s.access.ListUserTokens(r.Context(), p, p.UserID)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	if !slices.ContainsFunc(tokens, func(t domain.Token) bool { return t.ID == id }) {
		s.renderError(w, r, nil, domain.NotFoundf(errmsg.WebPageNotFound))
		return
	}
	if err := s.access.RevokeToken(r.Context(), p, id); err != nil {
		s.showTokens(w, r, p, httpStatus(err), tokensData{Error: s.message(r, err), Days: 90})
		return
	}
	http.Redirect(w, r, "/web/tokens?done=revoke", http.StatusSeeOther)
}

// hubURL is the address people and agents reach the hub at: the
// configured one, or else the one this request came to.
func (s *server) hubURL(r *http.Request) string {
	if s.publicURL != "" {
		return strings.TrimRight(s.publicURL, "/")
	}
	scheme := "http"
	if s.secureRequest(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
