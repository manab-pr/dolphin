// Package oidc signs people in with an OpenID Connect provider, such as
// Okta, Microsoft Entra ID, Google Workspace, Keycloak or Authentik.
//
// It uses the authorization code flow with PKCE and a nonce, and checks the
// ID token's signature, issuer, audience, expiry and nonce. It finds the
// provider's endpoints the first time they are needed, so the hub starts
// even when the provider is unreachable.
package oidc

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Config is how to reach the provider.
type Config struct {
	// Issuer is the provider's issuer URL, as its discovery document
	// gives it.
	Issuer       string
	ClientID     string
	ClientSecret string
	// RedirectURL is the hub's callback, registered with the provider.
	RedirectURL string
	// HTTPClient, when set, replaces the default client, which times out
	// after 15 seconds.
	HTTPClient *http.Client
}

// Provider is a port.IdentityProvider.
type Provider struct {
	cfg  Config
	http *http.Client

	mu       sync.Mutex
	oauth    *oauth2.Config
	verifier *gooidc.IDTokenVerifier
}

// New returns a provider. It does not contact the provider yet.
func New(cfg Config) *Provider {
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Provider{cfg: cfg, http: client}
}

// discover reads the provider's discovery document once it succeeds.
func (p *Provider) discover(ctx context.Context) (*oauth2.Config, *gooidc.IDTokenVerifier, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.oauth != nil {
		return p.oauth, p.verifier, nil
	}
	provider, err := gooidc.NewProvider(p.ctx(ctx), p.cfg.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("read the OpenID Connect provider's discovery document: %w", err)
	}
	p.oauth = &oauth2.Config{
		ClientID: p.cfg.ClientID, ClientSecret: p.cfg.ClientSecret, RedirectURL: p.cfg.RedirectURL,
		Endpoint: provider.Endpoint(), Scopes: []string{gooidc.ScopeOpenID, "email", "profile"},
	}
	p.verifier = provider.Verifier(&gooidc.Config{ClientID: p.cfg.ClientID})
	return p.oauth, p.verifier, nil
}

// ctx makes the libraries use the provider's HTTP client.
func (p *Provider) ctx(ctx context.Context) context.Context {
	return gooidc.ClientContext(ctx, p.http)
}

// Begin returns the provider's sign-in address. The secret is the nonce
// and the PKCE verifier.
func (p *Provider) Begin(ctx context.Context, state string) (string, string, error) {
	cfg, _, err := p.discover(ctx)
	if err != nil {
		return "", "", err
	}
	nonce, verifier := rand.Text(), oauth2.GenerateVerifier()
	url := cfg.AuthCodeURL(state, gooidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
	return url, nonce + " " + verifier, nil
}

// Identify trades the code for an ID token and checks it.
func (p *Provider) Identify(ctx context.Context, code, secret string) (domain.Identity, error) {
	failed := domain.Unauthenticatedf(errmsg.SSOFailed)
	nonce, verifier, ok := strings.Cut(secret, " ")
	if !ok || code == "" {
		return domain.Identity{}, failed
	}
	cfg, check, err := p.discover(ctx)
	if err != nil {
		return domain.Identity{}, err
	}
	tok, err := cfg.Exchange(p.ctx(ctx), code, oauth2.VerifierOption(verifier))
	if err != nil {
		// The provider refused the code: used, expired or not its own.
		if _, refused := errors.AsType[*oauth2.RetrieveError](err); refused {
			return domain.Identity{}, failed
		}
		return domain.Identity{}, fmt.Errorf("trade the code at the OpenID Connect provider: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return domain.Identity{}, failed
	}
	idt, err := check.Verify(p.ctx(ctx), raw)
	if err != nil || idt.Nonce != nonce {
		return domain.Identity{}, failed
	}
	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		return domain.Identity{}, failed
	}
	email, _ := claims["email"].(string)
	name, _ := claims["name"].(string)
	return domain.Identity{
		Issuer: idt.Issuer, Subject: idt.Subject, Email: email, Name: name,
		EmailVerified: verified(claims["email_verified"]),
	}, nil
}

// verified reads email_verified, which some providers send as a string.
func verified(v any) bool {
	switch v := v.(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true")
	}
	return false
}
