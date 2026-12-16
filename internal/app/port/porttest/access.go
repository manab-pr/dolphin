// Package porttest holds the contract every storage adapter must satisfy.
//
// An adapter's own test calls these functions with a factory for a fresh,
// empty store. A replacement adapter is safe to wire in once it passes.
package porttest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// AccessStore is everything the access use cases need from storage.
type AccessStore interface {
	port.Transactor
	port.OrgRepo
	port.UserRepo
	port.ProjectRepo
	port.MembershipRepo
	port.TokenRepo
	port.InviteRepo
	port.AuditLog
}

// baseTime is a fixed time with microsecond precision, the finest precision
// every adapter must keep.
var baseTime = time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)

// fixture creates an org with one user and one project.
type fixture struct {
	org     domain.Org
	user    domain.User
	project domain.Project
}

func seed(t *testing.T, s AccessStore, slug string) fixture {
	t.Helper()
	ctx := t.Context()
	f := fixture{org: domain.Org{ID: domain.NewID(), Slug: slug, Name: "Org " + slug, CreatedAt: baseTime}}
	f.user = domain.User{ID: domain.NewID(), OrgID: f.org.ID, Email: "a@" + slug + ".test", Name: "A", CreatedAt: baseTime}
	f.project = domain.Project{ID: domain.NewID(), OrgID: f.org.ID, Slug: "core", Name: "Core", RequireDistinctApprover: true, CreatedAt: baseTime}
	must(t, s.CreateOrg(ctx, f.org))
	must(t, s.CreateUser(ctx, f.user))
	must(t, s.CreateProject(ctx, f.project))
	return f
}

// RunAccessStore runs the storage contract for the access ports.
func RunAccessStore(t *testing.T, newStore func(t *testing.T) AccessStore) {
	t.Run("orgs", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")

		got, err := s.OrgBySlug(ctx, "acme")
		must(t, err)
		equal(t, "org", got.ID, f.org.ID)
		equal(t, "org name", got.Name, f.org.Name)
		sameTime(t, "org created_at", got.CreatedAt, baseTime)

		_, err = s.OrgBySlug(ctx, "nope")
		wantErr(t, err, domain.ErrNotFound)

		second := seed(t, s, "beta")
		orgs, err := s.ListOrgs(ctx)
		must(t, err)
		if len(orgs) != 2 || orgs[0].ID != f.org.ID || orgs[1].ID != second.org.ID {
			t.Errorf("orgs = %v, want acme then beta", orgs)
		}

		dup := domain.Org{ID: domain.NewID(), Slug: "acme", Name: "Other", CreatedAt: baseTime}
		wantErr(t, s.CreateOrg(ctx, dup), domain.ErrConflict)
	})

	t.Run("users by single sign-on", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		other := seed(t, s, "other")

		// Who a sign-on provider says the user is: unique within an org.
		_, err := s.UserBySSO(ctx, f.org.ID, "https://idp.test", "sub-1")
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.UserBySSO(ctx, f.org.ID, "", "")
		wantErr(t, err, domain.ErrNotFound)
		must(t, s.SetUserSSO(ctx, f.user.ID, "https://idp.test", "sub-1"))
		got, err := s.UserBySSO(ctx, f.org.ID, "https://idp.test", "sub-1")
		must(t, err)
		equal(t, "user by sso", got.ID, f.user.ID)
		equal(t, "sso subject", got.SSOSubject, "sub-1")
		_, err = s.UserBySSO(ctx, f.org.ID, "https://other.test", "sub-1")
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.UserBySSO(ctx, other.org.ID, "https://idp.test", "sub-1")
		wantErr(t, err, domain.ErrNotFound)
		taken := domain.User{ID: domain.NewID(), OrgID: f.org.ID, Email: "sso@acme.test", Name: "S", CreatedAt: baseTime, SSOIssuer: "https://idp.test", SSOSubject: "sub-1"}
		wantErr(t, s.CreateUser(ctx, taken), domain.ErrConflict)
		taken.SSOSubject = "sub-2"
		must(t, s.CreateUser(ctx, taken))
		wantErr(t, s.SetUserSSO(ctx, taken.ID, "https://idp.test", "sub-1"), domain.ErrConflict)
		must(t, s.SetUserSSO(ctx, other.user.ID, "https://idp.test", "sub-1")) // another org
		// A user who is someone already is not made someone else: the
		// link has to be forgotten first. Saying the same again is fine.
		wantErr(t, s.SetUserSSO(ctx, f.user.ID, "https://idp.test", "sub-9"), domain.ErrConflict)
		wantErr(t, s.SetUserSSO(ctx, f.user.ID, "https://other.test", "sub-1"), domain.ErrConflict)
		must(t, s.SetUserSSO(ctx, f.user.ID, "https://idp.test", "sub-1"))
		got, err = s.UserByID(ctx, f.user.ID)
		must(t, err)
		equal(t, "sso subject after a refused change", got.SSOSubject, "sub-1")
		must(t, s.SetUserSSO(ctx, f.user.ID, "", ""))
		must(t, s.SetUserSSO(ctx, f.user.ID, "https://idp.test", "sub-9"))
		must(t, s.SetUserSSO(ctx, f.user.ID, "", ""))
		must(t, s.SetUserSSO(ctx, taken.ID, "", "")) // several users without one
		_, err = s.UserBySSO(ctx, f.org.ID, "https://idp.test", "sub-1")
		wantErr(t, err, domain.ErrNotFound)
		wantErr(t, s.SetUserSSO(ctx, domain.NewID(), "a", "b"), domain.ErrNotFound)
	})

	t.Run("users", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		other := seed(t, s, "other")

		got, err := s.UserByID(ctx, f.user.ID)
		must(t, err)
		equal(t, "user email", got.Email, f.user.Email)
		equal(t, "user org", got.OrgID, f.org.ID)
		equal(t, "user org_admin", got.OrgAdmin, false)
		if got.DisabledAt != nil {
			t.Errorf("disabled_at = %v, want nil", got.DisabledAt)
		}

		_, err = s.UserByID(ctx, domain.NewID())
		wantErr(t, err, domain.ErrNotFound)

		got, err = s.UserByEmail(ctx, f.org.ID, f.user.Email)
		must(t, err)
		equal(t, "user by email", got.ID, f.user.ID)
		_, err = s.UserByEmail(ctx, other.org.ID, f.user.Email)
		wantErr(t, err, domain.ErrNotFound)

		// The same email is a conflict within an org but fine across orgs.
		dup := domain.User{ID: domain.NewID(), OrgID: f.org.ID, Email: f.user.Email, Name: "Dup", CreatedAt: baseTime}
		wantErr(t, s.CreateUser(ctx, dup), domain.ErrConflict)
		dup.OrgID = other.org.ID
		must(t, s.CreateUser(ctx, dup))

		orphan := domain.User{ID: domain.NewID(), OrgID: domain.NewID(), Email: "x@x.test", Name: "X", CreatedAt: baseTime}
		wantErr(t, s.CreateUser(ctx, orphan), domain.ErrNotFound)

		second := domain.User{ID: domain.NewID(), OrgID: f.org.ID, Email: "b@acme.test", Name: "B", OrgAdmin: true, CreatedAt: baseTime}
		must(t, s.CreateUser(ctx, second))
		users, err := s.UsersByOrg(ctx, f.org.ID)
		must(t, err)
		equal(t, "user count", len(users), 2)
		equal(t, "first user", users[0].ID, f.user.ID)
		equal(t, "second user", users[1].ID, second.ID)
		equal(t, "second user org_admin", users[1].OrgAdmin, true)

		// Disabling and enabling again.
		must(t, s.SetUserDisabled(ctx, second.ID, new(baseTime.Add(time.Hour))))
		got, err = s.UserByID(ctx, second.ID)
		must(t, err)
		if got.DisabledAt == nil || !got.DisabledAt.Equal(baseTime.Add(time.Hour)) {
			t.Errorf("disabled_at = %v, want %v", got.DisabledAt, baseTime.Add(time.Hour))
		}
		got, err = s.UserByEmail(ctx, f.org.ID, second.Email)
		must(t, err)
		if got.DisabledAt == nil {
			t.Error("UserByEmail lost disabled_at")
		}
		must(t, s.SetUserDisabled(ctx, second.ID, nil))
		got, err = s.UserByID(ctx, second.ID)
		must(t, err)
		if got.DisabledAt != nil {
			t.Errorf("disabled_at = %v after enabling, want nil", got.DisabledAt)
		}
		wantErr(t, s.SetUserDisabled(ctx, domain.NewID(), new(baseTime)), domain.ErrNotFound)
	})

	t.Run("projects", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		other := seed(t, s, "other") // also has a project with slug "core"

		got, err := s.ProjectBySlug(ctx, f.org.ID, "core")
		must(t, err)
		equal(t, "project", got.ID, f.project.ID)
		equal(t, "require_distinct_approver", got.RequireDistinctApprover, true)

		got, err = s.ProjectByID(ctx, other.project.ID)
		must(t, err)
		equal(t, "project org", got.OrgID, other.org.ID)

		_, err = s.ProjectBySlug(ctx, f.org.ID, "nope")
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.ProjectByID(ctx, domain.NewID())
		wantErr(t, err, domain.ErrNotFound)

		dup := domain.Project{ID: domain.NewID(), OrgID: f.org.ID, Slug: "core", Name: "Dup", CreatedAt: baseTime}
		wantErr(t, s.CreateProject(ctx, dup), domain.ErrConflict)

		alpha := domain.Project{ID: domain.NewID(), OrgID: f.org.ID, Slug: "alpha", Name: "Alpha", CreatedAt: baseTime}
		must(t, s.CreateProject(ctx, alpha))
		projects, err := s.ProjectsByOrg(ctx, f.org.ID)
		must(t, err)
		equal(t, "project count", len(projects), 2)
		equal(t, "first project", projects[0].Slug, "alpha")
		equal(t, "second project", projects[1].Slug, "core")
		equal(t, "alpha require_distinct_approver", projects[0].RequireDistinctApprover, false)
	})

	t.Run("memberships", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")

		_, err := s.Membership(ctx, f.project.ID, f.user.ID)
		wantErr(t, err, domain.ErrNotFound)

		m := domain.Membership{ProjectID: f.project.ID, UserID: f.user.ID, Role: domain.RoleReader, CreatedAt: baseTime}
		must(t, s.UpsertMembership(ctx, m))
		got, err := s.Membership(ctx, f.project.ID, f.user.ID)
		must(t, err)
		equal(t, "role", got.Role, domain.RoleReader)

		// Upserting again changes the role and keeps the original time.
		m.Role, m.CreatedAt = domain.RoleApprover, baseTime.Add(time.Hour)
		must(t, s.UpsertMembership(ctx, m))
		got, err = s.Membership(ctx, f.project.ID, f.user.ID)
		must(t, err)
		equal(t, "role after upsert", got.Role, domain.RoleApprover)
		sameTime(t, "created_at after upsert", got.CreatedAt, baseTime)

		orphan := domain.Membership{ProjectID: f.project.ID, UserID: domain.NewID(), Role: domain.RoleReader, CreatedAt: baseTime}
		wantErr(t, s.UpsertMembership(ctx, orphan), domain.ErrNotFound)

		projects, err := s.ProjectsByMember(ctx, f.user.ID)
		must(t, err)
		equal(t, "member project count", len(projects), 1)
		equal(t, "member project", projects[0].ID, f.project.ID)

		members, err := s.MembershipsByProject(ctx, f.project.ID)
		must(t, err)
		equal(t, "member count", len(members), 1)

		must(t, s.DeleteMembership(ctx, f.project.ID, f.user.ID))
		wantErr(t, s.DeleteMembership(ctx, f.project.ID, f.user.ID), domain.ErrNotFound)
		projects, err = s.ProjectsByMember(ctx, f.user.ID)
		must(t, err)
		equal(t, "member project count after delete", len(projects), 0)
	})

	t.Run("tokens", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")

		expires := baseTime.Add(24 * time.Hour)
		scoped := domain.Token{
			ID: domain.NewID(), UserID: f.user.ID, Kind: domain.TokenAgent, Label: "claude-code",
			Hash: domain.HashTokenSecret("one"), ProjectID: &f.project.ID, CreatedAt: baseTime, ExpiresAt: &expires,
		}
		must(t, s.CreateToken(ctx, scoped))
		plain := domain.Token{
			ID: domain.NewID(), UserID: f.user.ID, Kind: domain.TokenHuman, Label: "laptop",
			Hash: domain.HashTokenSecret("two"), CreatedAt: baseTime, IdleTimeout: 36 * time.Hour,
			Session: true, UserAgent: "Mozilla/5.0 (X11; Linux)", CreatedFrom: "2001:db8::1",
		}
		must(t, s.CreateToken(ctx, plain))
		session, err := s.TokenByHash(ctx, plain.Hash)
		must(t, err)
		equal(t, "idle timeout", session.IdleTimeout, 36*time.Hour)
		equal(t, "session", session.Session, true)
		equal(t, "user agent", session.UserAgent, "Mozilla/5.0 (X11; Linux)")
		equal(t, "created from", session.CreatedFrom, "2001:db8::1")
		equal(t, "last used from, before any use", session.LastUsedFrom, "")

		got, err := s.TokenByHash(ctx, scoped.Hash)
		must(t, err)
		equal(t, "token id", got.ID, scoped.ID)
		equal(t, "token kind", got.Kind, domain.TokenAgent)
		equal(t, "token label", got.Label, "claude-code")
		equal(t, "token hash", got.Hash, scoped.Hash)
		equal(t, "idle timeout of a token without one", got.IdleTimeout, time.Duration(0))
		equal(t, "session, of a token that is none", got.Session, false)
		if got.ProjectID == nil || *got.ProjectID != f.project.ID {
			t.Errorf("project_id = %v, want %v", got.ProjectID, f.project.ID)
		}
		if got.ExpiresAt == nil {
			t.Fatalf("expires_at = nil, want %v", expires)
		}
		sameTime(t, "expires_at", *got.ExpiresAt, expires)
		if got.RevokedAt != nil || got.LastUsedAt != nil {
			t.Errorf("revoked_at = %v, last_used_at = %v, want both nil", got.RevokedAt, got.LastUsedAt)
		}

		got, err = s.TokenByID(ctx, plain.ID)
		must(t, err)
		if got.ProjectID != nil || got.ExpiresAt != nil {
			t.Errorf("project_id = %v, expires_at = %v, want both nil", got.ProjectID, got.ExpiresAt)
		}

		_, err = s.TokenByHash(ctx, domain.HashTokenSecret("unknown"))
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.TokenByID(ctx, domain.NewID())
		wantErr(t, err, domain.ErrNotFound)

		dup := plain
		dup.ID = domain.NewID()
		wantErr(t, s.CreateToken(ctx, dup), domain.ErrConflict)

		orphan := domain.Token{ID: domain.NewID(), UserID: domain.NewID(), Kind: domain.TokenAgent, Label: "x", Hash: domain.HashTokenSecret("three"), CreatedAt: baseTime}
		wantErr(t, s.CreateToken(ctx, orphan), domain.ErrNotFound)

		tokens, err := s.TokensByUser(ctx, f.user.ID)
		must(t, err)
		equal(t, "token count", len(tokens), 2)
		equal(t, "newest token first", tokens[0].ID, plain.ID)

		used := baseTime.Add(time.Minute)
		must(t, s.TouchToken(ctx, plain.ID, used, "203.0.113.7"))
		wantErr(t, s.TouchToken(ctx, domain.NewID(), used, ""), domain.ErrNotFound)

		revoked := baseTime.Add(2 * time.Minute)
		must(t, s.RevokeToken(ctx, plain.ID, revoked))
		must(t, s.RevokeToken(ctx, plain.ID, revoked.Add(time.Hour))) // keeps the first time
		wantErr(t, s.RevokeToken(ctx, domain.NewID(), revoked), domain.ErrNotFound)

		got, err = s.TokenByID(ctx, plain.ID)
		must(t, err)
		if got.LastUsedAt == nil || got.RevokedAt == nil {
			t.Fatalf("last_used_at = %v, revoked_at = %v, want both set", got.LastUsedAt, got.RevokedAt)
		}
		sameTime(t, "last_used_at", *got.LastUsedAt, used)
		equal(t, "last used from", got.LastUsedFrom, "203.0.113.7")
		sameTime(t, "revoked_at", *got.RevokedAt, revoked)
	})

	t.Run("invites", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		other := seed(t, s, "other")

		member := domain.Invite{
			ID: domain.NewID(), OrgID: f.org.ID, Email: "new@acme.test", Name: "New",
			ProjectID: &f.project.ID, Role: domain.RoleContributor, Hash: domain.HashTokenSecret("invite-one"),
			CreatedBy: f.user.ID, CreatedAt: baseTime, ExpiresAt: baseTime.Add(7 * 24 * time.Hour),
		}
		must(t, s.CreateInvite(ctx, member))
		admin := domain.Invite{
			ID: domain.NewID(), OrgID: f.org.ID, Email: "boss@acme.test", Name: "Boss", OrgAdmin: true,
			Hash: domain.HashTokenSecret("invite-two"), CreatedBy: f.user.ID, CreatedAt: baseTime,
			ExpiresAt: baseTime.Add(time.Hour),
		}
		must(t, s.CreateInvite(ctx, admin))

		got, err := s.InviteByHash(ctx, member.Hash)
		must(t, err)
		equal(t, "invite id", got.ID, member.ID)
		equal(t, "invite email", got.Email, member.Email)
		equal(t, "invite name", got.Name, member.Name)
		equal(t, "invite role", got.Role, domain.RoleContributor)
		equal(t, "invite hash", got.Hash, member.Hash)
		equal(t, "invite created_by", got.CreatedBy, f.user.ID)
		if got.ProjectID == nil || *got.ProjectID != f.project.ID {
			t.Errorf("project_id = %v, want %v", got.ProjectID, f.project.ID)
		}
		sameTime(t, "invite created_at", got.CreatedAt, baseTime)
		sameTime(t, "invite expires_at", got.ExpiresAt, member.ExpiresAt)
		if got.UsedAt != nil || got.UsedBy != nil || got.RevokedAt != nil {
			t.Errorf("used_at = %v, used_by = %v, revoked_at = %v, want all nil", got.UsedAt, got.UsedBy, got.RevokedAt)
		}

		got, err = s.InviteByID(ctx, admin.ID)
		must(t, err)
		equal(t, "invite org_admin", got.OrgAdmin, true)
		equal(t, "invite without project role", got.Role, domain.Role(""))
		if got.ProjectID != nil {
			t.Errorf("project_id = %v, want nil", got.ProjectID)
		}

		_, err = s.InviteByHash(ctx, domain.HashTokenSecret("unknown"))
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.InviteByID(ctx, domain.NewID())
		wantErr(t, err, domain.ErrNotFound)

		dup := admin
		dup.ID = domain.NewID()
		wantErr(t, s.CreateInvite(ctx, dup), domain.ErrConflict)
		orphan := admin
		orphan.ID, orphan.Hash, orphan.OrgID = domain.NewID(), domain.HashTokenSecret("invite-three"), domain.NewID()
		wantErr(t, s.CreateInvite(ctx, orphan), domain.ErrNotFound)

		invites, err := s.InvitesByOrg(ctx, f.org.ID)
		must(t, err)
		equal(t, "invite count", len(invites), 2)
		equal(t, "newest invite first", invites[0].ID, admin.ID)
		invites, err = s.InvitesByOrg(ctx, other.org.ID)
		must(t, err)
		equal(t, "other org's invite count", len(invites), 0)

		// An invite works once.
		used := baseTime.Add(time.Minute)
		must(t, s.UseInvite(ctx, member.ID, f.user.ID, used))
		wantErr(t, s.UseInvite(ctx, member.ID, f.user.ID, used), domain.ErrConflict)
		wantErr(t, s.UseInvite(ctx, domain.NewID(), f.user.ID, used), domain.ErrNotFound)
		got, err = s.InviteByID(ctx, member.ID)
		must(t, err)
		if got.UsedAt == nil || got.UsedBy == nil || *got.UsedBy != f.user.ID {
			t.Fatalf("used_at = %v, used_by = %v, want both set", got.UsedAt, got.UsedBy)
		}
		sameTime(t, "used_at", *got.UsedAt, used)
		// A used invite cannot be revoked.
		wantErr(t, s.RevokeInvite(ctx, member.ID, used), domain.ErrConflict)

		// A revoked invite cannot be used.
		revoked := baseTime.Add(2 * time.Minute)
		must(t, s.RevokeInvite(ctx, admin.ID, revoked))
		must(t, s.RevokeInvite(ctx, admin.ID, revoked.Add(time.Hour))) // keeps the first time
		wantErr(t, s.RevokeInvite(ctx, domain.NewID(), revoked), domain.ErrNotFound)
		wantErr(t, s.UseInvite(ctx, admin.ID, f.user.ID, revoked), domain.ErrConflict)
		got, err = s.InviteByID(ctx, admin.ID)
		must(t, err)
		if got.RevokedAt == nil || got.UsedAt != nil {
			t.Fatalf("revoked_at = %v, used_at = %v, want revoked and unused", got.RevokedAt, got.UsedAt)
		}
		sameTime(t, "revoked_at", *got.RevokedAt, revoked)
	})

	t.Run("audit", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		other := seed(t, s, "other")

		event := func(org domain.Org, action string) domain.AuditEvent {
			return domain.AuditEvent{
				ID: domain.NewID(), OccurredAt: baseTime, OrgID: org.ID, ActorUserID: f.user.ID,
				TokenID: domain.NewID(), TokenKind: domain.TokenHuman, Action: action, Outcome: domain.AuditOK,
			}
		}
		first := event(f.org, "first")
		second := event(f.org, "second")
		second.Outcome = domain.AuditDenied
		second.ProjectID = &f.project.ID
		second.TargetType, second.TargetID = "project", "core"
		second.Detail = map[string]string{"reason": "because"}
		second.RequestID = "req-1"
		third := event(f.org, "third")
		for _, e := range []domain.AuditEvent{first, second, third, event(other.org, "elsewhere")} {
			must(t, s.Record(ctx, e))
		}

		events, err := s.List(ctx, f.org.ID, domain.AuditFilter{Limit: 10})
		must(t, err)
		equal(t, "event count", len(events), 3)
		equal(t, "newest event first", events[0].Action, "third")
		equal(t, "oldest event last", events[2].Action, "first")

		got := events[1]
		equal(t, "event id", got.ID, second.ID)
		equal(t, "event outcome", got.Outcome, domain.AuditDenied)
		equal(t, "event actor", got.ActorUserID, f.user.ID)
		equal(t, "event token", got.TokenID, second.TokenID)
		equal(t, "event token kind", got.TokenKind, domain.TokenHuman)
		equal(t, "event target type", got.TargetType, "project")
		equal(t, "event target id", got.TargetID, "core")
		equal(t, "event request id", got.RequestID, "req-1")
		equal(t, "event detail", got.Detail["reason"], "because")
		sameTime(t, "event time", got.OccurredAt, baseTime)
		if got.ProjectID == nil || *got.ProjectID != f.project.ID {
			t.Errorf("event project = %v, want %v", got.ProjectID, f.project.ID)
		}
		if events[0].ProjectID != nil {
			t.Errorf("event project = %v, want nil", events[0].ProjectID)
		}

		page, err := s.List(ctx, f.org.ID, domain.AuditFilter{Limit: 1})
		must(t, err)
		equal(t, "page size", len(page), 1)
		rest, err := s.List(ctx, f.org.ID, domain.AuditFilter{Limit: 10, Before: &page[0].ID})
		must(t, err)
		equal(t, "events before the newest", len(rest), 2)
		equal(t, "next event", rest[0].Action, "second")

		// Retention removes what is older than the cutoff, in every org.
		old := event(f.org, "old")
		old.OccurredAt = baseTime.Add(-48 * time.Hour)
		oldElsewhere := event(other.org, "old elsewhere")
		oldElsewhere.OccurredAt = old.OccurredAt
		must(t, s.Record(ctx, old))
		must(t, s.Record(ctx, oldElsewhere))
		n, err := s.DeleteBefore(ctx, baseTime.Add(-24*time.Hour))
		must(t, err)
		equal(t, "events removed", n, 2)
		events, err = s.List(ctx, f.org.ID, domain.AuditFilter{Limit: 10})
		must(t, err)
		equal(t, "events kept", len(events), 3)
		n, err = s.DeleteBefore(ctx, baseTime)
		must(t, err)
		equal(t, "events removed at the cutoff itself", n, 0)

		// Filters.
		late := event(f.org, "third")
		late.OccurredAt = baseTime.Add(time.Hour)
		late.ProjectID = &f.project.ID
		must(t, s.Record(ctx, late))
		for name, c := range map[string]struct {
			filter domain.AuditFilter
			want   int
		}{
			"of a project":         {domain.AuditFilter{ProjectID: &f.project.ID}, 2},
			"of another project":   {domain.AuditFilter{ProjectID: &other.project.ID}, 0},
			"with an action":       {domain.AuditFilter{Actions: []string{"third"}}, 2},
			"with one of actions":  {domain.AuditFilter{Actions: []string{"first", "second", "thir"}}, 2},
			"since":                {domain.AuditFilter{Since: new(baseTime.Add(time.Minute))}, 1},
			"since the first":      {domain.AuditFilter{Since: new(baseTime)}, 4},
			"all three together":   {domain.AuditFilter{ProjectID: &f.project.ID, Actions: []string{"third"}, Since: new(baseTime.Add(time.Minute))}, 1},
			"no actions means any": {domain.AuditFilter{Actions: []string{}}, 4},
		} {
			c.filter.Limit = 10
			got, err := s.List(ctx, f.org.ID, c.filter)
			must(t, err)
			equal(t, "events "+name, len(got), c.want)
		}
	})

	t.Run("transactions", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		boom := errors.New("boom")

		newUser := func(email string) domain.User {
			return domain.User{ID: domain.NewID(), OrgID: f.org.ID, Email: email, Name: "N", CreatedAt: baseTime}
		}

		rolledBack := newUser("rolled-back@acme.test")
		err := s.WithinTx(ctx, func(ctx context.Context) error {
			must(t, s.CreateUser(ctx, rolledBack))
			if _, err := s.UserByID(ctx, rolledBack.ID); err != nil {
				t.Errorf("a transaction must see its own writes: %v", err)
			}
			return boom
		})
		wantErr(t, err, boom)
		_, err = s.UserByID(ctx, rolledBack.ID)
		wantErr(t, err, domain.ErrNotFound)

		committed := newUser("committed@acme.test")
		must(t, s.WithinTx(ctx, func(ctx context.Context) error {
			return s.CreateUser(ctx, committed)
		}))
		_, err = s.UserByID(ctx, committed.ID)
		must(t, err)

		// A nested call joins the outer transaction: when the outer one
		// fails, the inner writes are undone too.
		nested := newUser("nested@acme.test")
		err = s.WithinTx(ctx, func(ctx context.Context) error {
			must(t, s.WithinTx(ctx, func(ctx context.Context) error {
				return s.CreateUser(ctx, nested)
			}))
			return boom
		})
		wantErr(t, err, boom)
		_, err = s.UserByID(ctx, nested.ID)
		wantErr(t, err, domain.ErrNotFound)
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Errorf("error = %v, want %v", err, target)
	}
}

func equal[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// sameTime checks the instant and that the adapter returns times in UTC.
func sameTime(t *testing.T, what string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
	if _, offset := got.Zone(); offset != 0 {
		t.Errorf("%s = %v, want it in UTC", what, got)
	}
}
