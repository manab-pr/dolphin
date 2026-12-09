package port

import (
	"context"
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

// KnowledgeStore is the versioned source of truth for approved documents.
// Each org has its own linear history of revisions.
type KnowledgeStore interface {
	// Head returns the org's latest revision, or "" if nothing has been
	// committed yet.
	Head(ctx context.Context, orgID domain.ID) (string, error)
	// Documents returns every document of every project at a revision. An
	// empty revision has no documents.
	Documents(ctx context.Context, orgID domain.ID, revision string) ([]domain.Document, error)
	// Commit records a change on top of c.Parent and makes it the new head.
	// It returns domain.ErrConflict if the head is no longer c.Parent.
	Commit(ctx context.Context, orgID domain.ID, c KnowledgeChange) (string, error)
	// Log returns the commits after since, up to and including the head,
	// oldest first. If since is empty or not in the history, it returns
	// the whole history.
	Log(ctx context.Context, orgID domain.ID, since string) ([]domain.KnowledgeCommit, error)
	// Purge rewrites the org's history so that no revision holds a
	// document of the project, removes what the old history kept, and
	// returns the new head ("" if nothing is left). Changes that were
	// about the project alone disappear from the history; every revision
	// from the first that held one of its documents gets a new name.
	// Purging again does nothing, and finishes a purge that was cut short.
	Purge(ctx context.Context, orgID domain.ID, project string) (string, error)
}

// DocumentPath locates a document in the knowledge store.
type DocumentPath struct {
	Project string
	Path    string
}

// KnowledgeChange is one atomic change to an org's knowledge.
type KnowledgeChange struct {
	Parent string
	// Put writes each document at its project and path.
	Put []domain.Document
	// Remove deletes the documents at these paths.
	Remove    []DocumentPath
	Author    domain.Person
	Committer domain.Person
	// At is kept to the second.
	At         time.Time
	Subject    string
	Body       string
	ProposalID domain.ID
	ReviewerID domain.ID
}

// IndexedDocument is a document prepared for search.
type IndexedDocument struct {
	Document  domain.Document
	ProjectID domain.ID
	Chunks    []domain.Chunk
}

// ChunkHit is a search result from approved knowledge.
type ChunkHit struct {
	Document domain.Document // without Body
	Chunk    domain.Chunk
	Score    float64
}

// NoteHit is a search result from notes.
type NoteHit struct {
	Note  domain.Note
	Score float64
}

// SearchIndex is a rebuildable, searchable copy of the knowledge store's
// head. It is never the source of truth.
type SearchIndex interface {
	// IndexedRevision returns the revision the org's index reflects, or ""
	// if the org has never been indexed.
	IndexedRevision(ctx context.Context, orgID domain.ID) (string, error)
	// ReplaceDocuments makes the org's index hold exactly docs, as of the
	// revision.
	ReplaceDocuments(ctx context.Context, orgID domain.ID, revision string, docs []IndexedDocument) error
	DocumentByID(ctx context.Context, projectID, docID domain.ID) (domain.Document, error)
	DocumentByPath(ctx context.Context, projectID domain.ID, path string) (domain.Document, error)
	// ListDocuments returns a project's documents by path, without bodies.
	ListDocuments(ctx context.Context, projectID domain.ID, filter domain.DocumentFilter) ([]domain.Document, error)
	// SearchChunks returns the best-matching sections of a project's
	// documents. A chunk matches if it contains any of the query's words,
	// ignoring common English stop words; more matches rank higher.
	SearchChunks(ctx context.Context, projectID domain.ID, query string, limit int) ([]ChunkHit, error)
}

// ProposalRepo stores proposals.
type ProposalRepo interface {
	CreateProposal(ctx context.Context, p domain.Proposal) error
	ProposalByID(ctx context.Context, id domain.ID) (domain.Proposal, error)
	ListProposals(ctx context.Context, projectID domain.ID, filter domain.ProposalFilter) ([]domain.Proposal, error)
	// DecideProposal closes a pending proposal. It returns
	// domain.ErrConflict if the proposal is no longer pending.
	DecideProposal(ctx context.Context, id domain.ID, d domain.ProposalDecision) error
	// SetProposalRevision records that an approved proposal's commit has
	// a new name, after the history was rewritten.
	SetProposalRevision(ctx context.Context, id domain.ID, revision string) error
	// ApprovedProposalsForDocument returns a document's approved changes,
	// oldest first.
	ApprovedProposalsForDocument(ctx context.Context, docID domain.ID) ([]domain.Proposal, error)
}

// FlagStore stores the flags on documents whose code changed. A document
// has at most one.
type FlagStore interface {
	// SetFlag flags a document, replacing the flag it has.
	SetFlag(ctx context.Context, f domain.DocumentFlag) error
	// ClearFlag removes a document's flag. It reports whether there was one.
	ClearFlag(ctx context.Context, projectID, docID domain.ID) (bool, error)
	// ListFlags returns a project's flags, the oldest first.
	ListFlags(ctx context.Context, projectID domain.ID) ([]domain.DocumentFlag, error)
}

// NoteStore stores notes and finds the ones relevant to a question.
type NoteStore interface {
	CreateNote(ctx context.Context, n domain.Note) error
	NoteByID(ctx context.Context, id domain.ID) (domain.Note, error)
	// CountNotesByToken counts the notes a token added at or after since,
	// whatever became of them.
	CountNotesByToken(ctx context.Context, tokenID domain.ID, since time.Time) (int, error)
	ListNotes(ctx context.Context, projectID domain.ID, filter domain.NoteFilter) ([]domain.Note, error)
	// SearchNotes returns a project's best-matching active notes, with the
	// same matching rule as SearchIndex.SearchChunks.
	SearchNotes(ctx context.Context, projectID domain.ID, query string, limit int) ([]NoteHit, error)
	// SetNoteStatus moves an active note to another status. It returns
	// domain.ErrConflict if the note is no longer active.
	SetNoteStatus(ctx context.Context, id domain.ID, status domain.NoteStatus, by domain.ID, at time.Time) error
}

// Embedder turns texts into vectors that lie close together when the texts
// mean similar things.
type Embedder interface {
	// Model names the model. Vectors from different models are never
	// compared.
	Model() string
	// Embed returns one vector per text, in order. It returns an error
	// wrapping domain.ErrInvalid when the provider refuses the input itself,
	// for example because a text is too long, so that the caller can skip
	// that text rather than retry it.
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// TextToEmbed is a text the vector index needs a vector for. Key identifies
// the text's content: equal texts share a key, and so a vector.
type TextToEmbed struct {
	Key  string
	Text string
}

// EmbeddedText is the vector of the text with Key.
type EmbeddedText struct {
	Key    string
	Vector []float32
}

// VectorIndex keeps a vector for each section of the search index and each
// active note, per embedding model, and finds those nearest to a query.
// Like the search index, it is rebuildable and never the source of truth.
type VectorIndex interface {
	// TextsToEmbed returns up to limit texts of sections and active notes,
	// across all orgs, that have no vector for the model yet. A section's
	// text is its domain.Chunk.EmbeddingText; a note's is its text.
	TextsToEmbed(ctx context.Context, model string, limit int) ([]TextToEmbed, error)
	// SaveVectors stores vectors for the model. Saving a key again
	// replaces its vector.
	SaveVectors(ctx context.Context, model string, vectors []EmbeddedText) error
	// NearestChunks returns the sections of a project's documents whose
	// vectors for the model are nearest to vector, nearest first, with
	// Score the cosine similarity. Sections without a vector are left out.
	NearestChunks(ctx context.Context, projectID domain.ID, model string, vector []float32, limit int) ([]ChunkHit, error)
	// NearestNotes does the same for a project's active notes.
	NearestNotes(ctx context.Context, projectID domain.ID, model string, vector []float32, limit int) ([]NoteHit, error)
	// PruneVectors removes the vectors no section or active note needs,
	// and every vector of another model. It returns how many it removed.
	PruneVectors(ctx context.Context, model string) (int, error)
}

// Locker serialises work on a key, such as all writes to one org's
// knowledge.
type Locker interface {
	// Lock blocks until the key is free or ctx is done, and returns the
	// function that releases it.
	Lock(ctx context.Context, key string) (unlock func(), err error)
}
