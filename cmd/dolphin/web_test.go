package main

import (
	"net/url"
	"runtime"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/app/access"
)

// browser is the program openBrowser starts on this system.
func browser() string {
	switch runtime.GOOS {
	case "darwin":
		return "open"
	case "windows":
		return "rundll32"
	}
	return "xdg-open"
}

// signInLink checks a sign-in link to the hub and returns its code.
func signInLink(t *testing.T, hub, link, next string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil || u.Scheme+"://"+u.Host != hub || u.Path != "/web/signin" || u.Query().Get("next") != next {
		t.Fatalf("link = %q", link)
	}
	code := u.Query().Get("code")
	if !strings.HasPrefix(code, "dps_") {
		t.Fatalf("code = %q", code)
	}
	return code
}

func TestWebOpensASignedInPage(t *testing.T) {
	h := newRealHub(t)
	m := newFakeMachine(t, browser())
	s := newSession(t)
	s.sys = m.sys
	s.env["DOLPHIN_URL"], s.env["DOLPHIN_TOKEN"] = h.url, h.admin

	out := s.mustRun("", "web", "0198c2a0-0000-7000-8000-000000000001")
	if !strings.Contains(out, "Opened the web page") || strings.Contains(out, "dps_") {
		t.Fatalf("output = %q", out)
	}
	if len(m.commands) != 1 {
		t.Fatalf("commands = %q", m.commands)
	}
	fields := strings.Fields(m.commands[0])
	link := fields[len(fields)-1]
	code := signInLink(t, h.url, link, "/web/proposals/0198c2a0-0000-7000-8000-000000000001")

	// The link signs in as the person who asked for it, once.
	res, err := h.svc.Login(t.Context(), access.LoginInput{Code: code, Label: "web session", TTL: access.WebSessionTTL})
	if err != nil || res.User.Email != "root@acme.test" {
		t.Fatalf("login = %+v, %v", res.User, err)
	}
	if _, err := h.svc.Login(t.Context(), access.LoginInput{Code: code, Label: "again"}); err == nil {
		t.Fatal("the code worked twice")
	}
}

func TestWebPrintsTheLinkWithoutABrowser(t *testing.T) {
	h := newRealHub(t)
	s := newSession(t) // its machine has no browser to start
	s.env["DOLPHIN_URL"], s.env["DOLPHIN_TOKEN"] = h.url, h.admin
	out := s.mustRun("", "web")
	_, link, ok := strings.Cut(strings.TrimSpace(out), "\n")
	if !ok || !strings.Contains(out, "works once") {
		t.Fatalf("output = %q", out)
	}
	signInLink(t, h.url, strings.TrimSpace(link), "/web/proposals")
}

func TestWebNeedsAHub(t *testing.T) {
	s := newSession(t)
	s.mustRun("", "init")
	if _, _, err := s.run("", "web"); err == nil || !strings.Contains(err.Error(), "team hub") {
		t.Fatalf("err = %v", err)
	}
}
