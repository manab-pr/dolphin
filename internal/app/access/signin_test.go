package access_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/reqctx"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestSignInCode(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	bob := e.user("bob@acme.test", domain.TokenHuman, "")
	code, expires, err := e.svc.CreateSignInCode(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(code, domain.SignInPrefix) || expires.Sub(e.clock.now) != access.SignInCodeTTL {
		t.Errorf("code = %q, expires = %v", code, expires)
	}
	res, err := e.svc.Login(ctx, access.LoginInput{Code: code, Label: "web session", TTL: access.WebSessionTTL})
	if err != nil {
		t.Fatal(err)
	}
	session := e.authenticate(res.Secret)
	if session.UserID != bob.UserID || !session.Human() || session.TokenProjectID != nil {
		t.Errorf("session = %+v", session)
	}
	if res.Token.ExpiresAt.Sub(e.clock.now) != access.WebSessionTTL || res.Token.Label != "web session" {
		t.Errorf("token = %+v", res.Token)
	}
	if got := e.lastAudit(); got.Action != "signin.redeem" || got.ActorUserID != bob.UserID || got.Detail["label"] != "web session" {
		t.Errorf("audit = %+v", got)
	}

	// Once only.
	_, err = e.svc.Login(ctx, access.LoginInput{Code: code, Label: "again"})
	wantErr(t, err, domain.ErrUnauthenticated)

	// Not after it expires.
	code, _, err = e.svc.CreateSignInCode(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	e.clock.now = e.clock.now.Add(access.SignInCodeTTL)
	_, err = e.svc.Login(ctx, access.LoginInput{Code: code, Label: "late"})
	wantErr(t, err, domain.ErrUnauthenticated)

	// Agents and project-limited tokens cannot make codes.
	agent := e.user("agent@acme.test", domain.TokenAgent, "")
	_, _, err = e.svc.CreateSignInCode(ctx, agent)
	wantErr(t, err, domain.ErrForbidden)
	e.project("core")
	scoped := e.user("scoped@acme.test", domain.TokenHuman, "core")
	_, _, err = e.svc.CreateSignInCode(ctx, scoped)
	wantErr(t, err, domain.ErrForbidden)

	// Anything else is not a code.
	_, err = e.svc.Login(ctx, access.LoginInput{Code: "dph_token", Label: "x"})
	wantErr(t, err, domain.ErrUnauthenticated)
	_, err = e.svc.Login(ctx, access.LoginInput{Code: domain.NewSignInCode(), Label: "x", TTL: time.Hour})
	wantErr(t, err, domain.ErrUnauthenticated)
}

// A code made with a short-lived token, such as a web session, must not
// give a token that outlives it.
func TestSignInCodeDoesNotOutliveItsToken(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	bob := e.user("bob@acme.test", domain.TokenHuman, "")
	code, _, err := e.svc.CreateSignInCode(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	session, err := e.svc.Login(ctx, access.LoginInput{Code: code, Label: "web session", TTL: access.WebSessionTTL})
	if err != nil {
		t.Fatal(err)
	}
	code, _, err = e.svc.CreateSignInCode(ctx, e.authenticate(session.Secret))
	if err != nil {
		t.Fatal(err)
	}
	long, err := e.svc.Login(ctx, access.LoginInput{Code: code, Label: "ten years", TTL: 3650 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if !long.Token.ExpiresAt.Equal(*session.Token.ExpiresAt) {
		t.Errorf("token expires %v, want no later than the session's %v", long.Token.ExpiresAt, session.Token.ExpiresAt)
	}

	// A code whose token expired before it was used gives nothing.
	e.clock.now = session.Token.ExpiresAt.Add(-time.Second)
	code, _, err = e.svc.CreateSignInCode(ctx, e.authenticate(session.Secret))
	if err != nil {
		t.Fatal(err)
	}
	e.clock.now = *session.Token.ExpiresAt
	_, err = e.svc.Login(ctx, access.LoginInput{Code: code, Label: "late"})
	wantErr(t, err, domain.ErrUnauthenticated)
}

func TestMaxTokenLifetime(t *testing.T) {
	store := memory.NewStore()
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	const limit = 30 * 24 * time.Hour
	svc := access.NewService(access.Deps{
		Tx: store, Orgs: store, Users: store, Projects: store, Members: store, Tokens: store, Invites: store,
		SignInCodes: codes, Audit: store, Clock: clock, MaxTokenTTL: limit,
	})
	ctx := t.Context()
	res, err := svc.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	admin, err := svc.Authenticate(ctx, res.Secret)
	if err != nil {
		t.Fatal(err)
	}
	for name, ttl := range map[string]time.Duration{"no expiry": 0, "longer": 365 * 24 * time.Hour} {
		tok, _, err := svc.IssueToken(ctx, admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: name, TTL: ttl})
		if err != nil {
			t.Fatal(err)
		}
		if tok.ExpiresAt == nil || tok.ExpiresAt.Sub(clock.now) != limit {
			t.Errorf("%s: expires %v, want in %v", name, tok.ExpiresAt, limit)
		}
	}
	short, _, err := svc.IssueToken(ctx, admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "short", TTL: time.Hour})
	if err != nil || short.ExpiresAt.Sub(clock.now) != time.Hour {
		t.Errorf("a shorter lifetime was changed: %v, %v", short.ExpiresAt, err)
	}
	// A login's default of 90 days is cut too.
	_, code, err := svc.CreateInvite(ctx, admin, access.CreateInviteInput{Email: "new@acme.test", Name: "New"})
	if err != nil {
		t.Fatal(err)
	}
	login, err := svc.Login(ctx, access.LoginInput{Code: code, Label: "laptop"})
	if err != nil || login.Token.ExpiresAt.Sub(clock.now) != limit {
		t.Errorf("login token expires %v, %v; want in %v", login.Token.ExpiresAt, err, limit)
	}
}

// A human token can issue tokens, so one it issues does not outlive it.
func TestHumanTokensDoNotOutliveTheirIssuer(t *testing.T) {
	store := memory.NewStore()
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	svc := access.NewService(access.Deps{
		Tx: store, Orgs: store, Users: store, Projects: store, Members: store, Tokens: store, Invites: store,
		SignInCodes: codes, Audit: store, Clock: clock,
	})
	ctx := t.Context()
	res, err := svc.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := svc.Authenticate(ctx, res.Secret)
	if err != nil {
		t.Fatal(err)
	}
	// A token that expires issues the others.
	parent, secret, err := svc.IssueToken(ctx, root, access.IssueTokenInput{Kind: domain.TokenHuman, Label: "laptop", TTL: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	for name, ttl := range map[string]time.Duration{"no expiry": 0, "longer": 365 * 24 * time.Hour} {
		tok, _, err := svc.IssueToken(ctx, p, access.IssueTokenInput{Kind: domain.TokenHuman, Label: name, TTL: ttl})
		if err != nil {
			t.Fatal(err)
		}
		if tok.ExpiresAt == nil || !tok.ExpiresAt.Equal(*parent.ExpiresAt) {
			t.Errorf("%s: a human token expires %v, want with its issuer at %v", name, tok.ExpiresAt, parent.ExpiresAt)
		}
	}
	short, _, err := svc.IssueToken(ctx, p, access.IssueTokenInput{Kind: domain.TokenHuman, Label: "short", TTL: time.Hour})
	if err != nil || short.ExpiresAt.Sub(clock.now) != time.Hour {
		t.Errorf("a shorter lifetime was changed: %v, %v", short.ExpiresAt, err)
	}
	// An agent token cannot issue anything, and keeps what was asked for.
	agent, _, err := svc.IssueToken(ctx, p, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "agent"})
	if err != nil || agent.ExpiresAt != nil {
		t.Errorf("an agent token expires %v, %v; want never", agent.ExpiresAt, err)
	}
}

// A browser session ends when it has not been used for its idle limit,
// and otherwise lasts until it expires.
func TestSessionsEndWhenIdle(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	signIn := func() string {
		t.Helper()
		code, _, err := e.svc.CreateSignInCode(ctx, e.admin)
		if err != nil {
			t.Fatal(err)
		}
		res, err := e.svc.Login(ctx, access.LoginInput{Code: code, Label: "web session", TTL: 30 * 24 * time.Hour, IdleTimeout: 7 * 24 * time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		if res.Token.IdleTimeout != 7*24*time.Hour {
			t.Fatalf("idle timeout = %v", res.Token.IdleTimeout)
		}
		return res.Secret
	}
	// Used every six days, it lasts the whole month and no longer.
	used := signIn()
	// Never used after signing in, it ends after a week.
	left := signIn()
	for day := 6; day < 30; day += 6 {
		e.clock.now = e.clock.now.Add(6 * 24 * time.Hour)
		if _, err := e.svc.Authenticate(ctx, used); err != nil {
			t.Fatalf("day %d: a session in use ended: %v", day, err)
		}
	}
	if _, err := e.svc.Authenticate(ctx, left); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("a session left for weeks still works: %v", err)
	}
	e.clock.now = e.clock.now.Add(6*24*time.Hour + time.Minute)
	if _, err := e.svc.Authenticate(ctx, used); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("a session outlived its 30 days: %v", err)
	}
	// One day short of the limit is fine; the limit itself is not.
	third := signIn()
	e.clock.now = e.clock.now.Add(7*24*time.Hour - time.Second)
	if _, err := e.svc.Authenticate(ctx, third); err != nil {
		t.Errorf("a session just inside its idle limit ended: %v", err)
	}
	if _, err := e.svc.Login(ctx, access.LoginInput{Code: "dps_x", Label: "x", IdleTimeout: -time.Hour}); err == nil {
		t.Error("a negative idle limit was accepted")
	}
}

// A web page session older than an hour cannot do what would take the hub
// over; a CLI login can, and so can a session that is new.
func TestRecentSignIn(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	bob := e.user("bob@acme.test", domain.TokenHuman, "")
	session := func() domain.Principal {
		t.Helper()
		code, _, err := e.svc.CreateSignInCode(ctx, e.admin)
		if err != nil {
			t.Fatal(err)
		}
		res, err := e.svc.Login(ctx, access.LoginInput{Code: code, Label: "web session", Session: true})
		if err != nil {
			t.Fatal(err)
		}
		return e.authenticate(res.Secret)
	}
	dangerous := map[string]func(domain.Principal) error{
		"disable": func(p domain.Principal) error { _, _, err := e.svc.DisableUser(ctx, p, bob.UserID); return err },
		"org admin": func(p domain.Principal) error {
			_, err := e.svc.CreateUser(ctx, p, access.CreateUserInput{Email: "x" + domain.NewID().String() + "@acme.test", Name: "X", OrgAdmin: true})
			return err
		},
		"invite an admin": func(p domain.Principal) error {
			_, _, err := e.svc.CreateInvite(ctx, p, access.CreateInviteInput{Email: "root@acme.test"})
			return err
		},
		"token for another": func(p domain.Principal) error {
			_, _, err := e.svc.IssueToken(ctx, p, access.IssueTokenInput{UserID: bob.UserID, Kind: domain.TokenHuman, Label: "x"})
			return err
		},
		// Either would be a credential that counts as newly signed in.
		"human token for oneself": func(p domain.Principal) error {
			_, _, err := e.svc.IssueToken(ctx, p, access.IssueTokenInput{Kind: domain.TokenHuman, Label: "x"})
			return err
		},
		"sign-in code": func(p domain.Principal) error {
			_, _, err := e.svc.CreateSignInCode(ctx, p)
			return err
		},
	}
	old := session()
	if !old.Session {
		t.Fatal("the principal of a session does not say so")
	}
	e.clock.now = e.clock.now.Add(access.RecentSignInWindow + time.Second)
	for name, do := range dangerous {
		if err := do(old); !errors.Is(err, access.ErrSignInAgain) {
			t.Errorf("%s from an old session: %v", name, err)
		}
		if got := e.lastAudit(); got.Outcome != domain.AuditDenied {
			t.Errorf("%s: the refusal is not audited: %+v", name, got)
		}
	}
	if _, _, err := e.svc.CreateInvite(ctx, old, access.CreateInviteInput{Email: "new@acme.test", Name: "New"}); err != nil {
		t.Errorf("an ordinary invite from an old session: %v", err)
	}
	if _, _, err := e.svc.IssueToken(ctx, old, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "laptop"}); err != nil {
		t.Errorf("an agent token for oneself from an old session: %v", err)
	}
	for name, do := range dangerous {
		if name == "disable" {
			continue // Last, below: it ends what the others need.
		}
		if err := do(e.admin); err != nil {
			t.Errorf("%s from a CLI login: %v", name, err)
		}
	}
	if err := dangerous["disable"](session()); err != nil {
		t.Errorf("disable from a new session: %v", err)
	}
}

// A token shows where it was made and last used from, and a new address
// is recorded at once.
func TestTokensRememberWhereTheyAreUsedFrom(t *testing.T) {
	e := newEnv(t)
	from := func(addr string) context.Context {
		return reqctx.WithClient(t.Context(), reqctx.Client{Address: addr, Agent: strings.Repeat("a", 500) + "\u202e"})
	}
	code, _, err := e.svc.CreateSignInCode(t.Context(), e.admin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Login(from("198.51.100.4"), access.LoginInput{Code: code, Label: "web session", Session: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Token.CreatedFrom != "198.51.100.4" || len(res.Token.UserAgent) != 200 {
		t.Errorf("token = %+v", res.Token)
	}
	lastFrom := func() string {
		t.Helper()
		tokens, err := e.svc.ListUserTokens(t.Context(), e.admin, e.admin.UserID)
		if err != nil {
			t.Fatal(err)
		}
		for _, tok := range tokens {
			if tok.ID == res.Token.ID {
				return tok.LastUsedFrom
			}
		}
		t.Fatal("the token is not listed")
		return ""
	}
	for _, addr := range []string{"198.51.100.4", "203.0.113.9"} {
		if _, err := e.svc.Authenticate(from(addr), res.Secret); err != nil {
			t.Fatal(err)
		}
		if got := lastFrom(); got != addr {
			t.Errorf("last used from %q, want %q", got, addr)
		}
	}
	// Local mode knows no address, and does not forget the last one.
	if _, err := e.svc.Authenticate(t.Context(), res.Secret); err != nil {
		t.Fatal(err)
	}
	if got := lastFrom(); got != "203.0.113.9" {
		t.Errorf("last used from %q after a use without an address", got)
	}
}
