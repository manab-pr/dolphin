package ephemeral_test

import (
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/ephemeral"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestSignInCodesPerUser(t *testing.T) {
	s := ephemeral.NewSignInCodes()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	flooder, other := domain.NewID(), domain.NewID()
	code := func(user domain.ID, n int) (domain.TokenHash, domain.SignInCode) {
		return domain.HashTokenSecret(user.String() + string(rune('a'+n))), domain.SignInCode{UserID: user, ExpiresAt: now.Add(2 * time.Minute)}
	}
	put := 0
	for i := range 50 {
		h, c := code(flooder, i)
		if s.PutSignInCode(h, c, now) {
			put++
		}
	}
	if put != 20 {
		t.Errorf("one user kept %d codes, want 20", put)
	}
	h, c := code(other, 0)
	if !s.PutSignInCode(h, c, now) {
		t.Error("another user was refused a code")
	}
	if _, ok := s.TakeSignInCode(h, now); !ok {
		t.Error("the other user's code is gone")
	}
	// Once the codes expire, the user gets room again.
	h, c = code(flooder, 60)
	c.ExpiresAt = now.Add(5 * time.Minute)
	if !s.PutSignInCode(h, c, now.Add(3*time.Minute)) {
		t.Error("expired codes still counted")
	}
}
