package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"net/mail"
	"regexp"
	"strings"
	"time"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidateSlug checks a URL- and path-safe identifier: lower-case letters,
// digits and hyphens, starting with a letter or digit, at most 63 characters.
func ValidateSlug(s string) error {
	if !slugPattern.MatchString(s) {
		return Invalidf("slug %q must be 1-63 characters of a-z, 0-9 or '-', and must not start with '-'", s)
	}
	return nil
}

// NormalizeEmail validates an email address and returns it lower-cased.
func NormalizeEmail(s string) (string, error) {
	s = strings.TrimSpace(s)
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s {
		return "", Invalidf("%q is not a valid email address", s)
	}
	return strings.ToLower(s), nil
}

// ValidateName checks a human-readable name or label.
func ValidateName(field, s string) error {
	if strings.TrimSpace(s) == "" {
		return Invalidf("%s must not be empty", field)
	}
	if len(s) > 200 {
		return Invalidf("%s must be at most 200 characters", field)
	}
	return nil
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
	return "", Invalidf("token kind must be agent or human")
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
}

// Usable reports whether the token may authenticate at the given time.
func (t Token) Usable(now time.Time) bool {
	if t.RevokedAt != nil {
		return false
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
	Label          string
}

// Human reports whether the caller holds a human token.
func (p Principal) Human() bool { return p.TokenKind == TokenHuman }

// OrgWide reports whether the caller may act across the whole org: an org
// admin using a human token that is not limited to one project.
func (p Principal) OrgWide() bool {
	return p.OrgAdmin && p.Human() && p.TokenProjectID == nil
}
