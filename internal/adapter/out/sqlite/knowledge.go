package sqlite

import (
	"context"
	"errors"
	"time"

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
	err := s.db.q(ctx).QueryRowContext(ctx, `select revision from knowledge_index_state where org_id = ?`, idArg(orgID)).Scan(&rev)
	err = translate(err)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	return rev, err
}

// ReplaceDocuments rewrites the org's index. It joins the caller's
// transaction or opens its own, so the index never shows a half-replaced
// state.
func (s *KnowledgeStore) ReplaceDocuments(ctx context.Context, orgID domain.ID, revision string, docs []port.IndexedDocument) error {
	return s.db.WithinTx(ctx, func(ctx context.Context) error {
		org := idArg(orgID)
		if _, err := s.db.exec(ctx,
			`delete from document_chunks where document_id in (select id from documents where org_id = ?)`, org); err != nil {
			return err
		}
		if _, err := s.db.exec(ctx, `delete from chunk_keys where org_id = ?`, org); err != nil {
			return err
		}
		if _, err := s.db.exec(ctx, `delete from documents where org_id = ?`, org); err != nil {
			return err
		}
		for _, d := range docs {
			doc := d.Document
			tags, err := listArg(doc.Tags)
			if err != nil {
				return err
			}
			codePaths, err := listArg(doc.CodePaths)
			if err != nil {
				return err
			}
			if _, err := s.db.exec(ctx,
				`insert into documents (id, org_id, project_id, path, title, type, owner, tags, pinned, body, version, review_by, code_paths)
				 values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				idArg(doc.ID), org, idArg(d.ProjectID), doc.Path, doc.Title, string(doc.Type), doc.Owner, tags,
				doc.Pinned, doc.Body, doc.Version, doc.ReviewBy, codePaths); err != nil {
				return err
			}
			for _, c := range d.Chunks {
				rowid, err := queryOne(ctx, s.db, func(row scanner) (int64, error) {
					var id int64
					return id, row.Scan(&id)
				}, `insert into chunk_keys (org_id, project_id, embed_key) values (?, ?, ?) returning chunk_rowid`,
					org, idArg(d.ProjectID), vector.Key(c.EmbeddingText(doc.Title)))
				if err != nil {
					return err
				}
				if _, err := s.db.exec(ctx,
					`insert into document_chunks (rowid, title, heading, text, document_id, project_id, ordinal)
					 values (?, ?, ?, ?, ?, ?, ?)`,
					rowid, doc.Title, c.Heading, c.Text, idArg(doc.ID), idArg(d.ProjectID), c.Ordinal); err != nil {
					return err
				}
			}
		}
		_, err := s.db.exec(ctx,
			`insert into knowledge_index_state (org_id, revision, indexed_at) values (?, ?, ?)
			 on conflict (org_id) do update set revision = excluded.revision, indexed_at = excluded.indexed_at`,
			org, revision, timeArg(time.Now()))
		return err
	})
}

const documentColumns = `d.id, p.slug, d.path, d.title, d.type, d.owner, d.tags, d.pinned, d.body, d.version, d.review_by, d.code_paths`

func scanDocument(row scanner) (domain.Document, error) {
	var d domain.Document
	err := row.Scan(idDest{&d.ID}, &d.Project, &d.Path, &d.Title, &d.Type, &d.Owner, jsonDest{&d.Tags}, &d.Pinned,
		&d.Body, &d.Version, &d.ReviewBy, jsonDest{&d.CodePaths})
	if len(d.CodePaths) == 0 {
		d.CodePaths = nil
	}
	return d, err
}

func (s *KnowledgeStore) DocumentByID(ctx context.Context, projectID, docID domain.ID) (domain.Document, error) {
	return queryOne(ctx, s.db, scanDocument,
		`select `+documentColumns+` from documents d join projects p on p.id = d.project_id
		  where d.project_id = ? and d.id = ?`, idArg(projectID), idArg(docID))
}

func (s *KnowledgeStore) DocumentByPath(ctx context.Context, projectID domain.ID, path string) (domain.Document, error) {
	return queryOne(ctx, s.db, scanDocument,
		`select `+documentColumns+` from documents d join projects p on p.id = d.project_id
		  where d.project_id = ? and d.path = ?`, idArg(projectID), path)
}

func (s *KnowledgeStore) ListDocuments(ctx context.Context, projectID domain.ID, f domain.DocumentFilter) ([]domain.Document, error) {
	return queryAll(ctx, s.db, scanDocument,
		`select d.id, p.slug, d.path, d.title, d.type, d.owner, d.tags, d.pinned, '', d.version, d.review_by, d.code_paths
		   from documents d join projects p on p.id = d.project_id
		  where d.project_id = ?1
		    and (?2 = '' or d.type = ?2)
		    and (?3 = '' or exists (select 1 from json_each(d.tags) where value = ?3))
		    and (not ?4 or d.pinned)
		  order by d.path`,
		idArg(projectID), string(f.Type), f.Tag, f.PinnedOnly)
}

func (s *KnowledgeStore) SearchChunks(ctx context.Context, projectID domain.ID, query string, limit int) ([]port.ChunkHit, error) {
	match := anyWordMatch(query)
	if match == "" {
		return nil, nil
	}
	// bm25 is lower for better matches; its weights rank the title above
	// the heading above the text, as the PostgreSQL adapter does.
	return queryAll(ctx, s.db, func(row scanner) (port.ChunkHit, error) {
		var h port.ChunkHit
		d := &h.Document
		err := row.Scan(idDest{&d.ID}, &d.Project, &d.Path, &d.Title, &d.Type, &d.Owner, jsonDest{&d.Tags}, &d.Pinned,
			&d.Version, &h.Chunk.Ordinal, &h.Chunk.Heading, &h.Chunk.Text, &h.Score)
		return h, err
	},
		`select d.id, p.slug, d.path, d.title, d.type, d.owner, d.tags, d.pinned, d.version,
		        document_chunks.ordinal, document_chunks.heading, document_chunks.text,
		        -bm25(document_chunks, 5.0, 2.0, 1.0) as score
		   from document_chunks
		   join documents d on d.id = document_chunks.document_id
		   join projects p on p.id = d.project_id
		  where document_chunks match ? and document_chunks.project_id = ?
		  order by score desc, d.path, document_chunks.ordinal
		  limit ?`,
		match, idArg(projectID), limit)
}

// --- proposals ---

const proposalColumns = `id, org_id, project_id, kind, document_id, path, title, type, owner, tags, pinned, body,
	base_version, base_path, rationale, source_note_id, proposed_by, proposed_token_id, proposed_token_kind,
	created_at, status, reviewed_by, review_note, commit_revision, decided_at, more_note_ids, review_by, code_paths`

// The project's slug is not stored on the proposal; it is joined in.
const proposalSelect = `select pr.id, pr.org_id, pr.project_id, pr.kind, pr.document_id, pr.path, pr.title, pr.type,
	pr.owner, pr.tags, pr.pinned, pr.body, pr.base_version, pr.base_path, pr.rationale, pr.source_note_id,
	pr.proposed_by, pr.proposed_token_id, pr.proposed_token_kind, pr.created_at, pr.status, pr.reviewed_by,
	pr.review_note, pr.commit_revision, pr.decided_at, pr.more_note_ids, pr.review_by, pr.code_paths, p.slug
	from proposals pr join projects p on p.id = pr.project_id`

func scanProposal(row scanner) (domain.Proposal, error) {
	var p domain.Proposal
	d := &p.Document
	err := row.Scan(idDest{&p.ID}, idDest{&p.OrgID}, idDest{&p.ProjectID}, &p.Kind, idDest{&d.ID}, &d.Path, &d.Title,
		&d.Type, &d.Owner, jsonDest{&d.Tags}, &d.Pinned, &d.Body, &p.BaseVersion, &p.BasePath, &p.Rationale,
		nullIDDest{&p.SourceNoteID}, idDest{&p.ProposedBy}, idDest{&p.ProposedTokenID}, &p.ProposedTokenKind,
		timeDest{&p.CreatedAt}, &p.Status, nullIDDest{&p.ReviewedBy}, &p.ReviewNote, &p.CommitRevision,
		nullTimeDest{&p.DecidedAt}, jsonDest{&p.MoreNoteIDs}, &d.ReviewBy, jsonDest{&d.CodePaths}, &d.Project)
	if len(d.CodePaths) == 0 {
		d.CodePaths = nil
	}
	if len(p.MoreNoteIDs) == 0 {
		p.MoreNoteIDs = nil
	}
	return p, err
}

func (s *KnowledgeStore) CreateProposal(ctx context.Context, p domain.Proposal) error {
	d := p.Document
	tags, err := listArg(d.Tags)
	if err != nil {
		return err
	}
	more, err := jsonText(append([]domain.ID{}, p.MoreNoteIDs...))
	if err != nil {
		return err
	}
	codePaths, err := listArg(d.CodePaths)
	if err != nil {
		return err
	}
	_, err = s.db.exec(ctx,
		`insert into proposals (`+proposalColumns+`)
		 values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		idArg(p.ID), idArg(p.OrgID), idArg(p.ProjectID), string(p.Kind), idArg(d.ID), d.Path, d.Title, string(d.Type),
		d.Owner, tags, d.Pinned, d.Body, p.BaseVersion, p.BasePath, p.Rationale, nullIDArg(p.SourceNoteID),
		idArg(p.ProposedBy), idArg(p.ProposedTokenID), string(p.ProposedTokenKind), timeArg(p.CreatedAt),
		string(p.Status), nullIDArg(p.ReviewedBy), p.ReviewNote, p.CommitRevision, nullTimeArg(p.DecidedAt), more, d.ReviewBy, codePaths)
	return err
}

func (s *KnowledgeStore) ProposalByID(ctx context.Context, id domain.ID) (domain.Proposal, error) {
	return queryOne(ctx, s.db, scanProposal, proposalSelect+` where pr.id = ?`, idArg(id))
}

func (s *KnowledgeStore) ListProposals(ctx context.Context, projectID domain.ID, f domain.ProposalFilter) ([]domain.Proposal, error) {
	return queryAll(ctx, s.db, scanProposal,
		proposalSelect+` where pr.project_id = ?1 and (?2 = '' or pr.status = ?2) and (?3 is null or pr.id < ?3)
		 order by pr.id desc limit ?4`,
		idArg(projectID), string(f.Status), nullIDArg(f.Before), f.Limit)
}

func (s *KnowledgeStore) DecideProposal(ctx context.Context, id domain.ID, d domain.ProposalDecision) error {
	n, err := s.db.exec(ctx,
		`update proposals
		    set status = ?, reviewed_by = ?, review_note = ?, commit_revision = ?, decided_at = ?
		  where id = ? and status = 'pending'`,
		string(d.Status), nullIDArg(d.ReviewedBy), d.ReviewNote, d.CommitRevision, timeArg(d.At), idArg(id))
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	exists, err := s.exists(ctx, `select exists (select 1 from proposals where id = ?)`, id)
	if err != nil {
		return err
	}
	if !exists {
		return domain.ErrNotFound
	}
	return domain.Conflictf(errmsg.ProposalClosed, id)
}

func (s *KnowledgeStore) SetProposalRevision(ctx context.Context, id domain.ID, revision string) error {
	n, err := s.db.exec(ctx, `update proposals set commit_revision = ? where id = ?`, revision, idArg(id))
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *KnowledgeStore) ApprovedProposalsForDocument(ctx context.Context, docID domain.ID) ([]domain.Proposal, error) {
	return queryAll(ctx, s.db, scanProposal,
		proposalSelect+` where pr.document_id = ? and pr.status = 'approved' order by pr.decided_at, pr.id`, idArg(docID))
}

func (s *KnowledgeStore) exists(ctx context.Context, query string, id domain.ID) (bool, error) {
	var exists bool
	err := s.db.q(ctx).QueryRowContext(ctx, query, idArg(id)).Scan(&exists)
	return exists, translate(err)
}

// --- notes ---

const noteColumns = `id, org_id, project_id, author_id, token_id, token_kind, token_label, text, tags, status,
	created_at, status_changed_at, status_changed_by`

func scanNote(row scanner) (domain.Note, error) {
	var n domain.Note
	err := row.Scan(noteDests(&n)...)
	return n, err
}

func noteDests(n *domain.Note) []any {
	return []any{idDest{&n.ID}, idDest{&n.OrgID}, idDest{&n.ProjectID}, idDest{&n.AuthorID}, idDest{&n.TokenID},
		&n.TokenKind, &n.TokenLabel, &n.Text, jsonDest{&n.Tags}, &n.Status, timeDest{&n.CreatedAt},
		nullTimeDest{&n.StatusChangedAt}, nullIDDest{&n.StatusChangedBy}}
}

// CreateNote stores the note and its words for search, together.
func (s *KnowledgeStore) CreateNote(ctx context.Context, n domain.Note) error {
	tags, err := listArg(n.Tags)
	if err != nil {
		return err
	}
	return s.db.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.db.exec(ctx,
			`insert into notes (`+noteColumns+`, embed_key) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			idArg(n.ID), idArg(n.OrgID), idArg(n.ProjectID), idArg(n.AuthorID), idArg(n.TokenID), string(n.TokenKind),
			n.TokenLabel, n.Text, tags, string(n.Status), timeArg(n.CreatedAt), nullTimeArg(n.StatusChangedAt),
			nullIDArg(n.StatusChangedBy), vector.Key(n.Text)); err != nil {
			return err
		}
		_, err := s.db.exec(ctx, `insert into notes_search (text, note_id) values (?, ?)`, n.Text, idArg(n.ID))
		return err
	})
}

func (s *KnowledgeStore) CountNotesByToken(ctx context.Context, tokenID domain.ID, since time.Time) (int, error) {
	return queryOne(ctx, s.db, func(row scanner) (int, error) {
		var n int
		err := row.Scan(&n)
		return n, err
	}, `select count(*) from notes where token_id = ? and created_at >= ?`, idArg(tokenID), timeArg(since))
}

func (s *KnowledgeStore) NoteByID(ctx context.Context, id domain.ID) (domain.Note, error) {
	return queryOne(ctx, s.db, scanNote, `select `+noteColumns+` from notes where id = ?`, idArg(id))
}

func (s *KnowledgeStore) ListNotes(ctx context.Context, projectID domain.ID, f domain.NoteFilter) ([]domain.Note, error) {
	return queryAll(ctx, s.db, scanNote,
		`select `+noteColumns+` from notes
		  where project_id = ?1 and (?2 = '' or status = ?2) and (?3 is null or id < ?3)
		  order by id desc limit ?4`,
		idArg(projectID), string(f.Status), nullIDArg(f.Before), f.Limit)
}

func (s *KnowledgeStore) SearchNotes(ctx context.Context, projectID domain.ID, query string, limit int) ([]port.NoteHit, error) {
	match := anyWordMatch(query)
	if match == "" {
		return nil, nil
	}
	return queryAll(ctx, s.db, func(row scanner) (port.NoteHit, error) {
		var h port.NoteHit
		err := row.Scan(append(noteDests(&h.Note), &h.Score)...)
		return h, err
	},
		`select n.id, n.org_id, n.project_id, n.author_id, n.token_id, n.token_kind, n.token_label, n.text, n.tags,
		        n.status, n.created_at, n.status_changed_at, n.status_changed_by, -bm25(notes_search) as score
		   from notes_search
		   join notes n on n.id = notes_search.note_id
		  where notes_search match ? and n.project_id = ? and n.status = 'active'
		  order by score desc, n.id desc
		  limit ?`,
		match, idArg(projectID), limit)
}

func (s *KnowledgeStore) SetNoteStatus(ctx context.Context, id domain.ID, status domain.NoteStatus, by domain.ID, at time.Time) error {
	n, err := s.db.exec(ctx,
		`update notes set status = ?, status_changed_by = ?, status_changed_at = ? where id = ? and status = 'active'`,
		string(status), idArg(by), timeArg(at), idArg(id))
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	exists, err := s.exists(ctx, `select exists (select 1 from notes where id = ?)`, id)
	if err != nil {
		return err
	}
	if !exists {
		return domain.ErrNotFound
	}
	return domain.Conflictf(errmsg.NoteClosed, id)
}

// --- flags ---

func (s *KnowledgeStore) SetFlag(ctx context.Context, f domain.DocumentFlag) error {
	paths, err := listArg(f.Paths)
	if err != nil {
		return err
	}
	_, err = s.db.exec(ctx,
		`insert into document_flags (document_id, project_id, flagged_at, ref, paths) values (?, ?, ?, ?, ?)
		 on conflict (document_id) do update set project_id = excluded.project_id, flagged_at = excluded.flagged_at,
		   ref = excluded.ref, paths = excluded.paths`,
		idArg(f.DocumentID), idArg(f.ProjectID), timeArg(f.FlaggedAt), f.Ref, paths)
	return err
}

func (s *KnowledgeStore) ClearFlag(ctx context.Context, projectID, docID domain.ID) (bool, error) {
	n, err := s.db.exec(ctx, `delete from document_flags where project_id = ? and document_id = ?`, idArg(projectID), idArg(docID))
	return n > 0, err
}

func (s *KnowledgeStore) ListFlags(ctx context.Context, projectID domain.ID) ([]domain.DocumentFlag, error) {
	return queryAll(ctx, s.db, func(row scanner) (domain.DocumentFlag, error) {
		var f domain.DocumentFlag
		err := row.Scan(idDest{&f.DocumentID}, idDest{&f.ProjectID}, timeDest{&f.FlaggedAt}, &f.Ref, jsonDest{&f.Paths})
		return f, err
	}, `select document_id, project_id, flagged_at, ref, paths from document_flags
	     where project_id = ? order by flagged_at, document_id`, idArg(projectID))
}
