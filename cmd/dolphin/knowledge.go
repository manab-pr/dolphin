package main

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

func (a *app) docsCmd() *cobra.Command {
	var docType, tag string
	cmd := &cobra.Command{
		Use:     "docs",
		Short:   "List approved documents",
		GroupID: groupKnowledge,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			q := url.Values{}
			if docType != "" {
				q.Set("type", docType)
			}
			if tag != "" {
				q.Set("tag", tag)
			}
			var res dto.DocumentList
			if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/documents"), q, nil, &res); err != nil {
				return err
			}
			rows := make([][]string, 0, len(res.Items))
			for _, d := range res.Items {
				pin := ""
				if d.Pinned {
					pin = "pinned"
				}
				rows = append(rows, []string{d.Path, d.Title, d.Type, d.ID, pin})
			}
			return a.table([]string{"PATH", "TITLE", "TYPE", "ID", ""}, rows)
		},
	}
	cmd.Flags().StringVar(&docType, "type", "", "only this type: architecture, decision, convention, runbook or reference")
	cmd.Flags().StringVar(&tag, "tag", "", "only this tag")
	return cmd
}

func (a *app) docCmd() *cobra.Command {
	var revision string
	var bodyOnly bool
	cmd := &cobra.Command{
		Use:     "doc <id|path>",
		Short:   "Print a document",
		GroupID: groupKnowledge,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			q := url.Values{}
			if revision != "" {
				q.Set("revision", revision)
			}
			var v dto.DocumentView
			if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/documents/"+url.PathEscape(args[0])), q, nil, &v); err != nil {
				return err
			}
			d := v.Document
			if bodyOnly {
				return a.printf("%s\n", strings.TrimRight(d.Body, "\n"))
			}
			flag := ""
			if f := v.Flag; f != nil {
				flag = fmt.Sprintf("code changed: %s (%s); check it, then dolphin reviewed or dolphin push\n",
					f.FlaggedAt.UTC().Format(time.DateOnly), strings.Join(f.Paths, ", "))
			}
			return a.printf("# %s\n\nid: %s\nversion: %s\ntype: %s\nowner: %s\ntags: %s\npinned: %t\nreview by: %s\ncode paths: %s\n%scitation: %s\n\n%s\n",
				d.Title, d.ID, d.Version, d.Type, d.Owner, strings.Join(d.Tags, ", "), d.Pinned, cmp.Or(d.ReviewBy, "-"),
				cmp.Or(strings.Join(d.CodePaths, ", "), "-"), flag, v.Citation, strings.TrimSpace(d.Body))
		},
	}
	cmd.Flags().StringVar(&revision, "revision", "", "read the document as it was at this revision")
	cmd.Flags().BoolVar(&bodyOnly, "body", false, "print only the Markdown body, for editing and pushing back")
	return cmd
}

func (a *app) pushCmd() *cobra.Command {
	var (
		req        dto.ProposeRequest
		id         string
		pin, unpin bool
	)
	cmd := &cobra.Command{
		Use:   "push <file.md>",
		Short: "Propose a new document, or a new version of one with --id",
		Long: `Propose a Markdown file as a new approved document, or with --id as the
next version of an existing one. Nothing changes until an approver approves.`,
		Example: `  dolphin push errors.md --title "Error handling" --type convention --tags errors,go --pin
  dolphin push errors.md --id 01a23776-4914-741d-8659-0d1ee06f66d9 --rationale "add 422 rule"`,
		GroupID: groupKnowledge,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			content, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			req.Body = string(content)
			switch {
			case pin && unpin:
				return errors.New(errmsg.PinAndUnpin)
			case pin:
				req.Pinned = new(true)
			case unpin:
				req.Pinned = new(false)
			}
			if id == "" {
				req.Action = "create"
				if req.Path == "" {
					req.Path = strings.ToLower(filepath.Base(args[0]))
				}
			} else {
				var current dto.DocumentView
				if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/documents/"+url.PathEscape(id)), nil, nil, &current); err != nil {
					return err
				}
				req.Action, req.DocumentID, req.BaseVersion = "update", current.Document.ID, current.Document.Version
			}
			var prop dto.Proposal
			if err := a.client.do(cmd.Context(), "POST", projectPath(project, "/proposals"), nil, req, &prop); err != nil {
				return err
			}
			return a.printf("Proposal %s created (%s %s). An approver can review it with:\n\n  dolphin review %s\n",
				prop.ID, prop.Action, prop.Document.Path, prop.ID)
		},
	}
	f := cmd.Flags()
	f.StringVar(&id, "id", "", "update this document instead of creating one")
	f.StringVar(&req.Path, "path", "", "document path in the project; defaults to the file name")
	f.StringVar(&req.Title, "title", "", "document title (required for a new document)")
	f.StringVar(&req.Type, "type", "", "architecture, decision, convention, runbook or reference (required for a new document)")
	f.StringSliceVar(&req.Tags, "tags", nil, "comma-separated tags")
	f.BoolVar(&pin, "pin", false, "pin the document so agents always get it")
	f.BoolVar(&unpin, "unpin", false, "unpin the document")
	f.StringVar(&req.Owner, "owner", "", "who is accountable for the document; defaults to you")
	f.StringSliceVar(&req.CodePaths, "code-paths", nil, "comma-separated files, directories or patterns in the code that the document describes; \"\" removes them")
	f.StringVar(&req.ReviewBy, "review-by", "", "the day to check the document again by, as YYYY-MM-DD; \"none\" removes it")
	f.StringVar(&req.Rationale, "rationale", "", "why this change is right; reviewers read it")
	return cmd
}

func (a *app) rmCmd() *cobra.Command {
	var rationale string
	cmd := &cobra.Command{
		Use:     "rm <id|path>",
		Short:   "Propose deleting a document",
		GroupID: groupKnowledge,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			var current dto.DocumentView
			if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/documents/"+url.PathEscape(args[0])), nil, nil, &current); err != nil {
				return err
			}
			req := dto.ProposeRequest{
				Action: "delete", DocumentID: current.Document.ID, BaseVersion: current.Document.Version, Rationale: rationale,
			}
			var prop dto.Proposal
			if err := a.client.do(cmd.Context(), "POST", projectPath(project, "/proposals"), nil, req, &prop); err != nil {
				return err
			}
			return a.printf("Proposal %s created to delete %s.\n", prop.ID, current.Document.Path)
		},
	}
	cmd.Flags().StringVar(&rationale, "rationale", "", "why the document should go")
	return cmd
}

func (a *app) searchCmd() *cobra.Command {
	var withNotes bool
	var limit int
	cmd := &cobra.Command{
		Use:     "search <query>...",
		Short:   "Search approved documents, and notes with --notes",
		GroupID: groupKnowledge,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			q := url.Values{"q": {strings.Join(args, " ")}}
			if withNotes {
				q.Set("notes", "true")
			}
			if limit > 0 {
				q.Set("limit", strconv.Itoa(limit))
			}
			var res dto.SearchResult
			if err := a.client.do(cmd.Context(), "GET", projectPath(project, "/search"), q, nil, &res); err != nil {
				return err
			}
			if len(res.Sections) == 0 && len(res.Notes) == 0 {
				return a.printf("No matches.\n")
			}
			for _, s := range res.Sections {
				if err := a.printf("== %s › %s\n   %s\n%s\n\n", s.Document.Title, s.Heading, s.Citation, indent(s.Text)); err != nil {
					return err
				}
			}
			for _, n := range res.Notes {
				if err := a.printf("== unverified note %s (%s)\n%s\n\n", n.ID, n.Author, indent(n.Text)); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&withNotes, "notes", false, "also search unverified notes")
	cmd.Flags().IntVar(&limit, "limit", 0, "maximum results, up to 50 (default 10)")
	return cmd
}
