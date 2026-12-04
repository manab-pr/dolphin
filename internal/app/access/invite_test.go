package access_test

import (
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
)

func (e *env) invite(in access.CreateInviteInput) (access.InviteView, string) {
	e.t.Helper()
	view, code, err := e.svc.CreateInvite(e.t.Context(), e.admin, in)
	if err != nil {
		e.t.Fatalf("create invite: %v", err)
	}
	return view, code
}

func (e *env) redeem(code string) access.RedeemResult {
	e.t.Helper()
	res, err := e.svc.RedeemInvite(e.t.Context(), access.RedeemInviteInput{Code: code, Label: "alice-mbp cli"})
	if err != nil {
		e.t.Fatalf("redeem: %v", err)
	}
	return res
}

func TestInviteMakesAMemberWhoCanSignIn(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	view, code := e.invite(access.CreateInviteInput{Email: "Alice@Acme.test", Name: "Alice", ProjectSlug: "core", Role: domain.RoleContributor})
	if view.Email != "alice@acme.test" || view.Project != "core" || view.Role != domain.RoleContributor {
		t.Errorf("invite = %+v", view)
	}
	if got := view.ExpiresAt.Sub(view.CreatedAt); got != access.DefaultInviteTTL {
		t.Errorf("invite lifetime = %v, want %v", got, access.DefaultInviteTTL)
	}
	if view.Hash != domain.HashTokenSecret(code) || code[:4] != domain.InvitePrefix {
		t.Errorf("code %q does not match the stored hash", code)
	}
	if got := e.lastAudit(); got.Action != "invite.create" || got.TargetID != view.ID.String() {
		t.Errorf("audit = %+v", got)
	}

	res := e.redeem(code)
	if res.User.Email != "alice@acme.test" || res.User.Name != "Alice" || res.User.OrgAdmin {
		t.Errorf("user = %+v", res.User)
	}
	if res.Token.Kind != domain.TokenHuman || res.Token.Label != "alice-mbp cli" || res.Token.ProjectID != nil {
		t.Errorf("token = %+v", res.Token)
	}
	if res.Token.ExpiresAt == nil || res.Token.ExpiresAt.Sub(e.clock.now) != access.DefaultLoginTTL {
		t.Errorf("token expires_at = %v, want %v from now", res.Token.ExpiresAt, access.DefaultLoginTTL)
	}
	alice := e.authenticate(res.Secret)
	if _, err := e.svc.AuthorizeProject(ctx, alice, "core", domain.RoleContributor); err != nil {
		t.Errorf("alice cannot contribute to core: %v", err)
	}
	got := e.lastAudit()
	if got.Action != "invite.redeem" || got.ActorUserID != res.User.ID || got.TokenID != res.Token.ID || got.Detail["new_user"] != "true" {
		t.Errorf("audit = %+v", got)
	}

	// The code works once.
	_, err := e.svc.RedeemInvite(ctx, access.RedeemInviteInput{Code: code, Label: "again"})
	wantErr(t, err, domain.ErrUnauthenticated)

	invites, err := e.svc.ListInvites(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(invites) != 1 || invites[0].State != domain.InviteUsed || invites[0].Project != "core" ||
		invites[0].UsedBy == nil || *invites[0].UsedBy != res.User.ID {
		t.Errorf("invites = %+v", invites)
	}
}

func TestInviteSignsInAnExistingUser(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	bob := e.user("bob@acme.test", domain.TokenHuman, "")
	e.member("core", bob, domain.RoleApprover)

	// No name is needed for an existing user, and a lower role does not
	// demote them.
	_, code := e.invite(access.CreateInviteInput{Email: "bob@acme.test", ProjectSlug: "core", Role: domain.RoleReader, TTL: time.Hour})
	res := e.redeem(code)
	if res.User.ID != bob.UserID {
		t.Errorf("redeemed as %v, want bob %v", res.User.ID, bob.UserID)
	}
	if _, err := e.svc.AuthorizeProject(ctx, e.authenticate(res.Secret), "core", domain.RoleApprover); err != nil {
		t.Errorf("bob lost his approver role: %v", err)
	}
	if got := e.lastAudit(); got.Detail["new_user"] != "false" {
		t.Errorf("audit = %+v", got)
	}

	// A higher role is granted.
	e.project("web")
	_, code = e.invite(access.CreateInviteInput{Email: "bob@acme.test", ProjectSlug: "web", Role: domain.RoleReader})
	e.redeem(code)
	_, code = e.invite(access.CreateInviteInput{Email: "bob@acme.test", ProjectSlug: "web", Role: domain.RoleApprover})
	e.redeem(code)
	if _, err := e.svc.AuthorizeProject(ctx, bob, "web", domain.RoleApprover); err != nil {
		t.Errorf("bob was not made an approver of web: %v", err)
	}
}

func TestInviteRefusals(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	e.user("bob@acme.test", domain.TokenHuman, "")
	tests := []struct {
		name string
		in   access.CreateInviteInput
		want error
	}{
		{"bad email", access.CreateInviteInput{Email: "nope", Name: "X"}, domain.ErrInvalid},
		{"new user without a name", access.CreateInviteInput{Email: "new@acme.test"}, domain.ErrInvalid},
		{"project without role", access.CreateInviteInput{Email: "new@acme.test", Name: "N", ProjectSlug: "core"}, domain.ErrInvalid},
		{"role without project", access.CreateInviteInput{Email: "new@acme.test", Name: "N", Role: domain.RoleReader}, domain.ErrInvalid},
		{"unknown role", access.CreateInviteInput{Email: "new@acme.test", Name: "N", ProjectSlug: "core", Role: "owner"}, domain.ErrInvalid},
		{"unknown project", access.CreateInviteInput{Email: "new@acme.test", Name: "N", ProjectSlug: "nope", Role: domain.RoleReader}, domain.ErrNotFound},
		{"too long", access.CreateInviteInput{Email: "new@acme.test", Name: "N", TTL: access.MaxInviteTTL + time.Hour}, domain.ErrInvalid},
		{"negative lifetime", access.CreateInviteInput{Email: "new@acme.test", Name: "N", TTL: -time.Hour}, domain.ErrInvalid},
		{"promote existing user", access.CreateInviteInput{Email: "bob@acme.test", OrgAdmin: true}, domain.ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := e.svc.CreateInvite(ctx, e.admin, tt.in)
			wantErr(t, err, tt.want)
		})
	}

	in := access.CreateInviteInput{Email: "new@acme.test", Name: "N"}
	for _, caller := range []domain.Principal{
		e.user("plain@acme.test", domain.TokenHuman, ""),
		e.adminAgent(),
	} {
		_, _, err := e.svc.CreateInvite(ctx, caller, in)
		wantErr(t, err, domain.ErrForbidden)
		_, err = e.svc.ListInvites(ctx, caller)
		wantErr(t, err, domain.ErrForbidden)
	}
}

// adminAgent is an agent token held by the org admin.
func (e *env) adminAgent() domain.Principal {
	e.t.Helper()
	_, secret, err := e.svc.IssueToken(e.t.Context(), e.admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "agent"})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.authenticate(secret)
}

func TestRedeemRefusals(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	redeem := func(code string) error {
		_, err := e.svc.RedeemInvite(ctx, access.RedeemInviteInput{Code: code, Label: "laptop"})
		return err
	}
	wantErr(t, redeem("dph_notaninvite"), domain.ErrUnauthenticated)
	wantErr(t, redeem(domain.NewInviteCode()), domain.ErrUnauthenticated)

	expiring, code := e.invite(access.CreateInviteInput{Email: "late@acme.test", Name: "Late", TTL: time.Hour})
	e.clock.now = expiring.ExpiresAt
	wantErr(t, redeem(code), domain.ErrUnauthenticated)

	revoked, code := e.invite(access.CreateInviteInput{Email: "gone@acme.test", Name: "Gone"})
	if err := e.svc.RevokeInvite(ctx, e.admin, revoked.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, redeem(code), domain.ErrUnauthenticated)
	if got := e.lastAudit(); got.Action != "invite.revoke" {
		t.Errorf("audit = %+v", got)
	}

	used, code := e.invite(access.CreateInviteInput{Email: "used@acme.test", Name: "Used"})
	e.redeem(code)
	wantErr(t, e.svc.RevokeInvite(ctx, e.admin, used.ID), domain.ErrConflict)
	wantErr(t, e.svc.RevokeInvite(ctx, e.admin, domain.NewID()), domain.ErrNotFound)

	_, code = e.invite(access.CreateInviteInput{Email: "x@acme.test", Name: "X"})
	_, err := e.svc.RedeemInvite(ctx, access.RedeemInviteInput{Code: code, Label: ""})
	wantErr(t, err, domain.ErrInvalid)
	_, err = e.svc.RedeemInvite(ctx, access.RedeemInviteInput{Code: code, Label: "l", TTL: -time.Hour})
	wantErr(t, err, domain.ErrInvalid)
	// Neither refusal used the invite up.
	e.redeem(code)
}

func TestRedeemIsAllOrNothing(t *testing.T) {
	store, clock := newEnv(t).store, &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	svc := newService(store, store, clock)
	ctx := t.Context()
	res, err := svc.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "beta", OrgName: "Beta", Email: "root@beta.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	admin, err := svc.Authenticate(ctx, res.Secret)
	if err != nil {
		t.Fatal(err)
	}
	_, code, err := svc.CreateInvite(ctx, admin, access.CreateInviteInput{Email: "new@beta.test", Name: "New"})
	if err != nil {
		t.Fatal(err)
	}
	// With the audit log down, nothing is created and the code still works.
	broken := newService(store, failingAudit{store}, clock)
	_, err = broken.RedeemInvite(ctx, access.RedeemInviteInput{Code: code, Label: "laptop"})
	wantErr(t, err, errAuditDown)
	if _, err := store.UserByEmail(ctx, admin.OrgID, "new@beta.test"); err == nil {
		t.Error("the user was created although the redemption failed")
	}
	if _, err := svc.RedeemInvite(ctx, access.RedeemInviteInput{Code: code, Label: "laptop"}); err != nil {
		t.Errorf("redeem after the failure: %v", err)
	}
}
