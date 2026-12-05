package oidc_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/oidc"
	"github.com/manab-pr/dolphin/internal/domain"
)

// fakeProvider is an OpenID Connect provider: discovery, keys and a token
// endpoint that checks the PKCE verifier and signs RS256 ID tokens.
type fakeProvider struct {
	t      *testing.T
	srv    *httptest.Server
	key    *rsa.PrivateKey
	mu     sync.Mutex
	codes  map[string]grant // code -> what it was issued for
	claims map[string]any   // extra claims for the next token
	// tamper changes the ID token after signing.
	tamper func(string) string
}

type grant struct{ challenge, nonce string }

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeProvider{t: t, key: key, codes: map[string]grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		f.json(w, map[string]any{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize", "token_endpoint": f.srv.URL + "/token",
			"jwks_uri": f.srv.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
		})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		f.json(w, map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		f.mu.Lock()
		g, ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || b64(sum[:]) != g.challenge {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		user, pass, _ := r.BasicAuth()
		if user != "dolphin" || pass != "s3cret" {
			t.Errorf("client credentials = %q, %q", user, pass)
		}
		claims := map[string]any{
			"iss": f.srv.URL, "sub": "u1", "aud": "dolphin", "exp": time.Now().Add(time.Hour).Unix(),
			"iat": time.Now().Unix(), "nonce": g.nonce, "email": "ada@acme.test", "email_verified": true, "name": "Ada",
		}
		for k, v := range f.claims {
			claims[k] = v
		}
		tok := f.sign(claims)
		if f.tamper != nil {
			tok = f.tamper(tok)
		}
		f.json(w, map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": tok})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (f *fakeProvider) json(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.MarshalWrite(w, v); err != nil {
		f.t.Error(err)
	}
}

func (f *fakeProvider) sign(claims map[string]any) string {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "k1"})
	if err != nil {
		f.t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		f.t.Fatal(err)
	}
	signed := b64(header) + "." + b64(payload)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	if err != nil {
		f.t.Fatal(err)
	}
	return signed + "." + b64(sig)
}

// authorize plays the person signing in at the provider: it checks the
// sign-in address and returns the code the provider would send back.
func (f *fakeProvider) authorize(t *testing.T, authURL, state string) string {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme+"://"+u.Host+u.Path != f.srv.URL+"/authorize" || q.Get("state") != state || q.Get("client_id") != "dolphin" ||
		q.Get("response_type") != "code" || q.Get("redirect_uri") != "https://hub.acme.test/web/sso/callback" ||
		q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" || !strings.Contains(q.Get("scope"), "openid") ||
		!strings.Contains(q.Get("scope"), "email") {
		t.Fatalf("sign-in address = %s", authURL)
	}
	code := rand.Text()
	f.mu.Lock()
	f.codes[code] = grant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce")}
	f.mu.Unlock()
	return code
}

func newProvider(f *fakeProvider) *oidc.Provider {
	return oidc.New(oidc.Config{
		Issuer: f.srv.URL, ClientID: "dolphin", ClientSecret: "s3cret", RedirectURL: "https://hub.acme.test/web/sso/callback",
	})
}

func TestSignIn(t *testing.T) {
	f := newFakeProvider(t)
	p := newProvider(f)
	authURL, secret, err := p.Begin(t.Context(), "state-1")
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Identify(t.Context(), f.authorize(t, authURL, "state-1"), secret)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Identity{Issuer: f.srv.URL, Subject: "u1", Email: "ada@acme.test", EmailVerified: true, Name: "Ada"}
	if id != want {
		t.Fatalf("identity = %+v, want %+v", id, want)
	}
}

func TestEmailVerifiedAsAString(t *testing.T) {
	for value, want := range map[any]bool{"true": true, "false": false, nil: false} {
		f := newFakeProvider(t)
		f.claims = map[string]any{"email_verified": value}
		p := newProvider(f)
		authURL, secret, err := p.Begin(t.Context(), "s")
		if err != nil {
			t.Fatal(err)
		}
		id, err := p.Identify(t.Context(), f.authorize(t, authURL, "s"), secret)
		if err != nil || id.EmailVerified != want {
			t.Errorf("email_verified %v: %+v, %v", value, id, err)
		}
	}
}

func TestRefusesWhatDoesNotCheckOut(t *testing.T) {
	tests := []struct {
		name string
		// setup changes the provider; secret changes what Identify gets.
		setup  func(*fakeProvider)
		secret func(string) string
		code   func(string) string
	}{
		{name: "wrong nonce", secret: func(s string) string { _, v, _ := strings.Cut(s, " "); return "other " + v }},
		{name: "wrong verifier", secret: func(s string) string { n, _, _ := strings.Cut(s, " "); return n + " " + strings.Repeat("a", 43) }},
		{name: "no secret", secret: func(string) string { return "" }},
		{name: "unknown code", code: func(string) string { return "nope" }},
		{name: "other audience", setup: func(f *fakeProvider) { f.claims = map[string]any{"aud": "someone-else"} }},
		{name: "other issuer", setup: func(f *fakeProvider) { f.claims = map[string]any{"iss": "https://evil.test"} }},
		{name: "expired", setup: func(f *fakeProvider) { f.claims = map[string]any{"exp": time.Now().Add(-time.Hour).Unix()} }},
		{name: "bad signature", setup: func(f *fakeProvider) {
			f.tamper = func(tok string) string { return tok[:len(tok)-4] + "AAAA" }
		}},
		{name: "unsigned", setup: func(f *fakeProvider) {
			f.tamper = func(tok string) string {
				parts := strings.Split(tok, ".")
				return b64([]byte(`{"alg":"none"}`)) + "." + parts[1] + "."
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeProvider(t)
			if tt.setup != nil {
				tt.setup(f)
			}
			p := newProvider(f)
			authURL, secret, err := p.Begin(t.Context(), "s")
			if err != nil {
				t.Fatal(err)
			}
			code := f.authorize(t, authURL, "s")
			if tt.code != nil {
				code = tt.code(code)
			}
			if tt.secret != nil {
				secret = tt.secret(secret)
			}
			_, err = p.Identify(t.Context(), code, secret)
			if !errors.Is(err, domain.ErrUnauthenticated) {
				t.Fatalf("err = %v, want unauthenticated", err)
			}
		})
	}
}

func TestStartsWithoutTheProvider(t *testing.T) {
	f := newFakeProvider(t)
	url := f.srv.URL
	f.srv.Close()
	p := oidc.New(oidc.Config{Issuer: url, ClientID: "dolphin", RedirectURL: "https://hub.acme.test/web/sso/callback"})
	_, _, err := p.Begin(t.Context(), "s")
	if err == nil || errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("err = %v, want an internal error", err)
	}
}
