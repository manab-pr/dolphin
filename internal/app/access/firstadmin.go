package access

import (
	"context"
	"errors"
	"fmt"

	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// EnsureFirstAdmin makes sure the org and its first admin exist, for hosts
// where nobody can run `hub bootstrap`, such as Render. Unlike Bootstrap,
// it gives the admin a one-time invite instead of a token, because the code
// is shown in the hub's log: once used, or after it expires, it is useless.
//
// It returns a new invite code until the admin has logged in once: the org
// was just created, or the admin has never had a token. A new code revokes
// the previous one, which only an old log still shows: logs are often lost
// with a restarted container, and the code itself is not kept. Once the
// admin has had a token, it returns "" for good, even when every token has
// expired, so that whoever reads the logs later cannot take over the
// account; OperatorInvite lets an admin back in, or in.Recover, set for one
// restart, where no shell can run it. Run it at every start.
// Like Bootstrap, it takes no principal, so only the operator may reach it.
func (s *Service) EnsureFirstAdmin(ctx context.Context, in BootstrapInput) (string, error) {
	email, err := in.check()
	if err != nil {
		return "", err
	}
	now := s.d.Clock.Now()
	org, err := s.d.Orgs.OrgBySlug(ctx, in.OrgSlug)
	if errors.Is(err, domain.ErrNotFound) {
		org = domain.Org{ID: domain.NewID(), Slug: in.OrgSlug, Name: in.OrgName, CreatedAt: now}
		admin := domain.User{ID: domain.NewID(), OrgID: org.ID, Email: email, Name: in.Name, OrgAdmin: true, CreatedAt: now}
		var code string
		err := s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
			if err := s.d.Orgs.CreateOrg(ctx, org); err != nil {
				return fmt.Errorf("create org: %w", err)
			}
			if err := s.d.Users.CreateUser(ctx, admin); err != nil {
				return fmt.Errorf("create admin: %w", err)
			}
			p := domain.Principal{UserID: admin.ID, OrgID: org.ID, OrgAdmin: true, TokenKind: domain.TokenHuman}
			if err := s.record(ctx, p, "org.bootstrap", domain.AuditOK, nil, "org", org.Slug, nil); err != nil {
				return err
			}
			code, err = s.adminInvite(ctx, admin, "first_admin")
			return err
		})
		if err != nil {
			return "", err
		}
		return code, nil
	}
	if err != nil {
		return "", fmt.Errorf("look up org: %w", err)
	}

	admin, err := s.d.Users.UserByEmail(ctx, org.ID, email)
	if errors.Is(err, domain.ErrNotFound) {
		return "", fmt.Errorf(errmsg.FirstAdminMissing, email, org.Slug)
	}
	if err != nil {
		return "", fmt.Errorf("look up admin: %w", err)
	}
	if admin.DisabledAt != nil || !admin.OrgAdmin {
		return "", fmt.Errorf(errmsg.FirstAdminUnusable, email)
	}
	tokens, err := s.d.Tokens.TokensByUser(ctx, admin.ID)
	if err != nil {
		return "", fmt.Errorf("list tokens: %w", err)
	}
	if len(tokens) > 0 && !in.Recover {
		return "", nil
	}
	for _, t := range tokens {
		if t.Usable(now) {
			return "", nil
		}
	}
	invites, err := s.d.Invites.InvitesByOrg(ctx, org.ID)
	if err != nil {
		return "", fmt.Errorf("list invites: %w", err)
	}
	var code string
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		// The admin's earlier first-admin invites, which they made for
		// themselves; another admin's invite for them is left alone.
		for _, inv := range invites {
			if inv.Email != email || inv.CreatedBy != admin.ID || inv.State(now) != domain.InvitePending {
				continue
			}
			if err := s.d.Invites.RevokeInvite(ctx, inv.ID, now); err != nil {
				return fmt.Errorf("revoke invite: %w", err)
			}
		}
		code, err = s.adminInvite(ctx, admin, "first_admin")
		return err
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

// OperatorInvite gives an org admin who can no longer log in a new
// one-time invite code, for example after every token of theirs expired.
// Like Bootstrap, it takes no principal, so only the operator may reach
// it, never the network.
func (s *Service) OperatorInvite(ctx context.Context, orgSlug, email string) (string, error) {
	email, err := domain.NormalizeEmail(email)
	if err != nil {
		return "", err
	}
	org, err := s.d.Orgs.OrgBySlug(ctx, orgSlug)
	if errors.Is(err, domain.ErrNotFound) {
		return "", domain.NotFoundf(errmsg.OrgNotFound, orgSlug)
	}
	if err != nil {
		return "", fmt.Errorf("look up org: %w", err)
	}
	admin, err := s.d.Users.UserByEmail(ctx, org.ID, email)
	if errors.Is(err, domain.ErrNotFound) {
		return "", domain.NotFoundf(errmsg.OperatorInviteNoUser, email, orgSlug)
	}
	if err != nil {
		return "", fmt.Errorf("look up user: %w", err)
	}
	if admin.DisabledAt != nil || !admin.OrgAdmin {
		return "", domain.Invalidf(errmsg.OperatorInviteNotAdmin, email)
	}
	var code string
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		code, err = s.adminInvite(ctx, admin, "operator")
		return err
	})
	return code, err
}

// adminInvite creates an org-admin invite for the admin, from themselves,
// inside the caller's transaction. via says how, for the audit log.
func (s *Service) adminInvite(ctx context.Context, admin domain.User, via string) (string, error) {
	now := s.d.Clock.Now()
	code := domain.NewInviteCode()
	invite := domain.Invite{
		ID: domain.NewID(), OrgID: admin.OrgID, Email: admin.Email, Name: admin.Name, OrgAdmin: true,
		Hash: domain.HashTokenSecret(code), CreatedBy: admin.ID, CreatedAt: now, ExpiresAt: now.Add(DefaultInviteTTL),
	}
	if err := s.d.Invites.CreateInvite(ctx, invite); err != nil {
		return "", fmt.Errorf("create invite: %w", err)
	}
	p := domain.Principal{UserID: admin.ID, OrgID: admin.OrgID, OrgAdmin: true, TokenKind: domain.TokenHuman}
	if err := s.record(ctx, p, "invite.create", domain.AuditOK, nil, "invite", invite.ID.String(),
		map[string]string{"email": admin.Email, "org_admin": "true", "via": via}); err != nil {
		return "", err
	}
	return code, nil
}
