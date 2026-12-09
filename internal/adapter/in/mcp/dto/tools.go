// Package dto holds the data transfer objects of the MCP server: the
// arguments of each tool. The jsonschema tags become the tool's input schema,
// so they are written for the agent that calls the tool.
package dto

// GetContextInput is the input of get_context.
type GetContextInput struct {
	Project   string `json:"project,omitempty" jsonschema:"Project slug. Optional when the token is limited to one project or the user has only one."`
	Task      string `json:"task,omitempty" jsonschema:"What you are about to do, in a sentence. Leave empty for just the pinned documents and recent notes."`
	MaxTokens int    `json:"max_tokens,omitempty" jsonschema:"Size budget for the result, 500 to 32000. Default 4000."`
}

// SearchInput is the input of search_context.
type SearchInput struct {
	Project      string `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Query        string `json:"query" jsonschema:"What to look for."`
	Limit        int    `json:"limit,omitempty" jsonschema:"Maximum results, up to 50. Default 10."`
	IncludeNotes bool   `json:"include_notes,omitempty" jsonschema:"Also search unverified notes."`
}

// GetDocumentInput is the input of get_document.
type GetDocumentInput struct {
	Project  string `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	ID       string `json:"id,omitempty" jsonschema:"Document id. Give this or path."`
	Path     string `json:"path,omitempty" jsonschema:"Document path within the project, for example architecture/overview.md. Give this or id."`
	Revision string `json:"revision,omitempty" jsonschema:"Read the document as it was at this revision. Default: current."`
}

// ListDocumentsInput is the input of list_documents.
type ListDocumentsInput struct {
	Project string `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Type    string `json:"type,omitempty" jsonschema:"Only documents of this type: architecture, decision, convention, runbook or reference."`
	Tag     string `json:"tag,omitempty" jsonschema:"Only documents with this tag."`
}

// AddNoteInput is the input of add_note.
type AddNoteInput struct {
	Project string   `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Text    string   `json:"text" jsonschema:"One self-contained fact, written so it makes sense without this conversation."`
	Tags    []string `json:"tags,omitempty" jsonschema:"Optional lower-case tags."`
}

// ProposeInput is the input of propose_change.
type ProposeInput struct {
	Project     string   `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Action      string   `json:"action" jsonschema:"create, update or delete."`
	DocumentID  string   `json:"document_id,omitempty" jsonschema:"The document to update or delete."`
	BaseVersion string   `json:"base_version,omitempty" jsonschema:"For update and delete: the version you read with get_document."`
	Path        string   `json:"path,omitempty" jsonschema:"For create, or to move a document: lower-case path ending in .md, for example decisions/0007-queues.md."`
	Title       string   `json:"title,omitempty" jsonschema:"Document title. Required for create."`
	Type        string   `json:"type,omitempty" jsonschema:"architecture, decision, convention, runbook or reference. Required for create."`
	Owner       string   `json:"owner,omitempty" jsonschema:"Who is accountable for the document. Defaults to you."`
	Tags        []string `json:"tags,omitempty" jsonschema:"Lower-case tags."`
	Pinned      *bool    `json:"pinned,omitempty" jsonschema:"Pinned documents are always included in get_context."`
	Body        string   `json:"body,omitempty" jsonschema:"The full Markdown body. Required for create. For an update, the complete new body, not a diff."`
	Rationale   string   `json:"rationale,omitempty" jsonschema:"Why this change is right. Reviewers read this."`
	ReviewBy    string   `json:"review_by,omitempty" jsonschema:"The day by which someone should check the document again, as YYYY-MM-DD. Pass none to remove it."`
	CodePaths   []string `json:"code_paths,omitzero" jsonschema:"Files, directories or patterns in the code that the document describes, relative to the root of the repository, such as internal/api or migrations/*.sql. When a change to one is reported, the document is flagged for review. An empty list removes them."`
	FromNote    string   `json:"from_note,omitempty" jsonschema:"Id of a note this proposal makes canonical."`
	MoreNotes   []string `json:"more_notes,omitempty" jsonschema:"Ids of further notes the same proposal makes canonical, when one document is made from several notes."`
}

// ListProposalsInput is the input of list_proposals.
type ListProposalsInput struct {
	Project string `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Status  string `json:"status,omitempty" jsonschema:"pending, approved, rejected or withdrawn. Default: all."`
}
