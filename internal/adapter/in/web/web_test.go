package web_test

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/in/web"
	"github.com/manab-pr/dolphin/internal/adapter/out/ephemeral"
	"github.com/manab-pr/dolphin/internal/adapter/out/gitstore"
	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/app/reqctx"
	"github.com/manab-pr/dolphin/internal/domain"
)

// clock is the real time, plus what a test moved it ahead by.
type clock struct{ ahead *atomic.Int64 }

func (c clock) Now() time.Time {
	return time.Now().UTC().Add(time.Duration(c.ahead.Load())).Truncate(time.Microsecond)
}

type env struct {
	t         *testing.T
	clock     clock
	sso       port.IdentityProvider
	server    *httptest.Server
	access    *access.Service
	knowledge *knowledge.Service
	notes     *note.Service
	// approver is a human approver in "core"; dev is a contributor using
	// an agent token; reader only reads "core".
	approver, dev, reader domain.Principal
	// admin is the org admin.
	admin        domain.Principal
	readerSecret string
}

func newEnv(t *testing.T, secure bool) *env { return newEnvWith(t, secure, nil, access.SSOPolicy{}) }

// newEnvWith is newEnv with single sign-on through idp, when not nil.
func newEnvWith(t *testing.T, secure bool, idp port.IdentityProvider, policy access.SSOPolicy) *env {
	t.Helper()
	ctx := t.Context()
	store := memory.NewStore()
	git, err := gitstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clk := clock{ahead: new(atomic.Int64)}
	acc := access.NewService(access.Deps{
		Tx: store, Orgs: store, Users: store, Projects: store, Members: store, Tokens: store, Invites: store,
		SignInCodes: ephemeral.NewSignInCodes(), Audit: store, Clock: clk, SSO: idp, SSOPolicy: policy,
	})
	kn := knowledge.NewService(knowledge.Deps{
		Tx: store, Access: acc, Orgs: store, Users: store, Projects: store, Store: git, Index: store,
		Proposals: store, Notes: store, Flags: store, Locker: locallock.New(), Clock: clk, Logger: slog.New(slog.DiscardHandler),
	})
	search := assembly.NewService(assembly.Deps{Access: acc, Index: store, Notes: store, Users: store})
	notes := note.NewService(note.Deps{Tx: store, Access: acc, Notes: store, Clock: clk})
	e := &env{t: t, clock: clk, access: acc, knowledge: kn, notes: notes, sso: idp}
	res, err := acc.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	admin := e.auth(res.Secret)
	if _, err := acc.CreateProject(ctx, admin, access.CreateProjectInput{Slug: "core", Name: "Core"}); err != nil {
		t.Fatal(err)
	}
	e.admin = admin
	member := func(email, name string, kind domain.TokenKind, role domain.Role) domain.Principal {
		user, err := acc.CreateUser(ctx, admin, access.CreateUserInput{Email: email, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := acc.SetMember(ctx, admin, "core", user.ID, role); err != nil {
			t.Fatal(err)
		}
		_, secret, err := acc.IssueToken(ctx, admin, access.IssueTokenInput{UserID: user.ID, Kind: kind, Label: email})
		if err != nil {
			t.Fatal(err)
		}
		e.readerSecret = secret
		return e.auth(secret)
	}
	e.approver = member("ada@acme.test", "Ada", domain.TokenHuman, domain.RoleApprover)
	e.dev = member("dev@acme.test", `Dev "Quotes" & Co`, domain.TokenAgent, domain.RoleContributor)
	e.reader = member("rita@acme.test", "Rita", domain.TokenHuman, domain.RoleReader)
	page := web.NewHandler(web.Deps{
		Access: acc, Knowledge: kn, Assembly: search, Notes: notes, Logger: slog.New(slog.DiscardHandler), SecureCookies: secure,
		PublicURL: "https://hub.acme.test/",
	})
	// As the hub's server does for every request.
	e.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		page.ServeHTTP(w, r.WithContext(reqctx.WithClient(r.Context(), reqctx.Client{Address: host, Agent: r.UserAgent()})))
	}))
	t.Cleanup(e.server.Close)
	return e
}

func (e *env) auth(secret string) domain.Principal {
	e.t.Helper()
	p, err := e.access.Authenticate(e.t.Context(), secret)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) propose(body string) domain.Proposal {
	e.t.Helper()
	prop, err := e.knowledge.Propose(e.t.Context(), e.dev, knowledge.ProposeInput{
		Project: "core", Kind: domain.ProposeCreate, Path: "conventions/errors.md", Title: "Errors",
		Type: domain.DocConvention, Body: body, Rationale: "We keep <b>forgetting</b> this.",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return prop
}

// code makes a one-time sign-in code for p.
func (e *env) code(p domain.Principal) string {
	e.t.Helper()
	code, _, err := e.access.CreateSignInCode(e.t.Context(), p)
	if err != nil {
		e.t.Fatal(err)
	}
	return code
}

// response is a consumed response.
type response struct {
	status int
	header http.Header
	body   string
	cookie *http.Cookie
}

// do sends a request without following redirects, as a browser on the
// hub's own origin would.
func (e *env) do(method, path, session string, form url.Values) response {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.server.URL+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "dolphin_session", Value: session})
	}
	return e.send(req)
}

func (e *env) send(req *http.Request) response {
	e.t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	r := response{status: resp.StatusCode, header: resp.Header, body: string(raw)}
	for _, c := range resp.Cookies() {
		if c.Name == "dolphin_session" {
			r.cookie = c
		}
	}
	return r
}

// signIn signs p in through the page and returns the session cookie.
func (e *env) signIn(p domain.Principal) string {
	e.t.Helper()
	res := e.do("POST", "/web/signin", "", url.Values{"code": {e.code(p)}, "next": {"/web/proposals"}})
	if res.status != http.StatusSeeOther || res.cookie == nil || res.cookie.Value == "" {
		e.t.Fatalf("sign in: status %d, cookie %v, body %s", res.status, res.cookie, res.body)
	}
	return res.cookie.Value
}

func want(t *testing.T, res response, status int, contains ...string) {
	t.Helper()
	if res.status != status {
		t.Fatalf("status = %d, want %d; body:\n%s", res.status, status, res.body)
	}
	for _, s := range contains {
		if !strings.Contains(res.body, s) {
			t.Fatalf("body lacks %q:\n%s", s, res.body)
		}
	}
}

func TestSignIn(t *testing.T) {
	e := newEnv(t, false)

	// A page needs a session, and comes back to itself after signing in.
	res := e.do("GET", "/web/proposals?status=all", "", nil)
	want(t, res, http.StatusSeeOther)
	if got := res.header.Get("Location"); got != "/web/signin?next="+url.QueryEscape("/web/proposals?status=all") {
		t.Fatalf("Location = %q", got)
	}

	// Opening a sign-in link does not use the code up: a link checker
	// may open it first.
	code := e.code(e.approver)
	res = e.do("GET", "/web/signin?code="+code+"&next=/web/proposals/x", "", nil)
	want(t, res, http.StatusOK, `value="`+code+`"`, "Continue")
	if res.cookie != nil {
		t.Fatal("opening the link set a cookie")
	}

	res = e.do("POST", "/web/signin", "", url.Values{"code": {code}, "next": {"/web/proposals?status=all"}})
	want(t, res, http.StatusSeeOther)
	if got := res.header.Get("Location"); got != "/web/proposals?status=all" {
		t.Fatalf("Location = %q", got)
	}
	c := res.cookie
	if c == nil || !c.HttpOnly || c.Path != "/web/" || c.SameSite != http.SameSiteLaxMode || c.Secure {
		t.Fatalf("cookie = %+v", c)
	}
	if c.Expires.Before(time.Now().Add(access.WebSessionTTL - time.Minute)) {
		t.Fatalf("cookie expires %v", c.Expires)
	}
	want(t, e.do("GET", "/web/proposals", c.Value, nil), http.StatusOK, "Ada")

	// The code works once.
	res = e.do("POST", "/web/signin", "", url.Values{"code": {code}})
	want(t, res, http.StatusUnauthorized, `class="error"`)
	if res.cookie != nil {
		t.Fatal("a used code set a cookie")
	}

	// Signing out ends the session for good.
	res = e.do("POST", "/web/signout", c.Value, url.Values{})
	want(t, res, http.StatusSeeOther)
	if res.cookie == nil || res.cookie.MaxAge >= 0 {
		t.Fatalf("sign-out cookie = %+v", res.cookie)
	}
	res = e.do("GET", "/web/proposals", c.Value, nil)
	want(t, res, http.StatusSeeOther)
	if res.cookie == nil || res.cookie.MaxAge >= 0 {
		t.Fatal("a revoked session's cookie was not cleared")
	}
}

func TestSignInRedirectsStayOnThePage(t *testing.T) {
	e := newEnv(t, false)
	for _, next := range []string{
		"https://evil.test/", "//evil.test/web/", `/\evil.test`, "/web/../v1/tokens", "/web/%2e%2e/v1/tokens", "javascript:alert(1)",
		"/v1/tokens", "", "/web/proposals?x=1",
	} {
		res := e.do("POST", "/web/signin", "", url.Values{"code": {e.code(e.approver)}, "next": {next}})
		want(t, res, http.StatusSeeOther)
		loc := res.header.Get("Location")
		if next == "/web/proposals?x=1" {
			if loc != next {
				t.Fatalf("next %q: Location = %q", next, loc)
			}
			continue
		}
		if loc != "/web/" {
			t.Fatalf("next %q: Location = %q, want /web/", next, loc)
		}
	}
}

func TestSecureCookie(t *testing.T) {
	e := newEnv(t, true)
	res := e.do("POST", "/web/signin", "", url.Values{"code": {e.code(e.approver)}})
	if res.cookie == nil || !res.cookie.Secure {
		t.Fatalf("cookie = %+v, want Secure", res.cookie)
	}

	// Behind a proxy that ends HTTPS, without the setting.
	e = newEnv(t, false)
	req, err := http.NewRequestWithContext(t.Context(), "POST", e.server.URL+"/web/signin",
		strings.NewReader(url.Values{"code": {e.code(e.approver)}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-Proto", "https")
	if res := e.send(req); res.cookie == nil || !res.cookie.Secure {
		t.Fatalf("cookie = %+v, want Secure", res.cookie)
	}
}

func TestAgentTokensCannotSignIn(t *testing.T) {
	e := newEnv(t, false)
	if _, _, err := e.access.CreateSignInCode(t.Context(), e.dev); err == nil {
		t.Fatal("an agent token made a sign-in code")
	}
}

func TestReviewProposal(t *testing.T) {
	e := newEnv(t, false)
	session := e.signIn(e.approver)
	prop := e.propose("# Errors\n\nWrap with <context>.\n")
	page := "/web/proposals/" + prop.ID.String()

	// The list shows it, escaped.
	res := e.do("GET", "/web/proposals", session, nil)
	want(t, res, http.StatusOK, "conventions/errors.md", "Dev &#34;Quotes&#34; &amp; Co")
	if strings.Contains(res.body, `"Quotes" &`) {
		t.Fatal("a name was not escaped")
	}

	res = e.do("GET", page, session, nil)
	want(t, res, http.StatusOK, `<span class="add">&#43;Wrap with &lt;context&gt;.</span>`,
		"We keep &lt;b&gt;forgetting&lt;/b&gt; this.", "through an agent", "Approve", "Reject")
	if strings.Contains(res.body, "Withdraw") {
		t.Fatal("someone else's proposal offered Withdraw")
	}

	// A reject needs a reason; what was typed comes back.
	res = e.do("POST", page+"/reject", session, url.Values{"reason": {"  "}})
	want(t, res, http.StatusBadRequest, `class="error"`)

	res = e.do("POST", page+"/approve", session, url.Values{"note": {"Thanks <3"}})
	want(t, res, http.StatusSeeOther)
	if got := res.header.Get("Location"); got != page+"?done=approve" {
		t.Fatalf("Location = %q", got)
	}
	res = e.do("GET", page+"?done=approve", session, nil)
	want(t, res, http.StatusOK, "Approved.", "approved", "Thanks &lt;3", "Decided by")
	if strings.Contains(res.body, `action="`+page+`/approve"`) {
		t.Fatal("a decided proposal still offers a decision")
	}

	// Deciding twice is refused, with the reason on the page.
	res = e.do("POST", page+"/reject", session, url.Values{"reason": {"too late"}})
	want(t, res, http.StatusConflict, `class="error"`)

	// The list's filters.
	want(t, e.do("GET", "/web/proposals?status=approved&project=core", session, nil), http.StatusOK, "conventions/errors.md")
	res = e.do("GET", "/web/proposals", session, nil)
	want(t, res, http.StatusOK)
	if strings.Contains(res.body, "conventions/errors.md") {
		t.Fatal("the pending list shows an approved proposal")
	}
	want(t, e.do("GET", "/web/proposals?status=bogus", session, nil), http.StatusBadRequest)
}

func TestReaderCannotDecide(t *testing.T) {
	e := newEnv(t, false)
	session := e.signIn(e.reader)
	prop := e.propose("# Errors\n")
	res := e.do("POST", "/web/proposals/"+prop.ID.String()+"/approve", session, url.Values{})
	want(t, res, http.StatusForbidden, `class="error"`)
	if p, err := e.knowledge.GetProposal(t.Context(), e.approver, prop.ID); err != nil || p.Proposal.Status != domain.ProposalPending {
		t.Fatalf("proposal = %v, %v; want pending", p.Proposal.Status, err)
	}
}

func TestWithdrawOwnProposal(t *testing.T) {
	e := newEnv(t, false)
	session := e.signIn(e.approver)
	prop, err := e.knowledge.Propose(t.Context(), e.approver, knowledge.ProposeInput{
		Project: "core", Kind: domain.ProposeCreate, Path: "runbooks/deploy.md", Title: "Deploy",
		Type: domain.DocRunbook, Body: "# Deploy\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	page := "/web/proposals/" + prop.ID.String()
	want(t, e.do("GET", page, session, nil), http.StatusOK, "Withdraw my proposal", "No reason given.")
	want(t, e.do("POST", page+"/withdraw", session, url.Values{}), http.StatusSeeOther)
	want(t, e.do("GET", page+"?done=withdraw", session, nil), http.StatusOK, "Withdrawn.", "withdrawn")
}

func TestCrossOriginFormsAreRefused(t *testing.T) {
	e := newEnv(t, false)
	session := e.signIn(e.approver)
	prop := e.propose("# Errors\n")
	req, err := http.NewRequestWithContext(t.Context(), "POST", e.server.URL+"/web/proposals/"+prop.ID.String()+"/approve",
		strings.NewReader("note=pwned"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(&http.Cookie{Name: "dolphin_session", Value: session})
	if res := e.send(req); res.status != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", res.status)
	}
	if p, err := e.knowledge.GetProposal(t.Context(), e.approver, prop.ID); err != nil || p.Proposal.Status != domain.ProposalPending {
		t.Fatalf("proposal = %v, %v; want pending", p.Proposal.Status, err)
	}
}

func TestHeadersAndMissingPages(t *testing.T) {
	e := newEnv(t, false)
	res := e.do("GET", "/web/signin", "", nil)
	want(t, res, http.StatusOK)
	for name, value := range map[string]string{
		"Content-Security-Policy": "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
		"X-Frame-Options":         "DENY",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "no-store",
	} {
		if got := res.header.Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
	if strings.Contains(res.body, "<script") {
		t.Error("the page has a script")
	}
	if got := res.header.Get("Strict-Transport-Security"); got != "" {
		t.Errorf("Strict-Transport-Security over plain HTTP = %q", got)
	}
	if got := newEnv(t, true).do("GET", "/web/signin", "", nil).header.Get("Strict-Transport-Security"); got != "max-age=31536000" {
		t.Errorf("Strict-Transport-Security over HTTPS = %q", got)
	}

	res = e.do("GET", "/web/static/style.css", "", nil)
	want(t, res, http.StatusOK)
	if res.header.Get("Cache-Control") == "no-store" || !strings.HasPrefix(res.header.Get("Content-Type"), "text/css") {
		t.Errorf("style sheet headers = %v", res.header)
	}

	want(t, e.do("GET", "/web/", "", nil), http.StatusSeeOther)
	want(t, e.do("GET", "/web/nowhere", "", nil), http.StatusNotFound)
	session := e.signIn(e.approver)
	want(t, e.do("GET", "/web/proposals/not-an-id", session, nil), http.StatusBadRequest)
	want(t, e.do("GET", "/web/proposals/"+domain.NewID().String(), session, nil), http.StatusNotFound)
	want(t, e.do("POST", "/web/proposals/"+domain.NewID().String()+"/merge", session, url.Values{}), http.StatusNotFound)

	// A form far larger than any note is refused.
	big := url.Values{"note": {strings.Repeat("x", 100<<10)}}
	want(t, e.do("POST", "/web/signin", "", big), http.StatusBadRequest)
}
