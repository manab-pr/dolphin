package web

import (
	"cmp"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Single sign-on, for the web page and for `dolphin login --sso`.
//
// GET /web/sso starts a sign-in: it keeps the attempt on the hub, gives the
// browser a cookie holding its state, and sends it to the provider. The
// provider sends the browser back to /web/sso/callback, which accepts the
// answer only from the browser that holds the cookie, so nobody can sign
// someone else in to their own account. The web page then starts a
// session. For the CLI, the callback instead offers a one-time sign-in
// code to the CLI's listener on this computer, at 127.0.0.1 only, and only
// once the person confirms on a page that they ran the command: anyone can
// make a link that starts a CLI sign-in, and a provider that already knows
// the person asks nothing, so without the page a link alone would hand a
// code to whatever listens on the port it names.

const ssoCookie = "dolphin_sso"

// pendingSSO is a sign-in waiting for the provider.
type pendingSSO struct {
	attempt access.SSOAttempt
	// next is where the web page goes afterwards.
	next string
	// cliPort and cliState, when set, say the CLI started the sign-in.
	cliPort  int
	cliState string
}

// maxPendingSSO bounds the sign-ins waiting for the provider, which anyone
// can start. When it is reached, the oldest gives way: refusing new ones
// instead would let anyone block single sign-on for everybody.
const maxPendingSSO = 50_000

// ssoAttempts keeps pending sign-ins for the few minutes they last.
type ssoAttempts struct {
	mu  sync.Mutex
	m   map[string]pendingSSO
	max int // for tests; zero means maxPendingSSO
}

func (a *ssoAttempts) put(p pendingSSO, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.m) >= a.limit() {
		var oldest string
		for k, v := range a.m {
			if !now.Before(v.attempt.ExpiresAt) {
				delete(a.m, k)
				continue
			}
			if oldest == "" || v.attempt.ExpiresAt.Before(a.m[oldest].attempt.ExpiresAt) {
				oldest = k
			}
		}
		if len(a.m) >= a.limit() {
			delete(a.m, oldest)
		}
	}
	a.m[p.attempt.State] = p
}

func (a *ssoAttempts) limit() int { return cmp.Or(a.max, maxPendingSSO) }

// take returns a pending sign-in and forgets it.
func (a *ssoAttempts) take(state string) (pendingSSO, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.m[state]
	delete(a.m, state)
	return p, ok
}

// cliState is what the CLI may pass to tell its own sign-in apart.
var cliState = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

func (s *server) handleSSOStart(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := pendingSSO{next: localPath(q.Get("next"))}
	if raw := q.Get("cli_port"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1024 || port > 65535 || !cliState.MatchString(q.Get("cli_state")) {
			s.renderError(w, r, nil, domain.Invalidf(errmsg.WebSSOCLIInvalid))
			return
		}
		p.cliPort, p.cliState = port, q.Get("cli_state")
	}
	attempt, err := s.access.BeginSSO(r.Context())
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	p.attempt = attempt
	s.sso.put(p, time.Now())
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is set whenever the request came over HTTPS
		Name: ssoCookie, Value: attempt.State, Path: "/web/sso", MaxAge: int(access.SSOAttemptTTL.Seconds()),
		HttpOnly: true, Secure: s.secureRequest(r), SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, attempt.URL, http.StatusSeeOther)
}

func (s *server) handleSSOCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	c, err := r.Cookie(ssoCookie)
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is set whenever the request came over HTTPS
		Name: ssoCookie, Value: "", Path: "/web/sso", MaxAge: -1,
		HttpOnly: true, Secure: s.secureRequest(r), SameSite: http.SameSiteLaxMode,
	})
	if err != nil || state == "" || c.Value != state {
		s.ssoFailed(w, r, pendingSSO{}, domain.Unauthenticatedf(errmsg.SSOStateMismatch))
		return
	}
	p, ok := s.sso.take(state)
	if !ok {
		s.ssoFailed(w, r, pendingSSO{}, domain.Unauthenticatedf(errmsg.SSOStateMismatch))
		return
	}
	// The provider's own error text is not shown: anyone can put words
	// in that address.
	if q.Get("error") != "" {
		s.ssoFailed(w, r, p, domain.Unauthenticatedf(errmsg.SSODeclined))
		return
	}
	code, err := s.access.FinishSSO(r.Context(), p.attempt, q.Get("code"))
	if err != nil {
		s.ssoFailed(w, r, p, err)
		return
	}
	if p.cliPort != 0 {
		s.render(w, r, http.StatusOK, "ssocli", nil, ssoCLIData{
			Continue: cliCallback(p, url.Values{"code": {code}, "state": {p.cliState}}),
		})
		return
	}
	s.signIn(w, r, code, p.next)
}

// ssoCLIData is the page that asks before signing the CLI in.
type ssoCLIData struct {
	// Continue is the CLI's listener, with the sign-in code.
	Continue string
}

// ssoFailed tells whoever started the sign-in why it failed: the CLI, or
// the person on the sign-in page.
func (s *server) ssoFailed(w http.ResponseWriter, r *http.Request, p pendingSSO, err error) {
	msg := s.message(r, err)
	if p.cliPort != 0 {
		http.Redirect(w, r, cliCallback(p, url.Values{"error": {msg}, "state": {p.cliState}}), http.StatusSeeOther)
		return
	}
	s.render(w, r, httpStatus(err), "signin", nil, signInData{Next: cmp.Or(p.next, "/web/proposals"), Error: msg, SSO: s.access.SSOEnabled()})
}

// cliCallback is the CLI's listener on this computer.
func cliCallback(p pendingSSO, q url.Values) string {
	return "http://127.0.0.1:" + strconv.Itoa(p.cliPort) + "/callback?" + q.Encode()
}
