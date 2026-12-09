package dto

import "time"

// User is a person in an org.
type User struct {
	ID         string     `json:"id"`
	Email      string     `json:"email"`
	Name       string     `json:"name"`
	OrgAdmin   bool       `json:"org_admin"`
	CreatedAt  time.Time  `json:"created_at"`
	DisabledAt *time.Time `json:"disabled_at,omitzero"`
	// SSOLinked says that the user has signed in with single sign-on, and
	// that later sign-ins are matched to who the provider said they were.
	SSOLinked bool `json:"sso_linked,omitzero"`
}

// Project groups knowledge and the people who may use it.
type Project struct {
	ID                string    `json:"id"`
	Slug              string    `json:"slug"`
	Name              string    `json:"name"`
	AllowSelfApproval bool      `json:"allow_self_approval"`
	CreatedAt         time.Time `json:"created_at"`
}

// Member is a user's role in a project.
type Member struct {
	UserID    string    `json:"user_id"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

// Token describes an API token. It never carries the token's hash. Secret
// is set only in the response that creates the token.
type Token struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	Kind       string     `json:"kind"`
	Label      string     `json:"label"`
	ProjectID  string     `json:"project_id,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitzero"`
	RevokedAt  *time.Time `json:"revoked_at,omitzero"`
	LastUsedAt *time.Time `json:"last_used_at,omitzero"`
	Secret     string     `json:"secret,omitempty"`
}

// Me describes the caller.
type Me struct {
	User  User    `json:"user"`
	Token MeToken `json:"token"`
}

// MeToken is the token the caller used.
type MeToken struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Label     string `json:"label"`
	ProjectID string `json:"project_id,omitempty"`
}

// AuditEvent is one entry in the audit log.
type AuditEvent struct {
	ID          string            `json:"id"`
	OccurredAt  time.Time         `json:"occurred_at"`
	ActorUserID string            `json:"actor_user_id"`
	TokenID     string            `json:"token_id"`
	TokenKind   string            `json:"token_kind"`
	Action      string            `json:"action"`
	Outcome     string            `json:"outcome"`
	ProjectID   string            `json:"project_id,omitempty"`
	TargetType  string            `json:"target_type,omitempty"`
	TargetID    string            `json:"target_id,omitempty"`
	Detail      map[string]string `json:"detail,omitempty"`
	RequestID   string            `json:"request_id,omitempty"`
}

// CreateUserRequest adds a user to the caller's org.
type CreateUserRequest struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	OrgAdmin bool   `json:"org_admin,omitzero"`
}

// CreateProjectRequest creates a project.
type CreateProjectRequest struct {
	Slug              string `json:"slug"`
	Name              string `json:"name"`
	AllowSelfApproval bool   `json:"allow_self_approval,omitzero"`
}

// SetMemberRequest gives a user a role in a project.
type SetMemberRequest struct {
	Role string `json:"role"`
}

// IssueTokenRequest issues a token.
type IssueTokenRequest struct {
	// UserID is who the token is for. Omit it to issue a token for yourself.
	UserID string `json:"user_id,omitempty"`
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	// Project limits the token to one project slug. Omit it for all of the
	// user's projects.
	Project string `json:"project,omitempty"`
	// ExpiresInDays is the token's lifetime. Omit it or send 0 for no expiry.
	ExpiresInDays int `json:"expires_in_days,omitzero"`
}

// Invite lets one person join the org, or sign in again, with a code. Code
// is set only in the response that creates the invite.
type Invite struct {
	ID       string `json:"id"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	OrgAdmin bool   `json:"org_admin"`
	// Project and Role, when set, are the membership the invite gives.
	Project   string     `json:"project,omitempty"`
	Role      string     `json:"role,omitempty"`
	State     string     `json:"state"` // pending, used, revoked or expired
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitzero"`
	UsedBy    string     `json:"used_by,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitzero"`
	Code      string     `json:"code,omitempty"`
}

// CreateInviteRequest invites a person.
type CreateInviteRequest struct {
	Email string `json:"email"`
	// Name is needed only when the person is not a user yet.
	Name     string `json:"name,omitempty"`
	OrgAdmin bool   `json:"org_admin,omitzero"`
	// Project and Role make the person a member of a project.
	Project string `json:"project,omitempty"`
	Role    string `json:"role,omitempty"`
	// ExpiresInDays is how long the code works. Omit it for 7 days.
	ExpiresInDays int `json:"expires_in_days,omitzero"`
}

// LoginRequest trades an invite code or a sign-in code for a human token.
type LoginRequest struct {
	Code string `json:"code"`
	// Label names the machine the token is for, such as "alice-mbp cli".
	Label string `json:"label"`
	// ExpiresInDays is the token's lifetime. Omit it for 90 days.
	ExpiresInDays int `json:"expires_in_days,omitzero"`
}

// Login is the result of a login: who you are and your new token, whose
// secret is shown once.
type Login struct {
	User  User  `json:"user"`
	Token Token `json:"token"`
}

// SignInCode is a one-time code that signs its holder in, valid for a few
// minutes.
type SignInCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// LoginOptions says how people can log in to the hub.
type LoginOptions struct {
	// SSO reports whether the hub offers single sign-on.
	SSO bool `json:"sso"`
}

// DeletedProject is a project that was just deleted, and how many approved
// documents it had.
type DeletedProject struct {
	Project   Project `json:"project"`
	Documents int     `json:"documents"`
	// Purged reports that the knowledge history no longer holds them.
	Purged bool `json:"purged,omitzero"`
}

// DisabledUser is a user who was just disabled, and how many of their
// tokens that revoked.
type DisabledUser struct {
	User          User `json:"user"`
	TokensRevoked int  `json:"tokens_revoked"`
}
