package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runHubInit(t *testing.T, m *fakeMachine, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd, a := newRoot(func(string) string { return "" }, m.sys)
	defer a.close()
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(append([]string{"hub", "init"}, args...))
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func envValues(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			env[k] = v
		}
	}
	return env
}

func TestHubInitDeploysAndCreatesTheFirstAdmin(t *testing.T) {
	m := newFakeMachine(t, "docker")
	m.reply = map[string]string{"hub bootstrap": "Created org \"acme\" with admin lead@acme.com.\n\n  dph_ABCDEF234567\n"}
	dir := filepath.Join(t.TempDir(), "hub")
	out, err := runHubInit(t, m, "", "--dir", dir, "--domain", "hub.acme.com", "--acme-email", "ops@acme.com",
		"--org", "acme", "--org-name", "Acme", "--email", "Lead@Acme.com", "--name", "Lead", "--version", "0.3.0")
	if err != nil {
		t.Fatalf("hub init: %v\n%s", err, out)
	}
	for _, want := range []string{"https://hub.acme.com", "dph_ABCDEF234567", "dolphin login https://hub.acme.com", "Let's Encrypt"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	for _, f := range []string{"docker-compose.yml", "Caddyfile", "backup.sh", "restore.sh"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	info, err := os.Stat(filepath.Join(dir, ".env"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf(".env: %v, %v; want mode 0600", info.Mode().Perm(), err)
	}
	env := envValues(t, filepath.Join(dir, ".env"))
	if len(env["POSTGRES_PASSWORD"]) != 48 || env["COMPOSE_PROFILES"] != "tls" || env["DOLPHIN_TLS"] != "ops@acme.com" ||
		env["DOLPHIN_DOMAIN"] != "hub.acme.com" || env["DOLPHIN_VERSION"] != "0.3.0" || env["COMPOSE_PROJECT_NAME"] != "dolphin" ||
		env["DOLPHIN_PUBLIC_URL"] != "https://hub.acme.com" {
		t.Errorf(".env = %v", env)
	}

	compose := "docker compose --project-directory " + dir + " -f " + filepath.Join(dir, "docker-compose.yml") + " --env-file " + filepath.Join(dir, ".env")
	want := []string{
		"docker compose version",
		compose + " up -d --wait --wait-timeout 600",
		compose + " exec -T hub hub bootstrap --org-slug acme --org-name Acme --email lead@acme.com --name Lead",
	}
	if got := strings.Join(m.commands, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}

	// A second run keeps the files and secrets and makes no second admin.
	m.commands = nil
	m.reply = map[string]string{}
	password := env["POSTGRES_PASSWORD"]
	m.sys.run = failing(m.sys.run, "hub bootstrap", `conflict: org "acme" already exists`)
	out, err = runHubInit(t, m, "", "--dir", dir, "--org", "acme", "--org-name", "Acme", "--email", "lead@acme.com", "--name", "Lead")
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if !strings.Contains(out, "kept as they were") || !strings.Contains(out, "already exists, so no new admin token") {
		t.Errorf("second run output:\n%s", out)
	}
	if envValues(t, filepath.Join(dir, ".env"))["POSTGRES_PASSWORD"] != password {
		t.Error("the second run changed the database password")
	}
}

func TestHubInitAsksForWhatIsMissing(t *testing.T) {
	m := newFakeMachine(t, "docker")
	dir := filepath.Join(t.TempDir(), "hub")
	// Domain left empty: the hub serves this machine only.
	out, err := runHubInit(t, m, "\nglobex\nGlobex Inc\nGina\ngina@globex.com\n", "--dir", dir, "--no-start")
	if err != nil {
		t.Fatalf("hub init: %v\n%s", err, out)
	}
	if len(m.commands) != 0 {
		t.Errorf("--no-start ran %v", m.commands)
	}
	env := envValues(t, filepath.Join(dir, ".env"))
	if env["COMPOSE_PROFILES"] != "" || env["DOLPHIN_VERSION"] != "latest" {
		t.Errorf(".env = %v", env)
	}
	if _, ok := env["DOLPHIN_PUBLIC_URL"]; ok {
		t.Error("a public URL without a domain")
	}
	if _, ok := env["DOLPHIN_DOMAIN"]; ok {
		t.Error("domain settings without a domain")
	}
}

func TestHubInitRefusals(t *testing.T) {
	base := []string{"--org", "acme", "--org-name", "Acme", "--email", "a@acme.com", "--name", "A", "--no-start"}
	tests := []struct {
		name  string
		args  []string
		stdin string
		want  string
	}{
		{"no answers", []string{"--no-start"}, "", "give --org"},
		{"bad org", append([]string{"--domain", "x.com", "--org", "Not A Slug"}, base[2:]...), "", "slug"},
		{"bad domain", append([]string{"--domain", "x.com;rm -rf /"}, base...), "", `--domain "x.com;rm -rf /" is not valid`},
		{"acme without domain", append([]string{"--domain", "", "--acme-email", "o@acme.com"}, base...), "", "--acme-email needs --domain"},
		{"bad port", append([]string{"--domain", "", "--port", "0"}, base...), "", "--port"},
		{"bad project name", append([]string{"--domain", "", "--project-name", "Acme Hub"}, base...), "", "--project-name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newFakeMachine(t, "docker")
			dir := filepath.Join(t.TempDir(), "hub")
			_, err := runHubInit(t, m, tt.stdin, append([]string{"--dir", dir}, tt.args...)...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if _, err := os.Stat(dir); err == nil {
				t.Error("wrote files despite the error")
			}
		})
	}
}

func TestImageVersion(t *testing.T) {
	defer func(v string) { version = v }(version)
	for v, want := range map[string]string{"0.3.0": "0.3.0", "dev": "latest", "0.0.0-SNAPSHOT-7ded267": "latest", "e11e0d0-dirty": "latest"} {
		version = v
		if got := imageVersion(); got != want {
			t.Errorf("imageVersion for %q = %q, want %q", v, got, want)
		}
	}
}

// failing wraps a runner so that commands containing match fail with out.
func failing(run func(ctx context.Context, name string, args ...string) (string, error), match, out string) func(ctx context.Context, name string, args ...string) (string, error) {
	return func(ctx context.Context, name string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), match) {
			return out, errors.New("exit status 1")
		}
		return run(ctx, name, args...)
	}
}

func TestHubInitEmbeddings(t *testing.T) {
	m := newFakeMachine(t, "docker")
	dir := filepath.Join(t.TempDir(), "hub")
	base := []string{"--dir", dir, "--org", "acme", "--org-name", "Acme", "--email", "a@acme.com", "--name", "A", "--no-start"}
	if _, err := runHubInit(t, m, "", append(base, "--embeddings-model", "text-embedding-3-small")...); err == nil ||
		!strings.Contains(err.Error(), "needs an API key") {
		t.Fatalf("OpenAI without a key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Fatal("wrote files for a refused setup")
	}
	out, err := runHubInit(t, m, "", append(base, "--embeddings-model", "nomic-embed-text",
		"--embeddings-url", "http://host.docker.internal:11434/v1/")...)
	if err != nil {
		t.Fatalf("hub init: %v\n%s", err, out)
	}
	env := envValues(t, filepath.Join(dir, ".env"))
	if env["DOLPHIN_EMBEDDINGS_MODEL"] != "nomic-embed-text" || env["DOLPHIN_EMBEDDINGS_URL"] != "http://host.docker.internal:11434/v1" ||
		env["DOLPHIN_EMBEDDINGS_API_KEY"] != "" {
		t.Errorf(".env = %v", env)
	}

	// A second run keeps the .env, and says the flags were not applied.
	out, err = runHubInit(t, m, "", append(base, "--embeddings-model", "other-model", "--embeddings-url", "http://ollama:11434/v1")...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "not applied to the existing .env") {
		t.Errorf("second run output:\n%s", out)
	}
	if envValues(t, filepath.Join(dir, ".env"))["DOLPHIN_EMBEDDINGS_MODEL"] != "nomic-embed-text" {
		t.Error("the second run changed the .env")
	}
}
