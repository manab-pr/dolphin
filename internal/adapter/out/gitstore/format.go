package gitstore

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/object"
	"go.yaml.in/yaml/v3"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// frontMatter is the YAML block at the top of every document file.
type frontMatter struct {
	ID     string   `yaml:"id"`
	Title  string   `yaml:"title"`
	Type   string   `yaml:"type"`
	Owner  string   `yaml:"owner,omitempty"`
	Tags   []string `yaml:"tags,flow,omitempty"`
	Pinned bool     `yaml:"pinned,omitempty"`
	// ReviewBy is quoted in the file, so that YAML reads a text and not a date.
	ReviewBy  string   `yaml:"review_by,omitempty"`
	CodePaths []string `yaml:"code_paths,omitempty"`
}

const fence = "---\n"

// encodeDocument renders a document as front matter followed by its body.
func encodeDocument(d domain.Document) ([]byte, error) {
	meta, err := yaml.Marshal(frontMatter{
		ID: d.ID.String(), Title: d.Title, Type: string(d.Type), Owner: d.Owner, Tags: d.Tags, Pinned: d.Pinned,
		ReviewBy: d.ReviewBy, CodePaths: d.CodePaths,
	})
	if err != nil {
		return nil, fmt.Errorf("encode front matter: %w", err)
	}
	var b bytes.Buffer
	b.WriteString(fence)
	b.Write(meta)
	b.WriteString(fence)
	b.WriteString("\n")
	b.WriteString(strings.TrimRight(d.Body, "\n"))
	b.WriteString("\n")
	return b.Bytes(), nil
}

// decodeDocument parses a document file. It is strict: the hub writes every
// file, so anything unexpected means the repository was changed by hand and
// must be fixed rather than silently half-read.
func decodeDocument(project, path string, content []byte) (domain.Document, error) {
	rest, ok := bytes.CutPrefix(content, []byte(fence))
	if !ok {
		return domain.Document{}, fmt.Errorf(errmsg.FrontMatterMissing)
	}
	meta, body, ok := bytes.Cut(rest, []byte("\n"+fence))
	if !ok {
		return domain.Document{}, fmt.Errorf(errmsg.FrontMatterOpen)
	}
	var fm frontMatter
	dec := yaml.NewDecoder(bytes.NewReader(meta))
	dec.KnownFields(true)
	if err := dec.Decode(&fm); err != nil {
		return domain.Document{}, fmt.Errorf("parse front matter: %w", err)
	}
	id, err := domain.ParseID(fm.ID)
	if err != nil {
		return domain.Document{}, fmt.Errorf("front matter id: %w", err)
	}
	docType, err := domain.ParseDocType(fm.Type)
	if err != nil {
		return domain.Document{}, fmt.Errorf("front matter type: %w", err)
	}
	return domain.Document{
		ID: id, Project: project, Path: path, Title: fm.Title, Type: docType, Owner: fm.Owner,
		Tags: fm.Tags, Pinned: fm.Pinned, ReviewBy: fm.ReviewBy, CodePaths: fm.CodePaths,
		Body: strings.TrimSuffix(strings.TrimPrefix(string(body), "\n"), "\n"),
	}, nil
}

// Commit message trailers that link a commit back to its approval.
const (
	trailerProposal = "Proposal-ID"
	trailerReviewer = "Reviewer-ID"
)

// commitMessage puts the trailers in the last paragraph, after anything
// taken from user input, so input cannot forge them.
func commitMessage(c port.KnowledgeChange) string {
	subject := strings.Join(strings.Fields(c.Subject), " ")
	var b strings.Builder
	b.WriteString(subject)
	b.WriteString("\n\n")
	if body := strings.TrimSpace(c.Body); body != "" {
		b.WriteString(body)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "%s: %s\n%s: %s\n", trailerProposal, c.ProposalID, trailerReviewer, c.ReviewerID)
	return b.String()
}

func toKnowledgeCommit(c *object.Commit) domain.KnowledgeCommit {
	kc := domain.KnowledgeCommit{
		Revision:  c.Hash.String(),
		Author:    domain.Person{Name: c.Author.Name, Email: c.Author.Email},
		Committer: domain.Person{Name: c.Committer.Name, Email: c.Committer.Email},
		At:        c.Committer.When.UTC(),
	}
	paragraphs := strings.Split(strings.TrimSpace(c.Message), "\n\n")
	for line := range strings.SplitSeq(paragraphs[len(paragraphs)-1], "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		id, err := domain.ParseID(strings.TrimSpace(value))
		// A change made without a proposal, such as deleting a project,
		// has zero IDs here.
		if err != nil || id == (domain.ID{}) {
			continue
		}
		switch key {
		case trailerProposal:
			kc.ProposalID = &id
		case trailerReviewer:
			kc.ReviewerID = &id
		}
	}
	return kc
}
