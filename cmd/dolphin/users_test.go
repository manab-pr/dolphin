package main

import (
	"regexp"
	"strings"
	"testing"
)

var tokenSecret = regexp.MustCompile(`dph_[A-Za-z0-9]+`)

func TestDisableAndEnableUsers(t *testing.T) {
	h := newRealHub(t)
	admin := newSession(t)
	admin.env["DOLPHIN_URL"], admin.env["DOLPHIN_TOKEN"] = h.url, h.admin

	out := admin.mustRun("", "users", "add", "--email", "bob@acme.test", "--name", "Bob")
	bobID := strings.Fields(out)[len(strings.Fields(out))-1]
	bobID = strings.TrimSuffix(bobID, ".")
	secret := tokenSecret.FindString(admin.mustRun("", "token", "issue", "--kind", "human", "--label", "laptop", "--user", bobID))
	if secret == "" || !h.authenticates(t, secret) {
		t.Fatal("no working token for Bob")
	}

	out = admin.mustRun("", "token", "list", "--user", "BOB@acme.test")
	if !strings.Contains(out, "laptop") || !strings.Contains(out, "active") {
		t.Fatalf("token list = %q", out)
	}

	out = admin.mustRun("", "users", "disable", "bob@acme.test")
	if !strings.Contains(out, "Disabled Bob <bob@acme.test> and revoked 1 of their tokens.") {
		t.Fatalf("disable = %q", out)
	}
	if h.authenticates(t, secret) {
		t.Fatal("Bob's token still works")
	}
	out = admin.mustRun("", "users")
	if !regexp.MustCompile(`bob@acme\.test\s+Bob\s+disabled`).MatchString(out) || !regexp.MustCompile(`root@acme\.test\s+Root\s+active\s+org admin`).MatchString(out) {
		t.Fatalf("users = %q", out)
	}
	if out := admin.mustRun("", "token", "list", "--user", bobID); !strings.Contains(out, "revoked") {
		t.Fatalf("token list = %q", out)
	}

	// Nobody can disable themselves; unknown people are named.
	if _, _, err := admin.run("", "users", "disable", "root@acme.test"); err == nil || !strings.Contains(err.Error(), "cannot disable yourself") {
		t.Fatalf("self: %v", err)
	}
	if _, _, err := admin.run("", "users", "disable", "nobody@acme.test"); err == nil || !strings.Contains(err.Error(), `no user "nobody@acme.test"`) {
		t.Fatalf("unknown: %v", err)
	}

	out = admin.mustRun("", "users", "enable", bobID)
	if !strings.Contains(out, "Enabled Bob <bob@acme.test>") {
		t.Fatalf("enable = %q", out)
	}
	if h.authenticates(t, secret) {
		t.Fatal("an old token works again after enabling")
	}
}
