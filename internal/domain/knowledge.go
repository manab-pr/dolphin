package domain

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/manab-pr/dolphin/internal/errmsg"
)

// DocType classifies a canonical document.
type DocType string

const (
	DocArchitecture DocType = "architecture" // how the system is built
	DocDecision     DocType = "decision"     // a decision and its reasons
	DocConvention   DocType = "convention"   // a rule everyone follows
	DocRunbook      DocType = "runbook"      // how to operate something
	DocReference    DocType = "reference"    // anything else worth keeping
)

// DocTypes lists the valid document types.
var DocTypes = []DocType{DocArchitecture, DocDecision, DocConvention, DocRunbook, DocReference}

// ParseDocType validates a document type.
func ParseDocType(s string) (DocType, error) {
	if slices.Contains(DocTypes, DocType(s)) {
		return DocType(s), nil
	}
	return "", Invalidf(errmsg.InvalidDocType)
}

// Document is a piece of approved, canonical knowledge. Its ID is assigned
// by the hub and never changes, even when the document moves.
type Document struct {
	ID      ID
	Project string // project slug
	Path    string // path within the project, for example "architecture/overview.md"
	Title   string
	Type    DocType
	Owner   string // who is accountable for keeping it right
	Tags    []string
	Pinned  bool // pinned documents always come first in assembled context
	// ReviewBy is the day by which someone should check the document
	// again, as YYYY-MM-DD, or empty for none.
	ReviewBy string
	// CodePaths are the places in the code the document describes: files,
	// directories, or patterns such as "internal/api/*.go". When a change
	// to one is reported, the document is flagged for review.
	CodePaths []string
	Body      string
	// Version identifies the document's content. It changes whenever any
	// field changes. It is set by storage on read and ignored on write.
	Version string
}

// Limits on document fields.
const (
	MaxDocPathLen  = 200
	MaxDocPathSegs = 6
	MaxDocBodyLen  = 256 << 10
	MaxTags        = 10
	MaxOwnerLen    = 200
	MaxCodePaths   = 20
	MaxCodePathLen = 200
)

var docSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ValidateDocPath checks a document path within a project: lower-case
// segments of letters, digits, '.', '_' or '-', none starting with '.', and
// ending in ".md". This rules out absolute paths, "..", hidden files and
// anything under ".git".
func ValidateDocPath(p string) error {
	if p == "" || len(p) > MaxDocPathLen {
		return Invalidf(errmsg.PathLength, MaxDocPathLen)
	}
	if !strings.HasSuffix(p, ".md") {
		return Invalidf(errmsg.PathNotMarkdown, p)
	}
	segments := strings.Split(p, "/")
	if len(segments) > MaxDocPathSegs {
		return Invalidf(errmsg.PathTooDeep, p, MaxDocPathSegs)
	}
	for _, seg := range segments {
		if !docSegment.MatchString(seg) {
			return Invalidf(errmsg.PathBadPart, p)
		}
	}
	return nil
}

// NormalizeTags validates tags and returns them sorted without duplicates.
func NormalizeTags(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if err := ValidateSlug(t); err != nil {
			return nil, Invalidf(errmsg.InvalidTag, t)
		}
		out = append(out, t)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxTags {
		return nil, Invalidf(errmsg.TooManyTags, MaxTags)
	}
	return out, nil
}

// ValidateBody checks a document or note body.
func ValidateBody(field, body string, maxLen int) error {
	if strings.TrimSpace(body) == "" {
		return Invalidf(errmsg.FieldEmpty, field)
	}
	if len(body) > maxLen {
		return Invalidf(errmsg.FieldTooLongBytes, field, maxLen)
	}
	return ValidateText(field, body)
}

// ValidateDocument checks every field of a document that is about to be
// proposed, and normalizes its tags.
func ValidateDocument(d *Document) error {
	if err := ValidateSlug(d.Project); err != nil {
		return err
	}
	if err := ValidateDocPath(d.Path); err != nil {
		return err
	}
	if err := ValidateName("title", d.Title); err != nil {
		return err
	}
	if strings.ContainsAny(d.Title, "\r\n") {
		return Invalidf(errmsg.TitleMultiline)
	}
	if _, err := ParseDocType(string(d.Type)); err != nil {
		return err
	}
	if len(d.Owner) > MaxOwnerLen || strings.ContainsAny(d.Owner, "\r\n") {
		return Invalidf(errmsg.OwnerInvalid, MaxOwnerLen)
	}
	if err := validateLine("owner", d.Owner); err != nil {
		return err
	}
	if d.ReviewBy != "" {
		if _, err := time.Parse(time.DateOnly, d.ReviewBy); err != nil {
			return Invalidf(errmsg.ReviewByInvalid, d.ReviewBy)
		}
	}
	tags, err := NormalizeTags(d.Tags)
	if err != nil {
		return err
	}
	d.Tags = tags
	if d.CodePaths, err = NormalizeCodePaths(d.CodePaths); err != nil {
		return err
	}
	return ValidateBody("body", d.Body, MaxDocBodyLen)
}

// Person identifies who made or approved a change.
type Person struct {
	Name  string
	Email string
}

// KnowledgeCommit describes one change recorded in the knowledge history.
type KnowledgeCommit struct {
	Revision string
	// ProposalID and ReviewerID are set on commits the hub made when
	// approving a proposal.
	ProposalID *ID
	ReviewerID *ID
	Author     Person
	Committer  Person
	At         time.Time
}

// ProposalKind is what a proposal does to a document.
type ProposalKind string

const (
	ProposeCreate ProposalKind = "create"
	ProposeUpdate ProposalKind = "update"
	ProposeDelete ProposalKind = "delete"
)

// ParseProposalKind validates a proposal kind.
func ParseProposalKind(s string) (ProposalKind, error) {
	switch ProposalKind(s) {
	case ProposeCreate, ProposeUpdate, ProposeDelete:
		return ProposalKind(s), nil
	}
	return "", Invalidf(errmsg.InvalidAction)
}

// ProposalStatus is where a proposal is in review.
type ProposalStatus string

const (
	ProposalPending   ProposalStatus = "pending"
	ProposalApproved  ProposalStatus = "approved"
	ProposalRejected  ProposalStatus = "rejected"
	ProposalWithdrawn ProposalStatus = "withdrawn"
)

// ParseProposalStatus validates a proposal status.
func ParseProposalStatus(s string) (ProposalStatus, error) {
	switch ProposalStatus(s) {
	case ProposalPending, ProposalApproved, ProposalRejected, ProposalWithdrawn:
		return ProposalStatus(s), nil
	}
	return "", Invalidf(errmsg.InvalidProposal)
}

// MaxRationaleLen bounds a proposal's rationale and a review note.
const MaxRationaleLen = 4000

// Proposal is a change to canonical knowledge waiting for a human decision.
type Proposal struct {
	ID        ID
	OrgID     ID
	ProjectID ID
	Kind      ProposalKind
	// Document is the document as it will be after the change. For a
	// delete it is the document being deleted.
	Document Document
	// BaseVersion and BasePath identify the version the change was made
	// against. Approval fails if the document has changed since. They are
	// empty for a create.
	BaseVersion string
	BasePath    string
	Rationale   string
	// SourceNoteID is set when the proposal promotes a note.
	SourceNoteID *ID
	// MoreNoteIDs are the further notes it promotes, when one document is
	// made from several.
	MoreNoteIDs []ID

	ProposedBy        ID
	ProposedTokenID   ID
	ProposedTokenKind TokenKind
	CreatedAt         time.Time

	Status         ProposalStatus
	ReviewedBy     *ID
	ReviewNote     string
	CommitRevision string // set when approved
	DecidedAt      *time.Time
}

// ProposalFilter narrows a proposal listing, newest first.
type ProposalFilter struct {
	Status ProposalStatus // empty for any
	Limit  int
	Before *ID
}

// ProposalDecision closes a pending proposal.
type ProposalDecision struct {
	Status         ProposalStatus
	ReviewedBy     *ID
	ReviewNote     string
	CommitRevision string
	At             time.Time
}

// NoteStatus is where a note is in its life.
type NoteStatus string

const (
	NoteActive    NoteStatus = "active"    // visible to agents as unverified
	NoteDismissed NoteStatus = "dismissed" // judged wrong or no longer useful
	NotePromoted  NoteStatus = "promoted"  // became part of an approved document
)

// ParseNoteStatus validates a note status.
func ParseNoteStatus(s string) (NoteStatus, error) {
	switch NoteStatus(s) {
	case NoteActive, NoteDismissed, NotePromoted:
		return NoteStatus(s), nil
	}
	return "", Invalidf(errmsg.InvalidNoteStatus)
}

// MaxNoteLen bounds a note's text.
const MaxNoteLen = 8000

// Note is an unverified fact recorded by a developer or an agent. Notes are
// shared at once but are never treated as canonical.
type Note struct {
	ID              ID
	OrgID           ID
	ProjectID       ID
	AuthorID        ID
	TokenID         ID
	TokenKind       TokenKind
	TokenLabel      string
	Text            string
	Tags            []string
	Status          NoteStatus
	CreatedAt       time.Time
	StatusChangedAt *time.Time
	StatusChangedBy *ID
}

// NoteFilter narrows a note listing, newest first.
type NoteFilter struct {
	Status NoteStatus // empty for any
	Limit  int
	Before *ID
}

// DocumentFilter narrows a document listing.
type DocumentFilter struct {
	Type       DocType
	Tag        string
	PinnedOnly bool
}

// Chunk is a searchable section of a document.
type Chunk struct {
	Ordinal int
	Heading string
	Text    string
}

// EmbeddingText is what is embedded for a section of a document titled
// title: the title and heading give the section's text its context.
func (c Chunk) EmbeddingText(title string) string {
	var b strings.Builder
	b.WriteString(title)
	if c.Heading != "" && c.Heading != title {
		b.WriteString("\n")
		b.WriteString(c.Heading)
	}
	b.WriteString("\n\n")
	b.WriteString(c.Text)
	return b.String()
}

// maxChunkLen keeps each search result small enough to fit many in an
// agent's context.
const maxChunkLen = 2000

// ChunkDocument splits a Markdown body into sections at headings, then
// splits long sections at paragraph breaks. Headings inside fenced code
// blocks are not treated as headings.
func ChunkDocument(body string) []Chunk {
	type section struct {
		heading string
		lines   []string
	}
	var (
		sections []section
		cur      section
		inFence  bool
	)
	for line := range strings.SplitSeq(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(trimmed, "#") {
			if heading, ok := markdownHeading(trimmed); ok {
				sections = append(sections, cur)
				cur = section{heading: heading}
			}
		}
		cur.lines = append(cur.lines, line)
	}
	sections = append(sections, cur)

	var chunks []Chunk
	for _, s := range sections {
		text := strings.TrimSpace(strings.Join(s.lines, "\n"))
		if text == "" {
			continue
		}
		for _, part := range splitLong(text, maxChunkLen) {
			chunks = append(chunks, Chunk{Ordinal: len(chunks), Heading: s.heading, Text: part})
		}
	}
	return chunks
}

// markdownHeading returns the text of an ATX heading line such as "## Auth".
func markdownHeading(line string) (string, bool) {
	level := len(line) - len(strings.TrimLeft(line, "#"))
	if level < 1 || level > 6 {
		return "", false
	}
	rest := line[level:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return "", false
	}
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(rest), "#")), true
}

// splitLong splits text into parts of at most maxLen bytes, preferring
// paragraph breaks, then line breaks, then spaces, and never splitting a
// UTF-8 sequence.
func splitLong(text string, maxLen int) []string {
	var parts []string
	for len(text) > maxLen {
		cut := strings.LastIndex(text[:maxLen], "\n\n")
		if cut <= 0 {
			cut = strings.LastIndex(text[:maxLen], "\n")
		}
		if cut <= 0 {
			cut = strings.LastIndex(text[:maxLen], " ")
		}
		if cut <= 0 {
			cut = maxLen
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
		}
		parts = append(parts, strings.TrimSpace(text[:cut]))
		text = strings.TrimSpace(text[cut:])
	}
	if text != "" {
		parts = append(parts, text)
	}
	return parts
}

// Citation is how agents and people refer to approved knowledge: the file in
// the knowledge repository at a revision, for example
// projects/core/errors.md@6b9345d4.
func Citation(project, path, revision string) string {
	if revision == "" {
		revision = "unindexed"
	}
	return "projects/" + project + "/" + path + "@" + revision
}

// NoteKey is a note's text without what does not change its meaning: case,
// spacing, and punctuation at its ends. Notes with the same key say the
// same thing, which agents writing down one fact twice often do.
func NoteKey(text string) string {
	key := strings.Join(strings.Fields(strings.ToLower(text)), " ")
	return strings.TrimFunc(key, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSpace(r) })
}

// NormalizeCodePaths checks a document's code paths and puts them in
// order without repeats. A path is relative to the root of a code
// repository, with "/" between its parts; a "/" at its end is dropped.
func NormalizeCodePaths(paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		p = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(p), "./"), "/")
		if p == "" {
			continue
		}
		if len(p) > MaxCodePathLen || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\r\n\x00") ||
			slices.Contains(strings.Split(p, "/"), "..") {
			return nil, Invalidf(errmsg.CodePathInvalid, MaxCodePathLen, p)
		}
		if _, err := path.Match(p, ""); err != nil {
			return nil, Invalidf(errmsg.CodePathInvalid, MaxCodePathLen, p)
		}
		out = append(out, p)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxCodePaths {
		return nil, Invalidf(errmsg.TooManyCodePaths, MaxCodePaths)
	}
	return out, nil
}

// MatchCodePath reports whether a changed file falls under a document's
// code path. The path matches the file of that name, every file below the
// directory of that name, and, as a pattern, what path.Match matches: "*"
// stands for any run of characters within one part of the path. A pattern
// that ends in "/**" matches everything below what comes before it.
func MatchCodePath(pattern, file string) bool {
	file = strings.TrimPrefix(file, "./")
	pattern = strings.TrimSuffix(pattern, "/**")
	if file == pattern || strings.HasPrefix(file, pattern+"/") {
		return true
	}
	if ok, err := path.Match(pattern, file); err == nil && ok {
		return true
	}
	// A pattern for a directory, such as "services/*/api", covers what is below it.
	parts := strings.Split(file, "/")
	for i := len(parts) - 1; i > 0; i-- {
		if ok, err := path.Match(pattern, strings.Join(parts[:i], "/")); err == nil && ok {
			return true
		}
	}
	return false
}

// DocumentFlag says that code a document describes was reported as
// changed, so the document may no longer be right.
type DocumentFlag struct {
	DocumentID ID
	ProjectID  ID
	FlaggedAt  time.Time
	// Ref is what the reporter called the change, such as a commit or a
	// link to it. It may be empty.
	Ref string
	// Paths are changed files that matched, a few of them.
	Paths []string
}

// MaxFlagPaths is the most changed files a flag keeps.
const MaxFlagPaths = 5
