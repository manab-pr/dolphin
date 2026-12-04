package main

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runLocal runs the CLI with no hub, so commands use the local store in
// the fake machine's home.
func runLocal(t *testing.T, m *fakeMachine, env map[string]string, args ...string) (string, error) {
	t.Helper()
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer
	cmd, a := newRoot(getenv, m.sys)
	defer a.close()
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func mustRun(t *testing.T, m *fakeMachine, args ...string) string {
	t.Helper()
	out, err := runLocal(t, m, nil, args...)
	if err != nil {
		t.Fatalf("dolphin %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func TestLocalModeNeedsInit(t *testing.T) {
	m := newFakeMachine(t)
	_, err := runLocal(t, m, nil, "docs")
	if err == nil || !strings.Contains(err.Error(), "dolphin init to use dolphin on your own") {
		t.Fatalf("err = %v", err)
	}
}

func TestLocalModeWorkflow(t *testing.T) {
	m := newFakeMachine(t)
	out := mustRun(t, m, "init", "--name", "Solo Dev", "--email", "solo@example.com")
	if !strings.Contains(out, "as Solo Dev <solo@example.com>") {
		t.Fatalf("init = %q", out)
	}
	if out := mustRun(t, m, "init"); !strings.Contains(out, "already set up") {
		t.Errorf("second init = %q", out)
	}
	// DOLPHIN_TOKEN belongs to a team hub; local mode ignores it.
	out, err := runLocal(t, m, map[string]string{"DOLPHIN_TOKEN": "dph_from_a_team_hub"}, "whoami")
	if err != nil || !strings.Contains(out, `token: human "bootstrap"`) {
		t.Fatalf("whoami = %q, %v", out, err)
	}

	// No project needs naming: local mode has one.
	mustRun(t, m, "note", "The staging database resets on Sundays")
	file := filepath.Join(t.TempDir(), "errors.md")
	if err := os.WriteFile(file, []byte("# Errors\n\nReturn 422 for validation errors.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out = mustRun(t, m, "push", file, "--title", "Errors", "--type", "convention", "--pin")
	id := strings.Fields(strings.TrimPrefix(out, "Proposal "))[0]
	// The person may approve their own proposal in local mode.
	if out := mustRun(t, m, "approve", id); !strings.Contains(out, "errors.md is now canonical") {
		t.Fatalf("approve = %q", out)
	}
	if out := mustRun(t, m, "docs"); !strings.Contains(out, "errors.md") || !strings.Contains(out, "pinned") {
		t.Errorf("docs = %q", out)
	}
	out = mustRun(t, m, "search", "validation sundays", "--notes")
	if !strings.Contains(out, "projects/default/errors.md@") || !strings.Contains(out, "staging database resets") {
		t.Errorf("search = %q", out)
	}

	// Files are private to the person.
	for _, f := range []string{"dolphin.db", "credentials.json"} {
		info, err := os.Stat(filepath.Join(m.sys.home, ".dolphin", f))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", f, info.Mode().Perm(), err)
		}
	}
}

func TestLocalConnectAndDisconnect(t *testing.T) {
	m := newFakeMachine(t, "claude", "codex", "agy")
	m.sys.executable = func() (string, error) { return "/opt/bin/dolphin", nil }
	if err := os.MkdirAll(filepath.Join(m.sys.home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	mustRun(t, m, "init", "--name", "Solo", "--email", "solo@example.com")

	if _, err := runLocal(t, m, nil, "connect", "-p", "web"); err == nil || !strings.Contains(err.Error(), "one project") {
		t.Errorf("connect -p = %v", err)
	}
	out := mustRun(t, m, "connect")
	if strings.Count(out, "connected") != 4 {
		t.Fatalf("connect:\n%s", out)
	}
	want := []string{
		"claude mcp add --scope user dolphin -- /opt/bin/dolphin mcp --agent claude",
		"codex mcp remove dolphin",
		"codex mcp add dolphin -- /opt/bin/dolphin mcp --agent codex",
		"agy mcp add dolphin -- /opt/bin/dolphin mcp --agent agy",
	}
	got := strings.Join(m.commands, "\n")
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("commands lack %q:\n%s", w, got)
		}
	}
	var cursor struct {
		MCPServers map[string]cursorServer `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(m.file(t, ".cursor/mcp.json")), &cursor); err != nil {
		t.Fatal(err)
	}
	if c := cursor.MCPServers["dolphin"]; c.Command != "/opt/bin/dolphin" || strings.Join(c.Args, " ") != "mcp --agent cursor" || c.URL != "" {
		t.Errorf("cursor entry = %+v", c)
	}
	// Each agent has its own token, issued by connect.
	if out := mustRun(t, m, "token", "list"); strings.Count(out, "local ") != 4 {
		t.Errorf("tokens:\n%s", out)
	}

	out = mustRun(t, m, "disconnect", "codex")
	if !strings.Contains(out, `Codex: removed "dolphin"`) {
		t.Errorf("disconnect = %q", out)
	}
	for line := range strings.Lines(mustRun(t, m, "token", "list")) {
		revoked := strings.Contains(line, "revoked")
		if strings.Contains(line, "local codex") != revoked {
			t.Errorf("only the codex token should be revoked: %q", line)
		}
	}
}

// A custom directory is passed to agents explicitly, since agents started
// from a desktop do not see the shell's environment.
func TestLocalConnectPassesACustomHome(t *testing.T) {
	m := newFakeMachine(t, "codex")
	m.sys.executable = func() (string, error) { return "/opt/bin/dolphin", nil }
	home := filepath.Join(t.TempDir(), "store")
	env := map[string]string{"DOLPHIN_HOME": home}
	if _, err := runLocal(t, m, env, "init", "--name", "S", "--email", "s@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := runLocal(t, m, env, "connect"); err != nil {
		t.Fatal(err)
	}
	want := "codex mcp add dolphin -- /opt/bin/dolphin mcp --agent codex --home " + home
	if !strings.Contains(strings.Join(m.commands, "\n"), want) {
		t.Errorf("commands:\n%s\nwant %q", strings.Join(m.commands, "\n"), want)
	}
}
