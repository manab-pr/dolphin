package access_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// fakeIdP signs in whoever it is told to, for the code "good".
type fakeIdP struct {
	id    domain.Identity
	begun []string
}

func (f *fakeIdP) Begin(_ context.Context, state string) (string, string, error) {
	f.begun = append(f.begun, state)
	return "https://idp.test/authorize?state=" + state, "secret:" + state, nil
}

func (f *fakeIdP) Identify(_ context.Context, code, secret string) (domain.Identity, error) {
	if code != "good" || !strings.HasPrefix(secret, "secret:") {
		return domain.Identity{}, domain.Unauthenticatedf(errmsg.SSOFailed)
	}
	return f.id, nil
}

func newSSOEnv(t *testing.T, policy access.SSOPolicy) (*env, *fakeIdP) {
	t.Helper()
	e := newEnv(t)
	idp := &fakeIdP{id: domain.Identity{Issuer: "https://idp.test", Subject: "u1", Email: "Ada@Acme.test", EmailVerified: true, Name: "Ada"}}
	e.svc = access.NewService(access.Deps{
		Tx: e.store, Orgs: e.store, Users: e.store, Projects: e.store, Members: e.store, Tokens: e.store, Invites: e.store,
		SignInCodes: codes, Audit: e.store, Clock: e.clock, SSO: idp, SSOPolicy: policy,
	})
	return e, idp
}

// sso runs a whole sign-in and returns the session it gives.
func (e *env) sso(code string) (access.RedeemResult, error) {
	e.t.Helper()
	ctx := e.t.Context()
	attempt, err := e.svc.BeginSSO(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	signIn, err := e.svc.FinishSSO(ctx, attempt, code)
	if err != nil {
		return access.RedeemResult{}, err
	}
	return e.svc.Login(ctx, access.LoginInput{Code: signIn, Label: "web session", TTL: access.WebSessionTTL})
}

func TestSSOSignsInExistingUsers(t *testing.T) {
	e, idp := newSSOEnv(t, access.SSOPolicy{})
	if !e.svc.SSOEnabled() {
		t.Fatal("SSO is off")
	}
	ada := e.user("ada@acme.test", domain.TokenHuman, "")
	attempt, err := e.svc.BeginSSO(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(attempt.State) < 40 || attempt.URL != "https://idp.test/authorize?state="+attempt.State ||
		attempt.ExpiresAt != e.clock.now.Add(access.SSOAttemptTTL) || idp.begun[0] != attempt.State {
		t.Fatalf("attempt = %+v", attempt)
	}
	res, err := e.sso("good")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.ID != ada.UserID || res.Token.Kind != domain.TokenHuman {
		t.Fatalf("signed in as %+v", res.User)
	}
	events, err := e.svc.ListAudit(t.Context(), e.admin, domain.AuditFilter{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	var login *domain.AuditEvent
	for i := range events {
		if events[i].Action == "sso.login" {
			login = &events[i]
		}
	}
	if login == nil || login.ActorUserID != ada.UserID || login.Detail["subject"] != "u1" || login.Detail["new_user"] != "false" {
		t.Fatalf("audit = %+v", events)
	}
}

func TestSSORefusals(t *testing.T) {
	tests := []struct {
		name   string
		policy access.SSOPolicy
		id     func(*domain.Identity)
		code   string
		want   error
	}{
		{"wrong code", access.SSOPolicy{}, nil, "bad", domain.ErrUnauthenticated},
		{"no account", access.SSOPolicy{}, nil, "good", domain.ErrForbidden},
		{"other domain", access.SSOPolicy{AllowedDomains: []string{"other.test"}}, nil, "good", domain.ErrForbidden},
		{"subdomain is not the domain", access.SSOPolicy{AllowedDomains: []string{"acme.test"}}, func(id *domain.Identity) { id.Email = "ada@evil.acme.test" }, "good", domain.ErrForbidden},
		{"unverified email", access.SSOPolicy{AllowedDomains: []string{"acme.test"}}, func(id *domain.Identity) { id.EmailVerified = false }, "good", domain.ErrUnauthenticated},
		{"no email", access.SSOPolicy{AllowedDomains: []string{"acme.test"}}, func(id *domain.Identity) { id.Email = "" }, "good", domain.ErrUnauthenticated},
		{"unknown org", access.SSOPolicy{OrgSlug: "nope"}, nil, "good", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, idp := newSSOEnv(t, tt.policy)
			if tt.id != nil {
				tt.id(&idp.id)
			}
			_, err := e.sso(tt.code)
			if err == nil {
				t.Fatal("signed in")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			users, _ := e.store.UsersByOrg(t.Context(), e.admin.OrgID)
			if len(users) != 1 {
				t.Errorf("users = %d, want only the admin", len(users))
			}
		})
	}
}

func TestSSOCreatesUsersOfAllowedDomains(t *testing.T) {
	e, _ := newSSOEnv(t, access.SSOPolicy{AllowedDomains: []string{"acme.test"}})
	res, err := e.sso("good")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Email != "ada@acme.test" || res.User.Name != "Ada" || res.User.OrgAdmin {
		t.Fatalf("user = %+v", res.User)
	}
	// They belong to no project until an admin adds them.
	projects, err := e.svc.ListProjects(t.Context(), e.authenticate(res.Secret))
	if err != nil || len(projects) != 0 {
		t.Fatalf("projects = %v, %v", projects, err)
	}
	// The second time, they sign in to the same account.
	again, err := e.sso("good")
	if err != nil || again.User.ID != res.User.ID {
		t.Fatalf("again = %+v, %v", again.User, err)
	}

	// A provider that never says whether it verified addresses.
	e, idp := newSSOEnv(t, access.SSOPolicy{AllowedDomains: []string{"acme.test"}, TrustUnverifiedEmail: true})
	idp.id.EmailVerified, idp.id.Name = false, ""
	res, err = e.sso("good")
	if err != nil || res.User.Name != "ada" {
		t.Fatalf("trusted = %+v, %v", res.User, err)
	}
}

func TestSSORefusesDisabledUsers(t *testing.T) {
	e, _ := newSSOEnv(t, access.SSOPolicy{AllowedDomains: []string{"acme.test"}})
	err := e.store.CreateUser(t.Context(), domain.User{
		ID: domain.NewID(), OrgID: e.admin.OrgID, Email: "ada@acme.test", Name: "Ada",
		CreatedAt: e.clock.now, DisabledAt: new(e.clock.now),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.sso("good")
	wantErr(t, err, domain.ErrForbidden)
}

func TestSSOAttemptsExpire(t *testing.T) {
	e, _ := newSSOEnv(t, access.SSOPolicy{AllowedDomains: []string{"acme.test"}})
	attempt, err := e.svc.BeginSSO(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e.clock.now = e.clock.now.Add(access.SSOAttemptTTL)
	_, err = e.svc.FinishSSO(t.Context(), attempt, "good")
	wantErr(t, err, domain.ErrUnauthenticated)
	// An attempt the hub did not make.
	_, err = e.svc.FinishSSO(t.Context(), access.SSOAttempt{State: "x", ExpiresAt: e.clock.now.Add(time.Hour)}, "good")
	wantErr(t, err, domain.ErrUnauthenticated)
}

func TestSSOOff(t *testing.T) {
	e := newEnv(t)
	if e.svc.SSOEnabled() {
		t.Fatal("SSO is on")
	}
	_, err := e.svc.BeginSSO(t.Context())
	wantErr(t, err, domain.ErrNotFound)
}

func TestSSOPicksTheOrg(t *testing.T) {
	e, _ := newSSOEnv(t, access.SSOPolicy{AllowedDomains: []string{"acme.test"}})
	// A second org makes the choice ambiguous.
	if _, err := e.svc.Bootstrap(t.Context(), access.BootstrapInput{OrgSlug: "beta", OrgName: "Beta", Email: "root@beta.test", Name: "Root"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sso("good"); err == nil || !strings.Contains(err.Error(), "DOLPHIN_OIDC_ORG") {
		t.Fatalf("err = %v", err)
	}

	e2, _ := newSSOEnv(t, access.SSOPolicy{OrgSlug: "beta", AllowedDomains: []string{"acme.test"}})
	if _, err := e2.svc.Bootstrap(t.Context(), access.BootstrapInput{OrgSlug: "beta", OrgName: "Beta", Email: "root@beta.test", Name: "Root"}); err != nil {
		t.Fatal(err)
	}
	res, err := e2.sso("good")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := e2.store.OrgBySlug(t.Context(), "beta")
	if err != nil || res.User.OrgID != beta.ID {
		t.Fatalf("org = %v, want beta (%v)", res.User.OrgID, err)
	}
}

func TestSSOMatchesBySubjectNotEmail(t *testing.T) {
	e, idp := newSSOEnv(t, access.SSOPolicy{AllowedDomains: []string{"acme.test"}})
	ctx := t.Context()
	ada := e.user("ada@acme.test", domain.TokenHuman, "")

	// The first sign-in links the account to who the provider says it is.
	if _, err := e.sso("good"); err != nil {
		t.Fatal(err)
	}
	linked, err := e.store.UserByID(ctx, ada.UserID)
	if err != nil || linked.SSOIssuer != "https://idp.test" || linked.SSOSubject != "u1" {
		t.Fatalf("after the first sign-in: %+v, %v", linked, err)
	}

	// Someone else at the provider who now has the address does not get the account.
	idp.id.Subject = "u2"
	_, err = e.sso("good")
	wantErr(t, err, domain.ErrForbidden)
	if !strings.Contains(err.Error(), "dolphin users unlink") {
		t.Errorf("message = %q", err)
	}
	events, err := e.svc.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 1})
	if err != nil || len(events) != 1 || events[0].Action != "sso.login" || events[0].Outcome != domain.AuditDenied || events[0].Detail["subject"] != "u2" {
		t.Errorf("audit of the refusal = %+v, %v", events, err)
	}
	// Another provider asserting the same subject is someone else too.
	idp.id.Subject, idp.id.Issuer = "u1", "https://other.test"
	_, err = e.sso("good")
	wantErr(t, err, domain.ErrForbidden)

	// The same person with a new address is still the same account, and no second one is made.
	idp.id.Issuer, idp.id.Email = "https://idp.test", "ada.lovelace@acme.test"
	res, err := e.sso("good")
	if err != nil || res.User.ID != ada.UserID || res.User.Email != "ada@acme.test" {
		t.Fatalf("with a new address: %+v, %v", res.User, err)
	}
	if _, err := e.store.UserByEmail(ctx, e.admin.OrgID, "ada.lovelace@acme.test"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("a second account was made: %v", err)
	}

	// Only an org admin unlinks; then the address decides once more.
	_, err = e.svc.UnlinkSSO(ctx, ada, ada.UserID)
	wantErr(t, err, domain.ErrForbidden)
	u, err := e.svc.UnlinkSSO(ctx, e.admin, ada.UserID)
	if err != nil || u.SSOSubject != "" {
		t.Fatalf("unlink: %+v, %v", u, err)
	}
	if _, err := e.svc.UnlinkSSO(ctx, e.admin, ada.UserID); err != nil { // again changes nothing
		t.Fatal(err)
	}
	idp.id.Subject, idp.id.Email = "u2", "ada@acme.test"
	if res, err = e.sso("good"); err != nil || res.User.ID != ada.UserID {
		t.Fatalf("after unlink: %+v, %v", res.User, err)
	}
	if got, _ := e.store.UserByID(ctx, ada.UserID); got.SSOSubject != "u2" {
		t.Errorf("subject after unlink and sign-in = %q", got.SSOSubject)
	}

	// A new person is created with their subject; a provider that names nobody is refused.
	idp.id = domain.Identity{Issuer: "https://idp.test", Subject: "u3", Email: "bob@acme.test", EmailVerified: true, Name: "Bob"}
	if res, err = e.sso("good"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.store.UserByID(ctx, res.User.ID); got.SSOSubject != "u3" {
		t.Errorf("new user's subject = %q", got.SSOSubject)
	}
	idp.id.Subject = ""
	_, err = e.sso("good")
	wantErr(t, err, domain.ErrUnauthenticated)

	// A disabled account stays shut when found by subject.
	if _, _, err := e.svc.DisableUser(ctx, e.admin, res.User.ID); err != nil {
		t.Fatal(err)
	}
	idp.id.Subject = "u3"
	_, err = e.sso("good")
	wantErr(t, err, domain.ErrForbidden)
}

// racingUsers is the store as a sign-in sees it when another sign-in links
// the same account just after this one looked the account up.
type racingUsers struct {
	*memory.Store
	other func(domain.User)
}

func (r racingUsers) UserByEmail(ctx context.Context, orgID domain.ID, email string) (domain.User, error) {
	user, err := r.Store.UserByEmail(ctx, orgID, email)
	if err == nil {
		r.other(user)
	}
	return user, err
}

// Of two first sign-ins with one address at the same moment, only one
// links the account; the other is refused like any later one.
func TestSSOLinksAnAccountOnce(t *testing.T) {
	e, _ := newSSOEnv(t, access.SSOPolicy{AllowedDomains: []string{"acme.test"}})
	ctx := t.Context()
	ada := e.user("ada@acme.test", domain.TokenHuman, "")
	users := racingUsers{Store: e.store, other: func(u domain.User) {
		if err := e.store.SetUserSSO(ctx, u.ID, "https://idp.test", "first"); err != nil {
			t.Errorf("the other sign-in: %v", err)
		}
	}}
	e.svc = access.NewService(access.Deps{
		Tx: e.store, Orgs: e.store, Users: users, Projects: e.store, Members: e.store, Tokens: e.store, Invites: e.store,
		SignInCodes: codes, Audit: e.store, Clock: e.clock, SSOPolicy: access.SSOPolicy{AllowedDomains: []string{"acme.test"}},
		SSO: &fakeIdP{id: domain.Identity{Issuer: "https://idp.test", Subject: "second", Email: "ada@acme.test", EmailVerified: true, Name: "Ada"}},
	})
	_, err := e.sso("good")
	wantErr(t, err, domain.ErrForbidden)
	got, err := e.store.UserByID(ctx, ada.UserID)
	if err != nil || got.SSOSubject != "first" {
		t.Errorf("the account is linked to %q, %v; want the first", got.SSOSubject, err)
	}
	if ev := e.lastAudit(); ev.Action != "sso.login" || ev.Outcome != domain.AuditDenied || ev.Detail["subject"] != "second" {
		t.Errorf("audit of the refusal = %+v", ev)
	}
}
