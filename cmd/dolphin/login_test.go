package main

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest"
	"github.com/manab-pr/dolphin/internal/adapter/in/web"
	"github.com/manab-pr/dolphin/internal/adapter/out/ephemeral"
	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/domain"
)

type utcClock struct{}

func (utcClock) Now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// realHub is a hub with its real REST handlers on an in-memory store.
type realHub struct {
	url   string
	svc   *access.Service
	admin string // the bootstrap admin's token
}

func newRealHub(t *testing.T) *realHub { return newRealHubWith(t, nil) }

// newRealHubWith is newRealHub with single sign-on through idp, when not
// nil, and the web page that serves it.
func newRealHubWith(t *testing.T, idp port.IdentityProvider) *realHub {
	t.Helper()
	store := memory.NewStore()
	svc := access.NewService(access.Deps{
		Tx: store, Orgs: store, Users: store, Projects: store, Members: store, Tokens: store, Invites: store,
		SignInCodes: ephemeral.NewSignInCodes(), Audit: store, Clock: utcClock{},
		SSO: idp, SSOPolicy: access.SSOPolicy{AllowedDomains: []string{"acme.test"}},
	})
	res, err := svc.Bootstrap(t.Context(), access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rest.NewHandler(rest.Deps{
		Access: svc, Ready: nil, Logger: slog.New(slog.DiscardHandler),
		Web: web.NewHandler(web.Deps{Access: svc, Logger: slog.New(slog.DiscardHandler)}),
	}))
	t.Cleanup(srv.Close)
	return &realHub{url: srv.URL, svc: svc, admin: res.Secret}
}

// session is one person's machine: a dolphin home and an environment.
type session struct {
	t    *testing.T
	home string
	env  map[string]string
	sys  *system
}

func newSession(t *testing.T) *session {
	home := t.TempDir()
	return &session{t: t, home: home, env: map[string]string{"DOLPHIN_HOME": home}, sys: newFakeMachine(t).sys}
}

// run runs dolphin with stdin and returns standard output and error.
func (s *session) run(stdin string, args ...string) (string, string, error) {
	s.t.Helper()
	cmd, a := newRoot(func(k string) string { return s.env[k] }, s.sys)
	defer a.close()
	var out, errOut bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(s.t.Context())
	return out.String(), errOut.String(), err
}

func (s *session) mustRun(stdin string, args ...string) string {
	s.t.Helper()
	out, errOut, err := s.run(stdin, args...)
	if err != nil {
		s.t.Fatalf("dolphin %s: %v\n%s%s", strings.Join(args, " "), err, out, errOut)
	}
	return out
}

var inviteCode = regexp.MustCompile(`invite code: (dpi_[A-Za-z0-9]+)`)

// invite has the admin invite someone with the CLI and returns the code.
func (h *realHub) invite(t *testing.T, args ...string) string {
	t.Helper()
	admin := newSession(t)
	admin.env["DOLPHIN_URL"], admin.env["DOLPHIN_TOKEN"] = h.url, h.admin
	out := admin.mustRun("", append([]string{"invites", "add"}, args...)...)
	m := inviteCode.FindStringSubmatch(out)
	if m == nil || !strings.Contains(out, "dolphin login "+h.url) {
		t.Fatalf("invites add = %q", out)
	}
	return m[1]
}

func (h *realHub) authenticates(t *testing.T, secret string) bool {
	t.Helper()
	_, err := h.svc.Authenticate(t.Context(), secret)
	return err == nil
}

func TestLoginWithAnInvite(t *testing.T) {
	hub := newRealHub(t)
	admin := newSession(t)
	admin.env["DOLPHIN_URL"], admin.env["DOLPHIN_TOKEN"] = hub.url, hub.admin
	admin.mustRun("", "project", "create", "core", "--name", "Core")
	code := hub.invite(t, "alice@acme.test", "--name", "Alice", "-p", "core")

	alice := newSession(t)
	out := alice.mustRun(code+"\n", "login", hub.url+"/")
	if !strings.Contains(out, "Logged in to "+hub.url+" as Alice <alice@acme.test>.") || !strings.Contains(out, "Next: dolphin connect") {
		t.Errorf("login = %q", out)
	}
	saved, err := bootstrap.ReadHubLogin(alice.home)
	if err != nil {
		t.Fatal(err)
	}
	if saved.URL != hub.url || !saved.Issued || !hub.authenticates(t, saved.Token) {
		t.Errorf("saved login = %+v", saved)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(bootstrap.LoginPath(alice.home))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("login.json mode = %v, %v; want 0600", info.Mode(), err)
		}
	}

	// Commands now use the hub with no DOLPHIN_URL or DOLPHIN_TOKEN.
	out = alice.mustRun("", "whoami")
	if !strings.Contains(out, "Alice <alice@acme.test>") || !strings.Contains(out, `token: human "mbp login"`) ||
		!strings.Contains(out, "hub: "+hub.url) {
		t.Errorf("whoami = %q", out)
	}
	if out := alice.mustRun("", "projects"); !strings.Contains(out, "core") {
		t.Errorf("projects = %q", out)
	}

	// The code worked once.
	again := newSession(t)
	if _, _, err := again.run(code, "login", hub.url); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("second use of the code: %v", err)
	}

	// Logging in again replaces the token and revokes the old one.
	code = hub.invite(t, "alice@acme.test")
	alice.mustRun(code, "login")
	renewed, err := bootstrap.ReadHubLogin(alice.home)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.Token == saved.Token || hub.authenticates(t, saved.Token) || !hub.authenticates(t, renewed.Token) {
		t.Error("the second login did not replace and revoke the first token")
	}

	// Logging out revokes the token and goes back to local mode.
	if out := alice.mustRun("", "logout"); !strings.Contains(out, "Logged out of "+hub.url) {
		t.Errorf("logout = %q", out)
	}
	if hub.authenticates(t, renewed.Token) {
		t.Error("logout left the token valid")
	}
	if _, err := os.Stat(bootstrap.LoginPath(alice.home)); !os.IsNotExist(err) {
		t.Errorf("login.json is still there: %v", err)
	}
	if _, _, err := alice.run("", "whoami"); err == nil || !strings.Contains(err.Error(), "dolphin is not set up on this machine") {
		t.Errorf("whoami after logout: %v", err)
	}
	if out := alice.mustRun("", "logout"); !strings.Contains(out, "not logged in") {
		t.Errorf("second logout = %q", out)
	}
}

func TestLoginWithAToken(t *testing.T) {
	hub := newRealHub(t)
	admin := newSession(t)
	admin.mustRun(hub.admin+"\n", "login", hub.url)
	saved, err := bootstrap.ReadHubLogin(admin.home)
	if err != nil || saved.Token != hub.admin || saved.Issued {
		t.Fatalf("saved login = %+v, %v", saved, err)
	}
	// A pasted token may be in use elsewhere, so logout leaves it valid.
	if out := admin.mustRun("", "logout"); !strings.Contains(out, "still valid") {
		t.Errorf("logout = %q", out)
	}
	if !hub.authenticates(t, hub.admin) {
		t.Error("logout revoked a token that login did not issue")
	}

	_, agent, err := hub.svc.IssueToken(t.Context(), mustAuth(t, hub, hub.admin), access.IssueTokenInput{Kind: domain.TokenAgent, Label: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ secret, want string }{
		{agent, "that is an agent token"},
		{"hunter2", "neither an invite code"},
		{"", "no invite code or token given"},
		{"dpi_WRONG", "not valid, was already used or has expired"},
		{"dph_WRONG", "unauthenticated"},
	} {
		s := newSession(t)
		_, _, err := s.run(tt.secret, "login", hub.url)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("login with %q: err = %v, want %q", tt.secret, err, tt.want)
		}
		if _, err := os.Stat(bootstrap.LoginPath(s.home)); !os.IsNotExist(err) {
			t.Errorf("a failed login saved %s", bootstrap.LoginPath(s.home))
		}
	}
}

func TestLoginGoesOnlyToItsHub(t *testing.T) {
	hub := newRealHub(t)
	s := newSession(t)
	s.mustRun(hub.admin, "login", hub.url)

	// Another hub named in the environment never gets the saved token.
	other := httptest.NewServer(&fakeHub{t: t})
	t.Cleanup(other.Close)
	s.env["DOLPHIN_URL"] = other.URL
	if _, _, err := s.run("", "whoami"); err == nil || !strings.Contains(err.Error(), "no token for this hub") {
		t.Errorf("whoami against another hub: %v", err)
	}

	// The environment takes precedence, and login says so.
	_, errOut, err := s.run(hub.admin, "login", hub.url)
	if err != nil || !strings.Contains(errOut, "takes precedence over this login") {
		t.Errorf("login with DOLPHIN_URL set: %v, stderr %q", err, errOut)
	}

	// login needs a hub.
	fresh := newSession(t)
	if _, _, err := fresh.run("x", "login"); err == nil || !strings.Contains(err.Error(), "give the hub's address") {
		t.Errorf("login without a hub: %v", err)
	}
	// A broken login file does not block logging in again.
	if err := os.WriteFile(bootstrap.LoginPath(fresh.home), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fresh.run("", "whoami"); err == nil || !strings.Contains(err.Error(), "is not valid") {
		t.Errorf("whoami with a broken login: %v", err)
	}
	// Local mode's commands do not depend on it.
	fresh.mustRun("", "init", "--name", "Me", "--email", "me@example.com")
	if out := fresh.mustRun("", "embeddings", "status"); out == "" {
		t.Error("embeddings status printed nothing")
	}
	fresh.mustRun(hub.admin, "login", hub.url)
}

func mustAuth(t *testing.T, h *realHub, secret string) domain.Principal {
	t.Helper()
	p, err := h.svc.Authenticate(t.Context(), secret)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInvitesCommands(t *testing.T) {
	hub := newRealHub(t)
	admin := newSession(t)
	admin.env["DOLPHIN_URL"], admin.env["DOLPHIN_TOKEN"] = hub.url, hub.admin
	admin.mustRun("", "project", "create", "core", "--name", "Core")
	hub.invite(t, "dev@acme.test", "--name", "Dev", "-p", "core", "--role", "approver", "--days", "2")
	hub.invite(t, "boss@acme.test", "--name", "Boss", "--org-admin")

	out := admin.mustRun("", "invites")
	for _, want := range []string{"dev@acme.test", "approver in core", "boss@acme.test", "org admin", "pending"} {
		if !strings.Contains(out, want) {
			t.Errorf("invites lacks %q:\n%s", want, out)
		}
	}
	id := strings.Fields(strings.Split(out, "\n")[1])[0]
	if out := admin.mustRun("", "invites", "revoke", id); !strings.Contains(out, "Revoked invite "+id) {
		t.Errorf("revoke = %q", out)
	}
	if out := admin.mustRun("", "invites"); !strings.Contains(out, "revoked") {
		t.Errorf("invites after revoke = %q", out)
	}

	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"invites", "add", "x@acme.test", "--name", "X", "--days", "31"}, "within 30 days"},
		{[]string{"invites", "add", "x@acme.test", "--name", "X", "-p", "core", "--role", "owner"}, "--role must be one of"},
		{[]string{"invites", "add", "x@acme.test"}, "needs their name"},
	} {
		if _, _, err := admin.run("", tt.args...); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%v: err = %v, want %q", tt.args, err, tt.want)
		}
	}

	// Local mode has one person and no invites.
	m := newFakeMachine(t)
	mustRun(t, m, "init")
	if _, err := runLocal(t, m, nil, "invites"); err == nil || !strings.Contains(err.Error(), "invites are for a team hub") {
		t.Errorf("invites in local mode: %v", err)
	}
}
