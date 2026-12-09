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

// Several agents run a command at the start of each session and add what
// it prints to the model's context. connect --hooks installs one that
// prints the project's pinned documents, so that the agent has them
// without having to decide to ask. Each agent keeps its hooks in a file
// of its own, and takes the text in a form of its own.

// hookArgs is in every installed command. An entry in an agent's settings
// is recognised as dolphin's by it.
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

// hookCommand is the command line an agent runs. format is the form the
// agent takes the text in; empty for plain text.
func (a *app) hookCommand(project, format string) (string, error) {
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
	if format != "" {
		cmd += " --format " + format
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
	return h.Type == "command" && isDolphinCommand(h.Command)
}

// isDolphinCommand reports whether a command line is the one connect
// --hooks writes.
func isDolphinCommand(command string) bool {
	return strings.Contains(command, "dolphin") && strings.Contains(command, " "+hookArgs)
}

// readHooksFile reads an agent's settings as a JSON object, and resolves
// the file's path. A file that is missing or empty is an empty object;
// missing reports the first.
func readHooksFile(file string) (path string, raw []byte, doc map[string]jsontext.Value, missing bool, err error) {
	if path, err = resolve(file); err != nil {
		return "", nil, nil, false, err
	}
	doc = map[string]jsontext.Value{}
	raw, err = os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return path, nil, doc, true, nil
	case err != nil:
		return "", nil, nil, false, err
	case len(bytes.TrimSpace(raw)) > 0:
		if err := json.Unmarshal(raw, &doc); err != nil {
			return "", nil, nil, false, fmt.Errorf("read %s: %w", path, err)
		}
	}
	return path, raw, doc, false, nil
}

// writeHooksFile writes an agent's settings back, and reports whether
// they changed.
func writeHooksFile(path string, raw []byte, doc map[string]jsontext.Value) (bool, error) {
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

// editEventHooks removes dolphin's session-start hook from settings in
// the form Claude Code and Codex share, and, when command is not empty,
// adds it again with that command. Everything else in the file stays as
// it was. A timeout of 0 writes none. It reports whether the file changed.
func editEventHooks(file, command string, timeout int) (bool, error) {
	path, raw, doc, missing, err := readHooksFile(file)
	if err != nil {
		return false, err
	}
	if missing && command == "" {
		return false, nil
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
		handler, err := json.Marshal(hookHandler{Type: "command", Command: command, Timeout: timeout})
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
	return writeHooksFile(path, raw, doc)
}

// editCursorHooks does the same in Cursor's form: a version, and under
// each event a list of commands.
func editCursorHooks(file, command string) (bool, error) {
	path, raw, doc, missing, err := readHooksFile(file)
	if err != nil {
		return false, err
	}
	if missing && command == "" {
		return false, nil
	}
	hooks := map[string]jsontext.Value{}
	if v, ok := doc["hooks"]; ok {
		if err := json.Unmarshal(v, &hooks); err != nil {
			return false, fmt.Errorf("read hooks in %s: %w", path, err)
		}
	}
	var entries []jsontext.Value
	if v, ok := hooks["sessionStart"]; ok {
		if err := json.Unmarshal(v, &entries); err != nil {
			return false, fmt.Errorf("read the sessionStart hooks in %s: %w", path, err)
		}
	}
	entries = slices.DeleteFunc(entries, func(raw jsontext.Value) bool {
		var h hookHandler
		return json.Unmarshal(raw, &h) == nil && isDolphinCommand(h.Command)
	})
	if command != "" {
		entry, err := json.Marshal(map[string]string{"command": command})
		if err != nil {
			return false, err
		}
		entries = append(entries, entry)
		if _, ok := doc["version"]; !ok {
			doc["version"] = jsontext.Value("1")
		}
	}
	if len(entries) == 0 {
		delete(hooks, "sessionStart")
	} else if hooks["sessionStart"], err = json.Marshal(entries); err != nil {
		return false, err
	}
	if len(hooks) == 0 && command == "" {
		delete(doc, "hooks")
	} else if doc["hooks"], err = json.Marshal(hooks); err != nil {
		return false, err
	}
	return writeHooksFile(path, raw, doc)
}

// agyHookName is the name dolphin's hook has in Antigravity's settings,
// where every hook has one.
const agyHookName = "dolphin"

// editAgyHooks does the same in Antigravity's form: hooks by name, each
// with its events.
func editAgyHooks(file, command string) (bool, error) {
	path, raw, doc, missing, err := readHooksFile(file)
	if err != nil {
		return false, err
	}
	if missing && command == "" {
		return false, nil
	}
	delete(doc, agyHookName)
	if command != "" {
		doc[agyHookName], err = json.Marshal(map[string][]hookHandler{
			// No timeout is written: the command stops by itself after
			// hookDeadline, well within Antigravity's own limit.
			"SessionStart": {{Type: "command", Command: command}},
		})
		if err != nil {
			return false, err
		}
	}
	return writeHooksFile(path, raw, doc)
}

// hookTarget is an agent that runs a command when a session starts.
type hookTarget struct {
	// file is where the agent keeps its hooks.
	file func(*system) string
	// edit removes dolphin's hook from the file and, when command is not
	// empty, adds it. It reports whether the file changed.
	edit func(file, command string) (bool, error)
	// format is the form the agent takes the text in; empty for plain text.
	format string
	// note is what the person should know after the hook is added.
	note string
}

// hookTargets are the agents connect --hooks knows, by agent id.
var hookTargets = map[string]hookTarget{
	"claude": {
		file: claudeSettings,
		edit: func(file, command string) (bool, error) { return editEventHooks(file, command, hookTimeoutSeconds) },
	},
	"codex": {
		file: func(s *system) string { return filepath.Join(filepath.Dir(codexConfig(s)), "hooks.json") },
		// Codex names no field for a timeout that this was checked against;
		// the command stops by itself after hookDeadline.
		edit: func(file, command string) (bool, error) { return editEventHooks(file, command, 0) },
		note: "Codex runs a new hook only once you have trusted it: start Codex and run /hooks.",
	},
	"cursor": {
		file:   func(s *system) string { return filepath.Join(s.home, ".cursor", "hooks.json") },
		edit:   editCursorHooks,
		format: "cursor",
		note:   "Some versions of Cursor do not pass a session-start hook's text to the model: ask a new chat what the pinned documents say.",
	},
	"agy": {
		file:   func(s *system) string { return filepath.Join(s.home, ".gemini", "config", "hooks.json") },
		edit:   editAgyHooks,
		format: "agy",
	},
}

// hookCmd holds the commands agents' hooks run. They are not for people.
func (a *app) hookCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "hook", Short: "Commands that an agent's hooks run", Hidden: true}
	var format string
	start := &cobra.Command{
		Use:   "session-start",
		Short: "Print the project's pinned documents for an agent that is starting",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// A hook must never stand in an agent's way: whatever goes
			// wrong, it prints nothing and succeeds.
			ctx, cancel := context.WithTimeout(cmd.Context(), hookDeadline)
			defer cancel()
			if text := a.sessionContext(ctx, cmd); text != "" {
				_, _ = fmt.Fprint(a.out, hookOutput(format, text))
			}
			return nil
		},
	}
	start.Flags().StringVar(&format, "format", "", "the form the agent takes the text in: cursor or agy; plain text otherwise")
	cmd.AddCommand(start)
	return cmd
}

// hookOutput puts the text in the form an agent's session-start hook
// must print it in. Claude Code and Codex take it as it is.
func hookOutput(format, text string) string {
	var v any
	switch format {
	case "cursor":
		v = map[string]string{"additional_context": text}
	case "agy":
		v = map[string]any{"injectSteps": []any{map[string]any{"systemMessage": map[string]string{"systemMessage": text}}}}
	default:
		return text
	}
	out, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(out) + "\n"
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
