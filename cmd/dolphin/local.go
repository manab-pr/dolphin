package main

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/user"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Local mode keeps everything in one directory on this machine, with no
// hub. The CLI runs the hub's own REST handlers in-process, so every
// command behaves exactly as it does against a hub.

// defaultHome is the local-mode directory unless DOLPHIN_HOME or --home
// says otherwise.
func (s *system) defaultHome() string { return filepath.Join(s.home, ".dolphin") }

// localLogger writes warnings to standard error. Standard output belongs to
// the command, and for `dolphin mcp` to the protocol.
func localLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

// openLocal opens the local-mode directory once per command.
func (a *app) openLocal(cmd *cobra.Command) (*bootstrap.App, error) {
	if a.local != nil {
		return a.local, nil
	}
	l, err := bootstrap.OpenLocal(cmd.Context(), a.home, localLogger(cmd.ErrOrStderr()))
	if err != nil {
		return nil, err
	}
	a.local = l
	return l, nil
}

// close releases what the command opened.
func (a *app) close() {
	if a.local != nil {
		a.local.Close()
		a.local = nil
	}
}

// localClient is a client whose requests are served in-process by the
// local App's REST handlers, with the person's own token.
func (a *app) localClient(cmd *cobra.Command) (*client, error) {
	l, err := a.openLocal(cmd)
	if err != nil {
		return nil, err
	}
	token, err := l.LocalHumanToken()
	if errors.Is(err, bootstrap.ErrLocalNotSetUp) {
		return nil, errors.New(errmsg.NoHubOrLocal)
	}
	if err != nil {
		return nil, err
	}
	// An explicit --token acts as that token, for example an agent's.
	// DOLPHIN_TOKEN is ignored here: it belongs to a team hub.
	if cmd.Flags().Changed("token") {
		token = a.flagToken
	}
	c, err := newClient("http://dolphin.local", token)
	if err != nil {
		return nil, err
	}
	c.http = &http.Client{Transport: handlerTransport{l.Handler()}}
	return c, nil
}

// handlerTransport answers requests with a handler instead of the network.
type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

func (a *app) initCmd() *cobra.Command {
	var name, email string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up dolphin on this machine, for your agents alone",
		Long: `init sets up local mode: dolphin keeps approved knowledge, notes and
proposals in a directory on this machine (` + "`~/.dolphin`" + ` unless DOLPHIN_HOME or
--home says otherwise), with no server and no tokens to manage.

Then run ` + "`dolphin connect`" + ` to add it to your agents. Commands use local mode
whenever DOLPHIN_URL is not set.`,
		GroupID: groupSetup,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := a.openLocal(cmd)
			if err != nil {
				return err
			}
			name = cmp.Or(name, a.gitConfig(cmd.Context(), "user.name"), a.userName(), "me")
			email = cmp.Or(email, a.gitConfig(cmd.Context(), "user.email"), a.userName()+"@localhost")
			created, err := l.InitLocal(cmd.Context(), name, email)
			if err != nil {
				return err
			}
			if !created {
				return a.printf("dolphin is already set up in %s.\n", a.home)
			}
			return a.printf(`Set up dolphin in %s, as %s <%s>.

Your agents share one project, %q. Agents read, add notes and propose
changes; you approve them with: dolphin proposals, dolphin approve <id>.

Next: dolphin connect

Optional, to find knowledge by meaning as well as by words:
  dolphin embeddings set --model nomic-embed-text --url http://localhost:11434/v1
`, a.home, name, email, bootstrap.LocalProject)
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "your name; default: git's user.name")
	f.StringVar(&email, "email", "", "your email, kept on this machine; default: git's user.email")
	return cmd
}

func (a *app) mcpCmd() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve local mode to an agent over standard input and output",
		Long: `mcp is the MCP server an agent starts in local mode. ` + "`dolphin connect`" + `
adds it to your agents; you do not run it yourself.`,
		GroupID: groupSetup,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := a.openLocal(cmd)
			if err != nil {
				return err
			}
			secret, err := l.LocalAgentToken(cmd.Context(), agent)
			if err != nil {
				return err
			}
			return l.ServeMCPStdio(cmd.Context(), secret, io.NopCloser(cmd.InOrStdin()), nopWriteCloser{cmd.OutOrStdout()})
		},
	}
	cmd.Flags().StringVar(&agent, "agent", "", "which agent this is, for the audit log")
	return cmd
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// gitConfig reads a value from git's configuration, or "" if git or the
// value is missing.
func (a *app) gitConfig(ctx context.Context, key string) string {
	if _, err := a.sys.lookPath("git"); err != nil {
		return ""
	}
	out, err := a.sys.run(ctx, "git", "config", "--get", key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// userName is the account name, reduced to characters that are valid in
// the local part of an email address.
func (a *app) userName() string {
	u, err := user.Current()
	if err != nil {
		return "me"
	}
	// On Windows the name may be DOMAIN\user.
	_, name, _ := strings.Cut(u.Username, `\`)
	if name == "" {
		name = u.Username
	}
	name = strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-", r)) {
			return r
		}
		return -1
	}, name)
	return cmp.Or(strings.Trim(name, "."), "me")
}
