package port

import (
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

// ProposalEventKind is what happened to a proposal.
type ProposalEventKind string

const (
	ProposalProposed  ProposalEventKind = "proposal.proposed"
	ProposalApproved  ProposalEventKind = "proposal.approved"
	ProposalRejected  ProposalEventKind = "proposal.rejected"
	ProposalWithdrawn ProposalEventKind = "proposal.withdrawn"
)

// ProposalEvent tells people what happened to a proposal.
type ProposalEvent struct {
	Kind ProposalEventKind
	// Project is the project's slug.
	Project  string
	Proposal domain.Proposal
	// Actor is who proposed the change, or who approved, rejected or
	// withdrew it.
	Actor domain.Person
}

// Notifier tells people about proposals, such as approvers about one that
// waits for review. Notify returns at once: delivery happens later, is
// best effort, and never fails the action that caused it.
type Notifier interface {
	Notify(e ProposalEvent)
}

// Digest says what waits for people across the hub's projects, for a
// notice sent now and then instead of at every event.
type Digest struct {
	// Projects are the projects where something waits, by slug.
	Projects []ProjectDigest
	// NoteAge is how old a note must be to count as waiting.
	NoteAge time.Duration
}

// ProjectDigest is what waits in one project.
type ProjectDigest struct {
	Project string
	// Proposals is how many wait for review, and OldestProposal when the
	// one waiting longest was made.
	Proposals      int
	OldestProposal time.Time
	// Notes is how many active notes are older than the digest's NoteAge:
	// nobody made them a document or dismissed them.
	Notes int
	// Overdue is how many documents are past their review-by day, and
	// Flagged how many describe code that was reported as changed.
	Overdue, Flagged int
	// More reports that there were more proposals or notes than the
	// digest counts, so the numbers are a lower bound.
	More bool
}

// DigestSender sends a digest to where notices go. Like Notify, it
// returns at once and delivery is best effort.
type DigestSender interface {
	SendDigest(d Digest)
}
