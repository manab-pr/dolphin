package access_test

import (
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestSignInCode(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	bob := e.user("bob@acme.test", domain.TokenHuman, "")
	code, expires, err := e.svc.CreateSignInCode(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(code, domain.SignInPrefix) || expires.Sub(e.clock.now) != access.SignInCodeTTL {
		t.Errorf("code = %q, expires = %v", code, expires)
	}
	res, err := e.svc.Login(ctx, access.LoginInput{Code: code, Label: "web session", TTL: access.WebSessionTTL})
	if err != nil {
		t.Fatal(err)
	}
	session := e.authenticate(res.Secret)
	if session.UserID != bob.UserID || !session.Human() || session.TokenProjectID != nil {
		t.Errorf("session = %+v", session)
	}
	if res.Token.ExpiresAt.Sub(e.clock.now) != access.WebSessionTTL || res.Token.Label != "web session" {
		t.Errorf("token = %+v", res.Token)
	}
	if got := e.lastAudit(); got.Action != "signin.redeem" || got.ActorUserID != bob.UserID || got.Detail["label"] != "web session" {
		t.Errorf("audit = %+v", got)
	}

	// Once only.
	_, err = e.svc.Login(ctx, access.LoginInput{Code: code, Label: "again"})
	wantErr(t, err, domain.ErrUnauthenticated)

	// Not after it expires.
	code, _, err = e.svc.CreateSignInCode(ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	e.clock.now = e.clock.now.Add(access.SignInCodeTTL)
	_, err = e.svc.Login(ctx, access.LoginInput{Code: code, Label: "late"})
	wantErr(t, err, domain.ErrUnauthenticated)

	// Agents and project-limited tokens cannot make codes.
	agent := e.user("agent@acme.test", domain.TokenAgent, "")
	_, _, err = e.svc.CreateSignInCode(ctx, agent)
	wantErr(t, err, domain.ErrForbidden)
	e.project("core")
	scoped := e.user("scoped@acme.test", domain.TokenHuman, "core")
	_, _, err = e.svc.CreateSignInCode(ctx, scoped)
	wantErr(t, err, domain.ErrForbidden)

	// Anything else is not a code.
	_, err = e.svc.Login(ctx, access.LoginInput{Code: "dph_token", Label: "x"})
	wantErr(t, err, domain.ErrUnauthenticated)
	_, err = e.svc.Login(ctx, access.LoginInput{Code: domain.NewSignInCode(), Label: "x", TTL: time.Hour})
	wantErr(t, err, domain.ErrUnauthenticated)
}
