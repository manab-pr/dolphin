package main

import (
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/bootstrap"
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

// fakeBrowser opens links like a person signing in at the provider with
// the given code.
func fakeBrowser(t *testing.T, code string) func(context.Context, string, ...string) (string, error) {
	return func(ctx context.Context, name string, args ...string) (string, error) {
		if name != browser() {
			return "", errors.New("unexpected program " + name)
		}
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		get := func(link string) (location, body string) {
			req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			return resp.Header.Get("Location"), string(raw)
		}
		link := args[len(args)-1]
		first, _ := get(link)
		idp, err := url.Parse(first)
		if err != nil || idp.Host != "idp.test" {
			t.Fatalf("the hub sent the browser to %v", idp)
		}
		hub, _ := url.Parse(link)
		back, page := get(hub.Scheme + "://" + hub.Host + "/web/sso/callback?" + url.Values{"state": {idp.Query().Get("state")}, "code": {code}}.Encode())
		if back == "" {
			// The hub asks first; the person presses Continue.
			m := regexp.MustCompile(`href="(http://127\.0\.0\.1:[^"]+)"`).FindStringSubmatch(page)
			if m == nil {
				t.Fatalf("the hub showed no confirmation page: %s", page)
			}
			back = html.UnescapeString(m[1])
		}
		if !strings.HasPrefix(back, "http://127.0.0.1:") {
			t.Fatalf("the hub sent the browser to %q", back)
		}
		get(back)
		return "", nil
	}
}

func TestLoginWithSSO(t *testing.T) {
	h := newRealHubWith(t, &fakeIdP{id: domain.Identity{Issuer: "https://idp.test", Subject: "u1", Email: "ada@acme.test", EmailVerified: true, Name: "Ada"}})
	m := newFakeMachine(t, browser())
	m.sys.run = fakeBrowser(t, "good")
	s := newSession(t)
	s.sys = m.sys

	out := s.mustRun("", "login", "--sso", h.url)
	if !strings.Contains(out, "Logged in to "+h.url+" as Ada <ada@acme.test>") || !strings.Contains(out, "expires on") {
		t.Fatalf("output = %q", out)
	}
	saved, err := bootstrap.ReadHubLogin(s.home)
	if err != nil || !saved.Issued || !strings.HasPrefix(saved.Token, domain.TokenPrefix) || !h.authenticates(t, saved.Token) {
		t.Fatalf("saved = %+v, %v", saved, err)
	}
	p, err := h.svc.Authenticate(t.Context(), saved.Token)
	if err != nil || !p.Human() {
		t.Fatalf("principal = %+v, %v", p, err)
	}
}

func TestLoginWithSSOFails(t *testing.T) {
	h := newRealHubWith(t, &fakeIdP{id: domain.Identity{Issuer: "https://idp.test", Subject: "u1", Email: "ada@acme.test", EmailVerified: true}})
	m := newFakeMachine(t, browser())
	m.sys.run = fakeBrowser(t, "bad")
	s := newSession(t)
	s.sys = m.sys
	_, _, err := s.run("", "login", "--sso", h.url)
	if err == nil || !strings.Contains(err.Error(), "did not confirm who you are") {
		t.Fatalf("err = %v", err)
	}
	if saved, _ := bootstrap.ReadHubLogin(s.home); saved.URL != "" {
		t.Fatalf("saved a login: %+v", saved)
	}
}

func TestLoginWithSSOWhenTheHubHasNone(t *testing.T) {
	h := newRealHub(t)
	s := newSession(t)
	if _, _, err := s.run("", "login", "--sso", h.url); err == nil || !strings.Contains(err.Error(), "no single sign-on") {
		t.Fatalf("err = %v", err)
	}
}
