package bootstrap_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/bootstrap"
)

func TestOIDCConfig(t *testing.T) {
	base := map[string]string{
		"DOLPHIN_DATABASE_URL":   "postgres://x",
		"DOLPHIN_PUBLIC_URL":     "https://hub.acme.test",
		"DOLPHIN_OIDC_ISSUER":    "https://acme.okta.test/",
		"DOLPHIN_OIDC_CLIENT_ID": "dolphin",
	}
	load := func(change map[string]string) (bootstrap.Config, error) {
		return bootstrap.LoadConfig(func(k string) string {
			if v, ok := change[k]; ok {
				return v
			}
			return base[k]
		})
	}
	cfg, err := load(map[string]string{
		"DOLPHIN_OIDC_CLIENT_SECRET": "SECRET", "DOLPHIN_OIDC_ORG": "acme",
		"DOLPHIN_OIDC_ALLOWED_DOMAINS": " Acme.test, @eu.acme.test ,", "DOLPHIN_OIDC_TRUST_EMAIL": "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	o := cfg.OIDC
	if !o.Enabled() || o.Issuer != "https://acme.okta.test" || o.ClientID != "dolphin" || o.ClientSecret != "SECRET" || o.Org != "acme" ||
		!slices.Equal(o.AllowedDomains, []string{"acme.test", "eu.acme.test"}) || !o.TrustEmail {
		t.Errorf("oidc = %+v", o)
	}

	cfg, err = load(map[string]string{"DOLPHIN_OIDC_ISSUER": "", "DOLPHIN_OIDC_CLIENT_ID": ""})
	if err != nil || cfg.OIDC.Enabled() {
		t.Errorf("off = %+v, %v", cfg.OIDC, err)
	}
	// A provider on this machine, for trying it out.
	if _, err := load(map[string]string{"DOLPHIN_OIDC_ISSUER": "http://127.0.0.1:5556/dex"}); err != nil {
		t.Errorf("loopback issuer: %v", err)
	}

	for _, bad := range []map[string]string{
		{"DOLPHIN_OIDC_ISSUER": "http://acme.okta.test"},
		{"DOLPHIN_OIDC_ISSUER": "acme.okta.test"},
		{"DOLPHIN_OIDC_ISSUER": "https://u:SECRET@acme.okta.test"},
		// Not a URL at all, because of what is in the password.
		{"DOLPHIN_OIDC_ISSUER": "https://u:SECRET^x@acme.okta.test"},
		{"DOLPHIN_PUBLIC_URL": "https://u:SECRET^x@hub.acme.test"},
		{"DOLPHIN_OIDC_CLIENT_ID": ""},
		{"DOLPHIN_PUBLIC_URL": ""},
		{"DOLPHIN_OIDC_ALLOWED_DOMAINS": "acme"},
		{"DOLPHIN_OIDC_ALLOWED_DOMAINS": "*.acme.test"},
		{"DOLPHIN_OIDC_TRUST_EMAIL": "maybe"},
		{"DOLPHIN_OIDC_ISSUER": "", "DOLPHIN_OIDC_CLIENT_ID": "", "DOLPHIN_OIDC_CLIENT_SECRET": "SECRET"},
	} {
		_, err := load(bad)
		if err == nil {
			t.Errorf("%v accepted", bad)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("the error repeats a secret: %v", err)
		}
	}
}
