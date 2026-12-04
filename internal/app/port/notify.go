package port

import "github.com/manab-pr/dolphin/internal/domain"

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
