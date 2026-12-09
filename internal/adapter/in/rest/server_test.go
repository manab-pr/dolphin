package rest_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest"
	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/adapter/out/ephemeral"
	"github.com/manab-pr/dolphin/internal/adapter/out/gitstore"
	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/reqctx"
	"github.com/manab-pr/dolphin/internal/domain"
)

type clock struct{}

func (clock) Now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

type api struct {
	t      *testing.T
	server *httptest.Server
	admin  string // the bootstrap admin's token secret
}

func newAPI(t *testing.T, ready func(context.Context) error) *api {
	t.Helper()
	store := memory.NewStore()
	svc := access.NewService(access.Deps{
		Tx: store, Orgs: store, Users: store, Projects: store, Members: store, Tokens: store, Invites: store,
		SignInCodes: ephemeral.NewSignInCodes(), Audit: store, Clock: clock{},
	})
	res, err := svc.Bootstrap(t.Context(), access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if ready == nil {
		ready = func(context.Context) error { return nil }
	}
	git, err := gitstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	know := knowledge.NewService(knowledge.Deps{
		Tx: store, Access: svc, Orgs: store, Users: store, Projects: store, Store: git, Index: store,
		Proposals: store, Notes: store, Flags: store, Locker: locallock.New(), Clock: clock{}, Logger: slog.New(slog.DiscardHandler),
	})
	server := httptest.NewServer(rest.NewHandler(rest.Deps{
		Access: svc, Knowledge: know, Ready: ready, Logger: slog.New(slog.DiscardHandler),
		Web: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Web-Page", r.URL.Path)
			c := reqctx.ClientOf(r.Context())
			w.Header().Set("X-Web-Client", c.Address+" "+c.Agent)
		}),
	}))
	t.Cleanup(server.Close)
	return &api{t: t, server: server, admin: res.Secret}
}

// result is what a test needs from a response once its body is consumed.
type result struct {
	method, path string
	status       int
	header       http.Header
}

// call sends a request and decodes the JSON response into out when out is
// not nil.
func (a *api) call(method, path, token, body string, out any) result {
	a.t.Helper()
	req, err := http.NewRequestWithContext(a.t.Context(), method, a.server.URL+path, strings.NewReader(body))
	if err != nil {
		a.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			a.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return result{method: method, path: path, status: resp.StatusCode, header: resp.Header}
}

func (a *api) wantStatus(res result, want int) {
	a.t.Helper()
	if res.status != want {
		a.t.Fatalf("%s %s: status = %d, want %d", res.method, res.path, res.status, want)
	}
}

type errorResponse struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func TestHealthAndReadiness(t *testing.T) {
	down := errors.New("database is down")
	var readyErr error
	a := newAPI(t, func(context.Context) error { return readyErr })

	// Probes need no token.
	a.wantStatus(a.call("GET", "/healthz", "", "", nil), http.StatusOK)
	a.wantStatus(a.call("GET", "/readyz", "", "", nil), http.StatusOK)

	readyErr = down
	a.wantStatus(a.call("GET", "/healthz", "", "", nil), http.StatusOK)
	a.wantStatus(a.call("GET", "/readyz", "", "", nil), http.StatusServiceUnavailable)
}

func TestEveryAPIRouteNeedsAValidToken(t *testing.T) {
	a := newAPI(t, nil)
	routes := []struct{ method, path string }{
		{"GET", "/v1/me"},
		{"GET", "/v1/users"},
		{"POST", "/v1/users"},
		{"GET", "/v1/projects"},
		{"POST", "/v1/projects"},
		{"DELETE", "/v1/projects/core"},
		{"GET", "/v1/projects/core/members"},
		{"PUT", "/v1/projects/core/members/0190a6a0-0000-7000-8000-000000000000"},
		{"DELETE", "/v1/projects/core/members/0190a6a0-0000-7000-8000-000000000000"},
		{"GET", "/v1/tokens"},
		{"POST", "/v1/tokens"},
		{"DELETE", "/v1/tokens/0190a6a0-0000-7000-8000-000000000000"},
		{"GET", "/v1/audit"},
		{"GET", "/v1/invites"},
		{"POST", "/v1/invites"},
		{"DELETE", "/v1/invites/0190a6a0-0000-7000-8000-000000000000"},
		{"POST", "/v1/signin-codes"},
		{"POST", "/v1/users/0190a6a0-0000-7000-8000-000000000000/disable"},
		{"POST", "/v1/users/0190a6a0-0000-7000-8000-000000000000/enable"},
	}
	for _, route := range routes {
		for name, token := range map[string]string{"no token": "", "wrong token": "dph_WRONG"} {
			var body errorResponse
			resp := a.call(route.method, route.path, token, "{}", &body)
			if resp.status != http.StatusUnauthorized || body.Error.Code != "unauthenticated" {
				t.Errorf("%s %s with %s: status = %d, code = %q; want 401 unauthenticated",
					route.method, route.path, name, resp.status, body.Error.Code)
			}
			if resp.header.Get("WWW-Authenticate") == "" {
				t.Errorf("%s %s with %s: missing WWW-Authenticate header", route.method, route.path, name)
			}
		}
	}
}

func TestOnboardingFlow(t *testing.T) {
	a := newAPI(t, nil)

	var me struct {
		User struct {
			ID       string `json:"id"`
			Email    string `json:"email"`
			OrgAdmin bool   `json:"org_admin"`
		} `json:"user"`
		Token struct {
			Kind string `json:"kind"`
		} `json:"token"`
	}
	a.wantStatus(a.call("GET", "/v1/me", a.admin, "", &me), http.StatusOK)
	if me.User.Email != "root@acme.test" || !me.User.OrgAdmin || me.Token.Kind != "human" {
		t.Errorf("me = %+v, want the bootstrap admin with a human token", me)
	}

	// The admin creates a project and a developer.
	var project struct {
		Slug              string `json:"slug"`
		AllowSelfApproval bool   `json:"allow_self_approval"`
	}
	a.wantStatus(a.call("POST", "/v1/projects", a.admin, `{"slug":"core","name":"Core"}`, &project), http.StatusCreated)
	if project.Slug != "core" || project.AllowSelfApproval {
		t.Errorf("project = %+v, want core with self-approval off", project)
	}
	var dev struct {
		ID string `json:"id"`
	}
	a.wantStatus(a.call("POST", "/v1/users", a.admin, `{"email":"dev@acme.test","name":"Dev"}`, &dev), http.StatusCreated)

	var member struct {
		Role string `json:"role"`
	}
	a.wantStatus(a.call("PUT", "/v1/projects/core/members/"+dev.ID, a.admin, `{"role":"contributor"}`, &member), http.StatusOK)
	if member.Role != "contributor" {
		t.Errorf("role = %q, want contributor", member.Role)
	}

	// The admin issues the developer's first token; the secret is returned
	// once and never listed again.
	var issued struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	resp := a.call("POST", "/v1/tokens", a.admin, `{"user_id":"`+dev.ID+`","kind":"human","label":"laptop","expires_in_days":30}`, &issued)
	a.wantStatus(resp, http.StatusCreated)
	if !strings.HasPrefix(issued.Secret, "dph_") {
		t.Fatalf("secret = %q, want a dph_ token", issued.Secret)
	}
	if got := resp.header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store on a response carrying a secret", got)
	}
	var tokens struct {
		Items []map[string]any `json:"items"`
	}
	a.wantStatus(a.call("GET", "/v1/tokens", issued.Secret, "", &tokens), http.StatusOK)
	if len(tokens.Items) != 1 {
		t.Fatalf("tokens = %d, want 1", len(tokens.Items))
	}
	for _, field := range []string{"secret", "hash"} {
		if _, leaked := tokens.Items[0][field]; leaked {
			t.Errorf("token listing leaks %q", field)
		}
	}
	if _, ok := tokens.Items[0]["expires_at"]; !ok {
		t.Errorf("token listing lacks expires_at: %v", tokens.Items[0])
	}

	// The developer sees their project but cannot do admin things.
	var projects struct {
		Items []struct {
			Slug string `json:"slug"`
		} `json:"items"`
	}
	a.wantStatus(a.call("GET", "/v1/projects", issued.Secret, "", &projects), http.StatusOK)
	if len(projects.Items) != 1 || projects.Items[0].Slug != "core" {
		t.Errorf("developer's projects = %+v, want only core", projects.Items)
	}
	var refused errorResponse
	a.wantStatus(a.call("POST", "/v1/projects", issued.Secret, `{"slug":"mine","name":"Mine"}`, &refused), http.StatusForbidden)
	if refused.Error.Code != "forbidden" {
		t.Errorf("error code = %q, want forbidden", refused.Error.Code)
	}
	a.wantStatus(a.call("GET", "/v1/audit", issued.Secret, "", nil), http.StatusForbidden)

	// Revoking the token locks the developer out.
	a.wantStatus(a.call("DELETE", "/v1/tokens/"+issued.ID, a.admin, "", nil), http.StatusNoContent)
	a.wantStatus(a.call("GET", "/v1/me", issued.Secret, "", nil), http.StatusUnauthorized)

	// Everything above is in the audit log, newest first, tagged with the
	// request that caused it.
	var audit struct {
		Items []struct {
			ID        string `json:"id"`
			Action    string `json:"action"`
			Outcome   string `json:"outcome"`
			RequestID string `json:"request_id"`
		} `json:"items"`
	}
	a.wantStatus(a.call("GET", "/v1/audit", a.admin, "", &audit), http.StatusOK)
	var got []string
	for _, event := range audit.Items {
		got = append(got, event.Action+":"+event.Outcome)
		if event.Action != "org.bootstrap" && event.RequestID == "" {
			t.Errorf("audit event %s has no request id", event.Action)
		}
	}
	want := []string{
		"token.revoke:ok", "audit.list:denied", "project.create:denied", "token.issue:ok",
		"member.set:ok", "user.create:ok", "project.create:ok", "org.bootstrap:ok",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("audit trail =\n  %v\nwant\n  %v", got, want)
	}

	// Paging walks backwards from a given event.
	var page struct {
		Items []struct {
			Action string `json:"action"`
		} `json:"items"`
	}
	a.wantStatus(a.call("GET", "/v1/audit?limit=2&before="+audit.Items[0].ID, a.admin, "", &page), http.StatusOK)
	if len(page.Items) != 2 || page.Items[0].Action != "audit.list" {
		t.Errorf("page = %+v, want 2 events starting at audit.list", page.Items)
	}
}

func TestBadRequests(t *testing.T) {
	a := newAPI(t, nil)
	cases := []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"malformed JSON", "POST", "/v1/projects", `{"slug":`, http.StatusBadRequest, "invalid"},
		{"unknown field", "POST", "/v1/projects", `{"slug":"core","name":"Core","owner":"me"}`, http.StatusBadRequest, "invalid"},
		{"bad slug", "POST", "/v1/projects", `{"slug":"Not A Slug","name":"X"}`, http.StatusBadRequest, "invalid"},
		{"bad email", "POST", "/v1/users", `{"email":"nope","name":"X"}`, http.StatusBadRequest, "invalid"},
		{"bad token kind", "POST", "/v1/tokens", `{"kind":"robot","label":"x"}`, http.StatusBadRequest, "invalid"},
		{"negative lifetime", "POST", "/v1/tokens", `{"kind":"agent","label":"x","expires_in_days":-1}`, http.StatusBadRequest, "invalid"},
		{"bad user id", "PUT", "/v1/projects/core/members/not-an-id", `{"role":"reader"}`, http.StatusBadRequest, "invalid"},
		{"bad role", "PUT", "/v1/projects/core/members/0190a6a0-0000-7000-8000-000000000000", `{"role":"owner"}`, http.StatusBadRequest, "invalid"},
		{"bad audit limit", "GET", "/v1/audit?limit=many", ``, http.StatusBadRequest, "invalid"},
		{"unknown project", "GET", "/v1/projects/missing/members", ``, http.StatusNotFound, "not_found"},
		{"unknown token", "DELETE", "/v1/tokens/0190a6a0-0000-7000-8000-000000000000", ``, http.StatusNotFound, "not_found"},
		{"oversized body", "POST", "/v1/projects", `{"slug":"big","name":"` + strings.Repeat("x", 1<<20) + `"}`, http.StatusBadRequest, "invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body errorResponse
			resp := a.call(tc.method, tc.path, a.admin, tc.body, &body)
			if resp.status != tc.status || body.Error.Code != tc.code {
				t.Errorf("status = %d, code = %q (%s); want %d %s",
					resp.status, body.Error.Code, body.Error.Message, tc.status, tc.code)
			}
		})
	}

	t.Run("duplicate project", func(t *testing.T) {
		a.wantStatus(a.call("POST", "/v1/projects", a.admin, `{"slug":"dup","name":"Dup"}`, nil), http.StatusCreated)
		var body errorResponse
		a.wantStatus(a.call("POST", "/v1/projects", a.admin, `{"slug":"dup","name":"Dup"}`, &body), http.StatusConflict)
		if body.Error.Code != "conflict" {
			t.Errorf("code = %q, want conflict", body.Error.Code)
		}
	})
}

func TestRequestID(t *testing.T) {
	a := newAPI(t, nil)

	resp := a.call("GET", "/healthz", "", "", nil)
	if resp.header.Get("X-Request-ID") == "" {
		t.Error("response has no generated X-Request-ID")
	}

	send := func(id string) string {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", a.server.URL+"/healthz", nil)
		req.Header.Set("X-Request-ID", id)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.Header.Get("X-Request-ID")
	}
	if got := send("trace-123"); got != "trace-123" {
		t.Errorf("X-Request-ID = %q, want the caller's plain ID kept", got)
	}
	if got := send("bad id with spaces"); got == "bad id with spaces" || got == "" {
		t.Errorf("X-Request-ID = %q, want an unsafe ID replaced", got)
	}
}

func TestInviteAndLogin(t *testing.T) {
	a := newAPI(t, nil)
	a.wantStatus(a.call("POST", "/v1/projects", a.admin, `{"slug":"core","name":"Core"}`, nil), http.StatusCreated)

	var invite dto.Invite
	resp := a.call("POST", "/v1/invites", a.admin,
		`{"email":"dev@acme.test","name":"Dev","project":"core","role":"contributor","expires_in_days":2}`, &invite)
	a.wantStatus(resp, http.StatusCreated)
	if invite.Email != "dev@acme.test" || invite.Project != "core" || invite.Role != "contributor" ||
		invite.State != "pending" || !strings.HasPrefix(invite.Code, "dpi_") {
		t.Fatalf("invite = %+v", invite)
	}
	if got := resp.header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store on a response carrying a code", got)
	}
	var bad errorResponse
	a.wantStatus(a.call("POST", "/v1/invites", a.admin, `{"email":"x@acme.test","name":"X","expires_in_days":31}`, &bad), http.StatusBadRequest)

	// Login needs no bearer token.
	var login dto.Login
	resp = a.call("POST", "/v1/login", "", `{"code":"`+invite.Code+`","label":"dev-mbp cli"}`, &login)
	a.wantStatus(resp, http.StatusCreated)
	if login.User.Email != "dev@acme.test" || login.Token.Kind != "human" || login.Token.Label != "dev-mbp cli" ||
		!strings.HasPrefix(login.Token.Secret, "dph_") {
		t.Fatalf("login = %+v", login)
	}
	if got := resp.header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store on a response carrying a secret", got)
	}
	var projects dto.List[dto.Project]
	a.wantStatus(a.call("GET", "/v1/projects", login.Token.Secret, "", &projects), http.StatusOK)
	if len(projects.Items) != 1 || projects.Items[0].Slug != "core" {
		t.Errorf("projects = %+v, want core", projects)
	}

	// A code works once, and a wrong one says why without saying which.
	var again errorResponse
	a.wantStatus(a.call("POST", "/v1/login", "", `{"code":"`+invite.Code+`","label":"x"}`, &again), http.StatusUnauthorized)
	if !strings.Contains(again.Error.Message, "already used") {
		t.Errorf("message = %q", again.Error.Message)
	}

	var list dto.List[dto.Invite]
	a.wantStatus(a.call("GET", "/v1/invites", a.admin, "", &list), http.StatusOK)
	if len(list.Items) != 1 || list.Items[0].State != "used" || list.Items[0].UsedBy == "" {
		t.Errorf("invites = %+v", list)
	}
	a.wantStatus(a.call("DELETE", "/v1/invites/"+invite.ID, a.admin, "", nil), http.StatusConflict)
	// A developer cannot invite.
	a.wantStatus(a.call("POST", "/v1/invites", login.Token.Secret, `{"email":"x@acme.test","name":"X"}`, nil), http.StatusForbidden)
}

func TestSignInCodes(t *testing.T) {
	a := newAPI(t, nil)
	var code dto.SignInCode
	resp := a.call("POST", "/v1/signin-codes", a.admin, "", &code)
	a.wantStatus(resp, http.StatusCreated)
	if !strings.HasPrefix(code.Code, "dps_") || time.Until(code.ExpiresAt) > 3*time.Minute {
		t.Fatalf("code = %+v", code)
	}
	if got := resp.header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	a.wantStatus(a.call("POST", "/v1/signin-codes", "", "", nil), http.StatusUnauthorized)

	var login dto.Login
	a.wantStatus(a.call("POST", "/v1/login", "", `{"code":"`+code.Code+`","label":"laptop"}`, &login), http.StatusCreated)
	if login.User.Email != "root@acme.test" || login.Token.Kind != "human" || login.Token.ExpiresAt == nil {
		t.Fatalf("login = %+v", login)
	}
	a.wantStatus(a.call("POST", "/v1/login", "", `{"code":"`+code.Code+`","label":"again"}`, nil), http.StatusUnauthorized)
}

func TestLoginOptions(t *testing.T) {
	a := newAPI(t, nil)
	var opts dto.LoginOptions
	a.wantStatus(a.call("GET", "/v1/login/options", "", "", &opts), http.StatusOK)
	if opts.SSO {
		t.Error("SSO offered without a provider")
	}
}

func TestWebPageIsMounted(t *testing.T) {
	a := newAPI(t, nil)
	if got := a.call("GET", "/web/proposals", "", "", nil).header.Get("X-Web-Page"); got != "/web/proposals" {
		t.Fatalf("X-Web-Page = %q", got)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(t.Context(), "GET", a.server.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/web/" {
		t.Fatalf("GET / = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestDisableUser(t *testing.T) {
	a := newAPI(t, nil)
	var bob dto.User
	a.wantStatus(a.call("POST", "/v1/users", a.admin, `{"email":"bob@acme.test","name":"Bob"}`, &bob), http.StatusCreated)
	var issued dto.Token
	a.wantStatus(a.call("POST", "/v1/tokens", a.admin, `{"user_id":"`+bob.ID+`","kind":"human","label":"laptop"}`, &issued), http.StatusCreated)

	// An admin sees Bob's tokens; Bob cannot see the admin's.
	var tokens dto.List[dto.Token]
	a.wantStatus(a.call("GET", "/v1/tokens?user="+bob.ID, a.admin, "", &tokens), http.StatusOK)
	if len(tokens.Items) != 1 || tokens.Items[0].Label != "laptop" || tokens.Items[0].Secret != "" {
		t.Fatalf("tokens = %+v", tokens)
	}
	var me dto.Me
	a.wantStatus(a.call("GET", "/v1/me", a.admin, "", &me), http.StatusOK)
	a.wantStatus(a.call("GET", "/v1/tokens?user="+me.User.ID, issued.Secret, "", nil), http.StatusForbidden)
	a.wantStatus(a.call("GET", "/v1/tokens?user=nope", a.admin, "", nil), http.StatusBadRequest)
	// Bob cannot disable anyone.
	a.wantStatus(a.call("POST", "/v1/users/"+me.User.ID+"/disable", issued.Secret, "", nil), http.StatusForbidden)

	var res dto.DisabledUser
	a.wantStatus(a.call("POST", "/v1/users/"+bob.ID+"/disable", a.admin, "", &res), http.StatusOK)
	if res.User.DisabledAt == nil || res.TokensRevoked != 1 {
		t.Fatalf("disable = %+v", res)
	}
	a.wantStatus(a.call("GET", "/v1/me", issued.Secret, "", nil), http.StatusUnauthorized)
	var users dto.List[dto.User]
	a.wantStatus(a.call("GET", "/v1/users", a.admin, "", &users), http.StatusOK)
	for _, u := range users.Items {
		if (u.ID == bob.ID) != (u.DisabledAt != nil) {
			t.Errorf("user %s disabled_at = %v", u.Email, u.DisabledAt)
		}
	}
	a.wantStatus(a.call("POST", "/v1/users/"+me.User.ID+"/disable", a.admin, "", nil), http.StatusBadRequest)

	var enabled dto.User
	a.wantStatus(a.call("POST", "/v1/users/"+bob.ID+"/enable", a.admin, "", &enabled), http.StatusOK)
	if enabled.DisabledAt != nil {
		t.Fatalf("enabled = %+v", enabled)
	}
	// The old token stays revoked.
	a.wantStatus(a.call("GET", "/v1/me", issued.Secret, "", nil), http.StatusUnauthorized)
	a.wantStatus(a.call("POST", "/v1/users/"+domain.NewID().String()+"/disable", a.admin, "", nil), http.StatusNotFound)
}

func TestDeleteProject(t *testing.T) {
	a := newAPI(t, nil)
	a.wantStatus(a.call("POST", "/v1/projects", a.admin, `{"slug":"old","name":"Old docs"}`, nil), http.StatusCreated)
	var bob dto.User
	a.wantStatus(a.call("POST", "/v1/users", a.admin, `{"email":"bob@acme.test","name":"Bob"}`, &bob), http.StatusCreated)
	a.wantStatus(a.call("PUT", "/v1/projects/old/members/"+bob.ID, a.admin, `{"role":"admin"}`, nil), http.StatusOK)
	var bobs dto.Token
	a.wantStatus(a.call("POST", "/v1/tokens", a.admin, `{"user_id":"`+bob.ID+`","kind":"human","label":"laptop"}`, &bobs), http.StatusCreated)

	// A project admin is not enough.
	a.wantStatus(a.call("DELETE", "/v1/projects/old", bobs.Secret, "", nil), http.StatusForbidden)

	var res dto.DeletedProject
	a.wantStatus(a.call("DELETE", "/v1/projects/old", a.admin, "", &res), http.StatusOK)
	if res.Project.Slug != "old" || res.Project.Name != "Old docs" || res.Documents != 0 {
		t.Errorf("delete = %+v", res)
	}
	var projects dto.List[dto.Project]
	a.wantStatus(a.call("GET", "/v1/projects", a.admin, "", &projects), http.StatusOK)
	if len(projects.Items) != 0 {
		t.Errorf("projects after delete = %+v", projects.Items)
	}
	a.wantStatus(a.call("DELETE", "/v1/projects/old", a.admin, "", nil), http.StatusNotFound)

	// With ?purge=true the answer says the history was purged too.
	a.wantStatus(a.call("POST", "/v1/projects", a.admin, `{"slug":"old","name":"Old docs"}`, nil), http.StatusCreated)
	a.wantStatus(a.call("DELETE", "/v1/projects/old?purge=maybe", a.admin, "", nil), http.StatusBadRequest)
	res = dto.DeletedProject{}
	a.wantStatus(a.call("DELETE", "/v1/projects/old?purge=true", a.admin, "", &res), http.StatusOK)
	if !res.Purged {
		t.Errorf("delete with purge = %+v", res)
	}
}

// The use cases are told where a request came from, the web page's too.
func TestRequestsCarryTheirClient(t *testing.T) {
	a := newAPI(t, nil)
	req, err := http.NewRequestWithContext(t.Context(), "GET", a.server.URL+"/web/tokens", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", "test-browser/1")
	// Not from a trusted proxy, so not believed.
	req.Header.Set("X-Forwarded-For", "203.0.113.50")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if got := res.Header.Get("X-Web-Client"); got != "127.0.0.1 test-browser/1" {
		t.Errorf("client = %q", got)
	}
}
