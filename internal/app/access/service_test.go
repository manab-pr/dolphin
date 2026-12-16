package access_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/ephemeral"
	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

// failingAudit refuses every write, to prove that an action is undone when
// it cannot be audited.
type failingAudit struct{ port.AuditLog }

var errAuditDown = errors.New("audit log is down")

func (failingAudit) Record(context.Context, domain.AuditEvent) error { return errAuditDown }

type env struct {
	t     *testing.T
	svc   *access.Service
	store *memory.Store
	clock *fakeClock
	admin domain.Principal
}

func newEnv(t *testing.T) *env {
	t.Helper()
	store := memory.NewStore()
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	svc := newService(store, store, clock)
	res, err := svc.Bootstrap(t.Context(), access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "Root@Acme.test", Name: "Root"})
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	e := &env{t: t, svc: svc, store: store, clock: clock}
	e.admin = e.authenticate(res.Secret)
	return e
}

// codes is shared, like the hub's one process.
var codes = ephemeral.NewSignInCodes()

func newService(store *memory.Store, audit port.AuditLog, clock port.Clock) *access.Service {
	return access.NewService(access.Deps{
		Tx: store, Orgs: store, Users: store, Projects: store, Members: store, Tokens: store, Invites: store,
		SignInCodes: codes, Audit: audit, Clock: clock,
	})
}

func (e *env) authenticate(secret string) domain.Principal {
	e.t.Helper()
	p, err := e.svc.Authenticate(e.t.Context(), secret)
	if err != nil {
		e.t.Fatalf("authenticate: %v", err)
	}
	return p
}

// user creates a user and returns a principal for a token of the given kind,
// optionally limited to a project.
func (e *env) user(email string, kind domain.TokenKind, projectSlug string) domain.Principal {
	e.t.Helper()
	ctx := e.t.Context()
	user, err := e.svc.CreateUser(ctx, e.admin, access.CreateUserInput{Email: email, Name: email})
	if err != nil {
		e.t.Fatalf("create user: %v", err)
	}
	_, secret, err := e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{UserID: user.ID, Kind: kind, Label: "test", ProjectSlug: projectSlug})
	if err != nil {
		e.t.Fatalf("issue token: %v", err)
	}
	return e.authenticate(secret)
}

func (e *env) project(slug string) domain.Project {
	e.t.Helper()
	project, err := e.svc.CreateProject(e.t.Context(), e.admin, access.CreateProjectInput{Slug: slug, Name: slug})
	if err != nil {
		e.t.Fatalf("create project: %v", err)
	}
	return project
}

func (e *env) member(projectSlug string, p domain.Principal, role domain.Role) {
	e.t.Helper()
	if _, err := e.svc.SetMember(e.t.Context(), e.admin, projectSlug, p.UserID, role); err != nil {
		e.t.Fatalf("set member: %v", err)
	}
}

// lastAudit returns the newest audit event.
func (e *env) lastAudit() domain.AuditEvent {
	e.t.Helper()
	events, err := e.svc.ListAudit(e.t.Context(), e.admin, domain.AuditFilter{Limit: 1})
	if err != nil || len(events) == 0 {
		e.t.Fatalf("list audit: %v (%d events)", err, len(events))
	}
	return events[0]
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Errorf("error = %v, want %v", err, target)
	}
}

func TestBootstrap(t *testing.T) {
	e := newEnv(t)
	if !e.admin.OrgWide() {
		t.Errorf("bootstrap admin is not org-wide: %+v", e.admin)
	}
	user, err := e.svc.Whoami(t.Context(), e.admin)
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "root@acme.test" {
		t.Errorf("email = %q, want it lower-cased", user.Email)
	}
	if got := e.lastAudit().Action; got != "org.bootstrap" {
		t.Errorf("last audit action = %q, want org.bootstrap", got)
	}

	_, err = e.svc.Bootstrap(t.Context(), access.BootstrapInput{OrgSlug: "acme", OrgName: "Again", Email: "x@acme.test", Name: "X"})
	wantErr(t, err, domain.ErrConflict)

	_, err = e.svc.Bootstrap(t.Context(), access.BootstrapInput{OrgSlug: "Bad Slug", OrgName: "B", Email: "x@b.test", Name: "X"})
	wantErr(t, err, domain.ErrInvalid)
}

// The first admin's token is a token like any other: with a longest
// lifetime set, it does not live for good.
func TestBootstrapTokenObeysTheLongestLifetime(t *testing.T) {
	store := memory.NewStore()
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	svc := access.NewService(access.Deps{
		Tx: store, Orgs: store, Users: store, Projects: store, Members: store, Tokens: store, Invites: store,
		SignInCodes: codes, Audit: store, Clock: clock, MaxTokenTTL: 30 * 24 * time.Hour,
	})
	res, err := svc.Bootstrap(t.Context(), access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Token.ExpiresAt == nil || !res.Token.ExpiresAt.Equal(clock.now.Add(30*24*time.Hour)) {
		t.Errorf("expires = %v, want 30 days after %v", res.Token.ExpiresAt, clock.now)
	}
	clock.now = clock.now.Add(31 * 24 * time.Hour)
	_, err = svc.Authenticate(t.Context(), res.Secret)
	wantErr(t, err, domain.ErrUnauthenticated)

	// Without one it does not expire, as before.
	if e := newEnv(t); e.admin.TokenExpiresAt != nil {
		t.Errorf("expires = %v without a longest lifetime", e.admin.TokenExpiresAt)
	}
}

// A token limited to one project lists and revokes only that project's
// tokens: a leaked one cannot name or end the person's other access.
func TestProjectLimitedTokenSeesOnlyItsProjectsTokens(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	e.project("web")
	bob := e.user("bob@acme.test", domain.TokenHuman, "")
	e.member("core", bob, domain.RoleContributor)
	e.member("web", bob, domain.RoleContributor)
	issue := func(kind domain.TokenKind, project string) (domain.Token, domain.Principal) {
		t.Helper()
		token, secret, err := e.svc.IssueToken(ctx, bob, access.IssueTokenInput{Kind: kind, Label: "t " + project, ProjectSlug: project})
		if err != nil {
			t.Fatal(err)
		}
		return token, e.authenticate(secret)
	}
	_, scoped := issue(domain.TokenHuman, "core")
	sameProject, _ := issue(domain.TokenAgent, "core")
	otherProject, _ := issue(domain.TokenAgent, "web")
	unlimited, _ := issue(domain.TokenAgent, "")

	listed, err := e.svc.ListUserTokens(ctx, scoped, bob.UserID)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[domain.ID]bool{}
	for _, token := range listed {
		ids[token.ID] = true
	}
	if !ids[scoped.TokenID] || !ids[sameProject.ID] || ids[otherProject.ID] || ids[unlimited.ID] || ids[bob.TokenID] {
		t.Errorf("a token limited to core lists %d tokens: %v", len(listed), ids)
	}
	for name, id := range map[string]domain.ID{"another project's": otherProject.ID, "an unlimited": unlimited.ID, "the login's": bob.TokenID} {
		if err := e.svc.RevokeToken(ctx, scoped, id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("revoke %s token with a token limited to core: %v", name, err)
		}
	}
	if err := e.svc.RevokeToken(ctx, scoped, sameProject.ID); err != nil {
		t.Errorf("revoke a token of the same project: %v", err)
	}
	// The unlimited login still sees and revokes all of them.
	all, err := e.svc.ListUserTokens(ctx, bob, bob.UserID)
	if err != nil || len(all) != 5 {
		t.Errorf("the login lists %d tokens, %v; want 5", len(all), err)
	}
	if err := e.svc.RevokeToken(ctx, bob, otherProject.ID); err != nil {
		t.Errorf("the login revokes another project's token: %v", err)
	}
}

func TestAuthenticateRejects(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()

	for _, secret := range []string{"", "not-a-token", domain.TokenPrefix + "UNKNOWN"} {
		_, err := e.svc.Authenticate(ctx, secret)
		wantErr(t, err, domain.ErrUnauthenticated)
	}

	t.Run("expired", func(t *testing.T) {
		_, secret, err := e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "short", TTL: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Authenticate(ctx, secret); err != nil {
			t.Fatalf("token should work before it expires: %v", err)
		}
		e.clock.now = e.clock.now.Add(time.Hour)
		_, err = e.svc.Authenticate(ctx, secret)
		wantErr(t, err, domain.ErrUnauthenticated)
	})

	t.Run("revoked", func(t *testing.T) {
		token, secret, err := e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "gone"})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.RevokeToken(ctx, e.admin, token.ID); err != nil {
			t.Fatal(err)
		}
		_, err = e.svc.Authenticate(ctx, secret)
		wantErr(t, err, domain.ErrUnauthenticated)
	})
}

func TestAuthenticateRecordsUseAtMostOncePerMinute(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	_, secret, err := e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "busy"})
	if err != nil {
		t.Fatal(err)
	}
	lastUsed := func() time.Time {
		t.Helper()
		token, err := e.store.TokenByHash(ctx, domain.HashTokenSecret(secret))
		if err != nil || token.LastUsedAt == nil {
			t.Fatalf("token = %+v, err = %v; want last_used_at set", token, err)
		}
		return *token.LastUsedAt
	}

	first := e.clock.now
	e.authenticate(secret)
	e.clock.now = first.Add(30 * time.Second)
	e.authenticate(secret)
	if got := lastUsed(); !got.Equal(first) {
		t.Errorf("last_used_at = %v, want it unchanged at %v within a minute", got, first)
	}
	e.clock.now = first.Add(time.Minute)
	e.authenticate(secret)
	if got := lastUsed(); !got.Equal(e.clock.now) {
		t.Errorf("last_used_at = %v, want %v after a minute", got, e.clock.now)
	}
}

func TestAuthorizeProject(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	e.project("secret")
	reader := e.user("reader@acme.test", domain.TokenAgent, "")
	e.member("core", reader, domain.RoleReader)
	approver := e.user("approver@acme.test", domain.TokenHuman, "")
	e.member("core", approver, domain.RoleApprover)

	if _, err := e.svc.AuthorizeProject(ctx, reader, "core", domain.RoleReader); err != nil {
		t.Errorf("reader reading: %v", err)
	}
	if _, err := e.svc.AuthorizeProject(ctx, approver, "core", domain.RoleContributor); err != nil {
		t.Errorf("approver contributing: %v", err)
	}
	if _, err := e.svc.AuthorizeProject(ctx, e.admin, "secret", domain.RoleAdmin); err != nil {
		t.Errorf("org admin on any project: %v", err)
	}

	// Lacking the role is forbidden, and the denial is audited.
	_, err := e.svc.AuthorizeProject(ctx, reader, "core", domain.RoleContributor)
	wantErr(t, err, domain.ErrForbidden)
	denied := e.lastAudit()
	if denied.Outcome != domain.AuditDenied || denied.ActorUserID != reader.UserID || denied.Action != "project.access" {
		t.Errorf("last audit = %+v, want a denied project.access by the reader", denied)
	}

	// A project the caller is not in looks the same as one that does not
	// exist.
	_, err = e.svc.AuthorizeProject(ctx, reader, "secret", domain.RoleReader)
	wantErr(t, err, domain.ErrNotFound)
	_, err = e.svc.AuthorizeProject(ctx, reader, "missing", domain.RoleReader)
	wantErr(t, err, domain.ErrNotFound)
}

func TestProjectLimitedToken(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	e.project("other")
	scoped := e.user("dev@acme.test", domain.TokenAgent, "core")
	e.member("core", scoped, domain.RoleContributor)
	e.member("other", scoped, domain.RoleContributor)

	if _, err := e.svc.AuthorizeProject(ctx, scoped, "core", domain.RoleContributor); err != nil {
		t.Errorf("token's own project: %v", err)
	}
	_, err := e.svc.AuthorizeProject(ctx, scoped, "other", domain.RoleReader)
	wantErr(t, err, domain.ErrNotFound)

	projects, err := e.svc.ListProjects(ctx, scoped)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].Slug != "core" {
		t.Errorf("projects = %+v, want only core", projects)
	}

	// An org admin's project-limited token loses the org-wide powers.
	_, secret, err := e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{Kind: domain.TokenHuman, Label: "narrow", ProjectSlug: "core"})
	if err != nil {
		t.Fatal(err)
	}
	narrow := e.authenticate(secret)
	_, err = e.svc.CreateProject(ctx, narrow, access.CreateProjectInput{Slug: "new", Name: "New"})
	wantErr(t, err, domain.ErrForbidden)
	_, err = e.svc.AuthorizeProject(ctx, narrow, "other", domain.RoleReader)
	wantErr(t, err, domain.ErrNotFound)
	_, _, err = e.svc.IssueToken(ctx, narrow, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "wide"})
	wantErr(t, err, domain.ErrForbidden)
	_, _, err = e.svc.IssueToken(ctx, narrow, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "elsewhere", ProjectSlug: "other"})
	wantErr(t, err, domain.ErrNotFound)
	if _, _, err = e.svc.IssueToken(ctx, narrow, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "same", ProjectSlug: "core"}); err != nil {
		t.Errorf("issuing a token limited to the same project: %v", err)
	}
}

func TestAgentTokensCannotGovern(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	target := e.user("target@acme.test", domain.TokenHuman, "")

	// Even an org admin's agent token is refused.
	_, secret, err := e.svc.IssueToken(ctx, e.admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "admin-agent"})
	if err != nil {
		t.Fatal(err)
	}
	agent := e.authenticate(secret)

	_, err = e.svc.CreateUser(ctx, agent, access.CreateUserInput{Email: "new@acme.test", Name: "New"})
	wantErr(t, err, domain.ErrForbidden)
	_, err = e.svc.CreateProject(ctx, agent, access.CreateProjectInput{Slug: "new", Name: "New"})
	wantErr(t, err, domain.ErrForbidden)
	_, err = e.svc.SetMember(ctx, agent, "core", target.UserID, domain.RoleAdmin)
	wantErr(t, err, domain.ErrForbidden)
	wantErr(t, e.svc.RemoveMember(ctx, agent, "core", target.UserID), domain.ErrForbidden)
	_, _, err = e.svc.IssueToken(ctx, agent, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "more"})
	wantErr(t, err, domain.ErrForbidden)
	wantErr(t, e.svc.RevokeToken(ctx, agent, agent.TokenID), domain.ErrForbidden)
	_, err = e.svc.ListAudit(ctx, agent, domain.AuditFilter{})
	wantErr(t, err, domain.ErrForbidden)

	if got := e.lastAudit(); got.Outcome != domain.AuditDenied || got.TokenKind != domain.TokenAgent {
		t.Errorf("last audit = %+v, want a denied action by an agent token", got)
	}
}

func TestMembers(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	projectAdmin := e.user("lead@acme.test", domain.TokenHuman, "")
	e.member("core", projectAdmin, domain.RoleAdmin)
	dev := e.user("dev@acme.test", domain.TokenHuman, "")

	// A project admin can manage members without being an org admin.
	if _, err := e.svc.SetMember(ctx, projectAdmin, "core", dev.UserID, domain.RoleContributor); err != nil {
		t.Fatalf("project admin adding a member: %v", err)
	}
	// A contributor cannot.
	_, err := e.svc.SetMember(ctx, dev, "core", dev.UserID, domain.RoleAdmin)
	wantErr(t, err, domain.ErrForbidden)

	members, err := e.svc.ListMembers(ctx, dev, "core")
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 {
		t.Errorf("members = %d, want 2", len(members))
	}

	_, err = e.svc.SetMember(ctx, projectAdmin, "core", domain.NewID(), domain.RoleReader)
	wantErr(t, err, domain.ErrNotFound)
	_, err = e.svc.SetMember(ctx, projectAdmin, "core", dev.UserID, domain.Role("owner"))
	wantErr(t, err, domain.ErrInvalid)

	if err := e.svc.RemoveMember(ctx, projectAdmin, "core", dev.UserID); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	wantErr(t, e.svc.RemoveMember(ctx, projectAdmin, "core", dev.UserID), domain.ErrNotFound)
	_, err = e.svc.ListMembers(ctx, dev, "core")
	wantErr(t, err, domain.ErrNotFound)
}

func TestTokens(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	alice := e.user("alice@acme.test", domain.TokenHuman, "")
	bob := e.user("bob@acme.test", domain.TokenHuman, "")

	// A user issues and lists their own tokens.
	own, _, err := e.svc.IssueToken(ctx, alice, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "cursor"})
	if err != nil {
		t.Fatalf("issue own token: %v", err)
	}
	if own.UserID != alice.UserID {
		t.Errorf("token owner = %v, want alice", own.UserID)
	}
	tokens, err := e.svc.ListUserTokens(ctx, alice, alice.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 2 { // the one from setup and the new one
		t.Errorf("alice has %d tokens, want 2", len(tokens))
	}

	// Only an org admin issues tokens for someone else.
	_, _, err = e.svc.IssueToken(ctx, alice, access.IssueTokenInput{UserID: bob.UserID, Kind: domain.TokenAgent, Label: "sneaky"})
	wantErr(t, err, domain.ErrForbidden)

	_, _, err = e.svc.IssueToken(ctx, alice, access.IssueTokenInput{Kind: domain.TokenKind("robot"), Label: "x"})
	wantErr(t, err, domain.ErrInvalid)
	_, _, err = e.svc.IssueToken(ctx, alice, access.IssueTokenInput{Kind: domain.TokenAgent, Label: " "})
	wantErr(t, err, domain.ErrInvalid)
	_, _, err = e.svc.IssueToken(ctx, alice, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "x", ProjectSlug: "missing"})
	wantErr(t, err, domain.ErrNotFound)

	// Someone else's token looks like it does not exist.
	wantErr(t, e.svc.RevokeToken(ctx, bob, own.ID), domain.ErrNotFound)
	if err := e.svc.RevokeToken(ctx, alice, own.ID); err != nil {
		t.Errorf("revoke own token: %v", err)
	}
	// An org admin can revoke anyone's.
	if err := e.svc.RevokeToken(ctx, e.admin, bob.TokenID); err != nil {
		t.Errorf("admin revoking bob's token: %v", err)
	}
	wantErr(t, e.svc.RevokeToken(ctx, e.admin, domain.NewID()), domain.ErrNotFound)
}

func TestOrgsAreIsolated(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	alice := e.user("alice@acme.test", domain.TokenHuman, "")

	res, err := e.svc.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "rival", OrgName: "Rival", Email: "root@rival.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	rival := e.authenticate(res.Secret)

	_, err = e.svc.AuthorizeProject(ctx, rival, "core", domain.RoleReader)
	wantErr(t, err, domain.ErrNotFound)
	_, _, err = e.svc.IssueToken(ctx, rival, access.IssueTokenInput{UserID: alice.UserID, Kind: domain.TokenHuman, Label: "takeover"})
	wantErr(t, err, domain.ErrNotFound)
	wantErr(t, e.svc.RevokeToken(ctx, rival, alice.TokenID), domain.ErrNotFound)

	users, err := e.svc.ListUsers(ctx, rival)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 {
		t.Errorf("rival sees %d users, want only its own admin", len(users))
	}
	events, err := e.svc.ListAudit(ctx, rival, domain.AuditFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.OrgID != rival.OrgID {
			t.Errorf("rival sees an audit event of another org: %+v", event)
		}
	}
}

func TestActionIsUndoneWhenItCannotBeAudited(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	broken := newService(e.store, failingAudit{e.store}, e.clock)

	_, err := broken.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "ghost", Name: "Ghost"})
	wantErr(t, err, errAuditDown)

	projects, err := e.svc.ListProjects(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 0 {
		t.Errorf("projects = %+v, want none: the unaudited create must be rolled back", projects)
	}
}

// A refused request is audited with what the caller sent, before anyone
// checked it: it must be kept short and free of hidden characters.
func TestAuditTargetIsBounded(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	agent := e.user("dev@acme.test", domain.TokenAgent, "core")

	huge := strings.Repeat("A", 1<<20) + "\x1b[2J"
	_, _, err := e.svc.IssueToken(ctx, agent, access.IssueTokenInput{Kind: domain.TokenAgent, Label: huge})
	wantErr(t, err, domain.ErrForbidden)
	if got := e.lastAudit(); got.Action != "token.issue" || len(got.TargetID) > 210 {
		t.Errorf("audit %s kept %d bytes of what the caller sent", got.Action, len(got.TargetID))
	}
	_, err = e.svc.CreateUser(ctx, agent, access.CreateUserInput{Email: "a\x1b[2Jb\u202e@acme.test", Name: "x"})
	wantErr(t, err, domain.ErrForbidden)
	if got := e.lastAudit(); strings.ContainsAny(got.TargetID, "\x1b\u202e") {
		t.Errorf("audit target holds hidden characters: %q", got.TargetID)
	}
}

// An agent token must not learn its person's other tokens.
func TestListingTokensNeedsAHumanToken(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.project("core")
	agent := e.user("dev@acme.test", domain.TokenAgent, "core")
	_, err := e.svc.ListUserTokens(ctx, agent, agent.UserID)
	wantErr(t, err, domain.ErrForbidden)
	if got := e.lastAudit(); got.Action != "token.list" || got.Outcome != domain.AuditDenied {
		t.Errorf("audit = %+v", got)
	}
	human := e.user("lead@acme.test", domain.TokenHuman, "")
	if tokens, err := e.svc.ListUserTokens(ctx, human, human.UserID); err != nil || len(tokens) != 1 {
		t.Errorf("a human's own tokens = %d, %v", len(tokens), err)
	}
}
