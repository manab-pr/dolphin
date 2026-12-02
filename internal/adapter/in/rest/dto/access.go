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
