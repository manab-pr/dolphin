package bootstrap_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/postgres/pgtest"
	"github.com/manab-pr/dolphin/internal/adapter/out/webhook"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestNotifyConfig(t *testing.T) {
	base := map[string]string{"DOLPHIN_DATABASE_URL": "postgres://x"}
	load := func(extra map[string]string) (bootstrap.Config, error) {
		return bootstrap.LoadConfig(func(k string) string {
			if v, ok := extra[k]; ok {
				return v
			}
			return base[k]
		})
	}
	cfg, err := load(nil)
	if err != nil || cfg.Notify.Enabled() {
		t.Fatalf("default = %+v, %v; want notices off", cfg.Notify, err)
	}
	cfg, err = load(map[string]string{"DOLPHIN_NOTIFY_WEBHOOK_URL": "https://hooks.slack.com/services/T/B/SECRET"})
	if err != nil || !cfg.Notify.Enabled() || cfg.Notify.Format != webhook.FormatSlack {
		t.Errorf("slack by default = %+v, %v", cfg.Notify, err)
	}
	cfg, err = load(map[string]string{"DOLPHIN_NOTIFY_WEBHOOK_URL": "https://example.test/hook", "DOLPHIN_NOTIFY_WEBHOOK_FORMAT": "Teams"})
	if err != nil || cfg.Notify.Format != webhook.FormatTeams {
		t.Errorf("teams = %+v, %v", cfg.Notify, err)
	}
	const hook = "https://example.test/hook/SECRET"
	if cfg.Notify.DigestHours != 0 || cfg.Notify.DigestNoteDays != 14 {
		t.Errorf("digest by default = %+v; want none, and notes of 14 days", cfg.Notify)
	}
	cfg, err = load(map[string]string{"DOLPHIN_NOTIFY_WEBHOOK_URL": hook, "DOLPHIN_NOTIFY_DIGEST_HOURS": "24", "DOLPHIN_NOTIFY_DIGEST_NOTE_DAYS": "30"})
	if err != nil || cfg.Notify.DigestHours != 24 || cfg.Notify.DigestNoteDays != 30 {
		t.Errorf("digest = %+v, %v", cfg.Notify, err)
	}
	if _, err = load(map[string]string{"DOLPHIN_NOTIFY_DIGEST_HOURS": "0"}); err != nil {
		t.Errorf("no digest and no webhook: %v", err)
	}
	for _, bad := range []map[string]string{
		{"DOLPHIN_NOTIFY_DIGEST_HOURS": "24"},
		{"DOLPHIN_NOTIFY_WEBHOOK_URL": hook, "DOLPHIN_NOTIFY_DIGEST_HOURS": "-1"},
		{"DOLPHIN_NOTIFY_WEBHOOK_URL": hook, "DOLPHIN_NOTIFY_DIGEST_HOURS": "169"},
		{"DOLPHIN_NOTIFY_WEBHOOK_URL": hook, "DOLPHIN_NOTIFY_DIGEST_HOURS": "daily"},
		{"DOLPHIN_NOTIFY_WEBHOOK_URL": hook, "DOLPHIN_NOTIFY_DIGEST_NOTE_DAYS": "0"},
		{"DOLPHIN_NOTIFY_WEBHOOK_URL": hook, "DOLPHIN_NOTIFY_DIGEST_NOTE_DAYS": "366"},
		{"DOLPHIN_NOTIFY_WEBHOOK_URL": "hooks.slack.com/services/T/B/SECRET"},
		{"DOLPHIN_NOTIFY_WEBHOOK_URL": "https://user:SECRET@example.test/hook"},
		{"DOLPHIN_NOTIFY_WEBHOOK_URL": "https://example.test/SECRET", "DOLPHIN_NOTIFY_WEBHOOK_FORMAT": "email"},
		{"DOLPHIN_NOTIFY_WEBHOOK_FORMAT": "slack"},
	} {
		_, err := load(bad)
		if err == nil {
			t.Errorf("%v accepted", bad)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("the error repeats the URL: %v", err)
		}
	}
}

func TestPublicURL(t *testing.T) {
	load := func(v string) (bootstrap.Config, error) {
		return bootstrap.LoadConfig(func(k string) string {
			switch k {
			case "DOLPHIN_DATABASE_URL":
				return "postgres://x"
			case "DOLPHIN_PUBLIC_URL":
				return v
			}
			return ""
		})
	}
	for in, want := range map[string]string{"": "", "https://hub.acme.test/": "https://hub.acme.test", "http://localhost:8080": "http://localhost:8080"} {
		if cfg, err := load(in); err != nil || cfg.PublicURL != want {
			t.Errorf("%q: PublicURL = %q, %v; want %q", in, cfg.PublicURL, err, want)
		}
	}
	for _, bad := range []string{"hub.acme.test", "ftp://hub.acme.test", "https://hub.acme.test/dolphin", "https://u:SECRET@hub.acme.test", "https://hub.acme.test?x=1"} {
		_, err := load(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
		} else if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("the error repeats a password: %v", err)
		}
	}
}

func TestHubNotifiesAboutProposals(t *testing.T) {
	got := make(chan string, 8)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got <- string(raw)
	}))
	t.Cleanup(receiver.Close)
	next := func() string {
		t.Helper()
		select {
		case body := <-got:
			return body
		case <-time.After(5 * time.Second):
			t.Fatal("no notice arrived")
			return ""
		}
	}

	_, dbURL := pgtest.New(t)
	ctx := t.Context()
	cfg := bootstrap.Config{
		DatabaseURL: dbURL, DataDir: t.TempDir(), AutoMigrate: true,
		Notify: bootstrap.NotifyConfig{WebhookURL: receiver.URL, Format: webhook.FormatJSON},
	}
	app, err := bootstrap.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := app.Access.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "lead@acme.test", Name: "Lead"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := app.Access.Authenticate(ctx, res.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Access.CreateProject(ctx, p, access.CreateProjectInput{Slug: "core", Name: "Core", AllowSelfApproval: true}); err != nil {
		t.Fatal(err)
	}
	prop, err := app.Knowledge.Propose(ctx, p, knowledge.ProposeInput{
		Project: "core", Kind: domain.ProposeCreate, Path: "errors.md", Title: "Errors", Type: domain.DocConvention,
		Body: "Return 422 for validation errors.", Rationale: "Agreed in review",
	})
	if err != nil {
		t.Fatal(err)
	}
	body := next()
	for _, want := range []string{`"event":"proposal.proposed"`, `"id":"` + prop.ID.String() + `"`, `"path":"errors.md"`, `"name":"Lead"`, `"rationale":"Agreed in review"`} {
		if !strings.Contains(body, want) {
			t.Errorf("proposed notice lacks %s:\n%s", want, body)
		}
	}
	if _, err := app.Knowledge.Approve(ctx, p, prop.ID, "ship it"); err != nil {
		t.Fatal(err)
	}
	body = next()
	for _, want := range []string{`"event":"proposal.approved"`, `"status":"approved"`, `"review_note":"ship it"`, `"commit_revision":"`} {
		if !strings.Contains(body, want) {
			t.Errorf("approved notice lacks %s:\n%s", want, body)
		}
	}
}
