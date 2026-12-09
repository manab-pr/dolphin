package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/errmsg"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidateSlug checks a URL- and path-safe identifier: lower-case letters,
// digits and hyphens, starting with a letter or digit, at most 63 characters.
func ValidateSlug(s string) error {
	if !slugPattern.MatchString(s) {
		return Invalidf(errmsg.InvalidSlug, s)
	}
	return nil
}

// NormalizeEmail validates an email address and returns it lower-cased.
func NormalizeEmail(s string) (string, error) {
	s = strings.TrimSpace(s)
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s {
		return "", Invalidf(errmsg.InvalidEmail, s)
	}
	return strings.ToLower(s), nil
}

// ValidateName checks a human-readable name or label.
func ValidateName(field, s string) error {
	if strings.TrimSpace(s) == "" {
		return Invalidf(errmsg.FieldEmpty, field)
	}
	if len(s) > 200 {
		return Invalidf(errmsg.FieldTooLongChars, field)
	}
	return validateLine(field, s)
}

// Org is the top-level tenant. Users, projects and knowledge belong to one org.
type Org struct {
	ID        ID
	Slug      string
	Name      string
	CreatedAt time.Time
}

// User is a person in an org. Agents act on behalf of a user through tokens.
type User struct {
	ID         ID
	OrgID      ID
	Email      string
	Name       string
	OrgAdmin   bool
	CreatedAt  time.Time
	DisabledAt *time.Time
	// SSOIssuer and SSOSubject are who the single sign-on provider says
	// the user is, kept from their first sign-in. Both are empty for a
	// user who has not signed in that way.
	SSOIssuer  string
	SSOSubject string
}

// Project groups knowledge and the people who may see or change it.
type Project struct {
	ID    ID
	OrgID ID
	Slug  string
	Name  string
	// RequireDistinctApprover forbids a proposer from approving their own
	// change. Turn it off only for projects with a single maintainer.
	RequireDistinctApprover bool
	CreatedAt               time.Time
}

// Membership gives a user a role in a project.
type Membership struct {
	ProjectID ID
	UserID    ID
	Role      Role
	CreatedAt time.Time
}

// TokenKind separates credentials held by a person from credentials handed
// to an AI agent. Governance actions require a human token.
type TokenKind string

const (
	TokenAgent TokenKind = "agent"
	TokenHuman TokenKind = "human"
)

// ParseTokenKind validates a token kind.
func ParseTokenKind(s string) (TokenKind, error) {
	switch TokenKind(s) {
	case TokenAgent, TokenHuman:
		return TokenKind(s), nil
	}
	return "", Invalidf(errmsg.InvalidTokenKind)
}

// TokenPrefix marks hub credentials so that secret scanners can spot them.
const TokenPrefix = "dph_"

// TokenHash is the SHA-256 of a token secret. Only the hash is stored.
type TokenHash [sha256.Size]byte

// NewTokenSecret returns a new random token secret with at least 128 bits of
// entropy. The secret is shown to the user once and never stored.
func NewTokenSecret() string { return TokenPrefix + rand.Text() }

// HashTokenSecret returns the stored form of a secret. A plain hash is
// sufficient because secrets are long random strings, not passwords.
func HashTokenSecret(secret string) TokenHash { return sha256.Sum256([]byte(secret)) }

// Token is a credential that authenticates as a user.
type Token struct {
	ID     ID
	UserID ID
	Kind   TokenKind
	Label  string // which agent or machine holds it, for audit and revocation
	Hash   TokenHash
	// ProjectID, when set, limits the token to one project.
	ProjectID  *ID
	CreatedAt  time.Time
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	LastUsedAt *time.Time
	// IdleTimeout, when set, ends the token once it has not been used
	// for that long, whatever its expiry. Browser sessions have one. It
	// is kept in whole seconds.
	IdleTimeout time.Duration
	// Session marks a web page session.
	Session bool
	// UserAgent is how the program that signed in described itself.
	// CreatedFrom and LastUsedFrom are the addresses the token was made
	// and last used from. All three are what the client or the network
	// said, kept for people to recognise their own tokens by.
	UserAgent, CreatedFrom, LastUsedFrom string
}

// Usable reports whether the token may authenticate at the given time.
func (t Token) Usable(now time.Time) bool {
	if t.RevokedAt != nil {
		return false
	}
	if t.IdleTimeout > 0 {
		last := t.CreatedAt
		if t.LastUsedAt != nil {
			last = *t.LastUsedAt
		}
		if now.Sub(last) >= t.IdleTimeout {
			return false
		}
	}
	return t.ExpiresAt == nil || now.Before(*t.ExpiresAt)
}

// Principal is the authenticated caller of a use case. Scope always comes
// from the principal, never from request arguments.
type Principal struct {
	UserID    ID
	OrgID     ID
	OrgAdmin  bool
	TokenID   ID
	TokenKind TokenKind
	// TokenProjectID, when set, limits the caller to one project.
	TokenProjectID *ID
	// TokenExpiresAt is when the caller's token stops working, if ever.
	TokenExpiresAt *time.Time
	Label          string
	// Session reports that the caller's token is a web page session, and
	// TokenCreatedAt when the token was made: a session must be recent
	// for dangerous actions.
	Session        bool
	TokenCreatedAt time.Time
}

// Human reports whether the caller holds a human token.
func (p Principal) Human() bool { return p.TokenKind == TokenHuman }

// OrgWide reports whether the caller may act across the whole org: an org
// admin using a human token that is not limited to one project.
func (p Principal) OrgWide() bool {
	return p.OrgAdmin && p.Human() && p.TokenProjectID == nil
}

// InvitePrefix marks invite codes, so that people and secret scanners can
// tell them from tokens.
const InvitePrefix = "dpi_"

// NewInviteCode returns a new random invite code with at least 128 bits of
// entropy. Like a token secret, it is shown once and only its hash is kept.
func NewInviteCode() string { return InvitePrefix + rand.Text() }

// Invite lets one person join an org, or sign in again, without an admin
// handing them a token. Redeeming it creates the user if needed, gives them
// the invite's project role and issues them a human token. It works once.
type Invite struct {
	ID       ID
	OrgID    ID
	Email    string
	Name     string
	OrgAdmin bool
	// ProjectID and Role, when set, make the person a member of a project.
	// Redeeming never lowers a role they already have.
	ProjectID *ID
	Role      Role
	Hash      TokenHash
	CreatedBy ID
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
	UsedBy    *ID
	RevokedAt *time.Time
}

// InviteState is where an invite is in its life.
type InviteState string

const (
	InvitePending InviteState = "pending"
	InviteUsed    InviteState = "used"
	InviteRevoked InviteState = "revoked"
	InviteExpired InviteState = "expired"
)

// State reports the invite's state at the given time.
func (i Invite) State(now time.Time) InviteState {
	switch {
	case i.UsedAt != nil:
		return InviteUsed
	case i.RevokedAt != nil:
		return InviteRevoked
	case !now.Before(i.ExpiresAt):
		return InviteExpired
	}
	return InvitePending
}

// SignInPrefix marks sign-in codes.
const SignInPrefix = "dps_"

// NewSignInCode returns a new random sign-in code.
func NewSignInCode() string { return SignInPrefix + rand.Text() }

// SignInCode is a one-time code, valid for a few minutes, that a person
// trades for a token: to open the web page from the command line, or to
// finish a single sign-on started by the command line.
type SignInCode struct {
	UserID    ID
	OrgID     ID
	ExpiresAt time.Time
	// TokenNotAfter, when set, is the latest the token it is traded for
	// may expire: when the token that made the code does. A short-lived
	// token, such as a web session, then cannot make itself a long one.
	TokenNotAfter *time.Time
}

// Identity is who a single sign-on provider says signed in.
type Identity struct {
	// Issuer and Subject identify the person at the provider.
	Issuer, Subject string
	Email           string
	// EmailVerified reports whether the provider checked the email
	// address belongs to the person.
	EmailVerified bool
	Name          string
}
