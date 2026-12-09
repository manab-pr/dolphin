package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/manab-pr/dolphin/internal/domain"
)

// AuditLog implements port.AuditLog. It only inserts and reads, and
// deletes only what the retention setting says is too old.
type AuditLog struct {
	db *DB
}

// NewAuditLog returns the audit log backed by db.
func NewAuditLog(db *DB) *AuditLog { return &AuditLog{db: db} }

const auditColumns = `id, occurred_at, org_id, actor_user_id, token_id, token_kind, action, outcome,
	project_id, target_type, target_id, detail, request_id`

func (a *AuditLog) Record(ctx context.Context, e domain.AuditEvent) error {
	detail := e.Detail
	if detail == nil {
		detail = map[string]string{}
	}
	_, err := a.db.q(ctx).Exec(ctx,
		`insert into audit_log (`+auditColumns+`) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		e.ID, e.OccurredAt, e.OrgID, e.ActorUserID, e.TokenID, string(e.TokenKind), e.Action, string(e.Outcome),
		e.ProjectID, e.TargetType, e.TargetID, detail, e.RequestID)
	return translate(err)
}

func (a *AuditLog) DeleteBefore(ctx context.Context, cutoff time.Time) (int, error) {
	tag, err := a.db.q(ctx).Exec(ctx, `delete from audit_log where occurred_at < $1`, cutoff)
	if err != nil {
		return 0, translate(err)
	}
	return int(tag.RowsAffected()), nil
}

func (a *AuditLog) List(ctx context.Context, orgID domain.ID, filter domain.AuditFilter) ([]domain.AuditEvent, error) {
	// A nil slice is sent as null, which means any action.
	var actions []string
	if len(filter.Actions) > 0 {
		actions = filter.Actions
	}
	return queryAll(ctx, a.db, scanAuditEvent,
		`select `+auditColumns+`
		   from audit_log
		  where org_id = $1 and ($2::uuid is null or id < $2)
		    and ($4::uuid is null or project_id = $4)
		    and ($5::text[] is null or action = any($5))
		    and ($6::timestamptz is null or occurred_at >= $6)
		  order by id desc
		  limit $3`,
		orgID, filter.Before, filter.Limit, filter.ProjectID, actions, filter.Since)
}

func scanAuditEvent(row pgx.CollectableRow) (domain.AuditEvent, error) {
	var e domain.AuditEvent
	err := row.Scan(&e.ID, &e.OccurredAt, &e.OrgID, &e.ActorUserID, &e.TokenID, &e.TokenKind, &e.Action, &e.Outcome,
		&e.ProjectID, &e.TargetType, &e.TargetID, &e.Detail, &e.RequestID)
	return e, err
}
