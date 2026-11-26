package rest

import (
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

// The types in this file are the wire format. They are kept separate from
// the domain types so that the API does not change when the domain does.

type statusBody struct {
	Status string `json:"status"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type listBody[T any] struct {
	Items []T `json:"items"`
}

type userBody struct {
	ID         domain.ID  `json:"id"`
	Email      string     `json:"email"`
	Name       string     `json:"name"`
	OrgAdmin   bool       `json:"org_admin"`
	CreatedAt  time.Time  `json:"created_at"`
	DisabledAt *time.Time `json:"disabled_at,omitzero"`
}

func toUserBody(u domain.User) userBody {
	return userBody{ID: u.ID, Email: u.Email, Name: u.Name, OrgAdmin: u.OrgAdmin, CreatedAt: u.CreatedAt, DisabledAt: u.DisabledAt}
}

type projectBody struct {
	ID                domain.ID `json:"id"`
	Slug              string    `json:"slug"`
	Name              string    `json:"name"`
	AllowSelfApproval bool      `json:"allow_self_approval"`
	CreatedAt         time.Time `json:"created_at"`
}

func toProjectBody(p domain.Project) projectBody {
	return projectBody{ID: p.ID, Slug: p.Slug, Name: p.Name, AllowSelfApproval: !p.RequireDistinctApprover, CreatedAt: p.CreatedAt}
}

type memberBody struct {
	UserID    domain.ID `json:"user_id"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

func toMemberBody(m domain.Membership) memberBody {
	return memberBody{UserID: m.UserID, Role: string(m.Role), CreatedAt: m.CreatedAt}
}

// tokenBody never carries the token's hash. Secret is set only in the
// response that creates the token.
type tokenBody struct {
	ID         domain.ID  `json:"id"`
	UserID     domain.ID  `json:"user_id"`
	Kind       string     `json:"kind"`
	Label      string     `json:"label"`
	ProjectID  *domain.ID `json:"project_id,omitzero"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitzero"`
	RevokedAt  *time.Time `json:"revoked_at,omitzero"`
	LastUsedAt *time.Time `json:"last_used_at,omitzero"`
	Secret     string     `json:"secret,omitempty"`
}

func toTokenBody(t domain.Token) tokenBody {
	return tokenBody{
		ID: t.ID, UserID: t.UserID, Kind: string(t.Kind), Label: t.Label, ProjectID: t.ProjectID,
		CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, RevokedAt: t.RevokedAt, LastUsedAt: t.LastUsedAt,
	}
}

type meBody struct {
	User  userBody    `json:"user"`
	Token meTokenBody `json:"token"`
}

type meTokenBody struct {
	ID        domain.ID  `json:"id"`
	Kind      string     `json:"kind"`
	Label     string     `json:"label"`
	ProjectID *domain.ID `json:"project_id,omitzero"`
}

type auditBody struct {
	ID          domain.ID         `json:"id"`
	OccurredAt  time.Time         `json:"occurred_at"`
	ActorUserID domain.ID         `json:"actor_user_id"`
	TokenID     domain.ID         `json:"token_id"`
	TokenKind   string            `json:"token_kind"`
	Action      string            `json:"action"`
	Outcome     string            `json:"outcome"`
	ProjectID   *domain.ID        `json:"project_id,omitzero"`
	TargetType  string            `json:"target_type,omitempty"`
	TargetID    string            `json:"target_id,omitempty"`
	Detail      map[string]string `json:"detail,omitempty"`
	RequestID   string            `json:"request_id,omitempty"`
}

func toAuditBody(e domain.AuditEvent) auditBody {
	return auditBody{
		ID: e.ID, OccurredAt: e.OccurredAt, ActorUserID: e.ActorUserID, TokenID: e.TokenID,
		TokenKind: string(e.TokenKind), Action: e.Action, Outcome: string(e.Outcome), ProjectID: e.ProjectID,
		TargetType: e.TargetType, TargetID: e.TargetID, Detail: e.Detail, RequestID: e.RequestID,
	}
}

func toList[In, Out any](in []In, convert func(In) Out) listBody[Out] {
	out := make([]Out, 0, len(in))
	for _, v := range in {
		out = append(out, convert(v))
	}
	return listBody[Out]{Items: out}
}

// Request bodies.

type createUserRequest struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	OrgAdmin bool   `json:"org_admin"`
}

type createProjectRequest struct {
	Slug              string `json:"slug"`
	Name              string `json:"name"`
	AllowSelfApproval bool   `json:"allow_self_approval"`
}

type setMemberRequest struct {
	Role string `json:"role"`
}

type issueTokenRequest struct {
	// UserID is who the token is for. Omit it to issue a token for yourself.
	UserID *domain.ID `json:"user_id"`
	Kind   string     `json:"kind"`
	Label  string     `json:"label"`
	// Project limits the token to one project slug. Omit it for all of the
	// user's projects.
	Project string `json:"project"`
	// ExpiresInDays is the token's lifetime. Omit it or send 0 for no expiry.
	ExpiresInDays int `json:"expires_in_days"`
}
