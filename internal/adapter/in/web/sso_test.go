package web_test

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// fakeIdP signs in whoever it is told to, for the code "good".
type fakeIdP struct{ id domain.Identity }

func (f *fakeIdP) Begin(_ context.Context, state string) (string, string, error) {
	return "https://idp.test/authorize?state=" + url.QueryEscape(state), "secret", nil
}

func (f *fakeIdP) Identify(_ context.Context, code, secret string) (domain.Identity, error) {
	if code != "good" || secret != "secret" {
		return domain.Identity{}, domain.Unauthenticatedf(errmsg.SSOFailed)
	}
	return f.id, nil
}

func (e *env) idp() *fakeIdP { return e.sso.(*fakeIdP) }

func newSSOEnv(t *testing.T) *env {
	t.Helper()
	idp := &fakeIdP{id: domain.Identity{Issuer: "https://idp.test", Subject: "u1", Email: "ada@acme.test", EmailVerified: true, Name: "Ada"}}
	return newEnvWith(t, false, idp, access.SSOPolicy{})
}

// startSSO starts a sign-in and returns the state and the browser's cookie.
func (e *env) startSSO(query string) (state string, cookie *http.Cookie) {
	e.t.Helper()
	res := e.do("GET", "/web/sso?"+query, "", nil)
	want(e.t, res, http.StatusSeeOther)
	loc, err := url.Parse(res.header.Get("Location"))
	if err != nil || loc.Host != "idp.test" {
		e.t.Fatalf("Location = %q", res.header.Get("Location"))
	}
	for _, c := range readSetCookies(res.header) {
		if c.Name == "dolphin_sso" {
			cookie = c
		}
	}
	state = loc.Query().Get("state")
	if cookie == nil || cookie.Value != state || !cookie.HttpOnly || cookie.Path != "/web/sso" || cookie.SameSite != http.SameSiteLaxMode {
		e.t.Fatalf("cookie = %+v, state %q", cookie, state)
	}
	return state, cookie
}

func readSetCookies(h http.Header) []*http.Cookie {
	return (&http.Response{Header: h}).Cookies()
}

// callback is the provider sending the browser back.
func (e *env) callback(query string, cookie *http.Cookie) response {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), "GET", e.server.URL+"/web/sso/callback?"+query, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return e.send(req)
}

func TestSSOSignsInOnTheWebPage(t *testing.T) {
	e := newSSOEnv(t)
	want(t, e.do("GET", "/web/signin?next=/web/proposals%3Fstatus%3Dall", "", nil), http.StatusOK,
		`href="/web/sso?next=%2fweb%2fproposals%3fstatus%3dall"`, "single sign-on")

	state, cookie := e.startSSO("next=" + url.QueryEscape("/web/proposals?status=all"))
	res := e.callback("state="+state+"&code=good", cookie)
	want(t, res, http.StatusSeeOther)
	if got := res.header.Get("Location"); got != "/web/proposals?status=all" {
		t.Fatalf("Location = %q", got)
	}
	if res.cookie == nil || res.cookie.Value == "" {
		t.Fatal("no session")
	}
	want(t, e.do("GET", "/web/proposals", res.cookie.Value, nil), http.StatusOK, "Ada")

	// The state works once.
	want(t, e.callback("state="+state+"&code=good", cookie), http.StatusUnauthorized, "did not start in this browser")
}

func TestSSOCallbackNeedsTheBrowserThatStarted(t *testing.T) {
	e := newSSOEnv(t)
	state, cookie := e.startSSO("")
	// Someone else's browser, sent the link: no cookie, or another one.
	res := e.callback("state="+state+"&code=good", nil)
	want(t, res, http.StatusUnauthorized, "did not start in this browser")
	if res.cookie != nil {
		t.Fatal("signed in without the cookie")
	}
	other, _ := e.startSSO("")
	want(t, e.callback("state="+state+"&code=good", &http.Cookie{Name: "dolphin_sso", Value: other}), http.StatusUnauthorized)
	// The attempt is still there for the browser that started it.
	want(t, e.callback("state="+state+"&code=good", cookie), http.StatusSeeOther)
}

func TestSSOFailures(t *testing.T) {
	e := newSSOEnv(t)
	state, cookie := e.startSSO("")
	res := e.callback("state="+state+"&error=access_denied&error_description=Call+555-SCAM", cookie)
	want(t, res, http.StatusUnauthorized, "did not sign you in")
	if strings.Contains(res.body, "SCAM") {
		t.Fatal("the provider's text was shown")
	}
	state, cookie = e.startSSO("")
	want(t, e.callback("state="+state+"&code=bad", cookie), http.StatusUnauthorized, "did not confirm who you are")

	// Someone the hub does not know.
	state, cookie = e.startSSO("")
	e.idp().id.Email = "eve@acme.test"
	want(t, e.callback("state="+state+"&code=good", cookie), http.StatusForbidden, "eve@acme.test has no account")
}

func TestSSOForTheCLI(t *testing.T) {
	e := newSSOEnv(t)
	cliState := strings.Repeat("s", 32)
	state, cookie := e.startSSO("cli_port=49152&cli_state=" + cliState)
	res := e.callback("state="+state+"&code=good", cookie)
	// The code is offered on a page the person must confirm, never by a
	// redirect: a link someone else made must not sign them in unasked.
	want(t, res, http.StatusOK)
	if res.header.Get("Location") != "" {
		t.Fatalf("the callback redirected to %q without asking", res.header.Get("Location"))
	}
	m := regexp.MustCompile(`href="(http://127\.0\.0\.1:[^"]+)"`).FindStringSubmatch(res.body)
	if m == nil || !strings.Contains(res.body, "Continue only if you ran that command yourself") {
		t.Fatalf("no confirmation page: %s", res.body)
	}
	loc, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil || loc.Scheme != "http" || loc.Host != "127.0.0.1:49152" || loc.Path != "/callback" || loc.Query().Get("state") != cliState {
		t.Fatalf("link = %q", m[1])
	}
	if res.cookie != nil {
		t.Fatal("the CLI's sign-in started a web session")
	}
	code := loc.Query().Get("code")
	got, err := e.access.Login(t.Context(), access.LoginInput{Code: code, Label: "mbp login"})
	if err != nil || got.User.Email != "ada@acme.test" {
		t.Fatalf("login = %+v, %v", got.User, err)
	}

	// A failure goes to the CLI too.
	state, cookie = e.startSSO("cli_port=49152&cli_state=" + cliState)
	res = e.callback("state="+state+"&code=bad", cookie)
	loc, _ = url.Parse(res.header.Get("Location"))
	if loc == nil || loc.Host != "127.0.0.1:49152" || !strings.Contains(loc.Query().Get("error"), "did not confirm") || loc.Query().Get("code") != "" {
		t.Fatalf("Location = %q", res.header.Get("Location"))
	}

	for _, q := range []string{"cli_port=80&cli_state=" + cliState, "cli_port=x&cli_state=" + cliState, "cli_port=49152&cli_state=short", "cli_port=49152"} {
		want(t, e.do("GET", "/web/sso?"+q, "", nil), http.StatusBadRequest)
	}
}

func TestSSOOff(t *testing.T) {
	e := newEnv(t, false)
	res := e.do("GET", "/web/signin", "", nil)
	want(t, res, http.StatusOK)
	if strings.Contains(res.body, "/web/sso") {
		t.Fatal("the page offers single sign-on")
	}
	want(t, e.do("GET", "/web/sso", "", nil), http.StatusNotFound)
}
