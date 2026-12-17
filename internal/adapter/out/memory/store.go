// Package memory implements the hub's storage ports in process memory.
//
// It exists so that use cases can be tested without a database. It passes
// the same contract tests as the PostgreSQL adapter, so a use-case test that
// passes here describes behaviour the real storage also has.
package memory

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

type membershipKey struct {
	projectID domain.ID
	userID    domain.ID
}

// state is everything the store holds. A transaction snapshots it and puts
// the snapshot back if the transaction fails.
type state struct {
	orgs        map[domain.ID]domain.Org
	users       map[domain.ID]domain.User
	projects    map[domain.ID]domain.Project
	memberships map[membershipKey]domain.Membership
	tokens      map[domain.ID]domain.Token
	invites     map[domain.ID]domain.Invite
	audit       []domain.AuditEvent
	indexState  map[domain.ID]string
	documents   map[domain.ID]indexedDoc
	proposals   map[domain.ID]domain.Proposal
	notes       map[domain.ID]domain.Note
	flags       map[domain.ID]domain.DocumentFlag
	vectors     map[vectorKey][]float32
}

func (s state) clone() state {
	return state{
		orgs:        maps.Clone(s.orgs),
		users:       maps.Clone(s.users),
		projects:    maps.Clone(s.projects),
		memberships: maps.Clone(s.memberships),
		tokens:      maps.Clone(s.tokens),
		invites:     maps.Clone(s.invites),
		audit:       slices.Clone(s.audit),
		indexState:  maps.Clone(s.indexState),
		documents:   maps.Clone(s.documents),
		proposals:   maps.Clone(s.proposals),
		notes:       maps.Clone(s.notes),
		flags:       maps.Clone(s.flags),
		vectors:     maps.Clone(s.vectors),
	}
}

// Store implements every storage port. The zero value is not usable; call
// NewStore.
type Store struct {
	txMu sync.Mutex // serialises transactions
	mu   sync.Mutex // guards st
	st   state
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{st: state{
		orgs:        map[domain.ID]domain.Org{},
		users:       map[domain.ID]domain.User{},
		projects:    map[domain.ID]domain.Project{},
		memberships: map[membershipKey]domain.Membership{},
		tokens:      map[domain.ID]domain.Token{},
		invites:     map[domain.ID]domain.Invite{},
		indexState:  map[domain.ID]string{},
		documents:   map[domain.ID]indexedDoc{},
		proposals:   map[domain.ID]domain.Proposal{},
		notes:       map[domain.ID]domain.Note{},
		flags:       map[domain.ID]domain.DocumentFlag{},
		vectors:     map[vectorKey][]float32{},
	}}
}

type txKey struct{}

// WithinTx runs fn and undoes its writes if it returns an error. A nested
// call joins the open transaction.
func (s *Store) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if ctx.Value(txKey{}) != nil {
		return fn(ctx)
	}
	s.txMu.Lock()
	defer s.txMu.Unlock()

	s.mu.Lock()
	snapshot := s.st.clone()
	s.mu.Unlock()

	if err := fn(context.WithValue(ctx, txKey{}, true)); err != nil {
		s.mu.Lock()
		s.st = snapshot
		s.mu.Unlock()
		return err
	}
	return nil
}

// --- orgs ---

func (s *Store) CreateOrg(_ context.Context, org domain.Org) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.st.orgs {
		if o.ID == org.ID || o.Slug == org.Slug {
			return domain.ErrConflict
		}
	}
	s.st.orgs[org.ID] = org
	return nil
}

func (s *Store) OrgBySlug(_ context.Context, slug string) (domain.Org, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.st.orgs {
		if o.Slug == slug {
			return o, nil
		}
	}
	return domain.Org{}, domain.ErrNotFound
}

func (s *Store) ListOrgs(_ context.Context) ([]domain.Org, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Collect(maps.Values(s.st.orgs))
	slices.SortFunc(out, func(a, b domain.Org) int { return a.ID.Compare(b.ID) })
	return out, nil
}

// --- users ---

func (s *Store) CreateUser(_ context.Context, user domain.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.orgs[user.OrgID]; !ok {
		return domain.ErrNotFound
	}
	for _, u := range s.st.users {
		if u.ID == user.ID || (u.OrgID == user.OrgID && u.Email == user.Email) {
			return domain.ErrConflict
		}
		if user.SSOSubject != "" && u.OrgID == user.OrgID && u.SSOIssuer == user.SSOIssuer && u.SSOSubject == user.SSOSubject {
			return domain.ErrConflict
		}
	}
	s.st.users[user.ID] = user
	return nil
}

func (s *Store) UserByID(_ context.Context, id domain.ID) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.users[id]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return u, nil
}

func (s *Store) UserByEmail(_ context.Context, orgID domain.ID, email string) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.st.users {
		if u.OrgID == orgID && u.Email == email {
			return u, nil
		}
	}
	return domain.User{}, domain.ErrNotFound
}

func (s *Store) UserBySSO(_ context.Context, orgID domain.ID, issuer, subject string) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if subject == "" {
		return domain.User{}, domain.ErrNotFound
	}
	for _, u := range s.st.users {
		if u.OrgID == orgID && u.SSOIssuer == issuer && u.SSOSubject == subject {
			return u, nil
		}
	}
	return domain.User{}, domain.ErrNotFound
}

func (s *Store) SetUserSSO(_ context.Context, id domain.ID, issuer, subject string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.st.users[id]
	if !ok {
		return domain.ErrNotFound
	}
	if subject != "" {
		if user.SSOSubject != "" && (user.SSOIssuer != issuer || user.SSOSubject != subject) {
			return domain.ErrConflict
		}
		for _, u := range s.st.users {
			if u.ID != id && u.OrgID == user.OrgID && u.SSOIssuer == issuer && u.SSOSubject == subject {
				return domain.ErrConflict
			}
		}
	}
	user.SSOIssuer, user.SSOSubject = issuer, subject
	s.st.users[id] = user
	return nil
}

func (s *Store) SetUserDisabled(_ context.Context, id domain.ID, at *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.users[id]
	if !ok {
		return domain.ErrNotFound
	}
	u.DisabledAt = nil
	if at != nil {
		u.DisabledAt = new(*at)
	}
	s.st.users[id] = u
	return nil
}

func (s *Store) UsersByOrg(_ context.Context, orgID domain.ID) ([]domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.User
	for _, u := range s.st.users {
		if u.OrgID == orgID {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b domain.User) int { return a.ID.Compare(b.ID) })
	return out, nil
}

// --- projects ---

func (s *Store) CreateProject(_ context.Context, project domain.Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.orgs[project.OrgID]; !ok {
		return domain.ErrNotFound
	}
	for _, p := range s.st.projects {
		if p.ID == project.ID || (p.OrgID == project.OrgID && p.Slug == project.Slug) {
			return domain.ErrConflict
		}
	}
	s.st.projects[project.ID] = project
	return nil
}

func (s *Store) ProjectByID(_ context.Context, id domain.ID) (domain.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.st.projects[id]
	if !ok {
		return domain.Project{}, domain.ErrNotFound
	}
	return p, nil
}

func (s *Store) ProjectBySlug(_ context.Context, orgID domain.ID, slug string) (domain.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.st.projects {
		if p.OrgID == orgID && p.Slug == slug {
			return p, nil
		}
	}
	return domain.Project{}, domain.ErrNotFound
}

func (s *Store) DeleteProject(_ context.Context, id domain.ID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.projects[id]; !ok {
		return domain.ErrNotFound
	}
	maps.DeleteFunc(s.st.memberships, func(k membershipKey, _ domain.Membership) bool { return k.projectID == id })
	maps.DeleteFunc(s.st.tokens, func(_ domain.ID, t domain.Token) bool { return t.ProjectID != nil && *t.ProjectID == id })
	maps.DeleteFunc(s.st.invites, func(_ domain.ID, i domain.Invite) bool { return i.ProjectID != nil && *i.ProjectID == id })
	maps.DeleteFunc(s.st.proposals, func(_ domain.ID, p domain.Proposal) bool { return p.ProjectID == id })
	maps.DeleteFunc(s.st.notes, func(_ domain.ID, n domain.Note) bool { return n.ProjectID == id })
	maps.DeleteFunc(s.st.flags, func(_ domain.ID, f domain.DocumentFlag) bool { return f.ProjectID == id })
	maps.DeleteFunc(s.st.documents, func(_ domain.ID, d indexedDoc) bool { return d.projectID == id })
	delete(s.st.projects, id)
	return nil
}

func (s *Store) ProjectsByOrg(_ context.Context, orgID domain.ID) ([]domain.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Project
	for _, p := range s.st.projects {
		if p.OrgID == orgID {
			out = append(out, p)
		}
	}
	sortProjects(out)
	return out, nil
}

func (s *Store) ProjectsByMember(_ context.Context, userID domain.ID) ([]domain.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Project
	for key := range s.st.memberships {
		if key.userID == userID {
			out = append(out, s.st.projects[key.projectID])
		}
	}
	sortProjects(out)
	return out, nil
}

func sortProjects(ps []domain.Project) {
	slices.SortFunc(ps, func(a, b domain.Project) int { return cmp.Compare(a.Slug, b.Slug) })
}

// --- memberships ---

func (s *Store) UpsertMembership(_ context.Context, m domain.Membership) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.projects[m.ProjectID]; !ok {
		return domain.ErrNotFound
	}
	if _, ok := s.st.users[m.UserID]; !ok {
		return domain.ErrNotFound
	}
	key := membershipKey{m.ProjectID, m.UserID}
	if existing, ok := s.st.memberships[key]; ok {
		existing.Role = m.Role
		m = existing
	}
	s.st.memberships[key] = m
	return nil
}

func (s *Store) DeleteMembership(_ context.Context, projectID, userID domain.ID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := membershipKey{projectID, userID}
	if _, ok := s.st.memberships[key]; !ok {
		return domain.ErrNotFound
	}
	delete(s.st.memberships, key)
	return nil
}

func (s *Store) Membership(_ context.Context, projectID, userID domain.ID) (domain.Membership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.st.memberships[membershipKey{projectID, userID}]
	if !ok {
		return domain.Membership{}, domain.ErrNotFound
	}
	return m, nil
}

func (s *Store) MembershipsByProject(_ context.Context, projectID domain.ID) ([]domain.Membership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Membership
	for key, m := range s.st.memberships {
		if key.projectID == projectID {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b domain.Membership) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), a.UserID.Compare(b.UserID))
	})
	return out, nil
}

// --- tokens ---

func (s *Store) CreateToken(_ context.Context, token domain.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.users[token.UserID]; !ok {
		return domain.ErrNotFound
	}
	if token.ProjectID != nil {
		if _, ok := s.st.projects[*token.ProjectID]; !ok {
			return domain.ErrNotFound
		}
	}
	for _, t := range s.st.tokens {
		if t.ID == token.ID || t.Hash == token.Hash {
			return domain.ErrConflict
		}
	}
	s.st.tokens[token.ID] = token
	return nil
}

func (s *Store) TokenByID(_ context.Context, id domain.ID) (domain.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.st.tokens[id]
	if !ok {
		return domain.Token{}, domain.ErrNotFound
	}
	return t, nil
}

func (s *Store) TokenByHash(_ context.Context, hash domain.TokenHash) (domain.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.st.tokens {
		if t.Hash == hash {
			return t, nil
		}
	}
	return domain.Token{}, domain.ErrNotFound
}

func (s *Store) TokensByUser(_ context.Context, userID domain.ID) ([]domain.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Token
	for _, t := range s.st.tokens {
		if t.UserID == userID {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b domain.Token) int { return b.ID.Compare(a.ID) })
	return out, nil
}

func (s *Store) RevokeToken(_ context.Context, id domain.ID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.st.tokens[id]
	if !ok {
		return domain.ErrNotFound
	}
	if t.RevokedAt == nil {
		t.RevokedAt = new(at)
		s.st.tokens[id] = t
	}
	return nil
}

func (s *Store) TouchToken(_ context.Context, id domain.ID, at time.Time, from string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.st.tokens[id]
	if !ok {
		return domain.ErrNotFound
	}
	t.LastUsedAt, t.LastUsedFrom = new(at), from
	s.st.tokens[id] = t
	return nil
}

// --- invites ---

func (s *Store) CreateInvite(_ context.Context, invite domain.Invite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.orgs[invite.OrgID]; !ok {
		return domain.ErrNotFound
	}
	if _, ok := s.st.users[invite.CreatedBy]; !ok {
		return domain.ErrNotFound
	}
	if invite.ProjectID != nil {
		if _, ok := s.st.projects[*invite.ProjectID]; !ok {
			return domain.ErrNotFound
		}
	}
	if (invite.ProjectID == nil) != (invite.Role == "") {
		return domain.ErrInvalid
	}
	for _, i := range s.st.invites {
		if i.ID == invite.ID || i.Hash == invite.Hash {
			return domain.ErrConflict
		}
	}
	s.st.invites[invite.ID] = invite
	return nil
}

func (s *Store) InviteByID(_ context.Context, id domain.ID) (domain.Invite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.st.invites[id]
	if !ok {
		return domain.Invite{}, domain.ErrNotFound
	}
	return i, nil
}

func (s *Store) InviteByHash(_ context.Context, hash domain.TokenHash) (domain.Invite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, i := range s.st.invites {
		if i.Hash == hash {
			return i, nil
		}
	}
	return domain.Invite{}, domain.ErrNotFound
}

func (s *Store) InvitesByOrg(_ context.Context, orgID domain.ID) ([]domain.Invite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Invite
	for _, i := range s.st.invites {
		if i.OrgID == orgID {
			out = append(out, i)
		}
	}
	slices.SortFunc(out, func(a, b domain.Invite) int { return b.ID.Compare(a.ID) })
	return out, nil
}

func (s *Store) UseInvite(_ context.Context, id, userID domain.ID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.st.invites[id]
	if !ok {
		return domain.ErrNotFound
	}
	if _, ok := s.st.users[userID]; !ok {
		return domain.ErrNotFound
	}
	if i.UsedAt != nil || i.RevokedAt != nil {
		return domain.ErrConflict
	}
	i.UsedAt, i.UsedBy = new(at), new(userID)
	s.st.invites[id] = i
	return nil
}

func (s *Store) RevokeInvite(_ context.Context, id domain.ID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.st.invites[id]
	if !ok {
		return domain.ErrNotFound
	}
	if i.UsedAt != nil {
		return domain.ErrConflict
	}
	if i.RevokedAt == nil {
		i.RevokedAt = new(at)
		s.st.invites[id] = i
	}
	return nil
}

// --- audit ---

func (s *Store) Record(_ context.Context, e domain.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.orgs[e.OrgID]; !ok {
		return domain.ErrNotFound
	}
	e.Detail = maps.Clone(e.Detail)
	if e.Detail == nil {
		e.Detail = map[string]string{}
	}
	s.st.audit = append(s.st.audit, e)
	return nil
}

func (s *Store) DeleteBefore(_ context.Context, cutoff time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := len(s.st.audit)
	s.st.audit = slices.DeleteFunc(slices.Clone(s.st.audit), func(e domain.AuditEvent) bool { return e.OccurredAt.Before(cutoff) })
	return before - len(s.st.audit), nil
}

func (s *Store) List(_ context.Context, orgID domain.ID, filter domain.AuditFilter) ([]domain.AuditEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.AuditEvent
	for _, e := range s.st.audit {
		if e.OrgID != orgID {
			continue
		}
		if filter.Before != nil && e.ID.Compare(*filter.Before) >= 0 {
			continue
		}
		if filter.ProjectID != nil && (e.ProjectID == nil || *e.ProjectID != *filter.ProjectID) {
			continue
		}
		if len(filter.Actions) > 0 && !slices.Contains(filter.Actions, e.Action) {
			continue
		}
		if filter.Since != nil && e.OccurredAt.Before(*filter.Since) {
			continue
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b domain.AuditEvent) int { return b.ID.Compare(a.ID) })
	return out[:min(len(out), filter.Limit)], nil
}
