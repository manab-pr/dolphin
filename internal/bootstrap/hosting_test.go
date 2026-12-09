package bootstrap_test

import (
	"testing"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/bootstrap"
)

// env is a getenv over a map, with a database URL.
func env(m map[string]string) func(string) string {
	return func(k string) string {
		if k == "DOLPHIN_DATABASE_URL" && m[k] == "" {
			return "postgres://x"
		}
		return m[k]
	}
}

func TestListenAddress(t *testing.T) {
	for _, tt := range []struct {
		env  map[string]string
		want string
	}{
		{nil, ":8080"},
		{map[string]string{"PORT": "10000"}, ":10000"},
		{map[string]string{"PORT": "10000", "DOLPHIN_HTTP_ADDR": "127.0.0.1:9000"}, "127.0.0.1:9000"},
	} {
		cfg, err := bootstrap.LoadConfig(env(tt.env))
		if err != nil || cfg.HTTPAddr != tt.want || bootstrap.HTTPAddr(env(tt.env)) != tt.want {
			t.Errorf("%v: addr = %q, %v; want %q", tt.env, cfg.HTTPAddr, err, tt.want)
		}
	}
}

func TestPublicURLOnRender(t *testing.T) {
	cfg, err := bootstrap.LoadConfig(env(map[string]string{"RENDER_EXTERNAL_URL": "https://dolphin-hub.onrender.com"}))
	if err != nil || cfg.PublicURL != "https://dolphin-hub.onrender.com" {
		t.Errorf("public URL = %q, %v", cfg.PublicURL, err)
	}
	cfg, err = bootstrap.LoadConfig(env(map[string]string{
		"RENDER_EXTERNAL_URL": "https://dolphin-hub.onrender.com", "DOLPHIN_PUBLIC_URL": "https://hub.acme.test",
	}))
	if err != nil || cfg.PublicURL != "https://hub.acme.test" {
		t.Errorf("public URL = %q, %v; want the setting to win", cfg.PublicURL, err)
	}
}

func TestFirstAdminConfig(t *testing.T) {
	cfg, err := bootstrap.LoadConfig(env(nil))
	if err != nil || cfg.FirstAdmin != nil {
		t.Fatalf("default = %+v, %v", cfg.FirstAdmin, err)
	}
	all := map[string]string{
		"DOLPHIN_BOOTSTRAP_ORG_SLUG": "acme", "DOLPHIN_BOOTSTRAP_ORG_NAME": "Acme",
		"DOLPHIN_BOOTSTRAP_ADMIN_EMAIL": "lead@acme.test", "DOLPHIN_BOOTSTRAP_ADMIN_NAME": "Lead",
	}
	cfg, err = bootstrap.LoadConfig(env(all))
	want := access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "lead@acme.test", Name: "Lead"}
	if err != nil || cfg.FirstAdmin == nil || *cfg.FirstAdmin != want {
		t.Fatalf("first admin = %+v, %v", cfg.FirstAdmin, err)
	}
	all["DOLPHIN_BOOTSTRAP_RECOVER"] = "true"
	if cfg, err = bootstrap.LoadConfig(env(all)); err != nil || !cfg.FirstAdmin.Recover {
		t.Errorf("recover = %+v, %v", cfg.FirstAdmin, err)
	}
	all["DOLPHIN_BOOTSTRAP_RECOVER"] = "maybe"
	if _, err := bootstrap.LoadConfig(env(all)); err == nil {
		t.Error("DOLPHIN_BOOTSTRAP_RECOVER=maybe accepted")
	}
	if _, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_BOOTSTRAP_RECOVER": "true"})); err == nil {
		t.Error("DOLPHIN_BOOTSTRAP_RECOVER without the other settings accepted")
	}
	delete(all, "DOLPHIN_BOOTSTRAP_RECOVER")
	delete(all, "DOLPHIN_BOOTSTRAP_ADMIN_NAME")
	if _, err := bootstrap.LoadConfig(env(all)); err == nil {
		t.Error("three of four settings accepted")
	}
}

func TestTrustedProxies(t *testing.T) {
	cfg, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_TRUSTED_PROXIES": " 10.0.0.0/8, 192.168.1.7 ,fd00::/8,"}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"10.0.0.0/8", "192.168.1.7/32", "fd00::/8"}
	if len(cfg.TrustedProxies) != len(want) {
		t.Fatalf("trusted = %v", cfg.TrustedProxies)
	}
	for i, p := range cfg.TrustedProxies {
		if p.String() != want[i] {
			t.Errorf("trusted[%d] = %s, want %s", i, p, want[i])
		}
	}
	if _, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_TRUSTED_PROXIES": "10.0.0.0/8, loadbalancer"})); err == nil {
		t.Error("a name was accepted")
	}
}

func TestMaxTokenDays(t *testing.T) {
	cfg, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_MAX_TOKEN_DAYS": " 90 "}))
	if err != nil || cfg.MaxTokenDays != 90 {
		t.Fatalf("MaxTokenDays = %d, %v", cfg.MaxTokenDays, err)
	}
	if cfg, err := bootstrap.LoadConfig(env(nil)); err != nil || cfg.MaxTokenDays != 0 {
		t.Errorf("unset: MaxTokenDays = %d, %v", cfg.MaxTokenDays, err)
	}
	for _, bad := range []string{"-1", "ninety", "3651", "1.5"} {
		if _, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_MAX_TOKEN_DAYS": bad})); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestNotesPerHour(t *testing.T) {
	for raw, want := range map[string]int{"": 60, "0": 0, "5": 5} {
		cfg, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_NOTES_PER_HOUR": raw}))
		if err != nil || cfg.NotesPerHour != want {
			t.Errorf("DOLPHIN_NOTES_PER_HOUR=%q: %d, %v; want %d", raw, cfg.NotesPerHour, err, want)
		}
	}
	for _, bad := range []string{"-1", "many", "10001"} {
		if _, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_NOTES_PER_HOUR": bad})); err == nil {
			t.Errorf("DOLPHIN_NOTES_PER_HOUR=%q accepted", bad)
		}
	}
}

func TestSecretScan(t *testing.T) {
	for raw, allow := range map[string]bool{"": false, "refuse": false, "off": true, "OFF": true} {
		cfg, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_SECRET_SCAN": raw}))
		if err != nil || cfg.AllowSecrets != allow {
			t.Errorf("DOLPHIN_SECRET_SCAN=%q: allow = %t, %v; want %t", raw, cfg.AllowSecrets, err, allow)
		}
	}
	if _, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_SECRET_SCAN": "warn"})); err == nil {
		t.Error("DOLPHIN_SECRET_SCAN=warn accepted")
	}
}

func TestAuditRetentionDays(t *testing.T) {
	cfg, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_AUDIT_RETENTION_DAYS": "365"}))
	if err != nil || cfg.AuditRetentionDays != 365 {
		t.Fatalf("AuditRetentionDays = %d, %v", cfg.AuditRetentionDays, err)
	}
	for _, keep := range []string{"", "0"} {
		if cfg, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_AUDIT_RETENTION_DAYS": keep})); err != nil || cfg.AuditRetentionDays != 0 {
			t.Errorf("%q: AuditRetentionDays = %d, %v", keep, cfg.AuditRetentionDays, err)
		}
	}
	// Too short would erase the trail of what has only just happened.
	for _, bad := range []string{"-1", "1", "29", "a year", "3651"} {
		if _, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_AUDIT_RETENTION_DAYS": bad})); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestWebSessionHours(t *testing.T) {
	cfg, err := bootstrap.LoadConfig(env(nil))
	if err != nil || cfg.WebSessionHours != 720 || cfg.WebSessionIdleHours != 168 {
		t.Fatalf("defaults = %d, %d, %v; want 30 days and 7 days", cfg.WebSessionHours, cfg.WebSessionIdleHours, err)
	}
	cfg, err = bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_WEB_SESSION_HOURS": "12", "DOLPHIN_WEB_SESSION_IDLE_HOURS": "0"}))
	if err != nil || cfg.WebSessionHours != 12 || cfg.WebSessionIdleHours != 0 {
		t.Fatalf("set = %d, %d, %v", cfg.WebSessionHours, cfg.WebSessionIdleHours, err)
	}
	for name, bad := range map[string]string{
		"DOLPHIN_WEB_SESSION_HOURS": "0", "DOLPHIN_WEB_SESSION_IDLE_HOURS": "-1",
	} {
		if _, err := bootstrap.LoadConfig(env(map[string]string{name: bad})); err == nil {
			t.Errorf("%s=%s was accepted", name, bad)
		}
	}
	for _, bad := range []string{"2161", "a day", "1.5"} {
		if _, err := bootstrap.LoadConfig(env(map[string]string{"DOLPHIN_WEB_SESSION_HOURS": bad})); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
