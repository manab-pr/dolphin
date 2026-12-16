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

// Sign-in lifetimes.
const (
	// SignInCodeTTL is how long a sign-in code works: long enough to open a
	// browser, short enough that a leaked link is soon useless.
	SignInCodeTTL = 2 * time.Minute
	// WebSessionTTL is how long a web page session lasts at most, and
	// WebSessionIdle how long it may go unused, unless the hub is set up
	// otherwise. Someone who uses the page every week signs in once a
	// month; a browser left behind stops working after a week.
	WebSessionTTL  = 30 * 24 * time.Hour
	WebSessionIdle = 7 * 24 * time.Hour
)

// CreateSignInCode returns a one-time code that signs the caller in
// elsewhere, such as on the web page. It needs a human token that is not
// limited to one project, since the code gives a token that is not.
func (s *Service) CreateSignInCode(ctx context.Context, p domain.Principal) (string, time.Time, error) {
	const action = "signin.code"
	if !p.Human() {
		return "", time.Time{}, s.denied(ctx, p, action, nil, "user", p.UserID.String(), errHumanOnly)
	}
	if p.TokenProjectID != nil {
		return "", time.Time{}, s.denied(ctx, p, action, p.TokenProjectID, "user", p.UserID.String(),
			domain.Forbiddenf(errmsg.SignInScoped))
	}
	// A code becomes a session that counts as newly signed in, so an old
	// session must not be able to make itself new with one.
	if err := s.RequireRecentSignIn(ctx, p, action, nil, "user", p.UserID.String()); err != nil {
		return "", time.Time{}, err
	}
	code, expires, err := s.issueSignInCode(p.UserID, p.OrgID, p.TokenExpiresAt)
	if err != nil {
		return "", time.Time{}, err
	}
	if err := s.record(ctx, p, action, domain.AuditOK, nil, "user", p.UserID.String(), nil); err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// issueSignInCode keeps a new code for the user and returns it. A token
// made from the code expires no later than tokenNotAfter, when that is set.
func (s *Service) issueSignInCode(userID, orgID domain.ID, tokenNotAfter *time.Time) (string, time.Time, error) {
	now := s.d.Clock.Now()
	code := domain.NewSignInCode()
	expires := now.Add(SignInCodeTTL)
	if !s.d.SignInCodes.PutSignInCode(domain.HashTokenSecret(code), domain.SignInCode{UserID: userID, OrgID: orgID, ExpiresAt: expires, TokenNotAfter: tokenNotAfter}, now) {
		return "", time.Time{}, domain.Conflictf(errmsg.SignInBusy)
	}
	return code, expires, nil
}

// LoginInput trades a code for a human token.
type LoginInput struct {
	// Code is an invite code or a sign-in code.
	Code string
	// Label names where the token is used, such as a machine.
	Label string
	// TTL is the token's lifetime. Zero means DefaultLoginTTL.
	TTL time.Duration
	// IdleTimeout, when set, also ends the token once it has not been
	// used for that long. For browser sessions.
	IdleTimeout time.Duration
	// Session marks the token as a web page session.
	Session bool
}

// Login trades an invite code or a sign-in code for a human token. It takes
// no principal: the code is the credential.
func (s *Service) Login(ctx context.Context, in LoginInput) (RedeemResult, error) {
	code := strings.TrimSpace(in.Code)
	switch {
	case strings.HasPrefix(code, domain.InvitePrefix):
		return s.RedeemInvite(ctx, in)
	case strings.HasPrefix(code, domain.SignInPrefix):
		return s.redeemSignInCode(ctx, in)
	}
	return RedeemResult{}, domain.Unauthenticatedf(errmsg.LoginCodeUnknown, domain.InvitePrefix, domain.SignInPrefix)
}

// redeemSignInCode issues a human token for the user a sign-in code names.
func (s *Service) redeemSignInCode(ctx context.Context, in LoginInput) (RedeemResult, error) {
	invalid := domain.Unauthenticatedf(errmsg.SignInCodeInvalid)
	if err := domain.ValidateName("label", in.Label); err != nil {
		return RedeemResult{}, err
	}
	ttl, err := s.tokenTTL(in.TTL, DefaultLoginTTL)
	if err != nil {
		return RedeemResult{}, err
	}
	now := s.d.Clock.Now()
	// Taking the code first makes it single-use even if what follows fails.
	code, ok := s.d.SignInCodes.TakeSignInCode(domain.HashTokenSecret(strings.TrimSpace(in.Code)), now)
	if !ok {
		return RedeemResult{}, invalid
	}
	user, err := s.d.Users.UserByID(ctx, code.UserID)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && (user.OrgID != code.OrgID || user.DisabledAt != nil)) {
		return RedeemResult{}, invalid
	}
	if err != nil {
		return RedeemResult{}, fmt.Errorf("look up user: %w", err)
	}
	expires := now.Add(ttl)
	if code.TokenNotAfter != nil && code.TokenNotAfter.Before(expires) {
		// The token that made the code has expired meanwhile.
		if !now.Before(*code.TokenNotAfter) {
			return RedeemResult{}, invalid
		}
		expires = *code.TokenNotAfter
	}
	if in.IdleTimeout < 0 {
		return RedeemResult{}, domain.Invalidf(errmsg.TokenLifetimeNegative)
	}
	return s.issueLoginToken(ctx, user, in.Label, expires, in.IdleTimeout, in.Session, "signin.redeem", nil, "user", user.ID.String(), nil)
}

// issueLoginToken creates a human token for a person who just proved who
// they are, and audits it as them.
func (s *Service) issueLoginToken(ctx context.Context, user domain.User, label string, expires time.Time, idle time.Duration, session bool, action string, projectID *domain.ID, targetType, targetID string, detail map[string]string) (RedeemResult, error) {
	now := s.d.Clock.Now()
	secret := domain.NewTokenSecret()
	res := RedeemResult{User: user, Secret: secret, Token: domain.Token{
		ID: domain.NewID(), UserID: user.ID, Kind: domain.TokenHuman, Label: label,
		Hash: domain.HashTokenSecret(secret), CreatedAt: now, ExpiresAt: new(expires),
		IdleTimeout: idle.Truncate(time.Second), Session: session,
		UserAgent: clientAgent(ctx), CreatedFrom: clientAddress(ctx),
	}}
	err := s.d.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.d.Tokens.CreateToken(ctx, res.Token); err != nil {
			return fmt.Errorf("create token: %w", err)
		}
		p := domain.Principal{UserID: user.ID, OrgID: user.OrgID, OrgAdmin: user.OrgAdmin, TokenID: res.Token.ID, TokenKind: domain.TokenHuman}
		if detail == nil {
			detail = map[string]string{}
		}
		detail["label"] = label
		return s.record(ctx, p, action, domain.AuditOK, projectID, targetType, targetID, detail)
	})
	if err != nil {
		return RedeemResult{}, err
	}
	return res, nil
}
