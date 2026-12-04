package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/errmsg"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const defaultURL = "http://localhost:8080"

// app holds what every command shares: the global flags and, once they are
// parsed, the API client.
type app struct {
	url, token, project string
	client              *client
	out                 io.Writer
	sys                 *system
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

func newRootCmd(getenv func(string) string) *cobra.Command {
	return newRoot(getenv, osSystem(getenv))
}

func newRoot(getenv func(string) string, sys *system) *cobra.Command {
	a := &app{sys: sys}
	root := &cobra.Command{
		Use:   "dolphin",
		Short: "Work with the team's shared engineering context",
		Long: `dolphin reads and proposes changes to your team's approved knowledge,
reviews proposals, and shares notes, through the dolphin hub.

Set DOLPHIN_URL, DOLPHIN_TOKEN and DOLPHIN_PROJECT, or pass the flags.`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			a.out = cmd.OutOrStdout()
			if offline(cmd) {
				return nil
			}
			// Environment values are read here, not used as flag defaults,
			// so that help never prints a token.
			a.token = cmp.Or(a.token, getenv("DOLPHIN_TOKEN"))
			a.project = cmp.Or(a.project, getenv("DOLPHIN_PROJECT"))
			c, err := newClient(a.url, a.token)
			if err != nil {
				return err
			}
			a.client = c
			return nil
		},
	}
	pf := root.PersistentFlags()
	pf.StringVar(&a.url, "url", cmp.Or(getenv("DOLPHIN_URL"), defaultURL), "the hub's address (env DOLPHIN_URL)")
	pf.StringVar(&a.token, "token", "", "your token (env DOLPHIN_TOKEN; prefer the variable, flags show in the process list)")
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
		a.docsCmd(), a.docCmd(), a.pushCmd(), a.rmCmd(), a.searchCmd(),
		a.proposalsCmd(), a.reviewCmd(), a.approveCmd(), a.rejectCmd(), a.withdrawCmd(),
		a.notesCmd(), a.noteCmd(), a.dismissCmd(),
		a.whoamiCmd(), a.projectsCmd(), a.tokenCmd(),
		a.usersCmd(), a.projectCmd(),
		a.connectCmd(), a.disconnectCmd(),
	)
	return root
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

// requireProject returns the project from --project or DOLPHIN_PROJECT.
func (a *app) requireProject() (string, error) {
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
