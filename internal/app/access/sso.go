package access

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// SSOPolicy decides who single sign-on lets in.
type SSOPolicy struct {
	// OrgSlug is the org people sign in to. Empty means the hub's only
	// org.
	OrgSlug string
	// AllowedDomains are email domains, in lower case, whose people get
	// an account the first time they sign in. Anyone else needs an
	// existing account, such as from an invite.
	AllowedDomains []string
	// TrustUnverifiedEmail accepts email addresses the provider does not
	// say it verified, for providers that never say, such as Microsoft
	// Entra ID. Turn it on only if the provider does not let people
	// choose their own address.
	TrustUnverifiedEmail bool
}

// SSOAttemptTTL is how long a person has to sign in at the provider.
const SSOAttemptTTL = 10 * time.Minute

// SSOAttempt is a sign-in that waits for the provider's answer. Keep it on
// the hub, and give it back to FinishSSO with the code the provider sends.
type SSOAttempt struct {
	// URL is the provider's sign-in page; send the browser there.
	URL string
	// State comes back from the provider with the code. It finds the
	// attempt, and must match what the browser that started it holds.
	State     string
	ExpiresAt time.Time
	// secret is the provider's, such as a nonce and a PKCE verifier.
	secret string
}

// SSOEnabled reports whether the hub offers single sign-on.
func (s *Service) SSOEnabled() bool { return s.d.SSO != nil }

// BeginSSO starts a single sign-on.
func (s *Service) BeginSSO(ctx context.Context) (SSOAttempt, error) {
	if s.d.SSO == nil {
		return SSOAttempt{}, domain.NotFoundf(errmsg.SSOOff)
	}
	state := rand.Text() + rand.Text()
	url, secret, err := s.d.SSO.Begin(ctx, state)
	if err != nil {
		return SSOAttempt{}, fmt.Errorf("start single sign-on: %w", err)
	}
	return SSOAttempt{URL: url, State: state, ExpiresAt: s.d.Clock.Now().Add(SSOAttemptTTL), secret: secret}, nil
}

// FinishSSO trades the provider's code for a one-time sign-in code, which
// Login trades for a token. A person with an account signs in as it; a
// new person gets one only if their email domain is allowed.
func (s *Service) FinishSSO(ctx context.Context, attempt SSOAttempt, code string) (string, error) {
	if s.d.SSO == nil {
		return "", domain.NotFoundf(errmsg.SSOOff)
	}
	if attempt.secret == "" || !s.d.Clock.Now().Before(attempt.ExpiresAt) {
		return "", domain.Unauthenticatedf(errmsg.SSOStateMismatch)
	}
	id, err := s.d.SSO.Identify(ctx, code, attempt.secret)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(id.Email) == "" {
		return "", domain.Unauthenticatedf(errmsg.SSONoEmail)
	}
	email, err := domain.NormalizeEmail(id.Email)
	if err != nil {
		return "", domain.Unauthenticatedf(errmsg.SSONoEmail)
	}
	if !id.EmailVerified && !s.d.SSOPolicy.TrustUnverifiedEmail {
		return "", domain.Unauthenticatedf(errmsg.SSOEmailUnverified, email)
	}
	org, err := s.ssoOrg(ctx)
	if err != nil {
		return "", err
	}

	if id.Issuer == "" || id.Subject == "" {
		return "", domain.Unauthenticatedf(errmsg.SSONoSubject)
	}

	// Who the provider says this is decides, not the address: a provider
	// can give a person's address to someone else. The address finds the
	// account only at the first sign-in.
	created, linked := false, false
	user, err := s.d.Users.UserBySSO(ctx, org.ID, id.Issuer, id.Subject)
	if errors.Is(err, domain.ErrNotFound) {
		user, err = s.d.Users.UserByEmail(ctx, org.ID, email)
		switch {
		case errors.Is(err, domain.ErrNotFound):
			if !s.ssoDomainAllowed(email) {
				return "", domain.Forbiddenf(errmsg.SSONoAccount, email)
			}
			if user, err = s.ssoUser(ctx, org.ID, email, id); err != nil {
				return "", err
			}
			created = true
		case err != nil:
			return "", fmt.Errorf("look up user: %w", err)
		case user.SSOSubject != "":
			return "", s.ssoLinkedToAnother(ctx, user, email, id)
		case user.DisabledAt != nil:
			return "", domain.Forbiddenf(errmsg.SSOUserDisabled, email)
		default:
			err := s.d.Users.SetUserSSO(ctx, user.ID, id.Issuer, id.Subject)
			if errors.Is(err, domain.ErrConflict) {
				// Someone else's sign-in linked the account between the
				// look-up above and here.
				return "", s.ssoLinkedToAnother(ctx, user, email, id)
			}
			if err != nil {
				return "", fmt.Errorf("link user to the sign-on provider: %w", err)
			}
			linked = true
		}
	} else if err != nil {
		return "", fmt.Errorf("look up user: %w", err)
	}
	if user.DisabledAt != nil {
		return "", domain.Forbiddenf(errmsg.SSOUserDisabled, user.Email)
	}

	signIn, _, err := s.issueSignInCode(user.ID, org.ID, nil)
	if err != nil {
		return "", err
	}
	p := domain.Principal{UserID: user.ID, OrgID: org.ID, OrgAdmin: user.OrgAdmin, TokenKind: domain.TokenHuman}
	detail := map[string]string{"email": user.Email, "issuer": id.Issuer, "subject": id.Subject, "new_user": fmt.Sprint(created)}
	if linked {
		detail["linked"] = "true"
	}
	if email != user.Email {
		detail["provider_email"] = email
	}
	if err := s.record(ctx, p, "sso.login", domain.AuditOK, nil, "user", user.ID.String(), detail); err != nil {
		return "", err
	}
	return signIn, nil
}

// ssoLinkedToAnother refuses, and audits, a sign-in with an address whose
// account the provider has said is someone else.
func (s *Service) ssoLinkedToAnother(ctx context.Context, user domain.User, email string, id domain.Identity) error {
	p := domain.Principal{UserID: user.ID, OrgID: user.OrgID, TokenKind: domain.TokenHuman}
	detail := map[string]string{"email": email, "issuer": id.Issuer, "subject": id.Subject, "reason": "the account is linked to another subject"}
	refusal := domain.Forbiddenf(errmsg.SSOIdentityChanged, email)
	if err := s.record(ctx, p, "sso.login", domain.AuditDenied, nil, "user", user.ID.String(), detail); err != nil {
		return errors.Join(refusal, err)
	}
	return refusal
}

// ssoOrg is the org single sign-on signs people in to.
func (s *Service) ssoOrg(ctx context.Context) (domain.Org, error) {
	if slug := s.d.SSOPolicy.OrgSlug; slug != "" {
		org, err := s.d.Orgs.OrgBySlug(ctx, slug)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Org{}, fmt.Errorf(errmsg.SSOOrgNotFound, slug)
		}
		return org, err
	}
	orgs, err := s.d.Orgs.ListOrgs(ctx)
	if err != nil {
		return domain.Org{}, fmt.Errorf("list orgs: %w", err)
	}
	if len(orgs) != 1 {
		return domain.Org{}, fmt.Errorf(errmsg.SSOOrgAmbiguous, len(orgs))
	}
	return orgs[0], nil
}

func (s *Service) ssoDomainAllowed(email string) bool {
	_, host, _ := strings.Cut(email, "@")
	return slices.Contains(s.d.SSOPolicy.AllowedDomains, host)
}

// ssoUser creates the account of a person signing in for the first time.
// They belong to no project until an admin adds them.
func (s *Service) ssoUser(ctx context.Context, orgID domain.ID, email string, id domain.Identity) (domain.User, error) {
	local, _, _ := strings.Cut(email, "@")
	name := strings.TrimSpace(id.Name)
	if domain.ValidatePersonName("name", name) != nil {
		name = local
	}
	user := domain.User{ID: domain.NewID(), OrgID: orgID, Email: email, Name: cmp.Or(name, email), CreatedAt: s.d.Clock.Now(),
		SSOIssuer: id.Issuer, SSOSubject: id.Subject}
	err := s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Users.CreateUser(ctx, user); err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		p := domain.Principal{UserID: user.ID, OrgID: orgID, TokenKind: domain.TokenHuman}
		return s.record(ctx, p, "user.create", domain.AuditOK, nil, "user", user.ID.String(), map[string]string{"email": email, "via": "sso"})
	})
	if err != nil {
		return domain.User{}, err
	}
	return user, nil
}
