package access_test

import (
	"testing"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestDisableUser(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	bob := e.user("bob@acme.test", domain.TokenHuman, "")
	// Bob also has an agent token, a web session and an unused sign-in code.
	_, agentSecret, err := e.svc.IssueToken(ctx, bob, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := e.svc.CreateSignInCode(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	before, err := e.svc.ListUserTokens(ctx, e.admin, bob.UserID)
	if err != nil || len(before) != 2 {
		t.Fatalf("tokens = %v, %v", before, err)
	}

	user, revoked, err := e.svc.DisableUser(ctx, e.admin, bob.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if user.DisabledAt == nil || !user.DisabledAt.Equal(e.clock.now) || revoked != 2 {
		t.Fatalf("user = %+v, revoked = %d", user, revoked)
	}
	if got := e.lastAudit(); got.Action != "user.disable" || got.TargetID != bob.UserID.String() || got.Detail["tokens_revoked"] != "2" {
		t.Errorf("audit = %+v", got)
	}

	// Cut off everywhere at once.
	if _, err := e.svc.Authenticate(ctx, agentSecret); err == nil {
		t.Error("an agent token still works")
	}
	_, err = e.svc.Login(ctx, access.LoginInput{Code: code, Label: "web session"})
	wantErr(t, err, domain.ErrUnauthenticated)
	_, _, err = e.svc.CreateInvite(ctx, e.admin, access.CreateInviteInput{Email: "bob@acme.test"})
	if err == nil {
		t.Error("an admin invited a disabled user")
	}
	_, _, err = e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{UserID: bob.UserID, Kind: domain.TokenHuman, Label: "x"})
	wantErr(t, err, domain.ErrInvalid)

	// Disabling again keeps the first time.
	first := *user.DisabledAt
	e.clock.now = e.clock.now.Add(1)
	user, revoked, err = e.svc.DisableUser(ctx, e.admin, bob.UserID)
	if err != nil || !user.DisabledAt.Equal(first) || revoked != 0 {
		t.Fatalf("again: %+v, %d, %v", user, revoked, err)
	}

	// Enabling lets them log in again, but old tokens stay revoked.
	user, err = e.svc.EnableUser(ctx, e.admin, bob.UserID)
	if err != nil || user.DisabledAt != nil {
		t.Fatalf("enable: %+v, %v", user, err)
	}
	if got := e.lastAudit(); got.Action != "user.enable" {
		t.Errorf("audit = %+v", got)
	}
	if _, err := e.svc.Authenticate(ctx, agentSecret); err == nil {
		t.Error("an old token works again after enabling")
	}
	_, secret, err := e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{UserID: bob.UserID, Kind: domain.TokenHuman, Label: "new"})
	if err != nil {
		t.Fatal(err)
	}
	e.authenticate(secret)
}

func TestDisableUserRules(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	bob := e.user("bob@acme.test", domain.TokenHuman, "")
	carol := e.user("carol@acme.test", domain.TokenHuman, "")

	// Nobody can disable themselves, so an org always keeps an admin.
	_, _, err := e.svc.DisableUser(ctx, e.admin, e.admin.UserID)
	wantErr(t, err, domain.ErrInvalid)

	// Only org admins with a human token.
	_, _, err = e.svc.DisableUser(ctx, bob, carol.UserID)
	wantErr(t, err, domain.ErrForbidden)
	_, err = e.svc.EnableUser(ctx, bob, carol.UserID)
	wantErr(t, err, domain.ErrForbidden)
	_, adminAgent, err := e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = e.svc.DisableUser(ctx, e.authenticate(adminAgent), carol.UserID)
	wantErr(t, err, domain.ErrForbidden)

	// Users of other orgs are not found.
	other, err := e.svc.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "beta", OrgName: "Beta", Email: "root@beta.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = e.svc.DisableUser(ctx, e.admin, other.User.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, err = e.svc.ListUserTokens(ctx, e.admin, other.User.ID)
	wantErr(t, err, domain.ErrNotFound)

	// Anyone lists their own tokens; only admins list someone else's.
	if mine, err := e.svc.ListUserTokens(ctx, bob, bob.UserID); err != nil || len(mine) != 1 {
		t.Errorf("own tokens = %v, %v", mine, err)
	}
	_, err = e.svc.ListUserTokens(ctx, bob, carol.UserID)
	wantErr(t, err, domain.ErrForbidden)

	// Enabling someone who is not disabled changes nothing.
	user, err := e.svc.EnableUser(ctx, e.admin, carol.UserID)
	if err != nil || user.DisabledAt != nil {
		t.Errorf("enable = %+v, %v", user, err)
	}
}
