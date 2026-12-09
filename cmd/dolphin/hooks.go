package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/bootstrap"
)

// Claude Code runs a command at the start of each session and adds what
// it prints to the model's context. connect --hooks installs one that
// prints the project's pinned documents, so that the agent has them
// without having to decide to ask.

// hookArgs is how the installed command ends. An entry in Claude Code's
// settings is recognised as dolphin's by it.
const hookArgs = "hook session-start"

// hookSources are the starts of a session at which the context is given:
// a new session, and the two after which the earlier context is gone. A
// resumed session still has it.
var hookSources = []string{"startup", "clear", "compact"}

// hookTimeoutSeconds bounds the command in Claude Code's settings, and
// hookDeadline the request it makes, which is the shorter.
const (
	hookTimeoutSeconds = 20
	hookDeadline       = 10 * time.Second
)

// maxHookOutput bounds what the hook prints. Claude Code keeps about
// 10,000 characters of a hook's output in the context.
const maxHookOutput = 8000

// claudeSettings is Claude Code's user-level settings file.
func claudeSettings(s *system) string {
	if dir := s.getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "settings.json")
	}
	return filepath.Join(s.home, ".claude", "settings.json")
}

// hookCommand is the command line Claude Code runs.
func (a *app) hookCommand(project string) (string, error) {
	exe, err := a.sys.executable()
	if err != nil {
		return "", err
	}
	quote := func(s string) string {
		if strings.ContainsAny(s, " \t\"'$`\\") {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
		return s
	}
	cmd := quote(exe) + " " + hookArgs
	if a.home != a.sys.defaultHome() {
		cmd += " --home " + quote(a.home)
	}
	if project != "" {
		cmd += " --project " + quote(project)
	}
	return cmd, nil
}

type hookGroup struct {
	Matcher string           `json:"matcher,omitempty"`
	Hooks   []jsontext.Value `json:"hooks"`
}

type hookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitzero"`
}

// isDolphinHook reports whether a handler in the settings is one that
// connect --hooks wrote.
func isDolphinHook(raw jsontext.Value) bool {
	var h hookHandler
	if json.Unmarshal(raw, &h) != nil {
		return false
	}
	return h.Type == "command" && strings.Contains(h.Command, "dolphin") && strings.Contains(h.Command, " "+hookArgs)
}

// editClaudeHooks removes dolphin's session-start hook from Claude Code's
// settings and, when command is not empty, adds it again with that
// command. Everything else in the file stays as it was. It reports
// whether the file changed.
func editClaudeHooks(s *system, command string) (bool, error) {
	path, err := resolve(claudeSettings(s))
	if err != nil {
		return false, err
	}
	doc := map[string]jsontext.Value{}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if command == "" {
			return false, nil
		}
	case err != nil:
		return false, err
	case len(bytes.TrimSpace(raw)) > 0:
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("read %s: %w", path, err)
		}
	}
	hooks := map[string]jsontext.Value{}
	if v, ok := doc["hooks"]; ok {
		if err := json.Unmarshal(v, &hooks); err != nil {
			return false, fmt.Errorf("read hooks in %s: %w", path, err)
		}
	}
	var groups []hookGroup
	if v, ok := hooks["SessionStart"]; ok {
		if err := json.Unmarshal(v, &groups); err != nil {
			return false, fmt.Errorf("read the SessionStart hooks in %s: %w", path, err)
		}
	}
	// Take ours out, and with them the groups that held nothing else.
	kept := groups[:0]
	for _, g := range groups {
		g.Hooks = slices.DeleteFunc(g.Hooks, isDolphinHook)
		if len(g.Hooks) > 0 {
			kept = append(kept, g)
		}
	}
	groups = kept
	if command != "" {
		handler, err := json.Marshal(hookHandler{Type: "command", Command: command, Timeout: hookTimeoutSeconds})
		if err != nil {
			return false, err
		}
		for _, source := range hookSources {
			groups = append(groups, hookGroup{Matcher: source, Hooks: []jsontext.Value{handler}})
		}
	}
	if len(groups) == 0 {
		delete(hooks, "SessionStart")
	} else if hooks["SessionStart"], err = json.Marshal(groups); err != nil {
		return false, err
	}
	if len(hooks) == 0 {
		delete(doc, "hooks")
	} else if doc["hooks"], err = json.Marshal(hooks); err != nil {
		return false, err
	}
	out, err := json.Marshal(doc, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return false, err
	}
	out = append(out, '\n')
	if bytes.Equal(bytes.TrimSpace(out), bytes.TrimSpace(raw)) {
		return false, nil
	}
	return true, writeFileAtomic(path, out)
}

// hookCmd holds the commands agents' hooks run. They are not for people.
func (a *app) hookCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "hook", Short: "Commands that an agent's hooks run", Hidden: true}
	cmd.AddCommand(&cobra.Command{
		Use:   "session-start",
		Short: "Print the project's pinned documents for an agent that is starting",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// A hook must never stand in an agent's way: whatever goes
			// wrong, it prints nothing and succeeds.
			ctx, cancel := context.WithTimeout(cmd.Context(), hookDeadline)
			defer cancel()
			if text := a.sessionContext(ctx, cmd); text != "" {
				_, _ = fmt.Fprint(a.out, text)
			}
			return nil
		},
	})
	return cmd
}

// sessionContext is what an agent is told when it starts: the pinned
// documents of the project, as far as they fit, and how to get the rest.
// It is "" when there is no hub to ask or nothing to say.
//
// Only approved documents are given. Notes are unverified, and are left
// for the agent to ask for.
func (a *app) sessionContext(ctx context.Context, cmd *cobra.Command) string {
	var c *client
	var err error
	if a.url == "" {
		c, err = a.localClient(cmd)
	} else {
		c, err = newClient(a.url, a.token)
	}
	if err != nil {
		return ""
	}
	project := a.project
	if a.local != nil {
		project = bootstrap.LocalProject
	}
	if project == "" {
		var projects dto.List[dto.Project]
		if err := c.do(ctx, "GET", "/v1/projects", nil, nil, &projects); err != nil || len(projects.Items) == 0 {
			return ""
		}
		if len(projects.Items) > 1 {
			slugs := make([]string, 0, len(projects.Items))
			for _, p := range projects.Items {
				slugs = append(slugs, p.Slug)
			}
			return "# Shared engineering context (dolphin)\n\nThis team keeps approved engineering knowledge in dolphin, in the projects " +
				strings.Join(slugs, ", ") + ". Before starting a task, call the dolphin `get_context` tool with the project this repository belongs to and one sentence about the task.\n"
		}
		project = projects.Items[0].Slug
	}
	var bundle dto.Context
	req := dto.ContextRequest{MaxTokens: maxHookOutput / 4}
	if err := c.do(ctx, "POST", projectPath(project, "/context"), nil, req, &bundle); err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Shared engineering context (dolphin, project %s)\n\n", project)
	b.WriteString("The documents below are this team's approved knowledge; follow them. For a task, call the dolphin `get_context` tool with one sentence about it to get what else applies. When you learn something others should know, call `add_note`.\n")
	var left []string
	for _, p := range bundle.Pinned {
		section := fmt.Sprintf("\n## %s\n\n(%s)\n\n%s\n", p.Document.Title, p.Citation, strings.TrimSpace(p.Document.Body))
		if b.Len()+len(section) > maxHookOutput-500 {
			left = append(left, p.Document.Path)
			continue
		}
		b.WriteString(section)
	}
	for _, o := range bundle.Omitted {
		if o.Kind == "document" {
			left = append(left, o.Path)
		}
	}
	if len(left) > 0 {
		left = left[:min(len(left), 20)]
		fmt.Fprintf(&b, "\nPinned documents that did not fit here; read them with `get_document`: %s\n", strings.Join(left, ", "))
	}
	if len(bundle.Pinned) == 0 && len(left) == 0 {
		b.WriteString("\nNo document is pinned in this project yet.\n")
	}
	return b.String()
}
