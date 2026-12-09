package domain

import "time"

// AuditOutcome says whether an audited action went ahead.
type AuditOutcome string

const (
	AuditOK     AuditOutcome = "ok"
	AuditDenied AuditOutcome = "denied"
)

// AuditEvent is one append-only record of who did what.
type AuditEvent struct {
	ID          ID
	OccurredAt  time.Time
	OrgID       ID
	ActorUserID ID
	TokenID     ID
	TokenKind   TokenKind
	Action      string // dotted verb, for example "token.issue"
	Outcome     AuditOutcome
	ProjectID   *ID
	TargetType  string
	TargetID    string
	Detail      map[string]string
	RequestID   string
}

// AuditFilter narrows an audit listing. Events are returned newest first.
type AuditFilter struct {
	Limit  int
	Before *ID // return only events older than this event
	// ProjectID, when set, keeps only that project's events.
	ProjectID *ID
	// Actions, when not empty, keeps only events with one of these actions.
	Actions []string
	// Since, when set, keeps only events from that time on.
	Since *time.Time
}
