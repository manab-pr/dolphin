package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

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

func (s *AccessStore) CreateOrg(ctx context.Context, org domain.Org) error {
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into orgs (id, slug, name, created_at) values ($1, $2, $3, $4)`,
		org.ID, org.Slug, org.Name, org.CreatedAt)
	return translate(err)
}

func (s *AccessStore) OrgBySlug(ctx context.Context, slug string) (domain.Org, error) {
	var org domain.Org
	err := s.db.q(ctx).QueryRow(ctx,
		`select id, slug, name, created_at from orgs where slug = $1`, slug).
		Scan(&org.ID, &org.Slug, &org.Name, &org.CreatedAt)
	return org, translate(err)
}

func (s *AccessStore) ListOrgs(ctx context.Context) ([]domain.Org, error) {
	return queryAll(ctx, s.db, func(row pgx.CollectableRow) (domain.Org, error) {
		var org domain.Org
		err := row.Scan(&org.ID, &org.Slug, &org.Name, &org.CreatedAt)
		return org, err
	}, `select id, slug, name, created_at from orgs order by id`)
}

// --- users ---

const userColumns = `id, org_id, email, name, org_admin, created_at, disabled_at, sso_issuer, sso_subject`

func scanUser(row pgx.CollectableRow) (domain.User, error) {
	var u domain.User
	err := row.Scan(&u.ID, &u.OrgID, &u.Email, &u.Name, &u.OrgAdmin, &u.CreatedAt, &u.DisabledAt, &u.SSOIssuer, &u.SSOSubject)
	return u, err
}

func (s *AccessStore) CreateUser(ctx context.Context, user domain.User) error {
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into users (`+userColumns+`) values ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		user.ID, user.OrgID, user.Email, user.Name, user.OrgAdmin, user.CreatedAt, user.DisabledAt, user.SSOIssuer, user.SSOSubject)
	return translate(err)
}

func (s *AccessStore) UserByID(ctx context.Context, id domain.ID) (domain.User, error) {
	return queryOne(ctx, s.db, scanUser, `select `+userColumns+` from users where id = $1`, id)
}

func (s *AccessStore) UserByEmail(ctx context.Context, orgID domain.ID, email string) (domain.User, error) {
	return queryOne(ctx, s.db, scanUser, `select `+userColumns+` from users where org_id = $1 and email = $2`, orgID, email)
}

func (s *AccessStore) UserBySSO(ctx context.Context, orgID domain.ID, issuer, subject string) (domain.User, error) {
	if subject == "" {
		return domain.User{}, domain.ErrNotFound
	}
	return queryOne(ctx, s.db, scanUser,
		`select `+userColumns+` from users where org_id = $1 and sso_issuer = $2 and sso_subject = $3`, orgID, issuer, subject)
}

func (s *AccessStore) SetUserSSO(ctx context.Context, id domain.ID, issuer, subject string) error {
	// One statement decides, so two links of one account cannot both win.
	tag, err := s.db.q(ctx).Exec(ctx,
		`update users set sso_issuer = $2, sso_subject = $3
		 where id = $1 and ($3 = '' or sso_subject = '' or (sso_issuer = $2 and sso_subject = $3))`, id, issuer, subject)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := s.db.q(ctx).QueryRow(ctx, `select exists(select 1 from users where id = $1)`, id).Scan(&exists); err != nil {
			return translate(err)
		}
		if exists {
			return domain.ErrConflict
		}
		return domain.ErrNotFound
	}
	return nil
}

func (s *AccessStore) UsersByOrg(ctx context.Context, orgID domain.ID) ([]domain.User, error) {
	return queryAll(ctx, s.db, scanUser,
		`select `+userColumns+` from users where org_id = $1 order by id`, orgID)
}

func (s *AccessStore) SetUserDisabled(ctx context.Context, id domain.ID, at *time.Time) error {
	tag, err := s.db.q(ctx).Exec(ctx, `update users set disabled_at = $2 where id = $1`, id, at)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// --- projects ---

const projectColumns = `id, org_id, slug, name, require_distinct_approver, created_at`

func scanProject(row pgx.CollectableRow) (domain.Project, error) {
	var p domain.Project
	err := row.Scan(&p.ID, &p.OrgID, &p.Slug, &p.Name, &p.RequireDistinctApprover, &p.CreatedAt)
	return p, err
}

func (s *AccessStore) CreateProject(ctx context.Context, project domain.Project) error {
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into projects (`+projectColumns+`) values ($1, $2, $3, $4, $5, $6)`,
		project.ID, project.OrgID, project.Slug, project.Name, project.RequireDistinctApprover, project.CreatedAt)
	return translate(err)
}

func (s *AccessStore) ProjectByID(ctx context.Context, id domain.ID) (domain.Project, error) {
	return queryOne(ctx, s.db, scanProject, `select `+projectColumns+` from projects where id = $1`, id)
}

func (s *AccessStore) ProjectBySlug(ctx context.Context, orgID domain.ID, slug string) (domain.Project, error) {
	return queryOne(ctx, s.db, scanProject,
		`select `+projectColumns+` from projects where org_id = $1 and slug = $2`, orgID, slug)
}

func (s *AccessStore) ProjectsByOrg(ctx context.Context, orgID domain.ID) ([]domain.Project, error) {
	return queryAll(ctx, s.db, scanProject,
		`select `+projectColumns+` from projects where org_id = $1 order by slug`, orgID)
}

func (s *AccessStore) ProjectsByMember(ctx context.Context, userID domain.ID) ([]domain.Project, error) {
	return queryAll(ctx, s.db, scanProject,
		`select p.id, p.org_id, p.slug, p.name, p.require_distinct_approver, p.created_at
		   from projects p
		   join memberships m on m.project_id = p.id
		  where m.user_id = $1
		  order by p.slug`, userID)
}

// DeleteProject removes the project and the records that belong to it, in
// one transaction. Proposals go before notes, which they may point to.
func (s *AccessStore) DeleteProject(ctx context.Context, id domain.ID) error {
	return s.db.WithinTx(ctx, func(ctx context.Context) error {
		q := s.db.q(ctx)
		for _, table := range []string{"memberships", "tokens", "invites", "proposals", "notes", "documents", "document_flags"} {
			if _, err := q.Exec(ctx, `delete from `+table+` where project_id = $1`, id); err != nil {
				return translate(err)
			}
		}
		tag, err := q.Exec(ctx, `delete from projects where id = $1`, id)
		if err != nil {
			return translate(err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		return nil
	})
}

// --- memberships ---

const membershipColumns = `project_id, user_id, role, created_at`

func scanMembership(row pgx.CollectableRow) (domain.Membership, error) {
	var m domain.Membership
	err := row.Scan(&m.ProjectID, &m.UserID, &m.Role, &m.CreatedAt)
	return m, err
}

func (s *AccessStore) UpsertMembership(ctx context.Context, m domain.Membership) error {
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into memberships (`+membershipColumns+`) values ($1, $2, $3, $4)
		 on conflict (project_id, user_id) do update set role = excluded.role`,
		m.ProjectID, m.UserID, string(m.Role), m.CreatedAt)
	return translate(err)
}

func (s *AccessStore) DeleteMembership(ctx context.Context, projectID, userID domain.ID) error {
	tag, err := s.db.q(ctx).Exec(ctx,
		`delete from memberships where project_id = $1 and user_id = $2`, projectID, userID)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *AccessStore) Membership(ctx context.Context, projectID, userID domain.ID) (domain.Membership, error) {
	return queryOne(ctx, s.db, scanMembership,
		`select `+membershipColumns+` from memberships where project_id = $1 and user_id = $2`,
		projectID, userID)
}

func (s *AccessStore) MembershipsByProject(ctx context.Context, projectID domain.ID) ([]domain.Membership, error) {
	return queryAll(ctx, s.db, scanMembership,
		`select `+membershipColumns+` from memberships where project_id = $1 order by created_at, user_id`,
		projectID)
}

// --- tokens ---

const tokenColumns = `id, user_id, kind, label, hash, project_id, created_at, expires_at, revoked_at, last_used_at, idle_seconds, session, user_agent, created_from, last_used_from`

func scanToken(row pgx.CollectableRow) (domain.Token, error) {
	var (
		t    domain.Token
		hash []byte
		idle int64
	)
	err := row.Scan(&t.ID, &t.UserID, &t.Kind, &t.Label, &hash, &t.ProjectID,
		&t.CreatedAt, &t.ExpiresAt, &t.RevokedAt, &t.LastUsedAt, &idle,
		&t.Session, &t.UserAgent, &t.CreatedFrom, &t.LastUsedFrom)
	t.IdleTimeout = time.Duration(idle) * time.Second
	copy(t.Hash[:], hash)
	return t, err
}

func (s *AccessStore) CreateToken(ctx context.Context, token domain.Token) error {
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into tokens (`+tokenColumns+`) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		token.ID, token.UserID, string(token.Kind), token.Label, token.Hash[:], token.ProjectID,
		token.CreatedAt, token.ExpiresAt, token.RevokedAt, token.LastUsedAt, int64(token.IdleTimeout/time.Second),
		token.Session, token.UserAgent, token.CreatedFrom, token.LastUsedFrom)
	return translate(err)
}

func (s *AccessStore) TokenByID(ctx context.Context, id domain.ID) (domain.Token, error) {
	return queryOne(ctx, s.db, scanToken, `select `+tokenColumns+` from tokens where id = $1`, id)
}

func (s *AccessStore) TokenByHash(ctx context.Context, hash domain.TokenHash) (domain.Token, error) {
	return queryOne(ctx, s.db, scanToken, `select `+tokenColumns+` from tokens where hash = $1`, hash[:])
}

func (s *AccessStore) TokensByUser(ctx context.Context, userID domain.ID) ([]domain.Token, error) {
	return queryAll(ctx, s.db, scanToken,
		`select `+tokenColumns+` from tokens where user_id = $1 order by id desc`, userID)
}

func (s *AccessStore) RevokeToken(ctx context.Context, id domain.ID, at time.Time) error {
	tag, err := s.db.q(ctx).Exec(ctx,
		`update tokens set revoked_at = coalesce(revoked_at, $2) where id = $1`, id, at)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *AccessStore) TouchToken(ctx context.Context, id domain.ID, at time.Time, from string) error {
	tag, err := s.db.q(ctx).Exec(ctx, `update tokens set last_used_at = $2, last_used_from = $3 where id = $1`, id, at, from)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// --- invites ---

const inviteColumns = `id, org_id, email, name, org_admin, project_id, role, hash, created_by, created_at, expires_at, used_at, used_by, revoked_at`

func scanInvite(row pgx.CollectableRow) (domain.Invite, error) {
	var (
		i    domain.Invite
		role *string
		hash []byte
	)
	err := row.Scan(&i.ID, &i.OrgID, &i.Email, &i.Name, &i.OrgAdmin, &i.ProjectID, &role, &hash,
		&i.CreatedBy, &i.CreatedAt, &i.ExpiresAt, &i.UsedAt, &i.UsedBy, &i.RevokedAt)
	if role != nil {
		i.Role = domain.Role(*role)
	}
	copy(i.Hash[:], hash)
	return i, err
}

func (s *AccessStore) CreateInvite(ctx context.Context, i domain.Invite) error {
	var role *string
	if i.Role != "" {
		role = new(string(i.Role))
	}
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into invites (`+inviteColumns+`) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		i.ID, i.OrgID, i.Email, i.Name, i.OrgAdmin, i.ProjectID, role, i.Hash[:],
		i.CreatedBy, i.CreatedAt, i.ExpiresAt, i.UsedAt, i.UsedBy, i.RevokedAt)
	return translate(err)
}

func (s *AccessStore) InviteByID(ctx context.Context, id domain.ID) (domain.Invite, error) {
	return queryOne(ctx, s.db, scanInvite, `select `+inviteColumns+` from invites where id = $1`, id)
}

func (s *AccessStore) InviteByHash(ctx context.Context, hash domain.TokenHash) (domain.Invite, error) {
	return queryOne(ctx, s.db, scanInvite, `select `+inviteColumns+` from invites where hash = $1`, hash[:])
}

func (s *AccessStore) InvitesByOrg(ctx context.Context, orgID domain.ID) ([]domain.Invite, error) {
	return queryAll(ctx, s.db, scanInvite,
		`select `+inviteColumns+` from invites where org_id = $1 order by id desc`, orgID)
}

func (s *AccessStore) UseInvite(ctx context.Context, id, userID domain.ID, at time.Time) error {
	tag, err := s.db.q(ctx).Exec(ctx,
		`update invites set used_at = $2, used_by = $3 where id = $1 and used_at is null and revoked_at is null`,
		id, at, userID)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 0 {
		return s.inviteMissingOrDone(ctx, id)
	}
	return nil
}

func (s *AccessStore) RevokeInvite(ctx context.Context, id domain.ID, at time.Time) error {
	tag, err := s.db.q(ctx).Exec(ctx,
		`update invites set revoked_at = coalesce(revoked_at, $2) where id = $1 and used_at is null`, id, at)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 0 {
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

// --- helpers ---

func queryOne[T any](ctx context.Context, db *DB, scan pgx.RowToFunc[T], sql string, args ...any) (T, error) {
	rows, err := db.q(ctx).Query(ctx, sql, args...)
	if err != nil {
		var zero T
		return zero, translate(err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, scan)
	return v, translate(err)
}

func queryAll[T any](ctx context.Context, db *DB, scan pgx.RowToFunc[T], sql string, args ...any) ([]T, error) {
	rows, err := db.q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, translate(err)
	}
	vs, err := pgx.CollectRows(rows, scan)
	return vs, translate(err)
}
