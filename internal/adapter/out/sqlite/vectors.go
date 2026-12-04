package sqlite

import (
	"cmp"
	"context"
	"slices"

	"github.com/manab-pr/dolphin/internal/adapter/out/internal/vector"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// --- vector index ---
//
// SQLite has no vector search, so the nearest sections and notes are found
// by comparing the query with each of the project's vectors in Go. That is
// quick at the size of one person's knowledge.

func (s *KnowledgeStore) TextsToEmbed(ctx context.Context, model string, limit int) ([]port.TextToEmbed, error) {
	type row struct {
		key, title, heading, text string
		chunk                     bool
	}
	rows, err := queryAll(ctx, s.db, func(r scanner) (row, error) {
		var x row
		err := r.Scan(&x.key, &x.title, &x.heading, &x.text, &x.chunk)
		return x, err
	},
		`select key, title, heading, text, chunk from (
		   select k.embed_key as key, c.title, c.heading, c.text, 1 as chunk
		     from chunk_keys k join document_chunks c on c.rowid = k.chunk_rowid
		    where not exists (select 1 from embeddings e where e.model = ?1 and e.key = k.embed_key)
		    group by k.embed_key
		   union all
		   select n.embed_key, '', '', n.text, 0
		     from notes n
		    where n.status = 'active'
		      and not exists (select 1 from embeddings e where e.model = ?1 and e.key = n.embed_key)
		    group by n.embed_key
		 )
		 order by key, chunk desc
		 limit ?2`, model, limit)
	if err != nil {
		return nil, err
	}
	out := make([]port.TextToEmbed, 0, len(rows))
	for i, x := range rows {
		if i > 0 && rows[i-1].key == x.key {
			continue // a section and a note with the same text
		}
		text := x.text
		if x.chunk {
			text = domain.Chunk{Heading: x.heading, Text: x.text}.EmbeddingText(x.title)
		}
		out = append(out, port.TextToEmbed{Key: x.key, Text: text})
	}
	return out, nil
}

func (s *KnowledgeStore) SaveVectors(ctx context.Context, model string, vectors []port.EmbeddedText) error {
	return s.db.WithinTx(ctx, func(ctx context.Context) error {
		for _, v := range vectors {
			if _, err := s.db.exec(ctx,
				`insert into embeddings (model, key, embedding) values (?, ?, ?)
				 on conflict (model, key) do update set embedding = excluded.embedding`,
				model, v.Key, vector.Encode(vector.Normalize(v.Vector))); err != nil {
				return err
			}
		}
		return nil
	})
}

// scored is a row found by its vector.
type scored[T any] struct {
	id    T
	score float64
}

// nearest scores each row's vector against the query and keeps the best
// limit, best first.
func nearest[T any](ctx context.Context, db *DB, query []float32, limit int, compare func(a, b T) int, scan func(scanner) (T, []byte, error), sql string, args ...any) ([]scored[T], error) {
	q := vector.Normalize(query)
	all, err := queryAll(ctx, db, func(row scanner) (scored[T], error) {
		id, blob, err := scan(row)
		if err != nil {
			return scored[T]{}, err
		}
		v, err := vector.Decode(blob)
		if err != nil {
			return scored[T]{}, err
		}
		return scored[T]{id: id, score: vector.Dot(q, v)}, nil
	}, sql, args...)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(all, func(a, b scored[T]) int { return cmp.Or(cmp.Compare(b.score, a.score), compare(a.id, b.id)) })
	return all[:min(len(all), limit)], nil
}

func (s *KnowledgeStore) NearestChunks(ctx context.Context, projectID domain.ID, model string, query []float32, limit int) ([]port.ChunkHit, error) {
	best, err := nearest(ctx, s.db, query, limit, cmp.Compare[int64], func(row scanner) (int64, []byte, error) {
		var rowid int64
		var blob []byte
		err := row.Scan(&rowid, &blob)
		return rowid, blob, err
	}, `select k.chunk_rowid, e.embedding
	      from chunk_keys k join embeddings e on e.model = ? and e.key = k.embed_key
	     where k.project_id = ?`, model, idArg(projectID))
	if err != nil {
		return nil, err
	}
	hits := make([]port.ChunkHit, 0, len(best))
	for _, b := range best {
		h, err := queryOne(ctx, s.db, func(row scanner) (port.ChunkHit, error) {
			var h port.ChunkHit
			d := &h.Document
			err := row.Scan(idDest{&d.ID}, &d.Project, &d.Path, &d.Title, &d.Type, &d.Owner, jsonDest{&d.Tags}, &d.Pinned,
				&d.Version, &h.Chunk.Ordinal, &h.Chunk.Heading, &h.Chunk.Text)
			return h, err
		},
			`select d.id, p.slug, d.path, d.title, d.type, d.owner, d.tags, d.pinned, d.version,
			        c.ordinal, c.heading, c.text
			   from document_chunks c
			   join documents d on d.id = c.document_id
			   join projects p on p.id = d.project_id
			  where c.rowid = ?`, b.id)
		if err != nil {
			return nil, err
		}
		h.Score = b.score
		hits = append(hits, h)
	}
	slices.SortStableFunc(hits, func(a, b port.ChunkHit) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Document.Path, b.Document.Path),
			cmp.Compare(a.Chunk.Ordinal, b.Chunk.Ordinal))
	})
	return hits, nil
}

func (s *KnowledgeStore) NearestNotes(ctx context.Context, projectID domain.ID, model string, query []float32, limit int) ([]port.NoteHit, error) {
	best, err := nearest(ctx, s.db, query, limit, func(a, b domain.ID) int { return b.Compare(a) },
		func(row scanner) (domain.ID, []byte, error) {
			var id domain.ID
			var blob []byte
			err := row.Scan(idDest{&id}, &blob)
			return id, blob, err
		}, `select n.id, e.embedding
		      from notes n join embeddings e on e.model = ? and e.key = n.embed_key
		     where n.project_id = ? and n.status = 'active'`, model, idArg(projectID))
	if err != nil {
		return nil, err
	}
	hits := make([]port.NoteHit, 0, len(best))
	for _, b := range best {
		n, err := s.NoteByID(ctx, b.id)
		if err != nil {
			return nil, err
		}
		hits = append(hits, port.NoteHit{Note: n, Score: b.score})
	}
	return hits, nil
}

func (s *KnowledgeStore) PruneVectors(ctx context.Context, model string) (int, error) {
	n, err := s.db.exec(ctx,
		`delete from embeddings
		  where model <> ?
		     or (not exists (select 1 from chunk_keys k where k.embed_key = embeddings.key)
		         and not exists (select 1 from notes n where n.status = 'active' and n.embed_key = embeddings.key))`, model)
	return int(n), err
}
