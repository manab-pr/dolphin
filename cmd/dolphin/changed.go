package main

import (
	"bufio"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

func (a *app) changedCmd() *cobra.Command {
	var ref string
	cmd := &cobra.Command{
		Use:   "changed [file]...",
		Short: "Report changed code, to flag the documents that describe it",
		Long: `Report that files of the code changed. Every document whose code paths
cover one of them is flagged for review: its page, the report and the
digest show it, and agents that read it are told it may be out of date.

Name the files, relative to the root of their repository, or pass - to
read them from standard input, one on a line. In a build, after a merge:

  git diff --name-only "$BEFORE" "$AFTER" | dolphin changed - --ref "$AFTER" -p backend

A document gets code paths when it is proposed or changed:
dolphin push --code-paths internal/api,migrations/*.sql

A flag stays until a change to the document is approved, or an approver
runs dolphin reviewed. For contributors, so a build can run it with a
token of its own.`,
		GroupID: groupReview,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			req := dto.CodeChangeRequest{Ref: ref}
			for _, arg := range args {
				if arg != "-" {
					req.Paths = append(req.Paths, arg)
					continue
				}
				lines := bufio.NewScanner(cmd.InOrStdin())
				lines.Buffer(nil, 1<<20)
				for lines.Scan() {
					if line := strings.TrimSpace(lines.Text()); line != "" {
						req.Paths = append(req.Paths, line)
					}
				}
				if err := lines.Err(); err != nil {
					return err
				}
			}
			if len(req.Paths) == 0 {
				// A merge that touched no file is not a mistake of the build.
				return a.printf("No changed files; nothing to report.\n")
			}
			var res dto.CodeChangeResult
			if err := a.client.do(cmd.Context(), "POST", projectPath(project, "/code-changes"), nil, req, &res); err != nil {
				return err
			}
			if len(res.Flagged) == 0 {
				return a.printf("No document describes the changed code.\n")
			}
			if err := a.printf("Flagged for review (%d):\n", len(res.Flagged)); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Flagged))
			for _, d := range res.Flagged {
				rows = append(rows, []string{d.Path, d.Title, d.Owner})
			}
			return a.table([]string{"PATH", "TITLE", "OWNER"}, rows)
		},
	}
	cmd.Flags().StringVar(&ref, "ref", "", "what the change was, such as a commit or a link to it")
	return cmd
}

func (a *app) reviewedCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reviewed <id|path>",
		Short: "Say a flagged document is still right, and remove its flag",
		Long: `Say that a document is still right after the code it describes changed,
and remove its flag. For approvers. When the document is no longer right,
propose a change instead: approving it removes the flag too.`,
		GroupID: groupReview,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			var d dto.Document
			path := projectPath(project, "/documents/"+url.PathEscape(args[0])+"/reviewed")
			if err := a.client.do(cmd.Context(), "POST", path, nil, nil, &d); err != nil {
				return err
			}
			return a.printf("%s is marked as still right.\n", d.Path)
		},
	}
}
