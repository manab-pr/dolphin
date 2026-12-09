package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// importFile is one file dolphin import found, and what it would become.
type importFile struct {
	// source is the file as the person would name it.
	source string
	// path, title and docType are the document's; body its Markdown.
	path, title, docType, body string
	// tags and pinned are the document's own, when what is imported is a
	// document already; why is the proposal's rationale, when not the
	// usual one.
	tags   []string
	pinned bool
	why    string
	// skip says why the file cannot be imported, if it cannot.
	skip string
}

// What dolphin import does with a file.
const (
	importCreate    = "new"
	importUpdate    = "changed"
	importUnchanged = "unchanged"
	importPending   = "waiting for review"
	importSkipped   = "skipped"
)

// maxImportFiles bounds one run, so that a wrong directory does not fill
// the review queue.
const maxImportFiles = 200

func (a *app) importCmd() *cobra.Command {
	var (
		dryRun          bool
		docType, prefix string
		tags            []string
	)
	cmd := &cobra.Command{
		Use:   "import <file-or-directory>...",
		Short: "Propose the context files you already have as documents",
		Long: `Propose existing Markdown files as documents: CLAUDE.md, AGENTS.md,
Cursor rules, ADRs, a docs folder. Each file becomes one proposal, so an
approver still decides what becomes canonical.

In a directory, import takes Markdown files (.md, .markdown, .mdx, .mdc) and the
agent instruction files it knows, and leaves out dependencies, build output,
hidden directories, changelogs and licences. A file you name is always
taken. The document's path follows the file's, its title is the first
heading, and its type is a guess from the path that --type overrides.

Run it again at any time: a file the project already has is left alone, a
file that changed becomes a proposal to update the document, and a file
still waiting for review is not proposed twice. Look at --dry-run first:
what you import is shared with the project.`,
		Example: `  dolphin import CLAUDE.md docs/ --dry-run
  dolphin import docs/adr --type decision --prefix backend --tags adr`,
		GroupID: groupKnowledge,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			project, err := a.requireProject()
			if err != nil {
				return err
			}
			if docType != "" {
				if _, err := domain.ParseDocType(docType); err != nil {
					return err
				}
			}
			if prefix != "" {
				if err := domain.ValidateDocPath(strings.Trim(prefix, "/") + "/x.md"); err != nil {
					return err
				}
			}
			files, err := collectImport(args, strings.Trim(prefix, "/"), docType)
			if err != nil {
				return err
			}
			if len(files) == 0 {
				return errors.New(errmsg.ImportNothing)
			}
			if len(files) > maxImportFiles {
				return fmt.Errorf(errmsg.ImportTooMany, len(files), maxImportFiles)
			}
			ctx := cmd.Context()
			var existing dto.DocumentList
			if err := a.client.do(ctx, "GET", projectPath(project, "/documents"), nil, nil, &existing); err != nil {
				return err
			}
			var pending dto.List[dto.Proposal]
			if err := a.client.do(ctx, "GET", projectPath(project, "/proposals"), url.Values{"status": {"pending"}, "limit": {"200"}}, nil, &pending); err != nil {
				return err
			}
			waiting := map[string]bool{}
			for _, p := range pending.Items {
				waiting[p.Document.Path] = true
			}

			rows := make([][]string, 0, len(files))
			counts := map[string]int{}
			failed := 0
			for _, f := range files {
				action, detail := importSkipped, f.skip
				if f.skip == "" {
					action, detail, err = a.importOne(ctx, project, f, existing.Items, waiting, tags, dryRun)
					if err != nil {
						// One refused file does not stop the others.
						action, detail = importSkipped, err.Error()
						failed++
					}
				}
				counts[action]++
				rows = append(rows, []string{f.source, f.path, f.docType, action, detail})
			}
			if err := a.table([]string{"FILE", "DOCUMENT", "TYPE", "", ""}, rows); err != nil {
				return err
			}
			proposed := counts[importCreate] + counts[importUpdate]
			switch {
			case dryRun:
				err = a.printf("\nWould propose %d (%d new, %d changed). Nothing was sent.\n", proposed, counts[importCreate], counts[importUpdate])
			case proposed == 0:
				err = a.printf("\nNothing to propose.\n")
			default:
				err = a.printf("\nProposed %d (%d new, %d changed). An approver can review them with:\n\n  dolphin proposals\n",
					proposed, counts[importCreate], counts[importUpdate])
			}
			if err != nil {
				return err
			}
			if failed > 0 {
				return fmt.Errorf(errmsg.ImportSomeRefused, failed)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&dryRun, "dry-run", false, "show what would be proposed and send nothing")
	f.StringVar(&docType, "type", "", "give every document this type instead of guessing: architecture, decision, convention, runbook or reference")
	f.StringVar(&prefix, "prefix", "", "put the documents under this directory in the project, such as backend")
	f.StringSliceVar(&tags, "tags", nil, "comma-separated tags for every document")
	return cmd
}

// importOne proposes one file, or says why not. It returns what it did
// and a detail to show: the proposal's id, or the document's.
func (a *app) importOne(ctx context.Context, project string, f importFile, docs []dto.Document, waiting map[string]bool, tags []string, dryRun bool) (string, string, error) {
	if waiting[f.path] {
		return importPending, "", nil
	}
	req := dto.ProposeRequest{
		Action: "create", Path: f.path, Title: f.title, Type: f.docType, Tags: slices.Concat(f.tags, tags), Body: f.body,
		Rationale: cmp.Or(f.why, "Imported from "+f.source+" with dolphin import."),
	}
	if f.pinned {
		req.Pinned = new(true)
	}
	action := importCreate
	if at := slices.IndexFunc(docs, func(d dto.Document) bool { return d.Path == f.path }); at >= 0 {
		var current dto.DocumentView
		if err := a.client.do(ctx, "GET", projectPath(project, "/documents/"+url.PathEscape(docs[at].ID)), nil, nil, &current); err != nil {
			return "", "", err
		}
		if strings.TrimSpace(current.Document.Body) == strings.TrimSpace(f.body) {
			return importUnchanged, "", nil
		}
		// The document keeps the title, type and tags it was approved with.
		action = importUpdate
		req = dto.ProposeRequest{
			Action: "update", DocumentID: current.Document.ID, BaseVersion: current.Document.Version, Body: f.body,
			Rationale: cmp.Or(f.why, "Imported again from "+f.source+" with dolphin import."),
		}
	}
	if dryRun {
		return action, f.title, nil
	}
	var prop dto.Proposal
	if err := a.client.do(ctx, "POST", projectPath(project, "/proposals"), nil, req, &prop); err != nil {
		return "", "", err
	}
	return action, "proposal " + prop.ID, nil
}

// collectImport finds the files under the given paths and works out the
// document each would be. Files come back in the order of their document
// paths, each once.
func collectImport(args []string, prefix, docType string) ([]importFile, error) {
	var files []importFile
	seen := map[string]bool{}
	add := func(file, rel string) error {
		abs, err := filepath.Abs(file)
		if err != nil {
			return err
		}
		if seen[abs] {
			return nil
		}
		seen[abs] = true
		files = append(files, readImport(file, rel, prefix, docType))
		return nil
	}
	for _, arg := range args {
		info, err := os.Stat(arg)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			// A file given by name keeps only its name: where it lies on
			// this machine says nothing about the project.
			if err := add(arg, filepath.Base(arg)); err != nil {
				return nil, err
			}
			continue
		}
		err = filepath.WalkDir(arg, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != arg && !importDir(d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			// Regular files only: a link may lead out of the directory.
			if !d.Type().IsRegular() || !importName(d.Name()) {
				return nil
			}
			rel, err := filepath.Rel(arg, path)
			if err != nil {
				return err
			}
			return add(path, rel)
		})
		if err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(files, func(a, b importFile) int { return strings.Compare(a.path, b.path) })
	// Two files may come to one document path, such as README.md and
	// readme.mdc: the first keeps it.
	taken := map[string]string{}
	for i := range files {
		f := &files[i]
		if f.skip != "" {
			continue
		}
		if other, ok := taken[f.path]; ok {
			f.skip = fmt.Sprintf(errmsg.ImportSamePath, other)
			continue
		}
		taken[f.path] = f.source
	}
	return files, nil
}

// Directories a walk enters although hidden, for the agent files in them.
var importHiddenDirs = []string{".cursor", ".github", ".claude", ".windsurf", ".clinerules"}

// Directories that hold other people's text or generated files.
var importSkipDirs = []string{"node_modules", "vendor", "dist", "build", "target", "out", "coverage", "third_party",
	"issue_template", "pull_request_template", "workflows"}

func importDir(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(name, ".") {
		return slices.Contains(importHiddenDirs, lower)
	}
	return !slices.Contains(importSkipDirs, lower)
}

// File name endings a directory walk takes as Markdown.
var importExts = []string{".md", ".markdown", ".mdx", ".mdc"}

// Agent instruction files that are Markdown without saying so.
var importBareNames = []string{".cursorrules", ".windsurfrules", ".clinerules"}

// Markdown files that are not knowledge about the system.
var importSkipFiles = []string{"changelog", "license", "licence", "code_of_conduct", "security", "pull_request_template",
	"issue_template", "notice", "authors", "contributors"}

// importName reports whether a directory walk takes a file of this name.
func importName(name string) bool {
	lower := strings.ToLower(name)
	if slices.Contains(importBareNames, lower) {
		return true
	}
	ext := filepath.Ext(lower)
	if !slices.Contains(importExts, ext) {
		return false
	}
	return !slices.Contains(importSkipFiles, strings.TrimSuffix(lower, ext))
}

// readImport reads a file and works out its document. rel is the file's
// path below the directory that was given.
func readImport(file, rel, prefix, docType string) importFile {
	f := importFile{source: filepath.ToSlash(file), path: importPath(rel, prefix)}
	if err := domain.ValidateDocPath(f.path); err != nil {
		f.skip = err.Error()
		return f
	}
	info, err := os.Stat(file)
	if err != nil {
		f.skip = err.Error()
		return f
	}
	if info.Size() > domain.MaxDocBodyLen {
		f.skip = fmt.Sprintf(errmsg.ImportTooLarge, info.Size()>>10, domain.MaxDocBodyLen>>10)
		return f
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		f.skip = err.Error()
		return f
	}
	if !utf8.Valid(raw) {
		f.skip = errmsg.ImportNotText
		return f
	}
	meta, body := frontMatter(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	f.body = strings.TrimSpace(body) + "\n"
	if strings.TrimSpace(body) == "" {
		f.skip = errmsg.ImportEmpty
		return f
	}
	f.title = importTitle(meta, body, rel)
	f.docType = docType
	if f.docType == "" {
		f.docType = guessDocType(rel)
	}
	return f
}

var importBadChars = regexp.MustCompile(`[^a-z0-9._-]+`)

// importPath turns a file's path into a document path: lower case, with
// the characters a document path may not hold replaced, without the dots
// that hide a file, and ending in .md.
func importPath(rel, prefix string) string {
	rel = strings.ToLower(filepath.ToSlash(rel))
	if ext := filepath.Ext(rel); slices.Contains(importExts, ext) {
		rel = strings.TrimSuffix(rel, ext)
	}
	var segments []string
	if prefix != "" {
		segments = strings.Split(prefix, "/")
	}
	for seg := range strings.SplitSeq(rel, "/") {
		seg = strings.Trim(importBadChars.ReplaceAllString(seg, "-"), ".-_")
		if seg != "" {
			segments = append(segments, seg)
		}
	}
	return strings.Join(segments, "/") + ".md"
}

// frontMatter splits the YAML block a Markdown file may start with from
// its body, and returns the block's plain "key: value" lines.
func frontMatter(text string) (map[string]string, string) {
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return nil, text
	}
	block, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		if block, ok = strings.CutSuffix(rest, "\n---"); !ok {
			return nil, text
		}
	}
	meta := map[string]string{}
	for line := range strings.SplitSeq(block, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(key, " ") || strings.HasPrefix(key, "#") {
			continue
		}
		meta[strings.ToLower(strings.TrimSpace(key))] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return meta, body
}

// maxImportTitle bounds a title taken from a file.
const maxImportTitle = 120

// importTitle is the document's title: the one the file gives itself, its
// first heading, or its name in words.
func importTitle(meta map[string]string, body, rel string) string {
	title := meta["title"]
	if title == "" {
		fenced := false
		for line := range strings.SplitSeq(body, "\n") {
			if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
				fenced = !fenced
			}
			if heading, ok := strings.CutPrefix(line, "# "); ok && !fenced {
				title = strings.TrimSpace(strings.Trim(strings.TrimSpace(heading), "#"))
				break
			}
		}
	}
	if title == "" {
		title = meta["description"]
	}
	if title == "" {
		name := filepath.Base(rel)
		name = strings.Trim(strings.TrimSuffix(name, filepath.Ext(name)), ".")
		title = strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == '.' }), " ")
		if title != "" {
			title = strings.ToUpper(title[:1]) + title[1:]
		}
	}
	if r := []rune(title); len(r) > maxImportTitle {
		title = strings.TrimSpace(string(r[:maxImportTitle]))
	}
	return title
}

// Words in a file's path that tell its type, most telling first.
var importTypeHints = []struct {
	docType domain.DocType
	words   []string
}{
	{domain.DocDecision, []string{"adr", "adrs", "decision", "decisions", "rfc", "rfcs"}},
	{domain.DocRunbook, []string{"runbook", "runbooks", "playbook", "playbooks", "oncall", "on-call", "incident", "incidents", "troubleshooting", "operations", "ops"}},
	{domain.DocArchitecture, []string{"architecture", "arch", "design", "designs", "overview"}},
	{domain.DocConvention, []string{"claude", "agents", "gemini", "copilot-instructions", "cursorrules", "windsurfrules", "clinerules",
		"rules", "convention", "conventions", "style", "styleguide", "guidelines", "contributing", "standards"}},
}

// guessDocType guesses a document's type from the words in its file's
// path; what it cannot place is reference.
func guessDocType(rel string) string {
	words := strings.FieldsFunc(strings.ToLower(filepath.ToSlash(rel)), func(r rune) bool {
		return r == '/' || r == '.' || r == '_' || r == ' '
	})
	for _, hint := range importTypeHints {
		for _, w := range words {
			if slices.Contains(hint.words, w) || slices.Contains(hint.words, strings.SplitN(w, "-", 2)[0]) {
				return string(hint.docType)
			}
		}
	}
	return string(domain.DocReference)
}
