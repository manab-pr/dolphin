// Package port declares what the use cases need from the outside world.
//
// Use cases depend on these interfaces only. Adapters under
// internal/adapter/out implement them, and internal/bootstrap chooses which
// implementation to wire in. Replacing a database or a third-party provider
// means writing a new adapter that passes the contract tests in porttest.
package port

import (
	"context"
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

// Transactor runs a function atomically. Repositories called with the
// context passed to fn take part in the same transaction. A nested call
// joins the transaction that is already open.
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Clock tells the time, so that tests can control it.
type Clock interface {
	Now() time.Time
}

// Repositories return domain.ErrNotFound when the entity does not exist and
// domain.ErrConflict when a uniqueness rule is broken.

// OrgRepo stores orgs.
type OrgRepo interface {
	CreateOrg(ctx context.Context, org domain.Org) error
	OrgBySlug(ctx context.Context, slug string) (domain.Org, error)
	// ListOrgs lists every org, oldest first.
	ListOrgs(ctx context.Context) ([]domain.Org, error)
}

// UserRepo stores users.
type UserRepo interface {
	CreateUser(ctx context.Context, user domain.User) error
	UserByID(ctx context.Context, id domain.ID) (domain.User, error)
	// UserByEmail finds a user of an org by their lower-cased email.
	UserByEmail(ctx context.Context, orgID domain.ID, email string) (domain.User, error)
	// UsersByOrg lists an org's users, oldest first.
	UsersByOrg(ctx context.Context, orgID domain.ID) ([]domain.User, error)
	// SetUserDisabled disables the user from at, or enables them again
	// when at is nil.
	SetUserDisabled(ctx context.Context, id domain.ID, at *time.Time) error
	// UserBySSO finds the user of an org that a single sign-on provider
	// knows by issuer and subject.
	UserBySSO(ctx context.Context, orgID domain.ID, issuer, subject string) (domain.User, error)
	// SetUserSSO records who the provider says the user is, or forgets
	// it when both are empty. It is a conflict when another user of the
	// org has them, and when the user is recorded as someone else
	// already: of two sign-ins that link an account at once, one loses.
	SetUserSSO(ctx context.Context, id domain.ID, issuer, subject string) error
}

// ProjectRepo stores projects.
type ProjectRepo interface {
	CreateProject(ctx context.Context, project domain.Project) error
	ProjectByID(ctx context.Context, id domain.ID) (domain.Project, error)
	ProjectBySlug(ctx context.Context, orgID domain.ID, slug string) (domain.Project, error)
	// ProjectsByOrg lists an org's projects by slug.
	ProjectsByOrg(ctx context.Context, orgID domain.ID) ([]domain.Project, error)
	// ProjectsByMember lists the projects a user is a member of, by slug.
	ProjectsByMember(ctx context.Context, userID domain.ID) ([]domain.Project, error)
	// DeleteProject removes the project and every record that belongs to
	// it: memberships, the tokens and invites limited to it, its notes and
	// proposals, and its documents in the search index. Audit events stay.
	DeleteProject(ctx context.Context, id domain.ID) error
}

// MembershipRepo stores project memberships.
type MembershipRepo interface {
	// UpsertMembership creates the membership or changes its role.
	UpsertMembership(ctx context.Context, m domain.Membership) error
	DeleteMembership(ctx context.Context, projectID, userID domain.ID) error
	Membership(ctx context.Context, projectID, userID domain.ID) (domain.Membership, error)
	// MembershipsByProject lists a project's members, oldest first.
	MembershipsByProject(ctx context.Context, projectID domain.ID) ([]domain.Membership, error)
}

// TokenRepo stores token records. It never sees a token secret.
type TokenRepo interface {
	CreateToken(ctx context.Context, token domain.Token) error
	TokenByID(ctx context.Context, id domain.ID) (domain.Token, error)
	TokenByHash(ctx context.Context, hash domain.TokenHash) (domain.Token, error)
	// TokensByUser lists a user's tokens, newest first.
	TokensByUser(ctx context.Context, userID domain.ID) ([]domain.Token, error)
	// RevokeToken marks the token revoked. Revoking twice keeps the first time.
	RevokeToken(ctx context.Context, id domain.ID, at time.Time) error
	// TouchToken records that the token was used, and from which address
	// ("" if unknown).
	TouchToken(ctx context.Context, id domain.ID, at time.Time, from string) error
}

// InviteRepo stores invites. It never sees an invite code.
type InviteRepo interface {
	CreateInvite(ctx context.Context, invite domain.Invite) error
	InviteByID(ctx context.Context, id domain.ID) (domain.Invite, error)
	InviteByHash(ctx context.Context, hash domain.TokenHash) (domain.Invite, error)
	// InvitesByOrg lists an org's invites, newest first.
	InvitesByOrg(ctx context.Context, orgID domain.ID) ([]domain.Invite, error)
	// UseInvite records that a user redeemed the invite. It returns
	// domain.ErrConflict if the invite was already used or revoked, so
	// that two redemptions racing each other cannot both succeed.
	UseInvite(ctx context.Context, id, userID domain.ID, at time.Time) error
	// RevokeInvite marks the invite revoked. Revoking twice keeps the first
	// time. It returns domain.ErrConflict if the invite was already used.
	RevokeInvite(ctx context.Context, id domain.ID, at time.Time) error
}

// AuditLog is the append-only record of actions.
type AuditLog interface {
	Record(ctx context.Context, event domain.AuditEvent) error
	// List returns an org's events, newest first.
	List(ctx context.Context, orgID domain.ID, filter domain.AuditFilter) ([]domain.AuditEvent, error)
	// DeleteBefore removes the events of every org that occurred before
	// cutoff, and returns how many. Only the retention setting uses it.
	DeleteBefore(ctx context.Context, cutoff time.Time) (int, error)
}
