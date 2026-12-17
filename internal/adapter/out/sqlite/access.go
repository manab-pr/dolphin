package sqlite

import (
	"context"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

// AccessStore implements the org, user, project, membership and token
// repositories.
type AccessStore struct {
	db *DB
}

// NewAccessStore returns the access repositories backed by db.
func NewAccessStore(db *DB) *AccessStore { return &AccessStore{db: db} }

// --- orgs ---

func scanOrg(row scanner) (domain.Org, error) {
	var org domain.Org
	err := row.Scan(idDest{&org.ID}, &org.Slug, &org.Name, timeDest{&org.CreatedAt})
	return org, err
}

func (s *AccessStore) CreateOrg(ctx context.Context, org domain.Org) error {
	_, err := s.db.exec(ctx, `insert into orgs (id, slug, name, created_at) values (?, ?, ?, ?)`,
		idArg(org.ID), org.Slug, org.Name, timeArg(org.CreatedAt))
	return err
}

func (s *AccessStore) OrgBySlug(ctx context.Context, slug string) (domain.Org, error) {
	return queryOne(ctx, s.db, scanOrg, `select id, slug, name, created_at from orgs where slug = ?`, slug)
}

func (s *AccessStore) ListOrgs(ctx context.Context) ([]domain.Org, error) {
	return queryAll(ctx, s.db, scanOrg, `select id, slug, name, created_at from orgs order by id`)
}

// --- users ---

const userColumns = `id, org_id, email, name, org_admin, created_at, disabled_at, sso_issuer, sso_subject`

func scanUser(row scanner) (domain.User, error) {
	var u domain.User
	err := row.Scan(idDest{&u.ID}, idDest{&u.OrgID}, &u.Email, &u.Name, &u.OrgAdmin,
		timeDest{&u.CreatedAt}, nullTimeDest{&u.DisabledAt}, &u.SSOIssuer, &u.SSOSubject)
	return u, err
}

func (s *AccessStore) CreateUser(ctx context.Context, u domain.User) error {
	_, err := s.db.exec(ctx, `insert into users (`+userColumns+`) values (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		idArg(u.ID), idArg(u.OrgID), u.Email, u.Name, u.OrgAdmin, timeArg(u.CreatedAt), nullTimeArg(u.DisabledAt), u.SSOIssuer, u.SSOSubject)
	return err
}

func (s *AccessStore) UserByID(ctx context.Context, id domain.ID) (domain.User, error) {
	return queryOne(ctx, s.db, scanUser, `select `+userColumns+` from users where id = ?`, idArg(id))
}

func (s *AccessStore) UserByEmail(ctx context.Context, orgID domain.ID, email string) (domain.User, error) {
	return queryOne(ctx, s.db, scanUser, `select `+userColumns+` from users where org_id = ? and email = ?`, idArg(orgID), email)
}

func (s *AccessStore) UserBySSO(ctx context.Context, orgID domain.ID, issuer, subject string) (domain.User, error) {
	if subject == "" {
		return domain.User{}, domain.ErrNotFound
	}
	return queryOne(ctx, s.db, scanUser,
		`select `+userColumns+` from users where org_id = ? and sso_issuer = ? and sso_subject = ?`, idArg(orgID), issuer, subject)
}

func (s *AccessStore) SetUserSSO(ctx context.Context, id domain.ID, issuer, subject string) error {
	// One statement decides, so two links of one account cannot both win.
	n, err := s.db.exec(ctx,
		`update users set sso_issuer = ?1, sso_subject = ?2
		 where id = ?3 and (?2 = '' or sso_subject = '' or (sso_issuer = ?1 and sso_subject = ?2))`, issuer, subject, idArg(id))
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.UserByID(ctx, id); err != nil {
			return err
		}
		return domain.ErrConflict
	}
	return nil
}

func (s *AccessStore) UsersByOrg(ctx context.Context, orgID domain.ID) ([]domain.User, error) {
	return queryAll(ctx, s.db, scanUser, `select `+userColumns+` from users where org_id = ? order by id`, idArg(orgID))
}

func (s *AccessStore) SetUserDisabled(ctx context.Context, id domain.ID, at *time.Time) error {
	n, err := s.db.exec(ctx, `update users set disabled_at = ? where id = ?`, nullTimeArg(at), idArg(id))
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// --- projects ---

const projectColumns = `id, org_id, slug, name, require_distinct_approver, created_at`

func scanProject(row scanner) (domain.Project, error) {
	var p domain.Project
	err := row.Scan(idDest{&p.ID}, idDest{&p.OrgID}, &p.Slug, &p.Name, &p.RequireDistinctApprover, timeDest{&p.CreatedAt})
	return p, err
}

func (s *AccessStore) CreateProject(ctx context.Context, p domain.Project) error {
	_, err := s.db.exec(ctx, `insert into projects (`+projectColumns+`) values (?, ?, ?, ?, ?, ?)`,
		idArg(p.ID), idArg(p.OrgID), p.Slug, p.Name, p.RequireDistinctApprover, timeArg(p.CreatedAt))
	return err
}

func (s *AccessStore) ProjectByID(ctx context.Context, id domain.ID) (domain.Project, error) {
	return queryOne(ctx, s.db, scanProject, `select `+projectColumns+` from projects where id = ?`, idArg(id))
}

func (s *AccessStore) ProjectBySlug(ctx context.Context, orgID domain.ID, slug string) (domain.Project, error) {
	return queryOne(ctx, s.db, scanProject,
		`select `+projectColumns+` from projects where org_id = ? and slug = ?`, idArg(orgID), slug)
}

func (s *AccessStore) ProjectsByOrg(ctx context.Context, orgID domain.ID) ([]domain.Project, error) {
	return queryAll(ctx, s.db, scanProject,
		`select `+projectColumns+` from projects where org_id = ? order by slug`, idArg(orgID))
}

func (s *AccessStore) ProjectsByMember(ctx context.Context, userID domain.ID) ([]domain.Project, error) {
	return queryAll(ctx, s.db, scanProject,
		`select p.id, p.org_id, p.slug, p.name, p.require_distinct_approver, p.created_at
		   from projects p
		   join memberships m on m.project_id = p.id
		  where m.user_id = ?
		  order by p.slug`, idArg(userID))
}

// DeleteProject removes the project and the records that belong to it, in
// one transaction. Search rows go before the rows they index, and
// proposals before notes, which they may point to.
func (s *AccessStore) DeleteProject(ctx context.Context, id domain.ID) error {
	return s.db.WithinTx(ctx, func(ctx context.Context) error {
		project := idArg(id)
		for _, stmt := range []string{
			`delete from notes_search where note_id in (select id from notes where project_id = ?)`,
			`delete from document_chunks where project_id = ?`,
			`delete from chunk_keys where project_id = ?`,
			`delete from memberships where project_id = ?`,
			`delete from tokens where project_id = ?`,
			`delete from invites where project_id = ?`,
			`delete from proposals where project_id = ?`,
			`delete from notes where project_id = ?`,
			`delete from documents where project_id = ?`,
			`delete from document_flags where project_id = ?`,
		} {
			if _, err := s.db.exec(ctx, stmt, project); err != nil {
				return err
			}
		}
		n, err := s.db.exec(ctx, `delete from projects where id = ?`, project)
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrNotFound
		}
		return nil
	})
}

// --- memberships ---

const membershipColumns = `project_id, user_id, role, created_at`

func scanMembership(row scanner) (domain.Membership, error) {
	var m domain.Membership
	err := row.Scan(idDest{&m.ProjectID}, idDest{&m.UserID}, &m.Role, timeDest{&m.CreatedAt})
	return m, err
}

func (s *AccessStore) UpsertMembership(ctx context.Context, m domain.Membership) error {
	_, err := s.db.exec(ctx,
		`insert into memberships (`+membershipColumns+`) values (?, ?, ?, ?)
		 on conflict (project_id, user_id) do update set role = excluded.role`,
		idArg(m.ProjectID), idArg(m.UserID), string(m.Role), timeArg(m.CreatedAt))
	return err
}

func (s *AccessStore) DeleteMembership(ctx context.Context, projectID, userID domain.ID) error {
	n, err := s.db.exec(ctx, `delete from memberships where project_id = ? and user_id = ?`, idArg(projectID), idArg(userID))
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *AccessStore) Membership(ctx context.Context, projectID, userID domain.ID) (domain.Membership, error) {
	return queryOne(ctx, s.db, scanMembership,
		`select `+membershipColumns+` from memberships where project_id = ? and user_id = ?`, idArg(projectID), idArg(userID))
}

func (s *AccessStore) MembershipsByProject(ctx context.Context, projectID domain.ID) ([]domain.Membership, error) {
	return queryAll(ctx, s.db, scanMembership,
		`select `+membershipColumns+` from memberships where project_id = ? order by created_at, user_id`, idArg(projectID))
}

// --- tokens ---

const tokenColumns = `id, user_id, kind, label, hash, project_id, created_at, expires_at, revoked_at, last_used_at, idle_seconds, session, user_agent, created_from, last_used_from`

func scanToken(row scanner) (domain.Token, error) {
	var (
		t    domain.Token
		hash []byte
		idle int64
	)
	err := row.Scan(idDest{&t.ID}, idDest{&t.UserID}, &t.Kind, &t.Label, &hash, nullIDDest{&t.ProjectID},
		timeDest{&t.CreatedAt}, nullTimeDest{&t.ExpiresAt}, nullTimeDest{&t.RevokedAt}, nullTimeDest{&t.LastUsedAt}, &idle,
		&t.Session, &t.UserAgent, &t.CreatedFrom, &t.LastUsedFrom)
	t.IdleTimeout = time.Duration(idle) * time.Second
	copy(t.Hash[:], hash)
	return t, err
}

func (s *AccessStore) CreateToken(ctx context.Context, t domain.Token) error {
	_, err := s.db.exec(ctx, `insert into tokens (`+tokenColumns+`) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		idArg(t.ID), idArg(t.UserID), string(t.Kind), t.Label, t.Hash[:], nullIDArg(t.ProjectID),
		timeArg(t.CreatedAt), nullTimeArg(t.ExpiresAt), nullTimeArg(t.RevokedAt), nullTimeArg(t.LastUsedAt), int64(t.IdleTimeout/time.Second),
		t.Session, t.UserAgent, t.CreatedFrom, t.LastUsedFrom)
	return err
}

func (s *AccessStore) TokenByID(ctx context.Context, id domain.ID) (domain.Token, error) {
	return queryOne(ctx, s.db, scanToken, `select `+tokenColumns+` from tokens where id = ?`, idArg(id))
}

func (s *AccessStore) TokenByHash(ctx context.Context, hash domain.TokenHash) (domain.Token, error) {
	return queryOne(ctx, s.db, scanToken, `select `+tokenColumns+` from tokens where hash = ?`, hash[:])
}

func (s *AccessStore) TokensByUser(ctx context.Context, userID domain.ID) ([]domain.Token, error) {
	return queryAll(ctx, s.db, scanToken, `select `+tokenColumns+` from tokens where user_id = ? order by id desc`, idArg(userID))
}

func (s *AccessStore) RevokeToken(ctx context.Context, id domain.ID, at time.Time) error {
	n, err := s.db.exec(ctx, `update tokens set revoked_at = coalesce(revoked_at, ?) where id = ?`, timeArg(at), idArg(id))
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *AccessStore) TouchToken(ctx context.Context, id domain.ID, at time.Time, from string) error {
	n, err := s.db.exec(ctx, `update tokens set last_used_at = ?, last_used_from = ? where id = ?`, timeArg(at), from, idArg(id))
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// --- invites ---

const inviteColumns = `id, org_id, email, name, org_admin, project_id, role, hash, created_by, created_at, expires_at, used_at, used_by, revoked_at`

func scanInvite(row scanner) (domain.Invite, error) {
	var (
		i    domain.Invite
		role *string
		hash []byte
	)
	err := row.Scan(idDest{&i.ID}, idDest{&i.OrgID}, &i.Email, &i.Name, &i.OrgAdmin, nullIDDest{&i.ProjectID}, &role, &hash,
		idDest{&i.CreatedBy}, timeDest{&i.CreatedAt}, timeDest{&i.ExpiresAt}, nullTimeDest{&i.UsedAt}, nullIDDest{&i.UsedBy},
		nullTimeDest{&i.RevokedAt})
	if role != nil {
		i.Role = domain.Role(*role)
	}
	copy(i.Hash[:], hash)
	return i, err
}

func (s *AccessStore) CreateInvite(ctx context.Context, i domain.Invite) error {
	var role any
	if i.Role != "" {
		role = string(i.Role)
	}
	_, err := s.db.exec(ctx, `insert into invites (`+inviteColumns+`) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		idArg(i.ID), idArg(i.OrgID), i.Email, i.Name, i.OrgAdmin, nullIDArg(i.ProjectID), role, i.Hash[:],
		idArg(i.CreatedBy), timeArg(i.CreatedAt), timeArg(i.ExpiresAt), nullTimeArg(i.UsedAt), nullIDArg(i.UsedBy),
		nullTimeArg(i.RevokedAt))
	return err
}

func (s *AccessStore) InviteByID(ctx context.Context, id domain.ID) (domain.Invite, error) {
	return queryOne(ctx, s.db, scanInvite, `select `+inviteColumns+` from invites where id = ?`, idArg(id))
}

func (s *AccessStore) InviteByHash(ctx context.Context, hash domain.TokenHash) (domain.Invite, error) {
	return queryOne(ctx, s.db, scanInvite, `select `+inviteColumns+` from invites where hash = ?`, hash[:])
}

func (s *AccessStore) InvitesByOrg(ctx context.Context, orgID domain.ID) ([]domain.Invite, error) {
	return queryAll(ctx, s.db, scanInvite, `select `+inviteColumns+` from invites where org_id = ? order by id desc`, idArg(orgID))
}

func (s *AccessStore) UseInvite(ctx context.Context, id, userID domain.ID, at time.Time) error {
	n, err := s.db.exec(ctx, `update invites set used_at = ?, used_by = ? where id = ? and used_at is null and revoked_at is null`,
		timeArg(at), idArg(userID), idArg(id))
	if err != nil {
		return err
	}
	if n == 0 {
		return s.inviteMissingOrDone(ctx, id)
	}
	return nil
}

func (s *AccessStore) RevokeInvite(ctx context.Context, id domain.ID, at time.Time) error {
	n, err := s.db.exec(ctx, `update invites set revoked_at = coalesce(revoked_at, ?) where id = ? and used_at is null`,
		timeArg(at), idArg(id))
	if err != nil {
		return err
	}
	if n == 0 {
		return s.inviteMissingOrDone(ctx, id)
	}
	return nil
}

// inviteMissingOrDone explains why an update matched no invite.
func (s *AccessStore) inviteMissingOrDone(ctx context.Context, id domain.ID) error {
	if _, err := s.InviteByID(ctx, id); err != nil {
		return err
	}
	return domain.ErrConflict
}

// --- audit ---

// AuditLog implements port.AuditLog. It only inserts and reads.
type AuditLog struct {
	db *DB
}

// NewAuditLog returns the audit log backed by db.
func NewAuditLog(db *DB) *AuditLog { return &AuditLog{db: db} }

const auditColumns = `id, occurred_at, org_id, actor_user_id, token_id, token_kind, action, outcome,
	project_id, target_type, target_id, detail, request_id`

func (a *AuditLog) DeleteBefore(ctx context.Context, cutoff time.Time) (int, error) {
	n, err := a.db.exec(ctx, `delete from audit_log where occurred_at < ?`, timeArg(cutoff))
	return int(n), err
}

func (a *AuditLog) Record(ctx context.Context, e domain.AuditEvent) error {
	detail := e.Detail
	if detail == nil {
		detail = map[string]string{}
	}
	raw, err := jsonText(detail)
	if err != nil {
		return err
	}
	_, err = a.db.exec(ctx, `insert into audit_log (`+auditColumns+`) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		idArg(e.ID), timeArg(e.OccurredAt), idArg(e.OrgID), idArg(e.ActorUserID), idArg(e.TokenID), string(e.TokenKind),
		e.Action, string(e.Outcome), nullIDArg(e.ProjectID), e.TargetType, e.TargetID, raw, e.RequestID)
	return err
}

func (a *AuditLog) List(ctx context.Context, orgID domain.ID, f domain.AuditFilter) ([]domain.AuditEvent, error) {
	// The actions as one text, each between line breaks, which no action
	// holds; null means any.
	var actions any
	if len(f.Actions) > 0 {
		actions = "\n" + strings.Join(f.Actions, "\n") + "\n"
	}
	return queryAll(ctx, a.db, scanAuditEvent,
		`select `+auditColumns+` from audit_log
		  where org_id = ?1 and (?2 is null or id < ?2)
		    and (?4 is null or project_id = ?4)
		    and (?5 is null or instr(?5, char(10) || action || char(10)) > 0)
		    and (?6 is null or occurred_at >= ?6)
		  order by id desc limit ?3`,
		idArg(orgID), nullIDArg(f.Before), f.Limit, nullIDArg(f.ProjectID), actions, nullTimeArg(f.Since))
}

func scanAuditEvent(row scanner) (domain.AuditEvent, error) {
	var e domain.AuditEvent
	err := row.Scan(idDest{&e.ID}, timeDest{&e.OccurredAt}, idDest{&e.OrgID}, idDest{&e.ActorUserID}, idDest{&e.TokenID},
		&e.TokenKind, &e.Action, &e.Outcome, nullIDDest{&e.ProjectID}, &e.TargetType, &e.TargetID,
		jsonDest{&e.Detail}, &e.RequestID)
	return e, err
}
