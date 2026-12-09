package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// app holds what every command shares: the global flags and, once they are
// parsed, the API client.
type app struct {
	url, token, project string
	// home is local mode's directory.
	home string
	// flagToken, flagURL and flagProject are the flags as given, before
	// the environment and the saved login fill them in.
	flagToken, flagURL, flagProject string
	client                          *client
	out                             io.Writer
	sys                             *system
	// local is local mode's in-process hub, when a command opened it.
	local *bootstrap.App
	// getenv reads the environment, which tests replace.
	getenv func(string) string
}

// Command groups, as shown in help.
const (
	groupKnowledge = "knowledge"
	groupReview    = "review"
	groupNotes     = "notes"
	groupAccess    = "access"
	groupAdmin     = "admin"
	groupSetup     = "setup"
)

// newRoot builds the command tree. Call the app's close after running it.
func newRoot(getenv func(string) string, sys *system) (*cobra.Command, *app) {
	a := &app{sys: sys, getenv: getenv}
	root := &cobra.Command{
		Use:   "dolphin",
		Short: "Work with the team's shared engineering context",
		Long: `dolphin reads and proposes changes to approved knowledge, reviews
proposals, and shares notes, for you and your AI agents.

With a team hub: run ` + "`dolphin login <hub-url>`" + ` once with the invite code
an admin gave you, then ` + "`dolphin connect`" + `. DOLPHIN_URL and DOLPHIN_TOKEN,
or the flags, take precedence over the login.

On your own: run ` + "`dolphin init`" + ` once, then ` + "`dolphin connect`" + `. Without a
hub, every command works on this machine's local store.`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			a.out = safeWriter{cmd.OutOrStdout()}
			if offline(cmd) {
				return nil
			}
			// Environment values are read here, not used as flag defaults,
			// so that help never prints a token.
			home, err := filepath.Abs(cmp.Or(a.home, getenv("DOLPHIN_HOME"), a.sys.defaultHome()))
			if err != nil {
				return err
			}
			a.home = home
			a.flagToken, a.flagURL, a.flagProject = a.token, a.url, a.project
			a.url = cmp.Or(a.url, getenv("DOLPHIN_URL"))
			a.token = cmp.Or(a.token, getenv("DOLPHIN_TOKEN"))
			a.project = cmp.Or(a.project, getenv("DOLPHIN_PROJECT"))
			// login and logout read the saved login themselves, and
			// replace or remove it even if it is broken. Local mode's
			// commands, such as the server agents start, never fail
			// because of it.
			if cmd.Name() != "login" && cmd.Name() != "logout" {
				if err := a.useLogin(); err != nil && !localOnly(cmd) {
					return err
				}
			}
			if localOnly(cmd) {
				return nil
			}
			if a.url == "" {
				c, err := a.localClient(cmd)
				if err != nil {
					return err
				}
				a.client = c
				return nil
			}
			c, err := newClient(a.url, a.token)
			if err != nil {
				return err
			}
			a.client = c
			return nil
		},
	}
	pf := root.PersistentFlags()
	pf.StringVar(&a.url, "url", "", "the team hub's address (env DOLPHIN_URL; default: the hub you logged in to); without a hub, dolphin uses the local store")
	pf.StringVar(&a.home, "home", "", "the local store's directory (env DOLPHIN_HOME; default ~/.dolphin)")
	pf.StringVar(&a.token, "token", "", "your token (env DOLPHIN_TOKEN; default: from dolphin login; flags show in the process list)")
	pf.StringVarP(&a.project, "project", "p", "", "project slug (env DOLPHIN_PROJECT)")

	root.AddGroup(
		&cobra.Group{ID: groupKnowledge, Title: "Knowledge:"},
		&cobra.Group{ID: groupReview, Title: "Review:"},
		&cobra.Group{ID: groupNotes, Title: "Notes:"},
		&cobra.Group{ID: groupAccess, Title: "Access:"},
		&cobra.Group{ID: groupAdmin, Title: "Admin:"},
		&cobra.Group{ID: groupSetup, Title: "Setup:"},
	)
	root.AddCommand(
		a.docsCmd(), a.docCmd(), a.pushCmd(), a.importCmd(), a.rmCmd(), a.searchCmd(),
		a.proposalsCmd(), a.reviewCmd(), a.approveCmd(), a.rejectCmd(), a.withdrawCmd(), a.webCmd(), a.reportCmd(), a.changedCmd(), a.reviewedCmd(),
		a.notesCmd(), a.noteCmd(), a.dismissCmd(),
		a.whoamiCmd(), a.projectsCmd(), a.tokenCmd(),
		a.usersCmd(), a.invitesCmd(), a.projectCmd(),
		a.loginCmd(), a.logoutCmd(), a.initCmd(), a.connectCmd(), a.disconnectCmd(), a.migrateCmd(), a.doctorCmd(), a.mcpCmd(), a.embeddingsCmd(), a.hubCmd(), a.hookCmd(),
	)
	return root, a
}

// localOnly reports whether a command needs no hub client: local mode's
// init, mcp and embeddings open the local store themselves, hub init sets
// up a hub, login and logout make their own, and doctor must run when
// nothing else does.
func localOnly(cmd *cobra.Command) bool {
	if p := cmd.Parent(); p != nil && p.Name() == "embeddings" {
		return true
	}
	switch cmd.Name() {
	case "init", "mcp", "login", "logout", "doctor", "session-start":
		return true
	}
	return false
}

// offline reports whether a command works without the hub, such as shell
// completion.
func offline(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		switch c.Name() {
		case "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
			return true
		}
	}
	return false
}

// requireProject returns the project from --project or DOLPHIN_PROJECT;
// local mode has one project, which needs no naming.
func (a *app) requireProject() (string, error) {
	if a.project == "" && a.local != nil {
		return bootstrap.LocalProject, nil
	}
	if a.project == "" {
		return "", errors.New(errmsg.ProjectNotSet)
	}
	return a.project, nil
}

// table prints rows aligned under a header.
func (a *app) table(header []string, rows [][]string) error {
	w := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, strings.Join(header, "\t"))
	for _, row := range rows {
		_, _ = fmt.Fprintln(w, strings.Join(row, "\t"))
	}
	return w.Flush()
}

func (a *app) printf(format string, args ...any) error {
	_, err := fmt.Fprintf(a.out, format, args...)
	return err
}

// oneOf checks a flag value against the allowed values.
func oneOf(flag, value string, allowed ...string) error {
	for _, v := range allowed {
		if v == value {
			return nil
		}
	}
	return fmt.Errorf(errmsg.FlagOneOf, flag, strings.Join(allowed, ", "), value)
}

func indent(s string) string {
	return "   " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n   ")
}

// safeWriter shows text from the hub without the control characters that
// could hide or rewrite what is on the terminal, such as escape sequences
// in a document someone proposed. The hub refuses them in new text; this
// covers text stored before, and hubs that do not.
type safeWriter struct{ w io.Writer }

func (s safeWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(s.w, domain.SafeText(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
