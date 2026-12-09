package access

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Invite and login lifetimes.
const (
	// DefaultInviteTTL is how long an invite works when no lifetime is given.
	DefaultInviteTTL = 7 * 24 * time.Hour
	// MaxInviteTTL bounds an invite's lifetime: an unused code should not
	// stay valid for long.
	MaxInviteTTL = 30 * 24 * time.Hour
	// DefaultLoginTTL is the lifetime of the token a login issues when no
	// lifetime is given.
	DefaultLoginTTL = 90 * 24 * time.Hour
)

// InviteView is an invite with its project's slug.
type InviteView struct {
	domain.Invite
	// Project is the slug of the invite's project, if it has one.
	Project string
	// State is the invite's state when it was read.
	State domain.InviteState
}

// CreateInviteInput describes an invite.
type CreateInviteInput struct {
	Email string
	// Name is needed only when the person is not a user yet.
	Name     string
	OrgAdmin bool
	// ProjectSlug and Role, when set, make the person a member.
	ProjectSlug string
	Role        domain.Role
	// TTL is how long the invite works. Zero means DefaultInviteTTL.
	TTL time.Duration
}

// CreateInvite creates an invite and returns it with its code. The code is
// not stored and cannot be shown again. Org admins only.
//
// Inviting someone who is already a user lets them sign in on another
// machine, or again after their token expired, and can give them a role.
func (s *Service) CreateInvite(ctx context.Context, p domain.Principal, in CreateInviteInput) (InviteView, string, error) {
	const action = "invite.create"
	if !p.OrgWide() {
		return InviteView{}, "", s.denied(ctx, p, action, nil, "invite", in.Email, errOrgAdminOnly)
	}
	email, err := domain.NormalizeEmail(in.Email)
	if err != nil {
		return InviteView{}, "", err
	}
	ttl := in.TTL
	if ttl == 0 {
		ttl = DefaultInviteTTL
	}
	if ttl < 0 || ttl > MaxInviteTTL {
		return InviteView{}, "", domain.Invalidf(errmsg.InviteLifetime, int(MaxInviteTTL/(24*time.Hour)))
	}

	var project domain.Project
	switch {
	case in.ProjectSlug != "":
		if in.Role == "" {
			return InviteView{}, "", domain.Invalidf(errmsg.InviteProjectWithoutRole, in.ProjectSlug)
		}
		if _, err := domain.ParseRole(string(in.Role)); err != nil {
			return InviteView{}, "", err
		}
		if project, err = s.AuthorizeProject(ctx, p, in.ProjectSlug, domain.RoleAdmin); err != nil {
			return InviteView{}, "", err
		}
	case in.Role != "":
		return InviteView{}, "", domain.Invalidf(errmsg.InviteRoleWithoutProject)
	}

	name := strings.TrimSpace(in.Name)
	existing, err := s.d.Users.UserByEmail(ctx, p.OrgID, email)
	// Whoever holds an invite's code becomes the person it names. An old
	// session must not be able to make an admin that way, nor to sign in
	// as one there already is.
	if in.OrgAdmin || in.Role == domain.RoleAdmin || (err == nil && existing.OrgAdmin) {
		if err := s.RequireRecentSignIn(ctx, p, action, nil, "invite", email); err != nil {
			return InviteView{}, "", err
		}
	}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		if name == "" {
			return InviteView{}, "", domain.Invalidf(errmsg.InviteNameRequired, email)
		}
		if err := domain.ValidatePersonName("name", name); err != nil {
			return InviteView{}, "", err
		}
	case err != nil:
		return InviteView{}, "", fmt.Errorf("look up user: %w", err)
	case existing.DisabledAt != nil:
		return InviteView{}, "", domain.Invalidf(errmsg.InviteUserDisabled, email)
	case in.OrgAdmin && !existing.OrgAdmin:
		return InviteView{}, "", domain.Invalidf(errmsg.InviteCannotPromote, email)
	default:
		name = existing.Name
	}
	if err := domain.ValidateName("name", name); err != nil {
		return InviteView{}, "", err
	}

	now := s.d.Clock.Now()
	code := domain.NewInviteCode()
	view := InviteView{
		Invite: domain.Invite{
			ID: domain.NewID(), OrgID: p.OrgID, Email: email, Name: name, OrgAdmin: in.OrgAdmin,
			Hash: domain.HashTokenSecret(code), CreatedBy: p.UserID, CreatedAt: now, ExpiresAt: now.Add(ttl),
		},
		State: domain.InvitePending,
	}
	if in.ProjectSlug != "" {
		view.ProjectID, view.Role, view.Project = &project.ID, in.Role, project.Slug
	}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Invites.CreateInvite(ctx, view.Invite); err != nil {
			return fmt.Errorf("create invite: %w", err)
		}
		return s.record(ctx, p, action, domain.AuditOK, view.ProjectID, "invite", view.ID.String(),
			map[string]string{"email": email, "org_admin": fmt.Sprint(in.OrgAdmin), "role": string(in.Role)})
	})
	if err != nil {
		return InviteView{}, "", err
	}
	return view, code, nil
}

// ListInvites lists the org's invites, newest first. Org admins only.
func (s *Service) ListInvites(ctx context.Context, p domain.Principal) ([]InviteView, error) {
	if !p.OrgWide() {
		return nil, s.denied(ctx, p, "invite.list", nil, "invite", "", errOrgAdminOnly)
	}
	invites, err := s.d.Invites.InvitesByOrg(ctx, p.OrgID)
	if err != nil {
		return nil, fmt.Errorf("list invites: %w", err)
	}
	projects, err := s.d.Projects.ProjectsByOrg(ctx, p.OrgID)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	slugs := make(map[domain.ID]string, len(projects))
	for _, project := range projects {
		slugs[project.ID] = project.Slug
	}
	now := s.d.Clock.Now()
	views := make([]InviteView, 0, len(invites))
	for _, invite := range invites {
		view := InviteView{Invite: invite, State: invite.State(now)}
		if invite.ProjectID != nil {
			view.Project = slugs[*invite.ProjectID]
		}
		views = append(views, view)
	}
	return views, nil
}

// RevokeInvite stops an unused invite from working. Org admins only.
func (s *Service) RevokeInvite(ctx context.Context, p domain.Principal, id domain.ID) error {
	const action = "invite.revoke"
	if !p.OrgWide() {
		return s.denied(ctx, p, action, nil, "invite", id.String(), errOrgAdminOnly)
	}
	invite, err := s.d.Invites.InviteByID(ctx, id)
	if err == nil && invite.OrgID != p.OrgID {
		err = domain.ErrNotFound
	}
	if errors.Is(err, domain.ErrNotFound) {
		return domain.NotFoundf(errmsg.InviteNotFound, id)
	}
	if err != nil {
		return fmt.Errorf("look up invite: %w", err)
	}
	return s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		err := s.d.Invites.RevokeInvite(ctx, id, s.d.Clock.Now())
		if errors.Is(err, domain.ErrConflict) {
			return domain.Conflictf(errmsg.InviteUsed, id)
		}
		if err != nil {
			return fmt.Errorf("revoke invite: %w", err)
		}
		return s.record(ctx, p, action, domain.AuditOK, invite.ProjectID, "invite", id.String(),
			map[string]string{"email": invite.Email})
	})
}

// RedeemResult is what redeeming an invite created. Secret is shown once.
type RedeemResult struct {
	User   domain.User
	Token  domain.Token
	Secret string
}

// RedeemInvite trades an invite code for a human token. It creates the user
// if needed and gives them the invite's project role, never lowering one
// they already have. It takes no principal: the code is the credential.
func (s *Service) RedeemInvite(ctx context.Context, in LoginInput) (RedeemResult, error) {
	invalid := domain.Unauthenticatedf(errmsg.InviteInvalid)
	code := strings.TrimSpace(in.Code)
	if !strings.HasPrefix(code, domain.InvitePrefix) {
		return RedeemResult{}, invalid
	}
	if err := domain.ValidateName("label", in.Label); err != nil {
		return RedeemResult{}, err
	}
	ttl, err := s.tokenTTL(in.TTL, DefaultLoginTTL)
	if err != nil {
		return RedeemResult{}, err
	}
	if in.IdleTimeout < 0 {
		return RedeemResult{}, domain.Invalidf(errmsg.TokenLifetimeNegative)
	}
	invite, err := s.d.Invites.InviteByHash(ctx, domain.HashTokenSecret(code))
	if errors.Is(err, domain.ErrNotFound) {
		return RedeemResult{}, invalid
	}
	if err != nil {
		return RedeemResult{}, fmt.Errorf("look up invite: %w", err)
	}
	now := s.d.Clock.Now()
	if invite.State(now) != domain.InvitePending {
		return RedeemResult{}, invalid
	}

	secret := domain.NewTokenSecret()
	res := RedeemResult{Secret: secret}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		user, created, err := s.inviteUser(ctx, invite, now)
		if err != nil {
			return err
		}
		if err := s.d.Invites.UseInvite(ctx, invite.ID, user.ID, now); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return invalid
			}
			return fmt.Errorf("use invite: %w", err)
		}
		if err := s.grantInviteRole(ctx, invite, user.ID, now); err != nil {
			return err
		}
		res.User = user
		res.Token = domain.Token{
			ID: domain.NewID(), UserID: user.ID, Kind: domain.TokenHuman, Label: in.Label,
			Hash: domain.HashTokenSecret(secret), CreatedAt: now, ExpiresAt: new(now.Add(ttl)),
			IdleTimeout: in.IdleTimeout.Truncate(time.Second), Session: in.Session,
			UserAgent: clientAgent(ctx), CreatedFrom: clientAddress(ctx),
		}
		if err := s.d.Tokens.CreateToken(ctx, res.Token); err != nil {
			return fmt.Errorf("create token: %w", err)
		}
		p := domain.Principal{UserID: user.ID, OrgID: user.OrgID, OrgAdmin: user.OrgAdmin, TokenID: res.Token.ID, TokenKind: domain.TokenHuman}
		return s.record(ctx, p, "invite.redeem", domain.AuditOK, invite.ProjectID, "invite", invite.ID.String(),
			map[string]string{"email": invite.Email, "new_user": fmt.Sprint(created), "label": in.Label})
	})
	if err != nil {
		return RedeemResult{}, err
	}
	return res, nil
}

// inviteUser returns the invite's user, creating them if they are new.
func (s *Service) inviteUser(ctx context.Context, invite domain.Invite, now time.Time) (domain.User, bool, error) {
	user, err := s.d.Users.UserByEmail(ctx, invite.OrgID, invite.Email)
	if errors.Is(err, domain.ErrNotFound) {
		user = domain.User{
			ID: domain.NewID(), OrgID: invite.OrgID, Email: invite.Email, Name: invite.Name,
			OrgAdmin: invite.OrgAdmin, CreatedAt: now,
		}
		if err := s.d.Users.CreateUser(ctx, user); err != nil {
			return domain.User{}, false, fmt.Errorf("create user: %w", err)
		}
		return user, true, nil
	}
	if err != nil {
		return domain.User{}, false, fmt.Errorf("look up user: %w", err)
	}
	if user.DisabledAt != nil {
		return domain.User{}, false, domain.Forbiddenf(errmsg.InviteUserDisabled, invite.Email)
	}
	if invite.OrgAdmin && !user.OrgAdmin {
		return domain.User{}, false, domain.Conflictf(errmsg.InviteCannotPromote, invite.Email)
	}
	return user, false, nil
}

// grantInviteRole gives the user the invite's project role unless they
// already have that role or a higher one.
func (s *Service) grantInviteRole(ctx context.Context, invite domain.Invite, userID domain.ID, now time.Time) error {
	if invite.ProjectID == nil {
		return nil
	}
	current, err := s.d.Members.Membership(ctx, *invite.ProjectID, userID)
	if err == nil && current.Role.Allows(invite.Role) {
		return nil
	}
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("look up membership: %w", err)
	}
	m := domain.Membership{ProjectID: *invite.ProjectID, UserID: userID, Role: invite.Role, CreatedAt: now}
	if err := s.d.Members.UpsertMembership(ctx, m); err != nil {
		return fmt.Errorf("set membership: %w", err)
	}
	return nil
}
