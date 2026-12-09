package dto

import "time"

// Document is approved knowledge. Body is left out of listings.
type Document struct {
	ID      string   `json:"id"`
	Project string   `json:"project"`
	Path    string   `json:"path"`
	Title   string   `json:"title"`
	Type    string   `json:"type"`
	Owner   string   `json:"owner,omitempty"`
	Tags    []string `json:"tags"`
	Pinned  bool     `json:"pinned"`
	// ReviewBy is the day to check the document again by, as YYYY-MM-DD.
	ReviewBy string `json:"review_by,omitempty"`
	// CodePaths are the places in the code the document describes.
	CodePaths []string `json:"code_paths,omitempty"`
	Version   string   `json:"version,omitempty"`
	Body      string   `json:"body,omitempty"`
}

// DocumentView is a document at a revision, with how to cite it.
type DocumentView struct {
	Document Document `json:"document"`
	Revision string   `json:"revision"`
	Citation string   `json:"citation"`
	// Flag is set when code the document describes was reported as
	// changed since it was last checked.
	Flag *DocumentFlag `json:"flag,omitempty"`
}

// DocumentFlag says that code a document describes changed.
type DocumentFlag struct {
	FlaggedAt time.Time `json:"flagged_at"`
	Ref       string    `json:"ref,omitempty"`
	Paths     []string  `json:"paths"`
}

// CodeChangeRequest reports that files of the code changed.
type CodeChangeRequest struct {
	// Paths are relative to the root of their repository.
	Paths []string `json:"paths"`
	// Ref says which change it was, such as a commit. Optional.
	Ref string `json:"ref,omitempty"`
}

// CodeChangeResult lists the documents a reported change flagged.
type CodeChangeResult struct {
	Flagged []Document `json:"flagged"`
}

// DocumentList lists a project's documents at the indexed revision.
type DocumentList struct {
	Items    []Document `json:"items"`
	Revision string     `json:"revision"`
}

// Proposal is a proposed change to approved knowledge.
type Proposal struct {
	ID          string     `json:"id"`
	Project     string     `json:"project"`
	Action      string     `json:"action"`
	Status      string     `json:"status"`
	Document    Document   `json:"document"`
	BaseVersion string     `json:"base_version,omitempty"`
	BasePath    string     `json:"base_path,omitempty"`
	Rationale   string     `json:"rationale,omitempty"`
	FromNote    string     `json:"from_note,omitempty"`
	MoreNotes   []string   `json:"more_notes,omitempty"`
	ProposedBy  string     `json:"proposed_by"`
	ProposedVia string     `json:"proposed_via"`
	CreatedAt   time.Time  `json:"created_at"`
	ReviewedBy  string     `json:"reviewed_by,omitempty"`
	ReviewNote  string     `json:"review_note,omitempty"`
	Commit      string     `json:"commit,omitempty"`
	DecidedAt   *time.Time `json:"decided_at,omitzero"`
}

// ProposalView is a proposal prepared for review.
type ProposalView struct {
	Proposal
	Proposer Person  `json:"proposer"`
	Reviewer *Person `json:"reviewer,omitzero"`
	// Diff shows the change against the current document, as a unified
	// diff of the document's fields and body.
	Diff string `json:"diff"`
}

// ProposeRequest proposes a create, update or delete. For an update or a
// delete, DocumentID and BaseVersion name the version the change was made
// against. In an update, empty fields keep their current value.
type ProposeRequest struct {
	Action      string   `json:"action"`
	DocumentID  string   `json:"document_id,omitempty"`
	BaseVersion string   `json:"base_version,omitempty"`
	Path        string   `json:"path,omitempty"`
	Title       string   `json:"title,omitempty"`
	Type        string   `json:"type,omitempty"`
	Owner       string   `json:"owner,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Pinned      *bool    `json:"pinned,omitempty"`
	// ReviewBy is a day as YYYY-MM-DD, or "none" to remove it.
	ReviewBy string `json:"review_by,omitempty"`
	// CodePaths, when present, replaces the document's code paths; an
	// empty list removes them.
	CodePaths []string `json:"code_paths,omitzero"`
	Body      string   `json:"body,omitempty"`
	Rationale string   `json:"rationale,omitempty"`
	FromNote  string   `json:"from_note,omitempty"`
	// MoreNotes are further notes the proposal makes canonical.
	MoreNotes []string `json:"more_notes,omitempty"`
}

// ApproveRequest approves a proposal.
type ApproveRequest struct {
	Note string `json:"note,omitempty"`
}

// RejectRequest rejects a proposal. Reason is required.
type RejectRequest struct {
	Reason string `json:"reason"`
}

// Section is a heading-sized part of a document that matched a search.
type Section struct {
	Document Document `json:"document"`
	Heading  string   `json:"heading,omitempty"`
	Text     string   `json:"text"`
	Citation string   `json:"citation"`
	Score    float64  `json:"score"`
}

// SearchResult holds the matches for a query.
type SearchResult struct {
	Revision string    `json:"revision"`
	Sections []Section `json:"sections"`
	Notes    []Note    `json:"notes,omitempty"`
}

// ContextRequest asks for the context an agent needs for a task.
type ContextRequest struct {
	Task      string `json:"task,omitempty"`
	MaxTokens int    `json:"max_tokens,omitzero"`
}

// Pinned is a pinned document, in full.
type Pinned struct {
	Document Document `json:"document"`
	Citation string   `json:"citation"`
}

// Omitted names something that matched but did not fit the budget.
type Omitted struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Path  string `json:"path,omitempty"`
	Title string `json:"title,omitempty"`
}

// Context is the knowledge assembled for a task.
type Context struct {
	Project         string    `json:"project"`
	Revision        string    `json:"revision"`
	Pinned          []Pinned  `json:"pinned"`
	Sections        []Section `json:"sections"`
	Notes           []Note    `json:"notes"`
	Omitted         []Omitted `json:"omitted"`
	EstimatedTokens int       `json:"estimated_tokens"`
}

// UsageReport says how a project's knowledge was used over some days.
type UsageReport struct {
	Days      int             `json:"days"`
	Since     time.Time       `json:"since"`
	Documents []DocumentUsage `json:"documents"`
	Misses    []SearchMiss    `json:"misses"`
	Searches  int             `json:"searches"`
	Contexts  int             `json:"contexts"`
	// Truncated: there were more events than one report reads.
	Truncated bool `json:"truncated,omitempty"`
}

// DocumentUsage is how one document was used. Reads counts the times it,
// or a section of it, was given to someone.
type DocumentUsage struct {
	Document      Document      `json:"document"`
	Reads         int           `json:"reads"`
	AgentReads    int           `json:"agent_reads"`
	LastReadAt    *time.Time    `json:"last_read_at,omitzero"`
	LastChangedAt *time.Time    `json:"last_changed_at,omitzero"`
	Flag          *DocumentFlag `json:"flag,omitempty"`
}

// SearchMiss is a search that found no section.
type SearchMiss struct {
	Query  string    `json:"query"`
	Count  int       `json:"count"`
	LastAt time.Time `json:"last_at"`
}
