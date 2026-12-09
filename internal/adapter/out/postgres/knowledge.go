package postgres

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/manab-pr/dolphin/internal/adapter/out/internal/vector"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// KnowledgeStore implements the search index, proposal and note ports.
type KnowledgeStore struct {
	db *DB
}

// NewKnowledgeStore returns the knowledge repositories backed by db.
func NewKnowledgeStore(db *DB) *KnowledgeStore { return &KnowledgeStore{db: db} }

// --- search index ---

func (s *KnowledgeStore) IndexedRevision(ctx context.Context, orgID domain.ID) (string, error) {
	var rev string
	err := s.db.q(ctx).QueryRow(ctx, `select revision from knowledge_index_state where org_id = $1`, orgID).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return rev, translate(err)
}

// ReplaceDocuments rewrites the org's index. It joins the caller's
// transaction or opens its own, so the index never shows a half-replaced
// state.
func (s *KnowledgeStore) ReplaceDocuments(ctx context.Context, orgID domain.ID, revision string, docs []port.IndexedDocument) error {
	return s.db.WithinTx(ctx, func(ctx context.Context) error {
		q := s.db.q(ctx)
		if _, err := q.Exec(ctx, `delete from documents where org_id = $1`, orgID); err != nil {
			return translate(err)
		}
		for _, d := range docs {
			doc := d.Document
			_, err := q.Exec(ctx,
				`insert into documents (id, org_id, project_id, path, title, type, owner, tags, pinned, body, version, review_by, code_paths)
				 values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
				doc.ID, orgID, d.ProjectID, doc.Path, doc.Title, string(doc.Type), doc.Owner, nonNil(doc.Tags),
				doc.Pinned, doc.Body, doc.Version, doc.ReviewBy, nonNil(doc.CodePaths))
			if err != nil {
				return translate(err)
			}
			for _, c := range d.Chunks {
				_, err := q.Exec(ctx,
					`insert into document_chunks (document_id, project_id, ordinal, title, heading, text, embed_key)
					 values ($1, $2, $3, $4, $5, $6, $7)`,
					doc.ID, d.ProjectID, c.Ordinal, doc.Title, c.Heading, c.Text, vector.Key(c.EmbeddingText(doc.Title)))
				if err != nil {
					return translate(err)
				}
			}
		}
		_, err := q.Exec(ctx,
			`insert into knowledge_index_state (org_id, revision, indexed_at) values ($1, $2, now())
			 on conflict (org_id) do update set revision = excluded.revision, indexed_at = excluded.indexed_at`,
			orgID, revision)
		return translate(err)
	})
}

const documentColumns = `d.id, p.slug, d.path, d.title, d.type, d.owner, d.tags, d.pinned, d.body, d.version, d.review_by, d.code_paths`

func scanDocument(row pgx.CollectableRow) (domain.Document, error) {
	var d domain.Document
	err := row.Scan(&d.ID, &d.Project, &d.Path, &d.Title, &d.Type, &d.Owner, &d.Tags, &d.Pinned, &d.Body, &d.Version, &d.ReviewBy, &d.CodePaths)
	if len(d.CodePaths) == 0 {
		d.CodePaths = nil
	}
	return d, err
}

func (s *KnowledgeStore) DocumentByID(ctx context.Context, projectID, docID domain.ID) (domain.Document, error) {
	return queryOne(ctx, s.db, scanDocument,
		`select `+documentColumns+` from documents d join projects p on p.id = d.project_id
		  where d.project_id = $1 and d.id = $2`, projectID, docID)
}

func (s *KnowledgeStore) DocumentByPath(ctx context.Context, projectID domain.ID, path string) (domain.Document, error) {
	return queryOne(ctx, s.db, scanDocument,
		`select `+documentColumns+` from documents d join projects p on p.id = d.project_id
		  where d.project_id = $1 and d.path = $2`, projectID, path)
}

func (s *KnowledgeStore) ListDocuments(ctx context.Context, projectID domain.ID, f domain.DocumentFilter) ([]domain.Document, error) {
	return queryAll(ctx, s.db, scanDocument,
		`select d.id, p.slug, d.path, d.title, d.type, d.owner, d.tags, d.pinned, '', d.version, d.review_by, d.code_paths
		   from documents d join projects p on p.id = d.project_id
		  where d.project_id = $1
		    and ($2 = '' or d.type = $2)
		    and ($3 = '' or $3 = any (d.tags))
		    and (not $4 or d.pinned)
		  order by d.path`,
		projectID, string(f.Type), f.Tag, f.PinnedOnly)
}

func (s *KnowledgeStore) SearchChunks(ctx context.Context, projectID domain.ID, query string, limit int) ([]port.ChunkHit, error) {
	tsq := anyWordQuery(query)
	if tsq == "" {
		return nil, nil
	}
	return queryAll(ctx, s.db, func(row pgx.CollectableRow) (port.ChunkHit, error) {
		var h port.ChunkHit
		err := row.Scan(&h.Document.ID, &h.Document.Project, &h.Document.Path, &h.Document.Title, &h.Document.Type,
			&h.Document.Owner, &h.Document.Tags, &h.Document.Pinned, &h.Document.Version,
			&h.Chunk.Ordinal, &h.Chunk.Heading, &h.Chunk.Text, &h.Score)
		return h, err
	},
		`select d.id, p.slug, d.path, d.title, d.type, d.owner, d.tags, d.pinned, d.version,
		        c.ordinal, c.heading, c.text, ts_rank_cd(c.search, q) as score
		   from document_chunks c
		   join documents d on d.id = c.document_id
		   join projects p on p.id = d.project_id,
		        websearch_to_tsquery('english', $2) q
		  where c.project_id = $1 and c.search @@ q
		  order by score desc, d.path, c.ordinal
		  limit $3`,
		projectID, tsq, limit)
}

// anyWordQuery turns free text into a websearch query that matches any of
// its words. Agents ask in natural language, where requiring every word
// would find almost nothing.
func anyWordQuery(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		if strings.EqualFold(w, "or") {
			words[i] = "" // the websearch operator; it is a stop word anyway
		}
	}
	return strings.Join(strings.Fields(strings.Join(words, " ")), " or ")
}

func nonNil(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

// --- proposals ---

const proposalColumns = `id, org_id, project_id, kind, document_id, path, title, type, owner, tags, pinned, body,
	base_version, base_path, rationale, source_note_id, proposed_by, proposed_token_id, proposed_token_kind,
	created_at, status, reviewed_by, review_note, commit_revision, decided_at, more_note_ids, review_by, code_paths`

func scanProposal(row pgx.CollectableRow) (domain.Proposal, error) {
	var p domain.Proposal
	d := &p.Document
	err := row.Scan(&p.ID, &p.OrgID, &p.ProjectID, &p.Kind, &d.ID, &d.Path, &d.Title, &d.Type, &d.Owner, &d.Tags,
		&d.Pinned, &d.Body, &p.BaseVersion, &p.BasePath, &p.Rationale, &p.SourceNoteID, &p.ProposedBy,
		&p.ProposedTokenID, &p.ProposedTokenKind, &p.CreatedAt, &p.Status, &p.ReviewedBy, &p.ReviewNote,
		&p.CommitRevision, &p.DecidedAt, &p.MoreNoteIDs, &d.ReviewBy, &d.CodePaths)
	if len(d.CodePaths) == 0 {
		d.CodePaths = nil
	}
	if len(p.MoreNoteIDs) == 0 {
		p.MoreNoteIDs = nil
	}
	return p, err
}

// withProjectSlug fills in the document's project, which is not stored on
// the proposal row.
func (s *KnowledgeStore) withProjectSlug(ctx context.Context, ps []domain.Proposal) ([]domain.Proposal, error) {
	slugs := map[domain.ID]string{}
	for i := range ps {
		slug, ok := slugs[ps[i].ProjectID]
		if !ok {
			if err := s.db.q(ctx).QueryRow(ctx, `select slug from projects where id = $1`, ps[i].ProjectID).Scan(&slug); err != nil {
				return nil, translate(err)
			}
			slugs[ps[i].ProjectID] = slug
		}
		ps[i].Document.Project = slug
	}
	return ps, nil
}

func (s *KnowledgeStore) CreateProposal(ctx context.Context, p domain.Proposal) error {
	d := p.Document
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into proposals (`+proposalColumns+`)
		 values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28)`,
		p.ID, p.OrgID, p.ProjectID, string(p.Kind), d.ID, d.Path, d.Title, string(d.Type), d.Owner, nonNil(d.Tags),
		d.Pinned, d.Body, p.BaseVersion, p.BasePath, p.Rationale, p.SourceNoteID, p.ProposedBy, p.ProposedTokenID,
		string(p.ProposedTokenKind), p.CreatedAt, string(p.Status), p.ReviewedBy, p.ReviewNote, p.CommitRevision, p.DecidedAt,
		append([]domain.ID{}, p.MoreNoteIDs...), d.ReviewBy, nonNil(d.CodePaths))
	return translate(err)
}

func (s *KnowledgeStore) ProposalByID(ctx context.Context, id domain.ID) (domain.Proposal, error) {
	p, err := queryOne(ctx, s.db, scanProposal, `select `+proposalColumns+` from proposals where id = $1`, id)
	if err != nil {
		return domain.Proposal{}, err
	}
	ps, err := s.withProjectSlug(ctx, []domain.Proposal{p})
	if err != nil {
		return domain.Proposal{}, err
	}
	return ps[0], nil
}

func (s *KnowledgeStore) ListProposals(ctx context.Context, projectID domain.ID, f domain.ProposalFilter) ([]domain.Proposal, error) {
	ps, err := queryAll(ctx, s.db, scanProposal,
		`select `+proposalColumns+` from proposals
		  where project_id = $1 and ($2 = '' or status = $2) and ($3::uuid is null or id < $3)
		  order by id desc limit $4`,
		projectID, string(f.Status), f.Before, f.Limit)
	if err != nil {
		return nil, err
	}
	return s.withProjectSlug(ctx, ps)
}

func (s *KnowledgeStore) DecideProposal(ctx context.Context, id domain.ID, d domain.ProposalDecision) error {
	tag, err := s.db.q(ctx).Exec(ctx,
		`update proposals
		    set status = $2, reviewed_by = $3, review_note = $4, commit_revision = $5, decided_at = $6
		  where id = $1 and status = 'pending'`,
		id, string(d.Status), d.ReviewedBy, d.ReviewNote, d.CommitRevision, d.At)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := s.db.q(ctx).QueryRow(ctx, `select exists (select 1 from proposals where id = $1)`, id).Scan(&exists); err != nil {
		return translate(err)
	}
	if !exists {
		return domain.ErrNotFound
	}
	return domain.Conflictf(errmsg.ProposalClosed, id)
}

func (s *KnowledgeStore) SetProposalRevision(ctx context.Context, id domain.ID, revision string) error {
	tag, err := s.db.q(ctx).Exec(ctx, `update proposals set commit_revision = $2 where id = $1`, id, revision)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *KnowledgeStore) ApprovedProposalsForDocument(ctx context.Context, docID domain.ID) ([]domain.Proposal, error) {
	ps, err := queryAll(ctx, s.db, scanProposal,
		`select `+proposalColumns+` from proposals
		  where document_id = $1 and status = 'approved'
		  order by decided_at, id`, docID)
	if err != nil {
		return nil, err
	}
	return s.withProjectSlug(ctx, ps)
}

// --- notes ---

const noteColumns = `id, org_id, project_id, author_id, token_id, token_kind, token_label, text, tags, status,
	created_at, status_changed_at, status_changed_by`

// qualifiedNoteColumns are noteColumns of a table aliased n.
const qualifiedNoteColumns = `n.id, n.org_id, n.project_id, n.author_id, n.token_id, n.token_kind, n.token_label, n.text,
	n.tags, n.status, n.created_at, n.status_changed_at, n.status_changed_by`

func scanNote(row pgx.CollectableRow) (domain.Note, error) {
	var n domain.Note
	err := row.Scan(&n.ID, &n.OrgID, &n.ProjectID, &n.AuthorID, &n.TokenID, &n.TokenKind, &n.TokenLabel, &n.Text,
		&n.Tags, &n.Status, &n.CreatedAt, &n.StatusChangedAt, &n.StatusChangedBy)
	return n, err
}

func (s *KnowledgeStore) CreateNote(ctx context.Context, n domain.Note) error {
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into notes (`+noteColumns+`, embed_key) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		n.ID, n.OrgID, n.ProjectID, n.AuthorID, n.TokenID, string(n.TokenKind), n.TokenLabel, n.Text, nonNil(n.Tags),
		string(n.Status), n.CreatedAt, n.StatusChangedAt, n.StatusChangedBy, vector.Key(n.Text))
	return translate(err)
}

func (s *KnowledgeStore) CountNotesByToken(ctx context.Context, tokenID domain.ID, since time.Time) (int, error) {
	var n int
	err := s.db.q(ctx).QueryRow(ctx, `select count(*) from notes where token_id = $1 and created_at >= $2`, tokenID, since).Scan(&n)
	return n, translate(err)
}

func (s *KnowledgeStore) NoteByID(ctx context.Context, id domain.ID) (domain.Note, error) {
	return queryOne(ctx, s.db, scanNote, `select `+noteColumns+` from notes where id = $1`, id)
}

func (s *KnowledgeStore) ListNotes(ctx context.Context, projectID domain.ID, f domain.NoteFilter) ([]domain.Note, error) {
	return queryAll(ctx, s.db, scanNote,
		`select `+noteColumns+` from notes
		  where project_id = $1 and ($2 = '' or status = $2) and ($3::uuid is null or id < $3)
		  order by id desc limit $4`,
		projectID, string(f.Status), f.Before, f.Limit)
}

func (s *KnowledgeStore) SearchNotes(ctx context.Context, projectID domain.ID, query string, limit int) ([]port.NoteHit, error) {
	tsq := anyWordQuery(query)
	if tsq == "" {
		return nil, nil
	}
	return queryAll(ctx, s.db, func(row pgx.CollectableRow) (port.NoteHit, error) {
		var h port.NoteHit
		n := &h.Note
		err := row.Scan(&n.ID, &n.OrgID, &n.ProjectID, &n.AuthorID, &n.TokenID, &n.TokenKind, &n.TokenLabel, &n.Text,
			&n.Tags, &n.Status, &n.CreatedAt, &n.StatusChangedAt, &n.StatusChangedBy, &h.Score)
		return h, err
	},
		`select `+noteColumns+`, ts_rank_cd(search, q) as score
		   from notes, websearch_to_tsquery('english', $2) q
		  where project_id = $1 and status = 'active' and search @@ q
		  order by score desc, id desc
		  limit $3`,
		projectID, tsq, limit)
}

func (s *KnowledgeStore) SetNoteStatus(ctx context.Context, id domain.ID, status domain.NoteStatus, by domain.ID, at time.Time) error {
	tag, err := s.db.q(ctx).Exec(ctx,
		`update notes set status = $2, status_changed_by = $3, status_changed_at = $4
		  where id = $1 and status = 'active'`, id, string(status), by, at)
	if err != nil {
		return translate(err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := s.db.q(ctx).QueryRow(ctx, `select exists (select 1 from notes where id = $1)`, id).Scan(&exists); err != nil {
		return translate(err)
	}
	if !exists {
		return domain.ErrNotFound
	}
	return domain.Conflictf(errmsg.NoteClosed, id)
}

// --- flags ---

func (s *KnowledgeStore) SetFlag(ctx context.Context, f domain.DocumentFlag) error {
	_, err := s.db.q(ctx).Exec(ctx,
		`insert into document_flags (document_id, project_id, flagged_at, ref, paths) values ($1, $2, $3, $4, $5)
		 on conflict (document_id) do update set project_id = excluded.project_id, flagged_at = excluded.flagged_at,
		   ref = excluded.ref, paths = excluded.paths`,
		f.DocumentID, f.ProjectID, f.FlaggedAt, f.Ref, nonNil(f.Paths))
	return translate(err)
}

func (s *KnowledgeStore) ClearFlag(ctx context.Context, projectID, docID domain.ID) (bool, error) {
	tag, err := s.db.q(ctx).Exec(ctx, `delete from document_flags where project_id = $1 and document_id = $2`, projectID, docID)
	if err != nil {
		return false, translate(err)
	}
	return tag.RowsAffected() > 0, nil
}

func (s *KnowledgeStore) ListFlags(ctx context.Context, projectID domain.ID) ([]domain.DocumentFlag, error) {
	return queryAll(ctx, s.db, func(row pgx.CollectableRow) (domain.DocumentFlag, error) {
		var f domain.DocumentFlag
		err := row.Scan(&f.DocumentID, &f.ProjectID, &f.FlaggedAt, &f.Ref, &f.Paths)
		return f, err
	}, `select document_id, project_id, flagged_at, ref, paths from document_flags
	     where project_id = $1 order by flagged_at, document_id`, projectID)
}
