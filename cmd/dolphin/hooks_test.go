package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

// claudeHooks reads the SessionStart hooks from the fake machine's Claude
// Code settings, as matcher and command.
func claudeHooks(t *testing.T, m *fakeMachine) (map[string]any, [][2]string) {
	t.Helper()
	var doc map[string]any
	raw, err := os.ReadFile(filepath.Join(m.sys.home, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("settings are not JSON: %v\n%s", err, raw)
	}
	var out [][2]string
	hooks, _ := doc["hooks"].(map[string]any)
	groups, _ := hooks["SessionStart"].([]any)
	for _, g := range groups {
		group := g.(map[string]any)
		matcher, _ := group["matcher"].(string)
		for _, h := range group["hooks"].([]any) {
			out = append(out, [2]string{matcher, h.(map[string]any)["command"].(string)})
		}
	}
	return doc, out
}

func TestConnectHooks(t *testing.T) {
	m := newFakeMachine(t, "claude", "codex")
	m.sys.executable = func() (string, error) { return "/opt/my tools/dolphin", nil }
	// Settings the person already has, with a hook of their own.
	m.write(t, ".claude/settings.json", `{
  "model": "opus",
  "permissions": {"allow": ["Bash(ls:*)"]},
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo mine"}]}],
    "SessionStart": [{"matcher": "startup", "hooks": [{"type": "command", "command": "echo hello"}]}]
  }
}`)
	env := map[string]string{"DOLPHIN_TOKEN": "tok"}

	// Without --hooks nothing is touched.
	before := m.file(t, ".claude/settings.json")
	if _, err := runWith(t, &fakeHub{t: t}, env, m.sys, "connect"); err != nil {
		t.Fatal(err)
	}
	if m.file(t, ".claude/settings.json") != before {
		t.Fatal("connect without --hooks changed Claude Code's settings")
	}
	out, err := runWith(t, &fakeHub{t: t}, env, m.sys, "connect", "--hooks", "-p", "core", "--dry-run")
	if err != nil || !strings.Contains(out, "A hook would be added to") || m.file(t, ".claude/settings.json") != before {
		t.Fatalf("dry run: %v\n%s", err, out)
	}

	for range 2 { // a second run replaces the hook and does not add another
		out, err = runWith(t, &fakeHub{t: t}, env, m.sys, "connect", "--hooks", "-p", "core")
		if err != nil || !strings.Contains(out, "Hooks: Claude Code now starts every session") {
			t.Fatalf("connect --hooks: %v\n%s", err, out)
		}
	}
	doc, hooks := claudeHooks(t, m)
	// The test's store is not the default one, so the command names it.
	if len(hooks) != 4 || hooks[0] != [2]string{"startup", "echo hello"} {
		t.Fatalf("hooks = %q", hooks)
	}
	for i, source := range []string{"startup", "clear", "compact"} {
		h := hooks[i+1]
		if h[0] != source || !strings.HasPrefix(h[1], `'/opt/my tools/dolphin' hook session-start --home `) || !strings.HasSuffix(h[1], " --project core") {
			t.Errorf("hook %d = %q", i+1, h)
		}
	}
	if doc["model"] != "opus" || doc["permissions"] == nil || doc["hooks"].(map[string]any)["PreToolUse"] == nil {
		t.Errorf("the person's own settings were lost: %v", doc)
	}
	if strings.Contains(m.file(t, ".claude/settings.json"), "tok") {
		t.Error("the settings hold a token")
	}

	// Only Claude Code has hooks.
	out, err = runWith(t, &fakeHub{t: t}, env, m.sys, "connect", "codex", "--hooks")
	if err != nil || !strings.Contains(out, "Hooks: none added") {
		t.Errorf("connect codex --hooks: %v\n%s", err, out)
	}

	out, err = runWith(t, &fakeHub{t: t}, env, m.sys, "disconnect", "claude")
	if err != nil || !strings.Contains(out, "removed the session-start hook") {
		t.Fatalf("disconnect: %v\n%s", err, out)
	}
	doc, hooks = claudeHooks(t, m)
	if len(hooks) != 1 || hooks[0] != [2]string{"startup", "echo hello"} || doc["model"] != "opus" {
		t.Errorf("after disconnect: hooks = %q, settings = %v", hooks, doc)
	}

	// Settings that are not JSON are left alone, and connect says so.
	m.write(t, ".claude/settings.json", "{ // my notes\n}")
	if _, err = runWith(t, &fakeHub{t: t}, env, m.sys, "connect", "claude", "--hooks"); err == nil || !strings.Contains(err.Error(), "hooks of Claude Code") {
		t.Errorf("broken settings: %v", err)
	}
	if m.file(t, ".claude/settings.json") != "{ // my notes\n}" {
		t.Error("settings that could not be read were overwritten")
	}
}

func TestSessionStartHook(t *testing.T) {
	m := newFakeMachine(t)
	env := map[string]string{"DOLPHIN_TOKEN": "tok"}
	long := strings.Repeat("A long runbook. ", 600)
	hub := &fakeHub{t: t, projects: []dto.Project{{Slug: "core"}},
		pinned: []dto.Pinned{
			{Document: dto.Document{Path: "errors.md", Title: "Error handling", Body: "Return 422 for validation errors.\n"}, Citation: "core/errors.md@abc"},
			{Document: dto.Document{Path: "big.md", Title: "Big", Body: long}, Citation: "core/big.md@abc"},
		},
		omitted: []dto.Omitted{{Kind: "document", Path: "more.md"}, {Kind: "note", ID: "n1"}},
	}
	out, err := runWith(t, hub, env, m.sys, "hook", "session-start")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# Shared engineering context (dolphin, project core)", "## Error handling", "(core/errors.md@abc)", "Return 422",
		"get_context", "did not fit here; read them with `get_document`: big.md, more.md",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("hook output lacks %q:\n%.600s", want, out)
		}
	}
	if len(out) > maxHookOutput || strings.Contains(out, "A long runbook") {
		t.Errorf("hook output is %d bytes, or holds the document that does not fit", len(out))
	}

	// Several projects and none named: it says which there are.
	hub.projects = append(hub.projects, dto.Project{Slug: "web"})
	if out, err = runWith(t, hub, env, m.sys, "hook", "session-start"); err != nil || !strings.Contains(out, "in the projects core, web") {
		t.Errorf("several projects: %v\n%s", err, out)
	}
	if out, err = runWith(t, hub, env, m.sys, "hook", "session-start", "--project", "core"); err != nil || !strings.Contains(out, "## Error handling") {
		t.Errorf("--project: %v\n%s", err, out)
	}

	// Whatever goes wrong, the agent's session is not held up: nothing is
	// printed and the command succeeds.
	for name, bad := range map[string]map[string]string{
		"no token":      {},
		"refused token": {"DOLPHIN_TOKEN": "old"},
	} {
		if out, err := runWith(t, hub, bad, m.sys, "hook", "session-start", "-p", "core"); err != nil || out != "" {
			t.Errorf("%s: err = %v, out = %q", name, err, out)
		}
	}
	gone := map[string]string{"DOLPHIN_URL": "http://127.0.0.1:1", "DOLPHIN_TOKEN": "tok", "DOLPHIN_HOME": t.TempDir()}
	if out, err := runLocal(t, m, gone, "hook", "session-start", "-p", "core"); err != nil || out != "" {
		t.Errorf("hub gone: err = %v, out = %q", err, out)
	}
	// Not set up at all.
	if out, err := runLocal(t, newFakeMachine(t), nil, "hook", "session-start"); err != nil || out != "" {
		t.Errorf("nothing set up: err = %v, out = %q", err, out)
	}
}

func TestSessionStartHookInLocalMode(t *testing.T) {
	m := newFakeMachine(t, "claude")
	m.sys.executable = func() (string, error) { return "/opt/bin/dolphin", nil }
	mustRun(t, m, "init", "--name", "Solo Dev", "--email", "solo@example.com")
	file := filepath.Join(t.TempDir(), "errors.md")
	if err := os.WriteFile(file, []byte("# Errors\n\nReturn 422 for validation errors.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, m, "push", file, "--title", "Errors", "--type", "convention", "--pin")
	mustRun(t, m, "approve", strings.Fields(strings.TrimPrefix(out, "Proposal "))[0])
	mustRun(t, m, "note", "An unverified note that must not be given at the start")

	if out := mustRun(t, m, "connect", "--hooks"); !strings.Contains(out, "Hooks: Claude Code now starts every session") {
		t.Fatalf("connect --hooks = %s", out)
	}
	if _, hooks := claudeHooks(t, m); len(hooks) != 3 || hooks[0][1] != "/opt/bin/dolphin hook session-start" {
		t.Errorf("hooks = %q", hooks)
	}
	out = mustRun(t, m, "hook", "session-start")
	if !strings.Contains(out, "## Errors") || !strings.Contains(out, "Return 422") || strings.Contains(out, "unverified note") {
		t.Errorf("hook output = %s", out)
	}
}
