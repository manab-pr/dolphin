package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

const (
	defaultServerName  = "dolphin"
	defaultConnectDays = 90
	// agentTimeout bounds each call to an agent's CLI.
	agentTimeout = 2 * time.Minute
)

var serverNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (a *app) connectCmd() *cobra.Command {
	var (
		name         string
		days         int
		instructions bool
		hooks        bool
		dryRun       bool
	)
	cmd := &cobra.Command{
		Use:   "connect [agent...]",
		Short: "Connect your AI agents to the hub",
		Long: `connect gives each agent its own agent token and adds the hub to the
agent's user-level configuration. With no agent named, it connects every
supported agent it finds on this machine: ` + strings.Join(agentIDs(), ", ") + `.

The tokens can use all your projects. Give -p to limit them to one.

Running it again replaces the token: the new one is issued and the one from
the previous run is revoked. Agents that are running must be restarted.

The token is written only to configuration in your home directory, never
into a repository.

With --hooks, Claude Code also gets the project's pinned documents at the
start of every session, without having to ask: connect adds a hook to its
settings that runs dolphin, with your own login. Other agents have no such
hook; for them, use --instructions. disconnect removes it.`,
		Example: `  dolphin connect                      # every agent found here
  dolphin connect claude codex -p core # only these, limited to project core
  dolphin connect --instructions       # also add the instructions to AGENTS.md / CLAUDE.md here
  dolphin connect claude --hooks -p core  # Claude Code starts every session with core's pinned documents`,
		GroupID:   groupSetup,
		ValidArgs: agentIDs(),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !serverNamePattern.MatchString(name) {
				return fmt.Errorf(errmsg.ServerNameInvalid, name)
			}
			if days < 0 || days > maxTokenDays {
				return fmt.Errorf(errmsg.DaysRange, maxTokenDays)
			}
			targets, err := a.targets(args)
			if err != nil {
				return err
			}
			// A project from DOLPHIN_PROJECT is only a default for other
			// commands; tokens are limited only when -p is given here.
			var project string
			if cmd.Flags().Changed("project") {
				project = a.project
			}
			if a.local != nil {
				if err := a.connectLocal(cmd, targets, name, instructions, dryRun); err != nil {
					return err
				}
				return a.connectHooks(targets, "", hooks, dryRun)
			}
			srv := mcpServer{name: name, url: strings.TrimRight(a.url, "/") + "/mcp"}
			if dryRun {
				if err := a.planConnect(targets, srv, project, instructions); err != nil {
					return err
				}
				return a.connectHooks(targets, project, hooks, true)
			}
			if err := a.requireHumanToken(cmd.Context()); err != nil {
				return err
			}
			existing, err := a.myTokens(cmd.Context())
			if err != nil {
				return err
			}
			var failed []error
			rows := make([][]string, 0, len(targets))
			for _, k := range targets {
				where, err := a.connectOne(cmd.Context(), k, srv, project, days, existing)
				if err != nil {
					failed = append(failed, fmt.Errorf("%s: %w", k.name, err))
					rows = append(rows, []string{k.name, "failed", ""})
					continue
				}
				rows = append(rows, []string{k.name, "connected", where})
			}
			if err := a.table([]string{"AGENT", "RESULT", "CONFIGURATION"}, rows); err != nil {
				return err
			}
			if instructions {
				if err := a.writeInstructions(targets); err != nil {
					failed = append(failed, err)
				}
			}
			if len(failed) < len(targets) {
				if err := a.printf("\nRestart agents that are running. Each one can now call get_context on %s.\n", srv.url); err != nil {
					return err
				}
			}
			if err := a.connectHooks(targets, project, hooks, false); err != nil {
				failed = append(failed, err)
			}
			return errors.Join(failed...)
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", defaultServerName, "the server's name in the agents' configuration")
	f.IntVar(&days, "days", defaultConnectDays, "token lifetime in days; 0 means no expiry")
	f.BoolVar(&instructions, "instructions", false, "also add instructions for the agents to AGENTS.md / CLAUDE.md in this directory")
	f.BoolVar(&hooks, "hooks", false, "also make the agents start every session with the project's pinned documents")
	f.BoolVar(&dryRun, "dry-run", false, "show what would change, and change nothing")
	return cmd
}

// connectHooks installs the session-start hook when --hooks asks for it,
// for the agents among targets that have one.
func (a *app) connectHooks(targets []agentKind, project string, hooks, dryRun bool) error {
	if !hooks {
		return nil
	}
	var failed []error
	for _, k := range targets {
		t, ok := hookTargets[k.id]
		if !ok {
			continue
		}
		command, err := a.hookCommand(project, t.format)
		if err != nil {
			return err
		}
		file := t.file(a.sys)
		if dryRun {
			if err := a.printf("A hook would be added to %s, run at the start of every %s session:\n  %s\n", file, k.name, command); err != nil {
				return err
			}
			continue
		}
		if _, err := t.edit(file, command); err != nil {
			failed = append(failed, fmt.Errorf("hooks of %s: %w", k.name, err))
			continue
		}
		if err := a.printf("Hooks: %s now starts every session with the pinned documents (%s).\n", k.name, file); err != nil {
			return err
		}
		if t.note != "" {
			if err := a.printf("  %s\n", t.note); err != nil {
				return err
			}
		}
	}
	return errors.Join(failed...)
}

func (a *app) disconnectCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "disconnect [agent...]",
		Short: "Remove the hub from your AI agents and revoke their tokens",
		Long: `disconnect removes the hub from each agent's configuration and revokes
the tokens connect issued for it on this machine. With no agent named, it
disconnects every supported agent it finds.`,
		GroupID:   groupSetup,
		ValidArgs: agentIDs(),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !serverNamePattern.MatchString(name) {
				return fmt.Errorf(errmsg.ServerNameInvalid, name)
			}
			targets, err := a.targets(args)
			if err != nil {
				return err
			}
			var existing []dto.Token
			if a.local == nil {
				if existing, err = a.myTokens(cmd.Context()); err != nil {
					return err
				}
			}
			var failed []error
			for _, k := range targets {
				if t, ok := hookTargets[k.id]; ok {
					// Whatever else fails, the hook must not stay behind
					// and run for an agent that is no longer connected.
					changed, err := t.edit(t.file(a.sys), "")
					if err != nil {
						failed = append(failed, fmt.Errorf("%s hooks: %w", k.name, err))
					} else if changed {
						if err := a.printf("%s: removed the session-start hook\n", k.name); err != nil {
							return err
						}
					}
				}
				ctx, cancel := context.WithTimeout(cmd.Context(), agentTimeout)
				err := k.remove(ctx, a.sys, name)
				cancel()
				if err != nil {
					failed = append(failed, fmt.Errorf("%s: %w", k.name, err))
					continue
				}
				if a.local != nil {
					if _, err := a.local.ForgetLocalAgent(cmd.Context(), k.id); err != nil {
						failed = append(failed, fmt.Errorf("%s: %w", k.name, err))
						continue
					}
					if err := a.printf("%s: removed %q\n", k.name, name); err != nil {
						return err
					}
					continue
				}
				revoked, err := a.revokeLabelled(cmd.Context(), existing, a.tokenLabel(k, name), "")
				if err != nil {
					failed = append(failed, fmt.Errorf("%s: %w", k.name, err))
					continue
				}
				if err := a.printf("%s: removed %q, revoked %d token(s)\n", k.name, name, revoked); err != nil {
					return err
				}
			}
			return errors.Join(failed...)
		},
	}
	cmd.Flags().StringVar(&name, "name", defaultServerName, "the server's name in the agents' configuration")
	return cmd
}

// connectLocal adds local mode to each agent: the agent starts
// `dolphin mcp` itself, with a token of its own that the local store keeps.
func (a *app) connectLocal(cmd *cobra.Command, targets []agentKind, name string, instructions, dryRun bool) error {
	if cmd.Flags().Changed("project") {
		return errors.New(errmsg.LocalOneProject)
	}
	exe, err := a.sys.executable()
	if err != nil {
		return err
	}
	server := func(k agentKind) mcpServer {
		args := []string{"mcp", "--agent", k.id}
		// Agents started from a desktop do not see the shell's
		// environment, so a custom directory is passed explicitly.
		if a.home != a.sys.defaultHome() {
			args = append(args, "--home", a.home)
		}
		return mcpServer{name: name, command: exe, args: args}
	}
	if dryRun {
		rows := make([][]string, 0, len(targets))
		for _, k := range targets {
			srv := server(k)
			rows = append(rows, []string{k.name, k.where(a.sys), strings.Join(append([]string{srv.command}, srv.args...), " ")})
		}
		if err := a.printf("Would connect to the local store in %s, as server %q:\n", a.home, name); err != nil {
			return err
		}
		if err := a.table([]string{"AGENT", "CONFIGURATION", "COMMAND"}, rows); err != nil {
			return err
		}
		if instructions {
			return a.printf("Instructions would be added to %s.\n", strings.Join(instructionFiles(targets), " and "))
		}
		return nil
	}
	var failed []error
	rows := make([][]string, 0, len(targets))
	for _, k := range targets {
		// The token is issued now, so that the agent's first start does
		// not wait for it.
		_, err := a.local.LocalAgentToken(cmd.Context(), k.id)
		if err == nil {
			ctx, cancel := context.WithTimeout(cmd.Context(), agentTimeout)
			err = k.add(ctx, a.sys, server(k))
			cancel()
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", k.name, err))
			rows = append(rows, []string{k.name, "failed", ""})
			continue
		}
		rows = append(rows, []string{k.name, "connected", k.where(a.sys)})
	}
	if err := a.table([]string{"AGENT", "RESULT", "CONFIGURATION"}, rows); err != nil {
		return err
	}
	if instructions {
		if err := a.writeInstructions(targets); err != nil {
			failed = append(failed, err)
		}
	}
	if len(failed) < len(targets) {
		if err := a.printf("\nRestart agents that are running. They share the local store in %s.\n", a.home); err != nil {
			return err
		}
	}
	return errors.Join(failed...)
}

// targets resolves the agents named on the command line, or finds the
// installed ones when none is named.
func (a *app) targets(args []string) ([]agentKind, error) {
	if len(args) == 0 {
		var found []agentKind
		for _, k := range agentKinds {
			if k.installed(a.sys) {
				found = append(found, k)
			}
		}
		if len(found) == 0 {
			return nil, errors.New(errmsg.NoAgentsFound)
		}
		return found, nil
	}
	var out []agentKind
	for _, id := range args {
		i := slices.IndexFunc(agentKinds, func(k agentKind) bool { return k.id == id })
		if i < 0 {
			return nil, fmt.Errorf(errmsg.AgentUnknown, id, strings.Join(agentIDs(), ", "))
		}
		k := agentKinds[i]
		if !k.installed(a.sys) {
			return nil, fmt.Errorf(errmsg.AgentNotInstalled, k.name, k.id)
		}
		if !slices.ContainsFunc(out, func(o agentKind) bool { return o.id == k.id }) {
			out = append(out, k)
		}
	}
	return out, nil
}

// connectOne issues a token for one agent, writes its configuration and
// then revokes the token the previous connect issued. If the configuration
// cannot be written, the new token is revoked and the old one kept.
func (a *app) connectOne(ctx context.Context, k agentKind, srv mcpServer, project string, days int, existing []dto.Token) (string, error) {
	label := a.tokenLabel(k, srv.name)
	var tok dto.Token
	req := dto.IssueTokenRequest{Kind: "agent", Label: label, Project: project, ExpiresInDays: days}
	if err := a.client.do(ctx, "POST", "/v1/tokens", nil, req, &tok); err != nil {
		return "", err
	}
	srv.token = tok.Secret
	actx, cancel := context.WithTimeout(ctx, agentTimeout)
	err := k.add(actx, a.sys, srv)
	cancel()
	if err != nil {
		if rerr := a.revoke(ctx, tok.ID); rerr != nil {
			err = errors.Join(err, fmt.Errorf(errmsg.TokenLeftActive, tok.ID, rerr))
		}
		return "", err
	}
	if _, err := a.revokeLabelled(ctx, existing, label, tok.ID); err != nil {
		return "", err
	}
	return k.where(a.sys), nil
}

// tokenLabel names the token connect issues for an agent on this machine.
// connect finds the previous token by this label.
func (a *app) tokenLabel(k agentKind, server string) string {
	label := a.machine() + " " + k.id
	if server != defaultServerName {
		label += " " + server
	}
	return label
}

// machine names this machine in token labels: its host name, without a
// domain.
func (a *app) machine() string {
	host, err := a.sys.hostname()
	if err != nil || host == "" {
		host = "unknown-host"
	}
	host, _, _ = strings.Cut(host, ".")
	return host
}

func (a *app) requireHumanToken(ctx context.Context) error {
	var me dto.Me
	if err := a.client.do(ctx, "GET", "/v1/me", nil, nil, &me); err != nil {
		return err
	}
	if me.Token.Kind != "human" {
		return errors.New(errmsg.ConnectNeedsHuman)
	}
	return nil
}

func (a *app) myTokens(ctx context.Context) ([]dto.Token, error) {
	var res dto.List[dto.Token]
	if err := a.client.do(ctx, "GET", "/v1/tokens", nil, nil, &res); err != nil {
		return nil, err
	}
	return res.Items, nil
}

// revokeLabelled revokes the active agent tokens with a label, except one.
func (a *app) revokeLabelled(ctx context.Context, tokens []dto.Token, label, keep string) (int, error) {
	n := 0
	for _, t := range tokens {
		if t.Kind != "agent" || t.Label != label || t.ID == keep || t.RevokedAt != nil {
			continue
		}
		if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
			continue
		}
		if err := a.revoke(ctx, t.ID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (a *app) revoke(ctx context.Context, id string) error {
	return a.client.do(ctx, "DELETE", "/v1/tokens/"+url.PathEscape(id), nil, nil, nil)
}

func (a *app) planConnect(targets []agentKind, srv mcpServer, project string, instructions bool) error {
	scope := "all your projects"
	if project != "" {
		scope = "project " + project
	}
	if err := a.printf("Would connect to %s, as server %q:\n", srv.url, srv.name); err != nil {
		return err
	}
	rows := make([][]string, 0, len(targets))
	for _, k := range targets {
		rows = append(rows, []string{k.name, k.where(a.sys), a.tokenLabel(k, srv.name)})
	}
	if err := a.table([]string{"AGENT", "CONFIGURATION", "NEW TOKEN LABEL"}, rows); err != nil {
		return err
	}
	if err := a.printf("Tokens would be agent tokens for %s; tokens from an earlier connect would be revoked.\n", scope); err != nil {
		return err
	}
	if instructions {
		return a.printf("Instructions would be added to %s.\n", strings.Join(instructionFiles(targets), " and "))
	}
	return nil
}

// --- instructions in the repository ---

const (
	instructionsBegin = "<!-- dolphin:begin -->"
	instructionsEnd   = "<!-- dolphin:end -->"
)

// agentInstructions tells an agent when to use the hub's tools. It matches
// the documentation site's agents/instructions page.
const agentInstructions = `## Shared engineering context (dolphin MCP server)

- Before starting any task, call ` + "`get_context`" + ` with a one-sentence description of the task. Follow the approved documents it returns; cite them by their citation when you rely on them.
- Approved documents are canonical. Notes are unverified: check them before relying on them. If they conflict, approved documents win.
- When you learn something other developers' agents should know (a gotcha, a fact about a system, a decision made in this conversation), call ` + "`add_note`" + ` with one short, self-contained fact.
- When an approved document is wrong or missing, call ` + "`propose_change`" + `. For an update, read the document with ` + "`get_document`" + ` first and pass its ` + "`version`" + ` as ` + "`base_version`" + `. Tell the user that a human must approve it.
- Never put secrets, credentials or customer data in notes or proposals.
`

func instructionFiles(targets []agentKind) []string {
	var files []string
	for _, k := range targets {
		if !slices.Contains(files, k.instructions) {
			files = append(files, k.instructions)
		}
	}
	slices.Sort(files)
	return files
}

// writeInstructions adds the instructions to each file the agents read, in
// the current directory. It replaces the block an earlier run added and
// leaves the rest of the file alone.
func (a *app) writeInstructions(targets []agentKind) error {
	var errs []error
	for _, file := range instructionFiles(targets) {
		changed, err := upsertInstructions(file)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", file, err))
			continue
		}
		verb := "Up to date"
		if changed {
			verb = "Wrote"
		}
		if err := a.printf("%s: instructions in %s\n", verb, file); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func upsertInstructions(path string) (bool, error) {
	block := instructionsBegin + "\n" + agentInstructions + instructionsEnd + "\n"
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	old := string(raw)
	var next string
	before, rest, found := strings.Cut(old, instructionsBegin)
	if found {
		_, after, ok := strings.Cut(rest, instructionsEnd)
		if !ok {
			return false, fmt.Errorf(errmsg.InstructionsUnclosed, instructionsBegin, instructionsEnd)
		}
		next = before + strings.TrimSuffix(block, "\n") + after
	} else {
		next = old
		if next != "" {
			next = strings.TrimRight(next, "\n") + "\n\n"
		}
		next += block
	}
	if next == old {
		return false, nil
	}
	info, err := os.Stat(path)
	mode := os.FileMode(0o644)
	if err == nil {
		mode = info.Mode().Perm()
	}
	return true, os.WriteFile(path, []byte(next), mode) //nolint:gosec // the path is the agent config file this command just read
}
