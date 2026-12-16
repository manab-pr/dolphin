package access

import (
	"context"
	"fmt"
	"slices"

	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// DisableUser cuts a person off: none of their tokens works any more, and
// they cannot log in again, by invite, sign-in code or single sign-on,
// until an admin enables them. Their tokens are also revoked, so enabling
// them later does not bring old tokens, such as a lost laptop's, back.
// Their knowledge, proposals, notes and audit history stay. Org admins
// only; nobody can disable themselves.
//
// It returns the user and how many tokens it revoked.
func (s *Service) DisableUser(ctx context.Context, p domain.Principal, userID domain.ID) (domain.User, int, error) {
	const action = "user.disable"
	if !p.OrgWide() {
		return domain.User{}, 0, s.denied(ctx, p, action, nil, "user", userID.String(), errOrgAdminOnly)
	}
	user, err := s.userInOrg(ctx, p.OrgID, userID)
	if err != nil {
		return domain.User{}, 0, err
	}
	if user.ID == p.UserID {
		return domain.User{}, 0, domain.Invalidf(errmsg.UserDisableSelf)
	}
	if err := s.RequireRecentSignIn(ctx, p, action, nil, "user", userID.String()); err != nil {
		return domain.User{}, 0, err
	}
	now := s.d.Clock.Now()
	revoked := 0
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		// Disabling twice keeps the first time.
		if user.DisabledAt == nil {
			if err := s.d.Users.SetUserDisabled(ctx, user.ID, &now); err != nil {
				return fmt.Errorf("disable user: %w", err)
			}
			user.DisabledAt = new(now)
		}
		tokens, err := s.d.Tokens.TokensByUser(ctx, user.ID)
		if err != nil {
			return fmt.Errorf("list tokens: %w", err)
		}
		for _, t := range tokens {
			if t.RevokedAt != nil {
				continue
			}
			if err := s.d.Tokens.RevokeToken(ctx, t.ID, now); err != nil {
				return fmt.Errorf("revoke token: %w", err)
			}
			revoked++
		}
		return s.record(ctx, p, action, domain.AuditOK, nil, "user", user.ID.String(),
			map[string]string{"email": user.Email, "tokens_revoked": fmt.Sprint(revoked)})
	})
	if err != nil {
		return domain.User{}, 0, err
	}
	return user, revoked, nil
}

// EnableUser lets a disabled person log in again. Their old tokens stay
// revoked: they log in afresh, with an invite, single sign-on, or a token
// an admin issues. Org admins only.
func (s *Service) EnableUser(ctx context.Context, p domain.Principal, userID domain.ID) (domain.User, error) {
	const action = "user.enable"
	if !p.OrgWide() {
		return domain.User{}, s.denied(ctx, p, action, nil, "user", userID.String(), errOrgAdminOnly)
	}
	user, err := s.userInOrg(ctx, p.OrgID, userID)
	if err != nil {
		return domain.User{}, err
	}
	if user.DisabledAt == nil {
		return user, nil
	}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Users.SetUserDisabled(ctx, user.ID, nil); err != nil {
			return fmt.Errorf("enable user: %w", err)
		}
		return s.record(ctx, p, action, domain.AuditOK, nil, "user", user.ID.String(), map[string]string{"email": user.Email})
	})
	if err != nil {
		return domain.User{}, err
	}
	user.DisabledAt = nil
	return user, nil
}

// UnlinkSSO forgets who the single sign-on provider said a user is, so
// that the next sign-in with their email address is taken as theirs. It
// is for an address that changed hands at the provider on purpose, or an
// account moved to another provider. Org admins only.
func (s *Service) UnlinkSSO(ctx context.Context, p domain.Principal, userID domain.ID) (domain.User, error) {
	const action = "user.sso_unlink"
	if !p.OrgWide() {
		return domain.User{}, s.denied(ctx, p, action, nil, "user", userID.String(), errOrgAdminOnly)
	}
	user, err := s.userInOrg(ctx, p.OrgID, userID)
	if err != nil {
		return domain.User{}, err
	}
	if user.SSOSubject == "" {
		return user, nil
	}
	err = s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Users.SetUserSSO(ctx, user.ID, "", ""); err != nil {
			return fmt.Errorf("unlink user: %w", err)
		}
		detail := map[string]string{"email": user.Email, "issuer": user.SSOIssuer, "subject": user.SSOSubject}
		return s.record(ctx, p, action, domain.AuditOK, nil, "user", user.ID.String(), detail)
	})
	if err != nil {
		return domain.User{}, err
	}
	user.SSOIssuer, user.SSOSubject = "", ""
	return user, nil
}

// ListUserTokens lists someone's tokens, newest first; secrets are never
// included. A token limited to one project lists only that project's. The caller may list their own; an org admin may list anyone's
// in the org. It needs a human token: an agent has no use for the names of
// a person's machines and other agents, and a leaked agent token should
// not hand them out.
func (s *Service) ListUserTokens(ctx context.Context, p domain.Principal, userID domain.ID) ([]domain.Token, error) {
	if !p.Human() {
		return nil, s.denied(ctx, p, "token.list", nil, "user", userID.String(), errHumanOnly)
	}
	if userID != p.UserID {
		if !p.OrgWide() {
			return nil, s.denied(ctx, p, "token.list", nil, "user", userID.String(), errOrgAdminOnly)
		}
		if _, err := s.userInOrg(ctx, p.OrgID, userID); err != nil {
			return nil, err
		}
	}
	tokens, err := s.d.Tokens.TokensByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(tokens, func(t domain.Token) bool { return !inTokenScope(p, t) }), nil
}
