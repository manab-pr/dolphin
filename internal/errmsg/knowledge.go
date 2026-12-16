package errmsg

// Knowledge: documents and proposals.
const (
	// ChangeRefTooLong: the limit.
	ChangeRefTooLong = "ref must be at most %d characters"
	// ChangedPathTooLong: the limit.
	ChangedPathTooLong = "a changed path must be at most %d characters"
	ChangedPathsEmpty  = "name at least one changed file"
	// ChangedPathsTooMany: the limit.
	ChangedPathsTooMany = "at most %d changed files in one report; send the rest in another"
	// DocumentNotFlagged: the document's path.
	DocumentNotFlagged = "%s is not flagged: nothing reported a change to its code since it was last checked"
	// ReportDays: the maximum.
	ReportDays          = "days must be between 1 and %d"
	DocumentRefRequired = "give either a document id or a path"
	// DocumentNotFound: the document id or path, the project slug.
	DocumentNotFound = "document %s in project %q"
	// DocumentNotFoundAt: the document id or path, the project slug, the revision.
	DocumentNotFoundAt = "document %s in project %q at revision %s"
	// DocumentChanged: the document id, its current version.
	DocumentChanged = "document %s has changed since that version; its current version is %s; read it again and redo the change"
	// PathTaken: the path, the project slug.
	PathTaken = "a document already exists at %q in project %q"
	// PathTakenNow: the path.
	PathTakenNow = "another document now exists at %q; propose again with a different path"
	// DocumentExists: the document id.
	DocumentExists = "document %s already exists"
	// DocumentGone: the document id.
	DocumentGone = "document %s no longer exists"
	// RevisionNotFound: the revision.
	RevisionNotFound = "revision %q"
	// KnowledgeChanged: the parent revision the change was made against.
	KnowledgeChanged = "knowledge has changed since revision %q"
	// FileNotFound: the file name in the knowledge repository.
	FileNotFound       = "document %s"
	FrontMatterMissing = "missing front matter"
	FrontMatterOpen    = "unterminated front matter"

	// RationaleTooLong: the limit.
	RationaleTooLong = "rationale must be at most %d bytes"
	// ReviewNoteTooLong: the limit.
	ReviewNoteTooLong = "note must be at most %d bytes"
	// ReasonTooLong: the limit.
	ReasonTooLong = "reason must be at most %d bytes"
	CreateWithID  = "a create must not name an existing document or version"
	// NeedsBase: the action.
	NeedsBase            = "to %s a document, give its id and the version the change was made against"
	UpdateChangesNothing = "the proposed update changes nothing"
	// ProposalNotFound: the proposal id.
	ProposalNotFound = "proposal %s"
	// ProposalNotPending: the proposal id, its status.
	ProposalNotPending = "proposal %s is %s, not pending"
	// ProposalClosed: the proposal id.
	ProposalClosed    = "proposal %s is no longer pending"
	SelfApproval      = "you proposed this change; another approver must review it"
	RejectNeedsReason = "a rejection needs a reason"
	ProposerOnly      = "only the proposer can withdraw a proposal"
	// WithdrawOtherToken: an agent token tried to withdraw a proposal it did not make.
	WithdrawOtherToken = "an agent can withdraw only a proposal it made itself; use your own human token"
)
