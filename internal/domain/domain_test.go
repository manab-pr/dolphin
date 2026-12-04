package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

func TestRoleAllows(t *testing.T) {
	order := []domain.Role{domain.RoleReader, domain.RoleContributor, domain.RoleApprover, domain.RoleAdmin}
	for have, role := range order {
		for need, required := range order {
			if got, want := role.Allows(required), have >= need; got != want {
				t.Errorf("%s.Allows(%s) = %v, want %v", role, required, got, want)
			}
		}
	}
	if domain.Role("owner").Allows(domain.RoleReader) {
		t.Error("an unknown role must allow nothing")
	}
	if domain.RoleAdmin.Allows(domain.Role("owner")) {
		t.Error("an unknown requirement must never be met")
	}
	if _, err := domain.ParseRole("owner"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("ParseRole(owner) error = %v, want ErrInvalid", err)
	}
}

func TestValidateSlug(t *testing.T) {
	valid := []string{"a", "core", "team-1", "0day", strings.Repeat("a", 63)}
	invalid := []string{"", "-core", "Core", "a b", "a_b", "a/b", "..", "café", strings.Repeat("a", 64)}
	for _, s := range valid {
		if err := domain.ValidateSlug(s); err != nil {
			t.Errorf("ValidateSlug(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range invalid {
		if err := domain.ValidateSlug(s); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("ValidateSlug(%q) = %v, want ErrInvalid", s, err)
		}
	}
}

func TestNormalizeEmail(t *testing.T) {
	got, err := domain.NormalizeEmail("  Dev@Acme.Test ")
	if err != nil || got != "dev@acme.test" {
		t.Errorf("NormalizeEmail = %q, %v; want dev@acme.test", got, err)
	}
	for _, s := range []string{"", "nope", "a@", "Dev <dev@acme.test>", "a@b.test, c@d.test"} {
		if _, err := domain.NormalizeEmail(s); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("NormalizeEmail(%q) error = %v, want ErrInvalid", s, err)
		}
	}
}

func TestTokenSecret(t *testing.T) {
	a, b := domain.NewTokenSecret(), domain.NewTokenSecret()
	if a == b {
		t.Error("two new secrets are equal")
	}
	if !strings.HasPrefix(a, domain.TokenPrefix) || len(a) < len(domain.TokenPrefix)+26 {
		t.Errorf("secret %q is not a prefixed random string of at least 26 characters", a)
	}
	hashA, hashAgain := domain.HashTokenSecret(a), domain.HashTokenSecret(strings.Clone(a))
	if hashA != hashAgain || hashA == domain.HashTokenSecret(b) {
		t.Error("hashing must be deterministic and distinguish secrets")
	}
}

func TestTokenUsable(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Second), now.Add(time.Second)
	cases := []struct {
		name  string
		token domain.Token
		want  bool
	}{
		{"no expiry", domain.Token{}, true},
		{"expires later", domain.Token{ExpiresAt: &future}, true},
		{"expires now", domain.Token{ExpiresAt: &now}, false},
		{"expired", domain.Token{ExpiresAt: &past}, false},
		{"revoked", domain.Token{RevokedAt: &past}, false},
		{"revoked but not expired", domain.Token{ExpiresAt: &future, RevokedAt: &past}, false},
	}
	for _, tc := range cases {
		if got := tc.token.Usable(now); got != tc.want {
			t.Errorf("%s: Usable = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPrincipalOrgWide(t *testing.T) {
	project := domain.NewID()
	cases := []struct {
		name string
		p    domain.Principal
		want bool
	}{
		{"admin with human token", domain.Principal{OrgAdmin: true, TokenKind: domain.TokenHuman}, true},
		{"admin with agent token", domain.Principal{OrgAdmin: true, TokenKind: domain.TokenAgent}, false},
		{"admin with project-limited token", domain.Principal{OrgAdmin: true, TokenKind: domain.TokenHuman, TokenProjectID: &project}, false},
		{"non-admin with human token", domain.Principal{TokenKind: domain.TokenHuman}, false},
	}
	for _, tc := range cases {
		if got := tc.p.OrgWide(); got != tc.want {
			t.Errorf("%s: OrgWide = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestInviteState(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	later := now.Add(time.Hour)
	tests := []struct {
		name   string
		invite domain.Invite
		want   domain.InviteState
	}{
		{"pending", domain.Invite{ExpiresAt: later}, domain.InvitePending},
		{"expired at the instant", domain.Invite{ExpiresAt: now}, domain.InviteExpired},
		{"revoked", domain.Invite{ExpiresAt: later, RevokedAt: &now}, domain.InviteRevoked},
		{"used beats expired", domain.Invite{ExpiresAt: now, UsedAt: &now}, domain.InviteUsed},
	}
	for _, tt := range tests {
		if got := tt.invite.State(now); got != tt.want {
			t.Errorf("%s: state = %s, want %s", tt.name, got, tt.want)
		}
	}
	if a, b := domain.NewInviteCode(), domain.NewInviteCode(); a == b || !strings.HasPrefix(a, domain.InvitePrefix) || len(a) < 30 {
		t.Errorf("invite codes %q, %q", a, b)
	}
}
