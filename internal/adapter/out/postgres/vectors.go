package postgres

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/manab-pr/dolphin/internal/adapter/out/internal/vector"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// --- vector index, with pgvector ---

// literal writes a vector in pgvector's text form, such as [1,0.5,-2],
// after scaling it to unit length.
func literal(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range vector.Normalize(v) {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

func (s *KnowledgeStore) TextsToEmbed(ctx context.Context, model string, limit int) ([]port.TextToEmbed, error) {
	type row struct {
		key, title, heading, text string
		chunk                     bool
	}
	rows, err := queryAll(ctx, s.db, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.key, &x.title, &x.heading, &x.text, &x.chunk)
		return x, err
	},
		`select key, title, heading, text, chunk from (
		   (select distinct on (c.embed_key) c.embed_key as key, c.title, c.heading, c.text, true as chunk
		      from document_chunks c
		     where not exists (select 1 from embeddings e where e.model = $1 and e.key = c.embed_key))
		   union all
		   (select distinct on (n.embed_key) n.embed_key, '', '', n.text, false
		      from notes n
		     where n.status = 'active'
		       and not exists (select 1 from embeddings e where e.model = $1 and e.key = n.embed_key))
		 ) t
		 order by key, chunk desc
		 limit $2`, model, limit)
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
			_, err := s.db.q(ctx).Exec(ctx,
				`insert into embeddings (model, key, embedding) values ($1, $2, $3::vector)
				 on conflict (model, key) do update set embedding = excluded.embedding`,
				model, v.Key, literal(v.Vector))
			if err != nil {
				return translate(err)
			}
		}
		return nil
	})
}

func (s *KnowledgeStore) NearestChunks(ctx context.Context, projectID domain.ID, model string, query []float32, limit int) ([]port.ChunkHit, error) {
	return queryAll(ctx, s.db, func(row pgx.CollectableRow) (port.ChunkHit, error) {
		var h port.ChunkHit
		err := row.Scan(&h.Document.ID, &h.Document.Project, &h.Document.Path, &h.Document.Title, &h.Document.Type,
			&h.Document.Owner, &h.Document.Tags, &h.Document.Pinned, &h.Document.Version,
			&h.Chunk.Ordinal, &h.Chunk.Heading, &h.Chunk.Text, &h.Score)
		return h, err
	},
		`select d.id, p.slug, d.path, d.title, d.type, d.owner, d.tags, d.pinned, d.version,
		        c.ordinal, c.heading, c.text, 1 - (e.embedding <=> $3::vector) as score
		   from document_chunks c
		   join embeddings e on e.model = $2 and e.key = c.embed_key
		   join documents d on d.id = c.document_id
		   join projects p on p.id = d.project_id
		  where c.project_id = $1
		  order by e.embedding <=> $3::vector, d.path, c.ordinal
		  limit $4`,
		projectID, model, literal(query), limit)
}

func (s *KnowledgeStore) NearestNotes(ctx context.Context, projectID domain.ID, model string, query []float32, limit int) ([]port.NoteHit, error) {
	return queryAll(ctx, s.db, func(row pgx.CollectableRow) (port.NoteHit, error) {
		var h port.NoteHit
		n := &h.Note
		err := row.Scan(&n.ID, &n.OrgID, &n.ProjectID, &n.AuthorID, &n.TokenID, &n.TokenKind, &n.TokenLabel, &n.Text,
			&n.Tags, &n.Status, &n.CreatedAt, &n.StatusChangedAt, &n.StatusChangedBy, &h.Score)
		return h, err
	},
		`select `+qualifiedNoteColumns+`, 1 - (e.embedding <=> $3::vector) as score
		   from notes n
		   join embeddings e on e.model = $2 and e.key = n.embed_key
		  where n.project_id = $1 and n.status = 'active'
		  order by e.embedding <=> $3::vector, n.id desc
		  limit $4`,
		projectID, model, literal(query), limit)
}

func (s *KnowledgeStore) PruneVectors(ctx context.Context, model string) (int, error) {
	tag, err := s.db.q(ctx).Exec(ctx,
		`delete from embeddings e
		  where e.model <> $1
		     or (not exists (select 1 from document_chunks c where c.embed_key = e.key)
		         and not exists (select 1 from notes n where n.status = 'active' and n.embed_key = e.key))`, model)
	if err != nil {
		return 0, translate(err)
	}
	return int(tag.RowsAffected()), nil
}
