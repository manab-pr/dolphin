// Package access holds the use cases for identity and permissions: who the
// caller is, what they may do, and how orgs, users, projects, memberships
// and tokens are managed.
package access

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/app/reqctx"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Deps are the ports the access use cases need.
type Deps struct {
	Tx       port.Transactor
	Orgs     port.OrgRepo
	Users    port.UserRepo
	Projects port.ProjectRepo
	Members  port.MembershipRepo
	Tokens   port.TokenRepo
	Invites  port.InviteRepo
	// SignInCodes keeps one-time sign-in codes.
	SignInCodes port.SignInCodes
	Audit       port.AuditLog
	Clock       port.Clock
	// SSO, when set, is the single sign-on provider, and SSOPolicy
	// decides who it lets in.
	SSO       port.IdentityProvider
	SSOPolicy SSOPolicy
	// MaxTokenTTL, when set, is the longest any new token lives. A token
	// asked to live longer, or forever, gets this lifetime instead.
	MaxTokenTTL time.Duration
}

// Service implements the access use cases.
type Service struct {
	d Deps
}

// NewService returns the access use cases wired to their ports.
func NewService(d Deps) *Service { return &Service{d: d} }

// tokenTTL is the lifetime a new token gets: what was asked for, or
// fallback when nothing was, and never more than MaxTokenTTL. Zero means
// the token does not expire.
func (s *Service) tokenTTL(asked, fallback time.Duration) (time.Duration, error) {
	if asked < 0 {
		return 0, domain.Invalidf(errmsg.TokenLifetimeNegative)
	}
	ttl := cmp.Or(asked, fallback)
	if limit := s.d.MaxTokenTTL; limit > 0 && (ttl == 0 || ttl > limit) {
		ttl = limit
	}
	return ttl, nil
}

// RecentSignInWindow is how fresh a web page session must be for the
// actions that could take a hub over or destroy what it holds. A cookie
// stolen yesterday can read and propose; it cannot do these.
const RecentSignInWindow = time.Hour

// ErrSignInAgain is the refusal of such an action from a session older
// than RecentSignInWindow. Signing in again lifts it.
var ErrSignInAgain = domain.Forbiddenf(errmsg.SignInAgain)

// RequireRecentSignIn refuses, and audits, a dangerous action from a web
// page session that is not recent. Other tokens pass: a CLI login sits in
// a file only its owner reads, where a session's cookie sits in a browser
// that is left open.
func (s *Service) RequireRecentSignIn(ctx context.Context, p domain.Principal, action string, projectID *domain.ID, targetType, targetID string) error {
	if !p.Session || s.d.Clock.Now().Sub(p.TokenCreatedAt) <= RecentSignInWindow {
		return nil
	}
	return s.denied(ctx, p, action, projectID, targetType, targetID, ErrSignInAgain)
}

// maxUserAgentLen bounds what is kept of a client's description of itself.
const maxUserAgentLen = 200

// clientAddress and clientAgent are where the request came from, as kept
// on a token: bounded, and without characters that hide text.
func clientAddress(ctx context.Context) string {
	return auditTarget(reqctx.ClientOf(ctx).Address)
}

func clientAgent(ctx context.Context) string {
	agent := reqctx.ClientOf(ctx).Agent
	if len(agent) > maxUserAgentLen {
		agent = strings.ToValidUTF8(agent[:maxUserAgentLen], "")
	}
	return domain.SafeText(agent)
}

// tokenTouchInterval limits how often a token's last-used time is written.
const tokenTouchInterval = time.Minute

// Authenticate resolves a token secret to the caller it stands for. Every
// failure is reported as domain.ErrUnauthenticated without saying why.
func (s *Service) Authenticate(ctx context.Context, secret string) (domain.Principal, error) {
	if !strings.HasPrefix(secret, domain.TokenPrefix) {
		return domain.Principal{}, domain.ErrUnauthenticated
	}
	token, err := s.d.Tokens.TokenByHash(ctx, domain.HashTokenSecret(secret))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, domain.ErrUnauthenticated
	}
	if err != nil {
		return domain.Principal{}, fmt.Errorf("look up token: %w", err)
	}
	now := s.d.Clock.Now()
	if !token.Usable(now) {
		return domain.Principal{}, domain.ErrUnauthenticated
	}
	user, err := s.d.Users.UserByID(ctx, token.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, domain.ErrUnauthenticated
	}
	if err != nil {
		return domain.Principal{}, fmt.Errorf("look up token owner: %w", err)
	}
	if user.DisabledAt != nil {
		return domain.Principal{}, domain.ErrUnauthenticated
	}
	// Also at once when the address changes: that is what shows a token
	// in use from somewhere new.
	from := clientAddress(ctx)
	if token.LastUsedAt == nil || now.Sub(*token.LastUsedAt) >= tokenTouchInterval || (from != "" && from != token.LastUsedFrom) {
		if err := s.d.Tokens.TouchToken(ctx, token.ID, now, cmp.Or(from, token.LastUsedFrom)); err != nil {
			return domain.Principal{}, fmt.Errorf("record token use: %w", err)
		}
	}
	reqctx.Authenticated(ctx)
	return domain.Principal{
		UserID:         user.ID,
		OrgID:          user.OrgID,
		OrgAdmin:       user.OrgAdmin,
		TokenID:        token.ID,
		TokenKind:      token.Kind,
		TokenProjectID: token.ProjectID,
		TokenExpiresAt: token.ExpiresAt,
		Label:          token.Label,
		Session:        token.Session,
		TokenCreatedAt: token.CreatedAt,
	}, nil
}

// AuthorizeProject checks that the caller holds at least the required role
// in the project and returns the project.
//
// A project the caller cannot see at all is reported as not found, so that
// project names do not leak. A project the caller can see but lacks the role
// for is reported as forbidden, and the denial is audited.
func (s *Service) AuthorizeProject(ctx context.Context, p domain.Principal, projectSlug string, required domain.Role) (domain.Project, error) {
	notFound := domain.NotFoundf(errmsg.ProjectNotFound, projectSlug)
	project, err := s.d.Projects.ProjectBySlug(ctx, p.OrgID, projectSlug)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Project{}, notFound
	}
	if err != nil {
		return domain.Project{}, fmt.Errorf("look up project: %w", err)
	}
	if p.TokenProjectID != nil && *p.TokenProjectID != project.ID {
		return domain.Project{}, notFound
	}
	if p.OrgAdmin {
		return project, nil
	}
	membership, err := s.d.Members.Membership(ctx, project.ID, p.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Project{}, notFound
	}
	if err != nil {
		return domain.Project{}, fmt.Errorf("look up membership: %w", err)
	}
	if !membership.Role.Allows(required) {
		return domain.Project{}, s.denied(ctx, p, "project.access", &project.ID, "project", project.Slug,
			domain.Forbiddenf(errmsg.RoleRequired, required, project.Slug))
	}
	return project, nil
}

// AuthorizeOrgWide returns a project of the caller's org for an action
// only an org admin may take, with a human token not limited to one
// project, such as deleting the project. A refusal is audited under
// action.
func (s *Service) AuthorizeOrgWide(ctx context.Context, p domain.Principal, action, projectSlug string) (domain.Project, error) {
	if !p.OrgWide() {
		return domain.Project{}, s.denied(ctx, p, action, nil, "project", projectSlug, errOrgAdminOnly)
	}
	project, err := s.d.Projects.ProjectBySlug(ctx, p.OrgID, projectSlug)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Project{}, domain.NotFoundf(errmsg.ProjectNotFound, projectSlug)
	}
	if err != nil {
		return domain.Project{}, fmt.Errorf("look up project: %w", err)
	}
	return project, nil
}

// BootstrapInput describes the first org and its first admin.
type BootstrapInput struct {
	OrgSlug string
	OrgName string
	Email   string
	Name    string
	// Recover makes EnsureFirstAdmin give the admin a new code even after
	// they logged in once, while they have no usable token: for hosts
	// with no shell to run OperatorInvite on, such as Render.
	Recover bool
}

// check validates the input and returns the normalized email.
func (in BootstrapInput) check() (string, error) {
	if err := domain.ValidateSlug(in.OrgSlug); err != nil {
		return "", err
	}
	if err := domain.ValidateName("org name", in.OrgName); err != nil {
		return "", err
	}
	if err := domain.ValidatePersonName("name", in.Name); err != nil {
		return "", err
	}
	return domain.NormalizeEmail(in.Email)
}

// BootstrapResult is what Bootstrap created. Secret is shown once.
type BootstrapResult struct {
	Org    domain.Org
	User   domain.User
	Token  domain.Token
	Secret string
}

// Bootstrap creates an org, its first admin and a human token for that
// admin. It takes no principal, so it must only be reachable by an operator
// with direct access to the hub, never over the network.
func (s *Service) Bootstrap(ctx context.Context, in BootstrapInput) (BootstrapResult, error) {
	email, err := in.check()
	if err != nil {
		return BootstrapResult{}, err
	}

	now := s.d.Clock.Now()
	secret := domain.NewTokenSecret()
	res := BootstrapResult{
		Org:    domain.Org{ID: domain.NewID(), Slug: in.OrgSlug, Name: in.OrgName, CreatedAt: now},
		Secret: secret,
	}
	res.User = domain.User{ID: domain.NewID(), OrgID: res.Org.ID, Email: email, Name: in.Name, OrgAdmin: true, CreatedAt: now}
	res.Token = domain.Token{
		ID: domain.NewID(), UserID: res.User.ID, Kind: domain.TokenHuman, Label: "bootstrap",
		Hash: domain.HashTokenSecret(secret), CreatedAt: now,
	}
	// The first admin's token obeys the longest lifetime like any other.
	if ttl, _ := s.tokenTTL(0, 0); ttl > 0 {
		res.Token.ExpiresAt = new(now.Add(ttl))
	}

	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Orgs.CreateOrg(ctx, res.Org); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return domain.Conflictf(errmsg.OrgExists, in.OrgSlug)
			}
			return fmt.Errorf("create org: %w", err)
		}
		if err := s.d.Users.CreateUser(ctx, res.User); err != nil {
			return fmt.Errorf("create admin: %w", err)
		}
		if err := s.d.Tokens.CreateToken(ctx, res.Token); err != nil {
			return fmt.Errorf("create token: %w", err)
		}
		p := domain.Principal{UserID: res.User.ID, OrgID: res.Org.ID, OrgAdmin: true, TokenID: res.Token.ID, TokenKind: domain.TokenHuman}
		return s.record(ctx, p, "org.bootstrap", domain.AuditOK, nil, "org", res.Org.Slug, nil)
	})
	if err != nil {
		return BootstrapResult{}, err
	}
	return res, nil
}

// Whoami returns the caller's user record.
func (s *Service) Whoami(ctx context.Context, p domain.Principal) (domain.User, error) {
	return s.d.Users.UserByID(ctx, p.UserID)
}

// CreateUserInput describes a new user.
type CreateUserInput struct {
	Email    string
	Name     string
	OrgAdmin bool
}

// CreateUser adds a user to the caller's org. Org admins only.
func (s *Service) CreateUser(ctx context.Context, p domain.Principal, in CreateUserInput) (domain.User, error) {
	if !p.OrgWide() {
		return domain.User{}, s.denied(ctx, p, "user.create", nil, "user", in.Email, errOrgAdminOnly)
	}
	if in.OrgAdmin {
		if err := s.RequireRecentSignIn(ctx, p, "user.create", nil, "user", in.Email); err != nil {
			return domain.User{}, err
		}
	}
	email, err := domain.NormalizeEmail(in.Email)
	if err != nil {
		return domain.User{}, err
	}
	if err := domain.ValidatePersonName("name", in.Name); err != nil {
		return domain.User{}, err
	}
	user := domain.User{ID: domain.NewID(), OrgID: p.OrgID, Email: email, Name: in.Name, OrgAdmin: in.OrgAdmin, CreatedAt: s.d.Clock.Now()}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Users.CreateUser(ctx, user); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return domain.Conflictf(errmsg.UserExists, email)
			}
			return fmt.Errorf("create user: %w", err)
		}
		return s.record(ctx, p, "user.create", domain.AuditOK, nil, "user", user.ID.String(),
			map[string]string{"email": email, "org_admin": fmt.Sprint(in.OrgAdmin)})
	})
	if err != nil {
		return domain.User{}, err
	}
	return user, nil
}

// ListUsers lists the users of the caller's org. It needs a human token:
// an agent has no use for everyone's names and emails, and a leaked agent
// token should not hand them out.
func (s *Service) ListUsers(ctx context.Context, p domain.Principal) ([]domain.User, error) {
	if !p.Human() {
		return nil, s.denied(ctx, p, "user.list", nil, "org", p.OrgID.String(), errHumanOnly)
	}
	return s.d.Users.UsersByOrg(ctx, p.OrgID)
}

// CreateProjectInput describes a new project.
type CreateProjectInput struct {
	Slug string
	Name string
	// AllowSelfApproval lets a proposer approve their own change. Leave it
	// off unless the project has a single maintainer.
	AllowSelfApproval bool
}

// CreateProject adds a project to the caller's org. Org admins only.
func (s *Service) CreateProject(ctx context.Context, p domain.Principal, in CreateProjectInput) (domain.Project, error) {
	if !p.OrgWide() {
		return domain.Project{}, s.denied(ctx, p, "project.create", nil, "project", in.Slug, errOrgAdminOnly)
	}
	if err := domain.ValidateSlug(in.Slug); err != nil {
		return domain.Project{}, err
	}
	if err := domain.ValidateName("project name", in.Name); err != nil {
		return domain.Project{}, err
	}
	project := domain.Project{
		ID: domain.NewID(), OrgID: p.OrgID, Slug: in.Slug, Name: in.Name,
		RequireDistinctApprover: !in.AllowSelfApproval, CreatedAt: s.d.Clock.Now(),
	}
	err := s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Projects.CreateProject(ctx, project); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return domain.Conflictf(errmsg.ProjectExists, in.Slug)
			}
			return fmt.Errorf("create project: %w", err)
		}
		return s.record(ctx, p, "project.create", domain.AuditOK, &project.ID, "project", project.Slug,
			map[string]string{"allow_self_approval": fmt.Sprint(in.AllowSelfApproval)})
	})
	if err != nil {
		return domain.Project{}, err
	}
	return project, nil
}

// ListProjects lists the projects the caller can see.
func (s *Service) ListProjects(ctx context.Context, p domain.Principal) ([]domain.Project, error) {
	var (
		projects []domain.Project
		err      error
	)
	if p.OrgAdmin {
		projects, err = s.d.Projects.ProjectsByOrg(ctx, p.OrgID)
	} else {
		projects, err = s.d.Projects.ProjectsByMember(ctx, p.UserID)
	}
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	if p.TokenProjectID == nil {
		return projects, nil
	}
	scoped := make([]domain.Project, 0, 1)
	for _, project := range projects {
		if project.ID == *p.TokenProjectID {
			scoped = append(scoped, project)
		}
	}
	return scoped, nil
}

// SetMember gives a user a role in a project, or changes their role. It
// needs a human token held by a project admin or an org admin.
func (s *Service) SetMember(ctx context.Context, p domain.Principal, projectSlug string, userID domain.ID, role domain.Role) (domain.Membership, error) {
	project, err := s.authorizeMemberAdmin(ctx, p, "member.set", projectSlug, userID)
	if err != nil {
		return domain.Membership{}, err
	}
	if _, err := domain.ParseRole(string(role)); err != nil {
		return domain.Membership{}, err
	}
	if role == domain.RoleAdmin {
		if err := s.RequireRecentSignIn(ctx, p, "member.set", &project.ID, "user", userID.String()); err != nil {
			return domain.Membership{}, err
		}
	}
	user, err := s.userInOrg(ctx, p.OrgID, userID)
	if err != nil {
		return domain.Membership{}, err
	}
	membership := domain.Membership{ProjectID: project.ID, UserID: user.ID, Role: role, CreatedAt: s.d.Clock.Now()}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Members.UpsertMembership(ctx, membership); err != nil {
			return fmt.Errorf("set membership: %w", err)
		}
		return s.record(ctx, p, "member.set", domain.AuditOK, &project.ID, "user", user.ID.String(),
			map[string]string{"role": string(role)})
	})
	if err != nil {
		return domain.Membership{}, err
	}
	return membership, nil
}

// RemoveMember takes a user out of a project. It needs a human token held by
// a project admin or an org admin.
func (s *Service) RemoveMember(ctx context.Context, p domain.Principal, projectSlug string, userID domain.ID) error {
	project, err := s.authorizeMemberAdmin(ctx, p, "member.remove", projectSlug, userID)
	if err != nil {
		return err
	}
	return s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Members.DeleteMembership(ctx, project.ID, userID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.NotFoundf(errmsg.NotAMember, userID, project.Slug)
			}
			return fmt.Errorf("remove membership: %w", err)
		}
		return s.record(ctx, p, "member.remove", domain.AuditOK, &project.ID, "user", userID.String(), nil)
	})
}

// ListMembers lists a project's members. Any member may call it.
func (s *Service) ListMembers(ctx context.Context, p domain.Principal, projectSlug string) ([]domain.Membership, error) {
	project, err := s.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return nil, err
	}
	return s.d.Members.MembershipsByProject(ctx, project.ID)
}

// IssueTokenInput describes a new token.
type IssueTokenInput struct {
	// UserID is who the token authenticates as. Zero means the caller.
	// Issuing for someone else is for org admins, to onboard a new user.
	UserID domain.ID
	Kind   domain.TokenKind
	Label  string
	// ProjectSlug, when set, limits the token to one project.
	ProjectSlug string
	// TTL is how long the token stays valid. Zero means it does not expire.
	TTL time.Duration
}

// IssueToken creates a token and returns it with its secret. The secret is
// not stored and cannot be shown again. It needs a human token, so an agent
// cannot mint further credentials.
func (s *Service) IssueToken(ctx context.Context, p domain.Principal, in IssueTokenInput) (domain.Token, string, error) {
	const action = "token.issue"
	if !p.Human() {
		return domain.Token{}, "", s.denied(ctx, p, action, nil, "token", in.Label, errHumanOnly)
	}
	ownerID := in.UserID
	if ownerID == (domain.ID{}) {
		ownerID = p.UserID
	}
	if ownerID != p.UserID && !p.OrgWide() {
		return domain.Token{}, "", s.denied(ctx, p, action, nil, "user", ownerID.String(),
			domain.Forbiddenf(errmsg.TokenForOtherUser))
	}
	if _, err := domain.ParseTokenKind(string(in.Kind)); err != nil {
		return domain.Token{}, "", err
	}
	if err := domain.ValidateName("label", in.Label); err != nil {
		return domain.Token{}, "", err
	}
	ttl, err := s.tokenTTL(in.TTL, 0)
	if err != nil {
		return domain.Token{}, "", err
	}
	// A token for someone else lets its holder act as them. A human token
	// is not a web page session, so one made from an old session would
	// escape the rule that such a session must sign in again.
	if ownerID != p.UserID || in.Kind == domain.TokenHuman {
		if err := s.RequireRecentSignIn(ctx, p, action, nil, "user", ownerID.String()); err != nil {
			return domain.Token{}, "", err
		}
	}
	owner, err := s.userInOrg(ctx, p.OrgID, ownerID)
	if err != nil {
		return domain.Token{}, "", err
	}
	if owner.DisabledAt != nil {
		return domain.Token{}, "", domain.Invalidf(errmsg.UserDisabled, owner.ID)
	}

	var projectID *domain.ID
	switch {
	case in.ProjectSlug != "":
		// AuthorizeProject also stops a project-limited caller from
		// issuing a token for a different project.
		project, err := s.AuthorizeProject(ctx, p, in.ProjectSlug, domain.RoleReader)
		if err != nil {
			return domain.Token{}, "", err
		}
		projectID = &project.ID
	case p.TokenProjectID != nil:
		return domain.Token{}, "", s.denied(ctx, p, action, p.TokenProjectID, "token", in.Label,
			domain.Forbiddenf(errmsg.TokenProjectScope))
	}

	now := s.d.Clock.Now()
	secret := domain.NewTokenSecret()
	token := domain.Token{
		ID: domain.NewID(), UserID: owner.ID, Kind: in.Kind, Label: in.Label,
		Hash: domain.HashTokenSecret(secret), ProjectID: projectID, CreatedAt: now,
		CreatedFrom: clientAddress(ctx),
	}
	if ttl > 0 {
		token.ExpiresAt = new(now.Add(ttl))
	}
	// A human token can issue tokens, so one that outlived its issuer
	// would let whoever holds a token for a day keep access for good.
	// Agent tokens cannot issue anything, and are meant to outlive the
	// login that connected them.
	if end := p.TokenExpiresAt; end != nil && in.Kind == domain.TokenHuman && (token.ExpiresAt == nil || token.ExpiresAt.After(*end)) {
		token.ExpiresAt = new(*end)
	}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Tokens.CreateToken(ctx, token); err != nil {
			return fmt.Errorf("create token: %w", err)
		}
		return s.record(ctx, p, action, domain.AuditOK, projectID, "token", token.ID.String(),
			map[string]string{"kind": string(token.Kind), "label": token.Label, "owner": owner.ID.String()})
	})
	if err != nil {
		return domain.Token{}, "", err
	}
	return token, secret, nil
}

// RevokeToken revokes one of the caller's tokens, or any token in the org
// when the caller is an org admin. It needs a human token.
func (s *Service) RevokeToken(ctx context.Context, p domain.Principal, tokenID domain.ID) error {
	const action = "token.revoke"
	if !p.Human() {
		return s.denied(ctx, p, action, nil, "token", tokenID.String(), errHumanOnly)
	}
	notFound := domain.NotFoundf(errmsg.TokenNotFound, tokenID)
	token, err := s.d.Tokens.TokenByID(ctx, tokenID)
	if errors.Is(err, domain.ErrNotFound) {
		return notFound
	}
	if err != nil {
		return fmt.Errorf("look up token: %w", err)
	}
	if token.UserID != p.UserID {
		if !p.OrgWide() {
			return notFound
		}
		if _, err := s.userInOrg(ctx, p.OrgID, token.UserID); err != nil {
			return notFound
		}
	}
	if !inTokenScope(p, token) {
		return notFound
	}
	return s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Tokens.RevokeToken(ctx, token.ID, s.d.Clock.Now()); err != nil {
			return fmt.Errorf("revoke token: %w", err)
		}
		return s.record(ctx, p, action, domain.AuditOK, token.ProjectID, "token", token.ID.String(),
			map[string]string{"owner": token.UserID.String()})
	})
}

// inTokenScope reports whether the caller's token reaches token: a token
// limited to one project sees and revokes only tokens limited to the same
// project, so a leaked one cannot list or end the person's other access.
func inTokenScope(p domain.Principal, token domain.Token) bool {
	return p.TokenProjectID == nil || (token.ProjectID != nil && *token.ProjectID == *p.TokenProjectID)
}

const (
	defaultAuditLimit = 50
	maxAuditLimit     = 200
)

// ListAudit returns the org's audit events, newest first. Org admins only.
func (s *Service) ListAudit(ctx context.Context, p domain.Principal, filter domain.AuditFilter) ([]domain.AuditEvent, error) {
	if !p.OrgWide() {
		return nil, s.denied(ctx, p, "audit.list", nil, "audit", "", errOrgAdminOnly)
	}
	if filter.Limit < 0 {
		return nil, domain.Invalidf(errmsg.LimitNegative)
	}
	if filter.Limit == 0 {
		filter.Limit = defaultAuditLimit
	}
	filter.Limit = min(filter.Limit, maxAuditLimit)
	return s.d.Audit.List(ctx, p.OrgID, filter)
}

// ProjectEvents returns a project's audit events with one of the given
// actions since a time, newest first, at most max of them, and whether
// there were more. It checks nothing: it is for use cases that have
// authorized the caller and report on the events, not for showing them.
func (s *Service) ProjectEvents(ctx context.Context, orgID, projectID domain.ID, actions []string, since time.Time, maxEvents int) ([]domain.AuditEvent, bool, error) {
	filter := domain.AuditFilter{Limit: 1000, ProjectID: &projectID, Actions: actions, Since: &since}
	var out []domain.AuditEvent
	for {
		page, err := s.d.Audit.List(ctx, orgID, filter)
		if err != nil {
			return nil, false, err
		}
		out = append(out, page...)
		if len(out) >= maxEvents {
			return out[:maxEvents], true, nil
		}
		if len(page) < filter.Limit {
			return out, false, nil
		}
		filter.Before = &page[len(page)-1].ID
	}
}

var (
	errOrgAdminOnly = domain.Forbiddenf(errmsg.OrgAdminOnly)
	errHumanOnly    = domain.Forbiddenf(errmsg.HumanOnly)
)

// authorizeMemberAdmin checks that the caller may manage a project's members.
func (s *Service) authorizeMemberAdmin(ctx context.Context, p domain.Principal, action, projectSlug string, userID domain.ID) (domain.Project, error) {
	if !p.Human() {
		return domain.Project{}, s.denied(ctx, p, action, nil, "user", userID.String(), errHumanOnly)
	}
	return s.AuthorizeProject(ctx, p, projectSlug, domain.RoleAdmin)
}

// userInOrg loads a user and hides users of other orgs.
func (s *Service) userInOrg(ctx context.Context, orgID, userID domain.ID) (domain.User, error) {
	user, err := s.d.Users.UserByID(ctx, userID)
	if err == nil && user.OrgID != orgID {
		err = domain.ErrNotFound
	}
	if errors.Is(err, domain.ErrNotFound) {
		return domain.User{}, domain.NotFoundf(errmsg.UserNotFound, userID)
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("look up user: %w", err)
	}
	return user, nil
}

// Record writes a successful audit event for the caller. Other use cases
// call it so that every audit event has the same shape. Call it inside the
// transaction that makes the change, so the change and its record commit
// together.
func (s *Service) Record(ctx context.Context, p domain.Principal, action string, projectID *domain.ID, targetType, targetID string, detail map[string]string) error {
	return s.record(ctx, p, action, domain.AuditOK, projectID, targetType, targetID, detail)
}

// Deny audits a refused action and returns the refusal.
func (s *Service) Deny(ctx context.Context, p domain.Principal, action string, projectID *domain.ID, targetType, targetID string, refusal error) error {
	return s.denied(ctx, p, action, projectID, targetType, targetID, refusal)
}

// ErrHumanOnly is the refusal for an agent token attempting a governance
// action.
var ErrHumanOnly = errHumanOnly

// ErrOrgAdminOnly is the refusal for anyone but an org admin, for other
// packages that enforce the same rule.
var ErrOrgAdminOnly = errOrgAdminOnly

// maxAuditTarget bounds what an audit event says its target was. A refused
// request is recorded with what the caller sent, before anyone checked it.
const maxAuditTarget = 200

// auditTarget makes a target safe to keep: short, and without characters
// that hide text.
func auditTarget(s string) string {
	if len(s) > maxAuditTarget {
		cut := maxAuditTarget
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	return domain.SafeText(s)
}

// record writes one audit event for the caller.
func (s *Service) record(ctx context.Context, p domain.Principal, action string, outcome domain.AuditOutcome, projectID *domain.ID, targetType, targetID string, detail map[string]string) error {
	err := s.d.Audit.Record(ctx, domain.AuditEvent{
		ID:          domain.NewID(),
		OccurredAt:  s.d.Clock.Now(),
		OrgID:       p.OrgID,
		ActorUserID: p.UserID,
		TokenID:     p.TokenID,
		TokenKind:   p.TokenKind,
		Action:      action,
		Outcome:     outcome,
		ProjectID:   projectID,
		TargetType:  targetType,
		TargetID:    auditTarget(targetID),
		Detail:      detail,
		RequestID:   reqctx.RequestID(ctx),
	})
	if err != nil {
		return fmt.Errorf("write audit event: %w", err)
	}
	return nil
}

// denied audits a refused action and returns the refusal. If the audit write
// fails, both errors are returned and the action stays refused.
func (s *Service) denied(ctx context.Context, p domain.Principal, action string, projectID *domain.ID, targetType, targetID string, refusal error) error {
	detail := map[string]string{"reason": refusal.Error()}
	if err := s.record(ctx, p, action, domain.AuditDenied, projectID, targetType, targetID, detail); err != nil {
		return errors.Join(refusal, err)
	}
	return refusal
}
