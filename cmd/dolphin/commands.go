package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

type cli struct {
	c              *client
	out            io.Writer
	defaultProject string
}

type handler func(ctx context.Context, args []string) error

func (cl *cli) commands() map[string]handler {
	return map[string]handler{
		"whoami":       cl.whoami,
		"projects":     cl.projects,
		"docs":         cl.docs,
		"doc":          cl.doc,
		"push":         cl.push,
		"rm":           cl.remove,
		"search":       cl.search,
		"proposals":    cl.proposals,
		"review":       cl.review,
		"approve":      cl.approve,
		"reject":       cl.reject,
		"withdraw":     cl.withdraw,
		"notes":        cl.notes,
		"note":         cl.addNote,
		"dismiss":      cl.dismiss,
		"token issue":  cl.tokenIssue,
		"token list":   cl.tokenList,
		"token revoke": cl.tokenRevoke,
	}
}

// projectFlag adds --project and returns a function that resolves it.
func (cl *cli) projectFlag(fs *flag.FlagSet) func() (string, error) {
	project := fs.String("project", cl.defaultProject, "project slug")
	return func() (string, error) {
		if *project == "" {
			return "", errors.New("give --project or set DOLPHIN_PROJECT")
		}
		return *project, nil
	}
}

func (cl *cli) table(header string, rows [][]string) error {
	w := tabwriter.NewWriter(cl.out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, header)
	for _, row := range rows {
		_, _ = fmt.Fprintln(w, strings.Join(row, "\t"))
	}
	return w.Flush()
}

// --- wire types (only the fields the CLI uses) ---

type document struct {
	ID      string   `json:"id"`
	Project string   `json:"project"`
	Path    string   `json:"path"`
	Title   string   `json:"title"`
	Type    string   `json:"type"`
	Owner   string   `json:"owner"`
	Tags    []string `json:"tags"`
	Pinned  bool     `json:"pinned"`
	Version string   `json:"version"`
	Body    string   `json:"body"`
}

type documentView struct {
	Document document `json:"document"`
	Revision string   `json:"revision"`
	Citation string   `json:"citation"`
}

type proposal struct {
	ID          string    `json:"id"`
	Project     string    `json:"project"`
	Action      string    `json:"action"`
	Status      string    `json:"status"`
	Document    document  `json:"document"`
	Rationale   string    `json:"rationale"`
	ProposedBy  string    `json:"proposed_by"`
	ProposedVia string    `json:"proposed_via"`
	CreatedAt   time.Time `json:"created_at"`
	Proposer    person    `json:"proposer"`
	Reviewer    *person   `json:"reviewer"`
	DecidedAt   time.Time `json:"decided_at"`
	ReviewNote  string    `json:"review_note"`
	Commit      string    `json:"commit"`
	Diff        string    `json:"diff"`
}

type person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

func (p person) String() string {
	if p.Email == "" {
		return "unknown"
	}
	return fmt.Sprintf("%s <%s>", p.Name, p.Email)
}

type note struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	Status    string    `json:"status"`
	Via       string    `json:"via"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

type list[T any] struct {
	Items []T `json:"items"`
}

// --- access ---

func (cl *cli) whoami(ctx context.Context, args []string) error {
	if err := exactly(0, args, ""); err != nil {
		return err
	}
	var me struct {
		User struct {
			ID       string `json:"id"`
			Email    string `json:"email"`
			Name     string `json:"name"`
			OrgAdmin bool   `json:"org_admin"`
		} `json:"user"`
		Token struct {
			Kind      string  `json:"kind"`
			Label     string  `json:"label"`
			ProjectID *string `json:"project_id"`
		} `json:"token"`
	}
	if err := cl.c.do(ctx, "GET", "/v1/me", nil, nil, &me); err != nil {
		return err
	}
	_, err := fmt.Fprintf(cl.out, "%s <%s> (user %s)\norg admin: %t\ntoken: %s %q\n",
		me.User.Name, me.User.Email, me.User.ID, me.User.OrgAdmin, me.Token.Kind, me.Token.Label)
	return err
}

func (cl *cli) projects(ctx context.Context, args []string) error {
	if err := exactly(0, args, ""); err != nil {
		return err
	}
	var res list[struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	}]
	if err := cl.c.do(ctx, "GET", "/v1/projects", nil, nil, &res); err != nil {
		return err
	}
	rows := make([][]string, 0, len(res.Items))
	for _, p := range res.Items {
		rows = append(rows, []string{p.Slug, p.Name})
	}
	return cl.table("PROJECT\tNAME", rows)
}

func (cl *cli) tokenIssue(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("token issue", flag.ContinueOnError)
	kind := fs.String("kind", "", "agent or human")
	label := fs.String("label", "", "where the token will be used, for example \"alice laptop claude-code\"")
	project := fs.String("project", "", "limit the token to one project")
	days := fs.Int("days", 0, "lifetime in days; 0 means no expiry")
	user := fs.String("user", "", "issue for another user (org admins only)")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(0, rest, ""); err != nil {
		return err
	}
	body := map[string]any{"kind": *kind, "label": *label, "project": *project, "expires_in_days": *days}
	if *user != "" {
		body["user_id"] = *user
	}
	var res struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err := cl.c.do(ctx, "POST", "/v1/tokens", nil, body, &res); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cl.out, "Token %s created. Its secret is shown once; store it now:\n\n  %s\n", res.ID, res.Secret)
	return err
}

func (cl *cli) tokenList(ctx context.Context, args []string) error {
	if err := exactly(0, args, ""); err != nil {
		return err
	}
	var res list[struct {
		ID        string     `json:"id"`
		Kind      string     `json:"kind"`
		Label     string     `json:"label"`
		ExpiresAt *time.Time `json:"expires_at"`
		RevokedAt *time.Time `json:"revoked_at"`
		LastUsed  *time.Time `json:"last_used_at"`
	}]
	if err := cl.c.do(ctx, "GET", "/v1/tokens", nil, nil, &res); err != nil {
		return err
	}
	when := func(t *time.Time) string {
		if t == nil {
			return "-"
		}
		return t.Local().Format(time.DateTime)
	}
	rows := make([][]string, 0, len(res.Items))
	for _, t := range res.Items {
		state := "active"
		if t.RevokedAt != nil {
			state = "revoked"
		} else if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
			state = "expired"
		}
		rows = append(rows, []string{t.ID, t.Kind, t.Label, state, when(t.ExpiresAt), when(t.LastUsed)})
	}
	return cl.table("ID\tKIND\tLABEL\tSTATE\tEXPIRES\tLAST USED", rows)
}

func (cl *cli) tokenRevoke(ctx context.Context, args []string) error {
	if err := exactly(1, args, "a token id"); err != nil {
		return err
	}
	if err := cl.c.do(ctx, "DELETE", "/v1/tokens/"+url.PathEscape(args[0]), nil, nil, nil); err != nil {
		return err
	}
	_, err := fmt.Fprintf(cl.out, "Revoked token %s.\n", args[0])
	return err
}

// --- knowledge ---

func (cl *cli) docs(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("docs", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	docType := fs.String("type", "", "only this type")
	tag := fs.String("tag", "", "only this tag")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(0, rest, ""); err != nil {
		return err
	}
	p, err := project()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *docType != "" {
		q.Set("type", *docType)
	}
	if *tag != "" {
		q.Set("tag", *tag)
	}
	var res list[document]
	if err := cl.c.do(ctx, "GET", projectPath(p, "/documents"), q, nil, &res); err != nil {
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
	return cl.table("PATH\tTITLE\tTYPE\tID\t", rows)
}

func (cl *cli) doc(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("doc", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	revision := fs.String("revision", "", "read the document at this revision")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(1, rest, "a document id or path"); err != nil {
		return err
	}
	p, err := project()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *revision != "" {
		q.Set("revision", *revision)
	}
	var v documentView
	if err := cl.c.do(ctx, "GET", projectPath(p, "/documents/"+url.PathEscape(rest[0])), q, nil, &v); err != nil {
		return err
	}
	d := v.Document
	_, err = fmt.Fprintf(cl.out, "# %s\n\nid: %s\nversion: %s\ntype: %s\nowner: %s\ntags: %s\npinned: %t\ncitation: %s\n\n%s\n",
		d.Title, d.ID, d.Version, d.Type, d.Owner, strings.Join(d.Tags, ", "), d.Pinned, v.Citation, strings.TrimSpace(d.Body))
	return err
}

func (cl *cli) push(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("push", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	id := fs.String("id", "", "update this document instead of creating one")
	path := fs.String("path", "", "document path in the project; defaults to the file name")
	title := fs.String("title", "", "document title")
	docType := fs.String("type", "", "architecture, decision, convention, runbook or reference")
	tags := fs.String("tags", "", "comma-separated tags")
	pin := fs.Bool("pin", false, "pin the document so agents always get it")
	unpin := fs.Bool("unpin", false, "unpin the document")
	owner := fs.String("owner", "", "who is accountable for the document")
	rationale := fs.String("rationale", "", "why this change is right")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(1, rest, "a Markdown file"); err != nil {
		return err
	}
	p, err := project()
	if err != nil {
		return err
	}
	content, err := os.ReadFile(rest[0])
	if err != nil {
		return err
	}
	body := map[string]any{
		"title": *title, "type": *docType, "owner": *owner, "body": string(content), "rationale": *rationale, "path": *path,
	}
	if t := splitList(*tags); t != nil {
		body["tags"] = t
	}
	switch {
	case *pin && *unpin:
		return errors.New("give --pin or --unpin, not both")
	case *pin:
		body["pinned"] = true
	case *unpin:
		body["pinned"] = false
	}

	if *id == "" {
		body["action"] = "create"
		if *path == "" {
			body["path"] = strings.ToLower(filepath.Base(rest[0]))
		}
	} else {
		var current documentView
		if err := cl.c.do(ctx, "GET", projectPath(p, "/documents/"+url.PathEscape(*id)), nil, nil, &current); err != nil {
			return err
		}
		body["action"], body["document_id"], body["base_version"] = "update", current.Document.ID, current.Document.Version
	}
	var prop proposal
	if err := cl.c.do(ctx, "POST", projectPath(p, "/proposals"), nil, body, &prop); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cl.out, "Proposal %s created (%s %s). An approver can review it with:\n\n  dolphin review %s\n",
		prop.ID, prop.Action, prop.Document.Path, prop.ID)
	return err
}

func (cl *cli) remove(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("rm", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	rationale := fs.String("rationale", "", "why the document should go")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(1, rest, "a document id"); err != nil {
		return err
	}
	p, err := project()
	if err != nil {
		return err
	}
	var current documentView
	if err := cl.c.do(ctx, "GET", projectPath(p, "/documents/"+url.PathEscape(rest[0])), nil, nil, &current); err != nil {
		return err
	}
	var prop proposal
	err = cl.c.do(ctx, "POST", projectPath(p, "/proposals"), nil, map[string]any{
		"action": "delete", "document_id": current.Document.ID, "base_version": current.Document.Version, "rationale": *rationale,
	}, &prop)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cl.out, "Proposal %s created to delete %s.\n", prop.ID, current.Document.Path)
	return err
}

func (cl *cli) search(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	withNotes := fs.Bool("notes", false, "also search notes")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("expected a query")
	}
	p, err := project()
	if err != nil {
		return err
	}
	q := url.Values{"q": {strings.Join(rest, " ")}}
	if *withNotes {
		q.Set("notes", "true")
	}
	var res struct {
		Sections []struct {
			Document document `json:"document"`
			Heading  string   `json:"heading"`
			Text     string   `json:"text"`
			Citation string   `json:"citation"`
		} `json:"sections"`
		Notes []note `json:"notes"`
	}
	if err := cl.c.do(ctx, "GET", projectPath(p, "/search"), q, nil, &res); err != nil {
		return err
	}
	if len(res.Sections) == 0 && len(res.Notes) == 0 {
		_, err := fmt.Fprintln(cl.out, "No matches.")
		return err
	}
	for _, s := range res.Sections {
		_, _ = fmt.Fprintf(cl.out, "== %s › %s\n   %s\n%s\n\n", s.Document.Title, s.Heading, s.Citation, indent(s.Text))
	}
	for _, n := range res.Notes {
		_, _ = fmt.Fprintf(cl.out, "== unverified note %s\n%s\n\n", n.ID, indent(n.Text))
	}
	return nil
}

func indent(s string) string {
	return "   " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n   ")
}

// --- review ---

func (cl *cli) proposals(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("proposals", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	status := fs.String("status", "pending", "pending, approved, rejected, withdrawn, or all")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(0, rest, ""); err != nil {
		return err
	}
	p, err := project()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *status != "all" {
		q.Set("status", *status)
	}
	var res list[proposal]
	if err := cl.c.do(ctx, "GET", projectPath(p, "/proposals"), q, nil, &res); err != nil {
		return err
	}
	rows := make([][]string, 0, len(res.Items))
	for _, pr := range res.Items {
		rows = append(rows, []string{pr.ID, pr.Status, pr.Action, pr.Document.Path, pr.ProposedVia, pr.CreatedAt.Local().Format(time.DateTime)})
	}
	return cl.table("ID\tSTATUS\tACTION\tPATH\tVIA\tCREATED", rows)
}

func (cl *cli) review(ctx context.Context, args []string) error {
	if err := exactly(1, args, "a proposal id"); err != nil {
		return err
	}
	var pr proposal
	if err := cl.c.do(ctx, "GET", "/v1/proposals/"+url.PathEscape(args[0]), nil, nil, &pr); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cl.out, "Proposal %s: %s %s in %s\nstatus: %s\nproposed by: %s via %s token, %s\n",
		pr.ID, pr.Action, pr.Document.Path, pr.Project, pr.Status, pr.Proposer, pr.ProposedVia, pr.CreatedAt.Local().Format(time.DateTime))
	if pr.Reviewer != nil {
		_, _ = fmt.Fprintf(cl.out, "%s by: %s, %s\n", pr.Status, *pr.Reviewer, pr.DecidedAt.Local().Format(time.DateTime))
	}
	if pr.Rationale != "" {
		_, _ = fmt.Fprintf(cl.out, "rationale: %s\n", pr.Rationale)
	}
	if pr.ReviewNote != "" {
		_, _ = fmt.Fprintf(cl.out, "review note: %s\n", pr.ReviewNote)
	}
	if pr.Commit != "" {
		_, _ = fmt.Fprintf(cl.out, "commit: %s\n", pr.Commit)
	}
	_, err := fmt.Fprintf(cl.out, "\n%s", pr.Diff)
	return err
}

func (cl *cli) approve(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	noteText := fs.String("note", "", "a note for the record")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(1, rest, "a proposal id"); err != nil {
		return err
	}
	var pr proposal
	if err := cl.c.do(ctx, "POST", "/v1/proposals/"+url.PathEscape(rest[0])+"/approve", nil, map[string]any{"note": *noteText}, &pr); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cl.out, "Approved. %s is now canonical at commit %s.\n", pr.Document.Path, pr.Commit)
	return err
}

func (cl *cli) reject(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("reject", flag.ContinueOnError)
	reason := fs.String("reason", "", "why it is rejected (required)")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(1, rest, "a proposal id"); err != nil {
		return err
	}
	if err := cl.c.do(ctx, "POST", "/v1/proposals/"+url.PathEscape(rest[0])+"/reject", nil, map[string]any{"reason": *reason}, nil); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cl.out, "Rejected.")
	return err
}

func (cl *cli) withdraw(ctx context.Context, args []string) error {
	if err := exactly(1, args, "a proposal id"); err != nil {
		return err
	}
	if err := cl.c.do(ctx, "POST", "/v1/proposals/"+url.PathEscape(args[0])+"/withdraw", nil, nil, nil); err != nil {
		return err
	}
	_, err := fmt.Fprintln(cl.out, "Withdrawn.")
	return err
}

// --- notes ---

func (cl *cli) notes(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("notes", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	status := fs.String("status", "active", "active, dismissed, promoted, or all")
	limit := fs.Int("limit", 50, "how many")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(0, rest, ""); err != nil {
		return err
	}
	p, err := project()
	if err != nil {
		return err
	}
	q := url.Values{"limit": {strconv.Itoa(*limit)}}
	if *status != "all" {
		q.Set("status", *status)
	}
	var res list[note]
	if err := cl.c.do(ctx, "GET", projectPath(p, "/notes"), q, nil, &res); err != nil {
		return err
	}
	rows := make([][]string, 0, len(res.Items))
	for _, n := range res.Items {
		text := strings.Join(strings.Fields(n.Text), " ")
		if len(text) > 80 {
			text = text[:77] + "..."
		}
		rows = append(rows, []string{n.ID, n.Status, n.Via + " " + n.Label, n.CreatedAt.Local().Format(time.DateOnly), text})
	}
	return cl.table("ID\tSTATUS\tVIA\tDATE\tTEXT", rows)
}

func (cl *cli) addNote(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("note", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	tags := fs.String("tags", "", "comma-separated tags")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("expected the note text")
	}
	p, err := project()
	if err != nil {
		return err
	}
	var n note
	err = cl.c.do(ctx, "POST", projectPath(p, "/notes"), nil, map[string]any{"text": strings.Join(rest, " "), "tags": splitList(*tags)}, &n)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cl.out, "Saved note %s.\n", n.ID)
	return err
}

func (cl *cli) dismiss(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("dismiss", flag.ContinueOnError)
	project := cl.projectFlag(fs)
	reason := fs.String("reason", "", "why")
	rest, err := flags(fs, args)
	if err != nil {
		return err
	}
	if err := exactly(1, rest, "a note id"); err != nil {
		return err
	}
	p, err := project()
	if err != nil {
		return err
	}
	if err := cl.c.do(ctx, "POST", projectPath(p, "/notes/"+url.PathEscape(rest[0])+"/dismiss"), nil, map[string]any{"reason": *reason}, nil); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cl.out, "Dismissed.")
	return err
}
