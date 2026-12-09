package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// system is what connect needs from the machine. Tests replace it.
type system struct {
	home     string
	getenv   func(string) string
	lookPath func(string) (string, error)
	// run executes a program and returns its combined output.
	run func(ctx context.Context, name string, args ...string) (string, error)
	// runInput is run with text for the program to read, for what must
	// not be an argument: other people on the machine can see those.
	runInput func(ctx context.Context, input, name string, args ...string) (string, error)
	hostname func() (string, error)
	// executable is the path agents should start dolphin with.
	executable func() (string, error)
}

func osSystem(getenv func(string) string) *system {
	home, _ := os.UserHomeDir()
	return &system{
		home:     home,
		getenv:   getenv,
		lookPath: exec.LookPath,
		run: func(ctx context.Context, name string, args ...string) (string, error) {
			out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
			return string(out), err
		},
		runInput: func(ctx context.Context, input, name string, args ...string) (string, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdin = strings.NewReader(input)
			out, err := cmd.CombinedOutput()
			return string(out), err
		},
		hostname:   os.Hostname,
		executable: executablePath,
	}
}

// executablePath prefers the path on PATH, such as /opt/homebrew/bin/dolphin,
// which survives upgrades, over the file it points to.
func executablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if onPath, err := exec.LookPath("dolphin"); err == nil {
		a, errA := os.Stat(onPath)
		b, errB := os.Stat(exe)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			return filepath.Abs(onPath)
		}
	}
	return exe, nil
}

// mcpServer is the entry connect writes into an agent's configuration:
// either a hub's URL with a token, or, in local mode, a command the agent
// starts.
type mcpServer struct {
	name, url, token string
	command          string
	args             []string
}

// stdio reports whether the agent starts the server itself.
func (s mcpServer) stdio() bool { return s.command != "" }

// commandLine is the command and its arguments, after "--".
func (s mcpServer) commandLine() []string { return append([]string{"--", s.command}, s.args...) }

func (s mcpServer) authHeader() string { return "Authorization: Bearer " + s.token }

// agentKind knows how to register an MCP server with one AI agent. Each one
// writes to the agent's user-level configuration, never into a repository,
// because the entry holds a token.
type agentKind struct {
	id   string // as typed on the command line
	name string // as shown to people
	// instructions is the file in a repository that the agent reads its
	// instructions from.
	instructions string
	installed    func(*system) bool
	add          func(context.Context, *system, mcpServer) error
	remove       func(context.Context, *system, string) error
	// where tells people where the entry was written.
	where func(*system) string
}

var agentKinds = []agentKind{
	{
		id: "claude", name: "Claude Code", instructions: "CLAUDE.md",
		installed: onPath("claude"),
		add: func(ctx context.Context, s *system, srv mcpServer) error {
			// claude refuses to add a server that exists; remove it first.
			// A failure here is fine: the add below reports any real problem.
			_, _ = s.run(ctx, "claude", "mcp", "remove", "--scope", "user", srv.name)
			if srv.stdio() {
				return runTool(ctx, s, "claude", append([]string{"mcp", "add", "--scope", "user", srv.name}, srv.commandLine()...)...)
			}
			return addClaudeHTTP(ctx, s, srv)
		},
		remove: func(ctx context.Context, s *system, name string) error {
			return runRemove(ctx, s, "claude", "mcp", "remove", "--scope", "user", name)
		},
		where: func(*system) string { return "claude mcp (user scope)" },
	},
	{
		id: "codex", name: "Codex", instructions: "AGENTS.md",
		installed: onPath("codex"),
		add:       addCodex,
		remove: func(ctx context.Context, s *system, name string) error {
			return runRemove(ctx, s, "codex", "mcp", "remove", name)
		},
		where: codexConfig,
	},
	{
		id: "cursor", name: "Cursor", instructions: "AGENTS.md",
		installed: func(s *system) bool {
			if onPath("cursor")(s) {
				return true
			}
			info, err := os.Stat(filepath.Join(s.home, ".cursor"))
			return err == nil && info.IsDir()
		},
		add:    addCursor,
		remove: removeCursor,
		where:  cursorConfig,
	},
	{
		id: "agy", name: "Antigravity", instructions: "AGENTS.md",
		installed: onPath("agy"),
		add: func(ctx context.Context, s *system, srv mcpServer) error {
			// agy adds or updates. Its flags must come before the name.
			if srv.stdio() {
				return runTool(ctx, s, "agy", append([]string{"mcp", "add", srv.name}, srv.commandLine()...)...)
			}
			return addAgyHTTP(ctx, s, srv)
		},
		remove: func(ctx context.Context, s *system, name string) error {
			return runRemove(ctx, s, "agy", "mcp", "remove", name)
		},
		where: func(*system) string { return "agy mcp (CLI and editor)" },
	},
}

// addClaudeHTTP registers a hub with Claude Code. The entry holds the
// token, and an argument of a command can be seen by everyone on the
// machine while it runs, so the entry is given on standard input.
func addClaudeHTTP(ctx context.Context, s *system, srv mcpServer) error {
	entry, err := json.Marshal(map[string]any{
		"type": "http", "url": srv.url, "headers": map[string]string{"Authorization": "Bearer " + srv.token},
	})
	if err != nil {
		return err
	}
	if _, err := s.runInput(ctx, string(entry), "claude", "mcp", "add-json", "--scope", "user", srv.name, "-"); err == nil {
		return nil
	}
	// A Claude Code that does not read the entry from standard input, or
	// that refuses to because the command runs inside one of its
	// sessions: the header as an argument, which every version takes.
	// --header takes several values, so it must come last.
	return runTool(ctx, s, "claude", "mcp", "add", "--scope", "user", "--transport", "http",
		srv.name, srv.url, "--header", srv.authHeader())
}

// agyPlaceholder stands for the token in the command that registers a hub
// with Antigravity, whose arguments everyone on the machine can see.
const agyPlaceholder = "Bearer set-by-dolphin-connect"

// agyServers is where Antigravity keeps its MCP servers.
func agyServers(s *system) string {
	return filepath.Join(s.home, ".gemini", "config", "mcp_config.json")
}

// addAgyHTTP registers a hub with Antigravity. agy takes the header only
// as an argument, so it is given a placeholder, and the token is then
// written into agy's file, which is also closed to other people.
func addAgyHTTP(ctx context.Context, s *system, srv mcpServer) error {
	if err := runTool(ctx, s, "agy", "mcp", "add", "--header", "Authorization: "+agyPlaceholder, srv.name, srv.url); err != nil {
		return err
	}
	if setAgyToken(s, srv) {
		return nil
	}
	// agy's file is not where or what this expects: its own way.
	return runTool(ctx, s, "agy", "mcp", "add", "--header", srv.authHeader(), srv.name, srv.url)
}

// setAgyToken puts the token in place of the placeholder in agy's file,
// and reports whether it did.
func setAgyToken(s *system, srv mcpServer) bool {
	path, err := resolve(agyServers(s))
	if err != nil {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	doc, servers, entry := map[string]jsontext.Value{}, map[string]jsontext.Value{}, map[string]jsontext.Value{}
	headers := map[string]string{}
	if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(doc["mcpServers"], &servers) != nil ||
		json.Unmarshal(servers[srv.name], &entry) != nil || json.Unmarshal(entry["headers"], &headers) != nil ||
		headers["Authorization"] != agyPlaceholder {
		return false
	}
	headers["Authorization"] = "Bearer " + srv.token
	if entry["headers"], err = json.Marshal(headers); err != nil {
		return false
	}
	if servers[srv.name], err = json.Marshal(entry); err != nil {
		return false
	}
	if doc["mcpServers"], err = json.Marshal(servers); err != nil {
		return false
	}
	out, err := json.Marshal(doc, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return false
	}
	return writeFileAtomic(path, append(out, '\n')) == nil
}

func agentIDs() []string {
	ids := make([]string, 0, len(agentKinds))
	for _, k := range agentKinds {
		ids = append(ids, k.id)
	}
	return ids
}

func onPath(program string) func(*system) bool {
	return func(s *system) bool {
		_, err := s.lookPath(program)
		return err == nil
	}
}

// runTool runs an agent's own CLI and turns a failure into an error that
// carries its output.
func runTool(ctx context.Context, s *system, name string, args ...string) error {
	out, err := s.run(ctx, name, args...)
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args[:2], " "), err, strings.TrimSpace(out))
	}
	return nil
}

// runRemove is runTool for a removal, where "not found" is success.
func runRemove(ctx context.Context, s *system, name string, args ...string) error {
	out, err := s.run(ctx, name, args...)
	if err == nil {
		return nil
	}
	low := strings.ToLower(out)
	if strings.Contains(low, "not found") || strings.Contains(low, "no mcp server") {
		return nil
	}
	return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args[:2], " "), err, strings.TrimSpace(out))
}

// --- Codex: ~/.codex/config.toml ---

func codexConfig(s *system) string {
	return filepath.Join(cmp.Or(s.getenv("CODEX_HOME"), filepath.Join(s.home, ".codex")), "config.toml")
}

// addCodex appends a table to Codex's config. Codex's own CLI cannot set a
// static header, but its config can. Codex removes any old entry first, in
// whatever form it has, and then validates the new one; a failure restores
// the file.
func addCodex(ctx context.Context, s *system, srv mcpServer) error {
	if err := runRemove(ctx, s, "codex", "mcp", "remove", srv.name); err != nil {
		return err
	}
	if srv.stdio() {
		// Codex's CLI writes a command entry itself.
		return runTool(ctx, s, "codex", append([]string{"mcp", "add", srv.name}, srv.commandLine()...)...)
	}
	path, err := resolve(codexConfig(s))
	if err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	next := bytes.Clone(old)
	if len(next) > 0 && !bytes.HasSuffix(next, []byte("\n")) {
		next = append(next, '\n')
	}
	next = fmt.Appendf(next, "\n[mcp_servers.%s]\nurl = %s\nhttp_headers = { \"Authorization\" = %s }\n",
		srv.name, tomlString(srv.url), tomlString("Bearer "+srv.token))
	if err := writeFileAtomic(path, next); err != nil {
		return err
	}
	if err := runTool(ctx, s, "codex", "mcp", "get", srv.name); err != nil {
		if old == nil {
			_ = os.Remove(path)
		} else {
			_ = writeFileAtomic(path, old)
		}
		return err
	}
	return nil
}

// tomlString quotes a value as a TOML basic string. Values here are URLs
// and tokens, which never hold control characters.
func tomlString(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

// --- Cursor: ~/.cursor/mcp.json ---

func cursorConfig(s *system) string { return filepath.Join(s.home, ".cursor", "mcp.json") }

type cursorServer struct {
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
}

func addCursor(_ context.Context, s *system, srv mcpServer) error {
	return editCursor(s, func(servers map[string]jsontext.Value) error {
		entry := cursorServer{URL: srv.url, Headers: map[string]string{"Authorization": "Bearer " + srv.token}}
		if srv.stdio() {
			entry = cursorServer{Command: srv.command, Args: srv.args}
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		servers[srv.name] = raw
		return nil
	})
}

func removeCursor(_ context.Context, s *system, name string) error {
	if _, err := os.Stat(cursorConfig(s)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return editCursor(s, func(servers map[string]jsontext.Value) error {
		delete(servers, name)
		return nil
	})
}

// editCursor changes the mcpServers object of Cursor's config and keeps
// everything else as it was.
func editCursor(s *system, change func(map[string]jsontext.Value) error) error {
	path, err := resolve(cursorConfig(s))
	if err != nil {
		return err
	}
	doc := map[string]jsontext.Value{}
	servers := map[string]jsontext.Value{}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case len(bytes.TrimSpace(raw)) > 0:
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		if v, ok := doc["mcpServers"]; ok {
			if err := json.Unmarshal(v, &servers); err != nil {
				return fmt.Errorf("read mcpServers in %s: %w", path, err)
			}
		}
	}
	if err := change(servers); err != nil {
		return err
	}
	enc, err := json.Marshal(servers)
	if err != nil {
		return err
	}
	doc["mcpServers"] = enc
	out, err := json.Marshal(doc, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(out, '\n'))
}

// --- files ---

// resolve follows a symlink, so that a config file managed by a dotfiles
// tool is changed in place instead of being replaced.
func resolve(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, nil
	}
	return real, err
}

// writeFileAtomic replaces a file in one step. The files connect writes
// hold a token, so only their owner may read them.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
