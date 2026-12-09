package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

// fakeMachine has the given agent programs installed and a home directory
// of its own. It records every agent command run.
type fakeMachine struct {
	sys      *system
	commands []string
	// inputs is what the commands run with input were given to read.
	inputs []string
	// agyFile makes "agy mcp add" write Antigravity's file, as agy does.
	agyFile bool
	// fail makes a command, matched by its first three words, fail.
	fail map[string]string
	// reply gives the output of a command that contains the key.
	reply map[string]string
}

func newFakeMachine(t *testing.T, programs ...string) *fakeMachine {
	t.Helper()
	m := &fakeMachine{fail: map[string]string{}}
	m.sys = &system{
		home:   t.TempDir(),
		getenv: func(string) string { return "" },
		lookPath: func(p string) (string, error) {
			if slices.Contains(programs, p) {
				return "/usr/bin/" + p, nil
			}
			return "", errors.New("not found")
		},
		run: func(_ context.Context, name string, args ...string) (string, error) {
			line := strings.Join(append([]string{name}, args...), " ")
			m.commands = append(m.commands, line)
			if m.agyFile && strings.HasPrefix(line, "agy mcp add --header") {
				header := strings.TrimPrefix(args[3], "Authorization: ")
				m.write(t, ".gemini/config/mcp_config.json", `{"mcpServers": {"other": {"serverUrl": "https://o.test"}, "`+args[4]+
					`": {"disabled": false, "headers": {"Authorization": "`+header+`"}, "serverUrl": "`+args[5]+`"}}}`)
			}
			key := strings.Join(append([]string{name}, args[:min(2, len(args))]...), " ")
			if out, ok := m.fail[key]; ok {
				return out, errors.New("exit status 1")
			}
			for k, out := range m.reply {
				if strings.Contains(line, k) {
					return out, nil
				}
			}
			return "", nil
		},
		hostname: func() (string, error) { return "mbp.local", nil },
	}
	m.sys.runInput = func(ctx context.Context, input, name string, args ...string) (string, error) {
		m.inputs = append(m.inputs, input)
		return m.sys.run(ctx, name, args...)
	}
	return m
}

func (m *fakeMachine) file(t *testing.T, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(m.sys.home, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (m *fakeMachine) write(t *testing.T, rel, content string) {
	t.Helper()
	path := filepath.Join(m.sys.home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestConnectConfiguresEveryAgentFound(t *testing.T) {
	m := newFakeMachine(t, "claude", "codex", "agy")
	m.agyFile = true
	m.write(t, ".cursor/mcp.json", `{"mcpServers": {"other": {"url": "https://x/mcp"}}, "theme": "dark"}`)
	m.write(t, ".codex/config.toml", `model = "gpt"`)
	hub := &fakeHub{t: t, tokens: []dto.Token{
		{ID: "old", Kind: "agent", Label: "mbp claude"},
		{ID: "mine", Kind: "human", Label: "mbp claude"},
		{ID: "elsewhere", Kind: "agent", Label: "desktop claude"},
	}}
	// DOLPHIN_PROJECT is a default for other commands; it must not limit
	// the agent tokens.
	env := map[string]string{"DOLPHIN_TOKEN": "tok", "DOLPHIN_PROJECT": "core"}
	out, err := runWith(t, hub, env, m.sys, "connect")
	if err != nil {
		t.Fatalf("connect: %v\n%s", err, out)
	}
	for _, want := range []string{"Claude Code", "Codex", "Cursor", "Antigravity", "connected", "Restart agents"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "dph_secret") {
		t.Error("output shows a token secret")
	}

	// One agent token per agent, for all projects.
	var issued []dto.IssueTokenRequest
	for i, r := range hub.requests {
		if r == "POST /v1/tokens" {
			var req dto.IssueTokenRequest
			if err := json.Unmarshal([]byte(hub.bodies[i]), &req); err != nil {
				t.Fatal(err)
			}
			issued = append(issued, req)
		}
	}
	labels := make([]string, 0, len(issued))
	for _, req := range issued {
		if req.Kind != "agent" || req.Project != "" || req.ExpiresInDays != defaultConnectDays {
			t.Errorf("issued %+v", req)
		}
		labels = append(labels, req.Label)
	}
	if strings.Join(labels, ",") != "mbp claude,mbp codex,mbp cursor,mbp agy" {
		t.Errorf("labels = %q", labels)
	}

	// The previous agent token for this machine's Claude Code is revoked;
	// the human token and other machines' tokens are not.
	revoked := map[string]bool{}
	for _, tok := range hub.tokens {
		revoked[tok.ID] = tok.RevokedAt != nil
	}
	if !revoked["old"] || revoked["mine"] || revoked["elsewhere"] || revoked["t4"] {
		t.Errorf("revoked = %v", revoked)
	}

	// Agent CLIs: no token is an argument, which other people on the
	// machine could see. claude reads its entry; agy gets a placeholder.
	wantCommands := []string{
		"claude mcp remove --scope user dolphin",
		"claude mcp add-json --scope user dolphin -",
		"codex mcp remove dolphin",
		"codex mcp get dolphin",
		"agy mcp add --header Authorization: Bearer set-by-dolphin-connect dolphin " + hubURL(t, out),
	}
	if strings.Join(m.commands, "\n") != strings.Join(wantCommands, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(m.commands, "\n"), strings.Join(wantCommands, "\n"))
	}
	if strings.Contains(strings.Join(m.commands, "\n"), "dph_") {
		t.Errorf("a token on a command line:\n%s", strings.Join(m.commands, "\n"))
	}
	if len(m.inputs) != 1 || !strings.Contains(m.inputs[0], `"Authorization":"Bearer dph_secret4"`) || !strings.Contains(m.inputs[0], `"type":"http"`) {
		t.Errorf("claude was given %q", m.inputs)
	}
	// Antigravity: the token is in its file, which is closed to others, and its other servers stay.
	agy := m.file(t, ".gemini/config/mcp_config.json")
	if !strings.Contains(agy, `"Authorization": "Bearer dph_secret7"`) || strings.Contains(agy, "set-by-dolphin-connect") || !strings.Contains(agy, "https://o.test") {
		t.Errorf("antigravity's file:\n%s", agy)
	}
	if info, err := os.Stat(filepath.Join(m.sys.home, ".gemini/config/mcp_config.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("antigravity's file mode: %v, %v", info.Mode().Perm(), err)
	}

	// Codex: the old settings stay, the server is appended.
	codex := m.file(t, ".codex/config.toml")
	if !strings.HasPrefix(codex, "model = \"gpt\"\n\n[mcp_servers.dolphin]\n") ||
		!strings.Contains(codex, `http_headers = { "Authorization" = "Bearer dph_secret5" }`) {
		t.Errorf("codex config:\n%s", codex)
	}

	// Cursor: other servers and settings stay.
	var cursor struct {
		MCPServers map[string]cursorServer `json:"mcpServers"`
		Theme      string                  `json:"theme"`
	}
	if err := json.Unmarshal([]byte(m.file(t, ".cursor/mcp.json")), &cursor); err != nil {
		t.Fatal(err)
	}
	if cursor.Theme != "dark" || cursor.MCPServers["other"].URL != "https://x/mcp" ||
		cursor.MCPServers["dolphin"].Headers["Authorization"] != "Bearer dph_secret6" {
		t.Errorf("cursor config = %+v", cursor)
	}
	for _, rel := range []string{".cursor/mcp.json", ".codex/config.toml"} {
		info, err := os.Stat(filepath.Join(m.sys.home, rel))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, %v; want 0600, as it holds a token", rel, info.Mode().Perm(), err)
		}
	}
}

// hubURL returns the MCP URL connect printed.
func hubURL(t *testing.T, out string) string {
	t.Helper()
	_, after, ok := strings.Cut(out, "get_context on ")
	if !ok {
		t.Fatalf("no URL in output:\n%s", out)
	}
	return strings.TrimSuffix(strings.TrimSpace(after), ".")
}

func TestConnectRollsBackAFailedAgent(t *testing.T) {
	m := newFakeMachine(t, "codex", "agy")
	m.write(t, ".codex/config.toml", "model = \"gpt\"\n")
	m.fail["codex mcp get"] = "Error: invalid config"
	hub := &fakeHub{t: t, tokens: []dto.Token{{ID: "old", Kind: "agent", Label: "mbp codex"}}}
	out, err := runWith(t, hub, map[string]string{"DOLPHIN_TOKEN": "tok"}, m.sys, "connect", "-p", "core")
	if err == nil || !strings.Contains(err.Error(), "Codex: codex mcp get: exit status 1: Error: invalid config") {
		t.Fatalf("err = %v", err)
	}
	if codex := m.file(t, ".codex/config.toml"); codex != "model = \"gpt\"\n" {
		t.Errorf("codex config not restored:\n%s", codex)
	}
	state := map[string]bool{}
	for _, tok := range hub.tokens {
		state[tok.ID] = tok.RevokedAt != nil
	}
	// Codex's new token is revoked and its old one kept; Antigravity, which
	// worked, is connected.
	if !state["t2"] || state["old"] || state["t3"] {
		t.Errorf("revoked = %v", state)
	}
	if !strings.Contains(out, "Antigravity  connected") || !strings.Contains(out, "Codex        failed") {
		t.Errorf("output:\n%s", out)
	}
	if !strings.Contains(hub.bodies[2], `"project":"core"`) {
		t.Errorf("-p did not limit the token: %s", hub.bodies[2])
	}
}

func TestConnectRefusals(t *testing.T) {
	tests := []struct {
		name     string
		programs []string
		meKind   string
		args     []string
		want     string
	}{
		{"agent token", []string{"codex"}, "agent", []string{"connect"}, "needs your human token"},
		{"nothing installed", nil, "", []string{"connect"}, "found none of Claude Code"},
		{"unknown agent", []string{"codex"}, "", []string{"connect", "vim"}, `unknown agent "vim"`},
		{"not installed", []string{"codex"}, "", []string{"connect", "claude"}, `Claude Code is not installed here: "claude"`},
		{"bad name", []string{"codex"}, "", []string{"connect", "--name", "a b"}, "may hold only letters"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newFakeMachine(t, tt.programs...)
			hub := &fakeHub{t: t, meKind: tt.meKind}
			_, err := runWith(t, hub, map[string]string{"DOLPHIN_TOKEN": "tok"}, m.sys, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if slices.Contains(hub.requests, "POST /v1/tokens") || len(m.commands) > 0 {
				t.Errorf("changed something: %v %v", hub.requests, m.commands)
			}
		})
	}
}

func TestConnectDryRunChangesNothing(t *testing.T) {
	m := newFakeMachine(t, "claude", "codex")
	hub := &fakeHub{t: t}
	out, err := runWith(t, hub, map[string]string{"DOLPHIN_TOKEN": "tok"}, m.sys, "connect", "--dry-run", "--instructions")
	if err != nil {
		t.Fatal(err)
	}
	if len(hub.requests) > 0 || len(m.commands) > 0 {
		t.Errorf("dry run changed something: %v %v", hub.requests, m.commands)
	}
	for _, want := range []string{"mbp claude", "mbp codex", "AGENTS.md and CLAUDE.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestDisconnect(t *testing.T) {
	m := newFakeMachine(t, "claude")
	m.write(t, ".cursor/mcp.json", `{"mcpServers": {"dolphin": {"url": "u"}, "other": {"url": "o"}}}`)
	m.fail["claude mcp remove"] = `No MCP server named "dolphin" in user scope`
	hub := &fakeHub{t: t, tokens: []dto.Token{
		{ID: "a", Kind: "agent", Label: "mbp claude"},
		{ID: "b", Kind: "agent", Label: "mbp cursor"},
		{ID: "c", Kind: "agent", Label: "mbp codex"},
	}}
	out, err := runWith(t, hub, map[string]string{"DOLPHIN_TOKEN": "tok"}, m.sys, "disconnect")
	if err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if !strings.Contains(out, `Claude Code: removed "dolphin", revoked 1 token(s)`) {
		t.Errorf("output:\n%s", out)
	}
	if got := m.file(t, ".cursor/mcp.json"); strings.Contains(got, `"dolphin"`) || !strings.Contains(got, `"other"`) {
		t.Errorf("cursor config:\n%s", got)
	}
	if hub.tokens[0].RevokedAt == nil || hub.tokens[1].RevokedAt == nil || hub.tokens[2].RevokedAt != nil {
		t.Errorf("tokens = %+v", hub.tokens)
	}
}

func TestInstructionsAreAddedOnce(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("AGENTS.md", []byte("# Repo rules\n\nUse tabs.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := upsertInstructions("AGENTS.md"); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile("AGENTS.md")
	got := string(raw)
	if !strings.HasPrefix(got, "# Repo rules\n\nUse tabs.\n\n"+instructionsBegin) || strings.Count(got, instructionsBegin) != 1 ||
		!strings.HasSuffix(got, instructionsEnd+"\n") {
		t.Errorf("AGENTS.md:\n%s", got)
	}
	changed, err := upsertInstructions("AGENTS.md")
	if err != nil || changed {
		t.Errorf("third run changed = %t, %v", changed, err)
	}
	if err := os.WriteFile("CLAUDE.md", []byte(instructionsBegin+"\nold"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := upsertInstructions("CLAUDE.md"); err == nil {
		t.Error("an unclosed block was overwritten")
	}
}

// The instructions connect writes are the ones the documentation shows.
func TestInstructionsMatchTheDocs(t *testing.T) {
	const page = "../../site/src/content/docs/agents/instructions.mdx"
	raw, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), agentInstructions) {
		t.Errorf("%s and agentInstructions in connect.go differ; keep them the same", page)
	}
}

// An agent that cannot take the token off the command line still gets
// connected, the way it was before.
func TestConnectFallsBackToArguments(t *testing.T) {
	m := newFakeMachine(t, "claude", "agy")
	// This claude does not read an entry from standard input, and this agy keeps no file where expected.
	m.fail["claude mcp add-json"] = "Reading the JSON from stdin is refused"
	hub := &fakeHub{t: t}
	out, err := runWith(t, hub, map[string]string{"DOLPHIN_TOKEN": "tok"}, m.sys, "connect")
	if err != nil {
		t.Fatalf("connect: %v\n%s", err, out)
	}
	got := strings.Join(m.commands, "\n")
	for _, want := range []string{
		"claude mcp add-json --scope user dolphin -",
		"claude mcp add --scope user --transport http dolphin " + hubURL(t, out) + " --header Authorization: Bearer dph_",
		"agy mcp add --header Authorization: Bearer set-by-dolphin-connect dolphin ",
		"agy mcp add --header Authorization: Bearer dph_",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("commands lack %q:\n%s", want, got)
		}
	}
}
