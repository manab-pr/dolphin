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
	// ApprovedProposalsForDocument returns a document's approved changes,
	// oldest first.
	ApprovedProposalsForDocument(ctx context.Context, docID domain.ID) ([]domain.Proposal, error)
}

// NoteStore stores notes and finds the ones relevant to a question.
type NoteStore interface {
	CreateNote(ctx context.Context, n domain.Note) error
	NoteByID(ctx context.Context, id domain.ID) (domain.Note, error)
	ListNotes(ctx context.Context, projectID domain.ID, filter domain.NoteFilter) ([]domain.Note, error)
	// SearchNotes returns a project's best-matching active notes, with the
	// same matching rule as SearchIndex.SearchChunks.
	SearchNotes(ctx context.Context, projectID domain.ID, query string, limit int) ([]NoteHit, error)
	// SetNoteStatus moves an active note to another status. It returns
	// domain.ErrConflict if the note is no longer active.
	SetNoteStatus(ctx context.Context, id domain.ID, status domain.NoteStatus, by domain.ID, at time.Time) error

	// The methods below keep NoteMemory in step with the store. Each note
	// records the reference of its copy in NoteMemory, if it has one.

	// NotesToRemember returns active notes that have no copy in NoteMemory
	// yet, oldest first, across all orgs.
	NotesToRemember(ctx context.Context, limit int) ([]domain.Note, error)
	// NotesToForget returns notes that are no longer active but still have
	// a copy in NoteMemory, oldest first, across all orgs.
	NotesToForget(ctx context.Context, limit int) ([]NoteMemoryRef, error)
	// SetNoteMemoryRef records the reference of a note's copy; an empty ref
	// records that it has none. It returns domain.ErrNotFound for an
	// unknown note.
	SetNoteMemoryRef(ctx context.Context, id domain.ID, ref string) error
	// ClearNoteMemoryRefs records that no note has a copy, so that every
	// active note is copied again. It returns how many references it
	// cleared.
	ClearNoteMemoryRefs(ctx context.Context) (int, error)
}

// NoteMemoryRef is the reference of a note's copy in NoteMemory.
type NoteMemoryRef struct {
	NoteID domain.ID
	Ref    string
}

// NoteMemory finds notes by meaning rather than by words, for example with
// Mem0. It holds copies of active notes; NoteStore stays the source of
// truth, and callers check every match against it.
type NoteMemory interface {
	// Remember stores a copy of a note and returns its reference.
	Remember(ctx context.Context, n domain.Note) (ref string, err error)
	// Forget removes a copy. Forgetting a copy that is already gone is not
	// an error.
	Forget(ctx context.Context, ref string) error
	// Recall returns the notes of a project that best match a query, best
	// first. It never returns notes of other projects.
	Recall(ctx context.Context, projectID domain.ID, query string, limit int) ([]MemoryMatch, error)
}

// MemoryMatch is a note found by NoteMemory. Score is the provider's own
// relevance score; higher is better.
type MemoryMatch struct {
	NoteID domain.ID
	Score  float64
}

// Locker serialises work on a key, such as all writes to one org's
// knowledge.
type Locker interface {
	// Lock blocks until the key is free or ctx is done, and returns the
	// function that releases it.
	Lock(ctx context.Context, key string) (unlock func(), err error)
}
