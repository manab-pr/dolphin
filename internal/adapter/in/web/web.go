// Package web serves the hub's web page, where people read the knowledge,
// review proposals and manage their agents in a browser.
//
// Pages are rendered on the server and need no JavaScript. A person signs
// in with a one-time code from `dolphin web`, an invite code, or single
// sign-on, and gets a human token kept in an HttpOnly cookie. Forms are protected
// against cross-site requests, and the Content-Security-Policy allows
// nothing but the page's own style sheet.
package web

import (
	"cmp"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Deps are what the web page needs.
type Deps struct {
	Access    *access.Service
	Knowledge *knowledge.Service
	// Assembly searches the knowledge. Without it the page has no search.
	Assembly *assembly.Service
	// Notes lists, adds and dismisses notes.
	Notes  *note.Service
	Logger *slog.Logger
	// PublicURL is the address people reach the hub at, shown where the
	// page tells how to connect an agent. Empty means the request's own.
	PublicURL string
	// SessionTTL is how long a session lasts at most, and SessionIdle how
	// long it may go unused. Zero means access.WebSessionTTL and
	// access.WebSessionIdle; a negative SessionIdle means no idle limit.
	SessionTTL, SessionIdle time.Duration
	// SecureCookies marks the session cookie Secure even on a plain HTTP
	// request, for a hub behind a proxy that ends HTTPS.
	SecureCookies bool
}

type server struct {
	access    *access.Service
	knowledge *knowledge.Service
	assembly  *assembly.Service
	notes     *note.Service
	log       *slog.Logger
	publicURL string
	// sessionTTL and sessionIdle bound a session; a zero sessionIdle
	// means no idle limit.
	sessionTTL, sessionIdle time.Duration
	secure                  bool
	pages                   map[string]*template.Template
	sso                     *ssoAttempts
}

// NewHandler returns the web page, to be served at /web/.
func NewHandler(d Deps) http.Handler {
	s := &server{access: d.Access, knowledge: d.Knowledge, assembly: d.Assembly, notes: d.Notes, log: d.Logger,
		publicURL: d.PublicURL, secure: d.SecureCookies, pages: parsePages(),
		sso: &ssoAttempts{m: map[string]pendingSSO{}}}
	s.sessionTTL = cmp.Or(d.SessionTTL, access.WebSessionTTL)
	s.sessionIdle = max(cmp.Or(d.SessionIdle, access.WebSessionIdle), 0)
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /web/static/", http.StripPrefix("/web/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /web/{$}", s.signedIn(s.handleHome))
	mux.HandleFunc("GET /web/projects/{project}", s.signedIn(s.handleProject))
	mux.HandleFunc("GET /web/projects/{project}/docs/{path...}", s.signedIn(s.handleDocument))
	mux.HandleFunc("GET /web/projects/{project}/notes", s.signedIn(s.handleNotes))
	mux.HandleFunc("POST /web/projects/{project}/notes", s.signedIn(s.handleAddNote))
	mux.HandleFunc("POST /web/projects/{project}/notes/{id}/dismiss", s.signedIn(s.handleDismissNote))
	mux.HandleFunc("POST /web/projects/{project}/notes/dismiss", s.signedIn(s.handleDismissNotes))
	mux.HandleFunc("GET /web/projects/{project}/notes/{id}/place", s.signedIn(s.handlePlaceNote))
	mux.HandleFunc("GET /web/projects/{project}/propose", s.signedIn(s.handleProposePage))
	mux.HandleFunc("POST /web/projects/{project}/propose", s.signedIn(s.handlePropose))
	mux.HandleFunc("POST /web/projects/{project}/reviewed", s.signedIn(s.handleReviewed))
	mux.HandleFunc("GET /web/projects/{project}/usage", s.signedIn(s.handleUsage))
	mux.HandleFunc("GET /web/projects/{project}/members", s.signedIn(s.handleMembers))
	mux.HandleFunc("POST /web/projects/{project}/members", s.signedIn(s.handleSetMember))
	mux.HandleFunc("GET /web/admin/people", s.signedIn(s.handlePeople))
	mux.HandleFunc("POST /web/admin/invites", s.signedIn(s.handleInvite))
	mux.HandleFunc("POST /web/admin/invites/{id}/revoke", s.signedIn(s.handleRevokeInvite))
	mux.HandleFunc("GET /web/admin/people/{id}", s.signedIn(s.handlePerson))
	mux.HandleFunc("POST /web/admin/people/{id}/{action}", s.signedIn(s.handlePersonAction))
	mux.HandleFunc("GET /web/admin/projects", s.signedIn(s.handleAdminProjects))
	mux.HandleFunc("POST /web/admin/projects", s.signedIn(s.handleCreateProject))
	mux.HandleFunc("POST /web/admin/projects/{project}/delete", s.signedIn(s.handleDeleteProject))
	mux.HandleFunc("GET /web/admin/audit", s.signedIn(s.handleAudit))
	mux.HandleFunc("GET /web/tokens", s.signedIn(s.handleTokens))
	mux.HandleFunc("POST /web/tokens", s.signedIn(s.handleCreateToken))
	mux.HandleFunc("POST /web/signout-everywhere", s.signedIn(s.handleSignOutEverywhere))
	mux.HandleFunc("POST /web/tokens/{id}/revoke", s.signedIn(s.handleRevokeToken))
	mux.HandleFunc("GET /web/signin", s.handleSignInPage)
	mux.HandleFunc("POST /web/signin", s.handleSignIn)
	mux.HandleFunc("POST /web/signout", s.signedIn(s.handleSignOut))
	mux.HandleFunc("GET /web/sso", s.handleSSOStart)
	mux.HandleFunc("GET /web/sso/callback", s.handleSSOCallback)
	mux.HandleFunc("GET /web/proposals", s.signedIn(s.handleProposals))
	mux.HandleFunc("GET /web/proposals/{id}", s.signedIn(s.handleProposal))
	mux.HandleFunc("POST /web/proposals/{id}/{decision}", s.signedIn(s.handleDecide))
	mux.HandleFunc("/web/", func(w http.ResponseWriter, r *http.Request) {
		s.renderError(w, r, nil, domain.NotFoundf(errmsg.WebPageNotFound))
	})
	return s.withHeaders(http.NewCrossOriginProtection().Handler(mux))
}

// maxFormBytes bounds a form: a code, or a note or reason, whose own limit
// is far smaller. maxDocumentFormBytes bounds the form that holds a whole
// document, whose text is sent with every byte outside ASCII as three.
const (
	maxFormBytes         = 64 << 10
	maxDocumentFormBytes = 3*domain.MaxDocBodyLen + maxFormBytes
)

// withHeaders sets the security headers of every response and bounds the
// request body.
func (s *server) withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if s.secureRequest(r) {
			// Browsers that reached the page over HTTPS never go back to HTTP.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		// Sign-in links carry a code; never pass the address on.
		h.Set("Referrer-Policy", "no-referrer")
		if !strings.HasPrefix(r.URL.Path, "/web/static/") {
			h.Set("Cache-Control", "no-store")
		}
		limit := int64(maxFormBytes)
		if strings.HasSuffix(r.URL.Path, "/propose") {
			limit = maxDocumentFormBytes
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

// --- session ---

const cookieName = "dolphin_session"

// signedInHandler runs only for a signed-in person.
type signedInHandler func(w http.ResponseWriter, r *http.Request, p domain.Principal)

// signedIn authenticates the session cookie. Without a valid one, a page
// sends the person to sign in and comes back afterwards.
func (s *server) signedIn(next signedInHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		var p domain.Principal
		if err == nil {
			p, err = s.access.Authenticate(r.Context(), c.Value)
		}
		if err != nil || !p.Human() {
			if err != nil && !errors.Is(err, http.ErrNoCookie) && !errors.Is(err, domain.ErrUnauthenticated) {
				s.renderError(w, r, nil, err)
				return
			}
			s.clearCookie(w, r)
			next := r.URL.RequestURI()
			if r.Method != http.MethodGet {
				next = homePath
			}
			http.Redirect(w, r, "/web/signin?next="+url.QueryEscape(next), http.StatusSeeOther)
			return
		}
		next(w, r, p)
	}
}

func (s *server) setCookie(w http.ResponseWriter, r *http.Request, secret string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is set whenever the request came over HTTPS
		Name: cookieName, Value: secret, Path: "/web/", Expires: expires,
		HttpOnly: true, Secure: s.secureRequest(r), SameSite: http.SameSiteLaxMode,
	})
}

func (s *server) clearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is set whenever the request came over HTTPS
		Name: cookieName, Value: "", Path: "/web/", MaxAge: -1,
		HttpOnly: true, Secure: s.secureRequest(r), SameSite: http.SameSiteLaxMode,
	})
}

// secureRequest reports whether the browser reached the hub over HTTPS.
func (s *server) secureRequest(r *http.Request) bool {
	return s.secure || r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// homePath is where signing in leads when nothing else was asked for.
const homePath = "/web/"

// localPath keeps a redirect on this page, so that a link cannot send a
// person elsewhere after they sign in.
func localPath(next string) string {
	if next == homePath {
		return homePath
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Path != path.Clean(u.Path) ||
		!strings.HasPrefix(u.Path, "/web/") || strings.HasPrefix(next, "//") || strings.Contains(next, `\`) {
		return homePath
	}
	return u.RequestURI()
}

// signIn starts a session for whoever holds a code, and sends them to next.
func (s *server) signIn(w http.ResponseWriter, r *http.Request, code, next string) {
	res, err := s.access.Login(r.Context(), access.LoginInput{
		Code: code, Label: "web session", TTL: s.sessionTTL, IdleTimeout: s.sessionIdle, Session: true,
	})
	if err != nil {
		s.render(w, r, httpStatus(err), "signin", nil, signInData{Next: next, Error: s.message(r, err), SSO: s.access.SSOEnabled()})
		return
	}
	// Signing in again in the same browser replaces the session it had,
	// so that sessions do not pile up.
	if c, err := r.Cookie(cookieName); err == nil {
		if old, err := s.access.Authenticate(r.Context(), c.Value); err == nil && old.Session && old.UserID == res.User.ID {
			if err := s.access.RevokeToken(r.Context(), old, old.TokenID); err != nil {
				s.log.WarnContext(r.Context(), "could not revoke the session a new sign-in replaces", "error", err)
			}
		}
	}
	s.setCookie(w, r, res.Secret, *res.Token.ExpiresAt)
	http.Redirect(w, r, localPath(next), http.StatusSeeOther) //nolint:gosec // localPath keeps it on this page
}

// --- rendering ---

type layoutData struct {
	Me *domain.User
	// Section is the part of the page to mark in the navigation.
	Section string
	Page    any
}

// sections says which part of the navigation each page belongs to.
var sections = map[string]string{
	"home": "home", "project": "home", "document": "home", "notes": "home", "propose": "home", "members": "home", "usage": "home", "place": "home",
	"people": "admin", "person": "admin", "adminprojects": "admin", "audit": "admin",
	"proposals": "proposals", "proposal": "proposals", "tokens": "tokens",
}

func parsePages() map[string]*template.Template {
	funcs := template.FuncMap{
		"when": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
		"whenp": func(t *time.Time) string {
			if t == nil {
				return ""
			}
			return t.UTC().Format("2006-01-02 15:04 UTC")
		},
		"short": func(id domain.ID) string { return id.String()[:8] },
		"day": func(t *time.Time) string {
			if t == nil {
				return ""
			}
			return t.UTC().Format("2006-01-02")
		},
		// dict builds the argument of a shared template.
		"dict": func(pairs ...string) map[string]string {
			m := map[string]string{}
			for i := 0; i+1 < len(pairs); i += 2 {
				m[pairs[i]] = pairs[i+1]
			}
			return m
		},
		"client": clientName,
		"dayt":   func(t time.Time) string { return t.UTC().Format("2006-01-02") },
		// level keeps a document's headings below the page's own.
		"level": func(n int) int { return min(n+1, 4) },
	}
	pages := map[string]*template.Template{}
	for _, name := range []string{"signin", "home", "project", "document", "notes", "propose", "place", "members", "usage", "people", "person", "adminprojects", "audit", "proposals", "proposal", "tokens", "again", "error", "ssocli"} {
		pages[name] = template.Must(template.New("layout.html").Funcs(funcs).
			ParseFS(templateFS, "templates/layout.html", "templates/"+name+".html"))
	}
	return pages
}

func (s *server) render(w http.ResponseWriter, r *http.Request, status int, page string, me *domain.User, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[page].Execute(w, layoutData{Me: me, Section: sections[page], Page: data}); err != nil {
		s.log.ErrorContext(r.Context(), "render page", "page", page, "error", err)
	}
}

type againData struct{ Next string }

// signInAgain reports whether err is the refusal of a dangerous action
// from a session that is not recent, and if so shows how to go on: sign in
// again, and come back to the page at back.
func (s *server) signInAgain(w http.ResponseWriter, r *http.Request, p domain.Principal, err error, back string) bool {
	if !errors.Is(err, access.ErrSignInAgain) {
		return false
	}
	me, err := s.access.Whoami(r.Context(), p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return true
	}
	s.render(w, r, http.StatusForbidden, "again", &me, againData{Next: localPath(back)})
	return true
}

// clientName says which program a User-Agent header describes, in words
// a person recognises their own browser by, or "" if it cannot tell.
func clientName(agent string) string {
	has := func(s string) bool { return strings.Contains(agent, s) }
	var program string
	switch {
	case has("dolphin"):
		return "dolphin CLI"
	case has("Edg/"):
		program = "Edge"
	case has("OPR/"):
		program = "Opera"
	case has("Firefox/"):
		program = "Firefox"
	case has("Chrome/"), has("CriOS/"):
		program = "Chrome"
	case has("Safari/"):
		program = "Safari"
	default:
		return ""
	}
	switch {
	case has("iPhone"), has("iPad"):
		return program + " on iOS"
	case has("Android"):
		return program + " on Android"
	case has("Windows"):
		return program + " on Windows"
	case has("Mac OS X"), has("Macintosh"):
		return program + " on macOS"
	case has("Linux"), has("X11"):
		return program + " on Linux"
	}
	return program
}

type errorData struct{ Message string }

func (s *server) renderError(w http.ResponseWriter, r *http.Request, me *domain.User, err error) {
	s.render(w, r, httpStatus(err), "error", me, errorData{Message: s.message(r, err)})
}

// message is what a person may see of an error. Domain errors carry
// messages written for them; anything else is logged and hidden.
func (s *server) message(r *http.Request, err error) string {
	if httpStatus(err) == http.StatusInternalServerError {
		s.log.ErrorContext(r.Context(), "web request failed", "error", err, "method", r.Method, "path", r.URL.Path)
		return errmsg.Internal
	}
	return err.Error()
}

func httpStatus(err error) int {
	switch {
	case errors.Is(err, domain.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, domain.ErrUnauthenticated):
		return http.StatusUnauthorized
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrConflict):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}
