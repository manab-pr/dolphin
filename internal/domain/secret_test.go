package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/domain"
)

func TestFindSecrets(t *testing.T) {
	// Values are built here so that no scanner takes this file for a leak.
	rnd := "q7Rk2ZpX9vLm4TnB8wYc3HdF6sJa1GeU"
	found := map[string]string{
		"a private key":                             "-----BEGIN OPENSSH PRIVATE KEY-----",
		"an AWS access key":                         "aws_access_key_id = AKIA" + "IOSFODNN7EXAMPLQ",
		"a GitHub token":                            "token: ghp_" + rnd + "abcd1234",
		"a Slack token":                             "xoxb-" + "123456789012-abcdefghijkl",
		"a Slack webhook address":                   "https://hooks.slack.com/services/T0123/B0123/" + rnd,
		"a Stripe key":                              "sk_live_" + rnd,
		"a Google API key":                          "AIza" + "SyA1b2C3d4E5f6G7h8I9j0KlMnOpQrStUvW",
		"an API key of an AI provider":              "sk-ant-" + rnd,
		"a dolphin token or code":                   "dph_" + rnd,
		"a signed web token (JWT)":                  "eyJhbGciOiJIUzI1NiJ9" + ".eyJzdWIiOiIxMjM0NTY3ODkwIn0" + ".abcDEF123456ghiJKL",
		"an address with a password in it":          "postgres://app:" + "k3Jx9Lq2Vb7Z" + "@db.internal:5432/app",
		"a password with what looks like its value": `DB_PASSWORD="` + rnd + `"`,
		"a api key with what looks like its value":  "api_key: " + rnd,
	}
	for kind, line := range found {
		got := domain.FindSecrets("First line.\n" + line + "\nLast line.")
		if len(got) != 1 || got[0].Kind != kind || got[0].Line != 2 {
			t.Errorf("%q: found %+v, want %s on line 2", line, got, kind)
		}
	}
	for _, clean := range []string{
		"Set DB_PASSWORD in the secret store; never commit it.",
		"password: <your password>",
		"api_key = ${API_KEY}",
		"token: changeme-changeme-changeme-1234",
		"Connect with postgres://user:password@localhost:5432/app in development.",
		"The commit is 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08.",
		"secret_name: payments-service-production-database",
		"The token lifetime is 90 days. Tokens start with dph_ and are shown once.",
		"image: ghcr.io/acme/app@sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
		"See https://example.com/docs/api-keys#rotating for how keys are rotated.",
	} {
		if got := domain.FindSecrets(clean); len(got) != 0 {
			t.Errorf("%q: found %+v, want nothing", clean, got)
		}
	}
}

func TestRefuseSecrets(t *testing.T) {
	value := "q7Rk2ZpX9vLm4TnB8wYc3HdF6sJa1GeU"
	err := domain.RefuseSecrets("note", "ok\nPASSWORD="+value+"\nmore\nsk_live_"+value)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "the note looks as if it holds a password") || !strings.Contains(msg, "line 2") || !strings.Contains(msg, "1 more") {
		t.Errorf("message = %q", msg)
	}
	if strings.Contains(msg, value) {
		t.Errorf("the message repeats the value: %q", msg)
	}
	if err := domain.RefuseSecrets("note", "Deploys freeze on Fridays."); err != nil {
		t.Errorf("clean text refused: %v", err)
	}
}
