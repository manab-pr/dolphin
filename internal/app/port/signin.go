package port

import (
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

// SignInCodes keeps one-time sign-in codes for the few minutes they are
// valid. They need not survive a restart.
type SignInCodes interface {
	// PutSignInCode keeps a code. It reports false when too many codes
	// are waiting to be used, in all or for the code's user.
	PutSignInCode(hash domain.TokenHash, code domain.SignInCode, now time.Time) bool
	// TakeSignInCode returns the code and forgets it. It reports false if
	// the code is unknown or expired at now.
	TakeSignInCode(hash domain.TokenHash, now time.Time) (domain.SignInCode, bool)
}
