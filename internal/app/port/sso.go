package port

import (
	"context"

	"github.com/manab-pr/dolphin/internal/domain"
)

// IdentityProvider is a single sign-on provider, such as an OpenID Connect
// issuer. A sign-in goes through the person's browser: Begin gives the
// address to send it to, and the provider sends it back to the hub with
// the state and a code, which Identify trades for who signed in.
type IdentityProvider interface {
	// Begin returns the provider's sign-in address for state, and a
	// secret that Identify needs back. The secret is opaque to the caller
	// and must stay on the hub.
	Begin(ctx context.Context, state string) (url, secret string, err error)
	// Identify trades the code the provider returned for the person's
	// identity. A code or answer that does not check out is
	// domain.ErrUnauthenticated.
	Identify(ctx context.Context, code, secret string) (domain.Identity, error)
}
