package access_test

import (
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestEnsureFirstAdmin(t *testing.T) {
	ctx := t.Context()
	store := memory.NewStore()
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	svc := newService(store, store, clock)
	in := access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "Lead@Acme.test", Name: "Lead"}

	// The first start creates the org and the admin, with an invite.
	code, err := svc.EnsureFirstAdmin(ctx, in)
	if err != nil || !strings.HasPrefix(code, domain.InvitePrefix) {
		t.Fatalf("code = %q, %v", code, err)
	}
	// The next start, before the admin logged in, gives a new code and
	// cancels the old one, which may only survive in a lost log.
	again, err := svc.EnsureFirstAdmin(ctx, in)
	if err != nil || again == "" || again == code {
		t.Fatalf("again = %q, %v", again, err)
	}
	if _, err := svc.Login(ctx, access.LoginInput{Code: code, Label: "old"}); err == nil {
		t.Fatal("the previous code still works")
	}
	code = again

	// The code logs the admin in, as an org admin.
	res, err := svc.Login(ctx, access.LoginInput{Code: code, Label: "laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Email != "lead@acme.test" || !res.User.OrgAdmin {
		t.Fatalf("user = %+v", res.User)
	}
	admin, err := svc.Authenticate(ctx, res.Secret)
	if err != nil || !admin.OrgWide() {
		t.Fatalf("admin = %+v, %v", admin, err)
	}
	// Once the admin has a token, nothing more.
	if again, err := svc.EnsureFirstAdmin(ctx, in); err != nil || again != "" {
		t.Fatalf("after login = %q, %v", again, err)
	}

	// When every token is gone and no invite waits, a new invite.
	if err := svc.RevokeToken(ctx, admin, admin.TokenID); err != nil {
		t.Fatal(err)
	}
	code, err = svc.EnsureFirstAdmin(ctx, in)
	if err != nil || code == "" {
		t.Fatalf("after revoking = %q, %v", code, err)
	}
	// And again once that invite expires unused.
	clock.now = clock.now.Add(access.DefaultInviteTTL)
	if code, err = svc.EnsureFirstAdmin(ctx, in); err != nil || code == "" {
		t.Fatalf("after expiry = %q, %v", code, err)
	}

	events, err := svc.ListAudit(ctx, mustAuth(t, svc, code), domain.AuditFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if events[len(events)-1].Action != "org.bootstrap" {
		t.Errorf("first event = %+v", events[len(events)-1])
	}
}

// mustAuth logs in with an invite code and returns the principal.
func mustAuth(t *testing.T, svc *access.Service, code string) domain.Principal {
	t.Helper()
	res, err := svc.Login(t.Context(), access.LoginInput{Code: code, Label: "x"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.Authenticate(t.Context(), res.Secret)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEnsureFirstAdminRefusals(t *testing.T) {
	e := newEnv(t) // org acme, admin root@acme.test
	ctx := t.Context()

	// Bad settings.
	_, err := e.svc.EnsureFirstAdmin(ctx, access.BootstrapInput{OrgSlug: "Not A Slug", OrgName: "X", Email: "a@b.test", Name: "A"})
	wantErr(t, err, domain.ErrInvalid)

	// An admin email that is not a user of the existing org.
	_, err = e.svc.EnsureFirstAdmin(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "who@acme.test", Name: "Who"})
	if err == nil || !strings.Contains(err.Error(), "not a user of org") {
		t.Fatalf("err = %v", err)
	}

	// A user who is not an org admin gets no admin invite.
	e.user("bob@acme.test", domain.TokenAgent, "")
	_, err = e.svc.EnsureFirstAdmin(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "bob@acme.test", Name: "Bob"})
	if err == nil || !strings.Contains(err.Error(), "not an org admin") {
		t.Fatalf("err = %v", err)
	}

	// The bootstrap admin, who has a token, needs nothing.
	code, err := e.svc.EnsureFirstAdmin(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil || code != "" {
		t.Fatalf("code = %q, %v", code, err)
	}
}
