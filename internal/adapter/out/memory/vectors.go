package memory

import (
	"cmp"
	"context"
	"slices"

	"github.com/manab-pr/dolphin/internal/adapter/out/internal/vector"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

type vectorKey struct {
	model string
	key   string
}

// needed returns the text of every section and active note by key.
func (s *Store) needed() map[string]string {
	texts := map[string]string{}
	for _, d := range s.st.documents {
		for _, c := range d.chunks {
			text := c.EmbeddingText(d.doc.Title)
			texts[vector.Key(text)] = text
		}
	}
	for _, n := range s.st.notes {
		if n.Status == domain.NoteActive {
			texts[vector.Key(n.Text)] = n.Text
		}
	}
	return texts
}

func (s *Store) TextsToEmbed(_ context.Context, model string, limit int) ([]port.TextToEmbed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []port.TextToEmbed
	for key, text := range s.needed() {
		if _, ok := s.st.vectors[vectorKey{model, key}]; !ok {
			out = append(out, port.TextToEmbed{Key: key, Text: text})
		}
	}
	slices.SortFunc(out, func(a, b port.TextToEmbed) int { return cmp.Compare(a.Key, b.Key) })
	return out[:min(len(out), limit)], nil
}

func (s *Store) SaveVectors(_ context.Context, model string, vectors []port.EmbeddedText) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range vectors {
		s.st.vectors[vectorKey{model, v.Key}] = vector.Normalize(v.Vector)
	}
	return nil
}

func (s *Store) NearestChunks(_ context.Context, projectID domain.ID, model string, query []float32, limit int) ([]port.ChunkHit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := vector.Normalize(query)
	var hits []port.ChunkHit
	for _, d := range s.st.documents {
		if d.projectID != projectID {
			continue
		}
		for _, c := range d.chunks {
			v, ok := s.st.vectors[vectorKey{model, vector.Key(c.EmbeddingText(d.doc.Title))}]
			if !ok {
				continue
			}
			doc := d.doc
			doc.Body = ""
			hits = append(hits, port.ChunkHit{Document: doc, Chunk: c, Score: vector.Dot(q, v)})
		}
	}
	slices.SortFunc(hits, func(a, b port.ChunkHit) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Document.Path, b.Document.Path),
			cmp.Compare(a.Chunk.Ordinal, b.Chunk.Ordinal))
	})
	return hits[:min(len(hits), limit)], nil
}

func (s *Store) NearestNotes(_ context.Context, projectID domain.ID, model string, query []float32, limit int) ([]port.NoteHit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := vector.Normalize(query)
	var hits []port.NoteHit
	for _, n := range s.st.notes {
		if n.ProjectID != projectID || n.Status != domain.NoteActive {
			continue
		}
		if v, ok := s.st.vectors[vectorKey{model, vector.Key(n.Text)}]; ok {
			hits = append(hits, port.NoteHit{Note: n, Score: vector.Dot(q, v)})
		}
	}
	slices.SortFunc(hits, func(a, b port.NoteHit) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), b.Note.ID.Compare(a.Note.ID))
	})
	return hits[:min(len(hits), limit)], nil
}

func (s *Store) PruneVectors(_ context.Context, model string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	needed := s.needed()
	removed := 0
	for k := range s.st.vectors {
		if _, ok := needed[k.key]; k.model != model || !ok {
			delete(s.st.vectors, k)
			removed++
		}
	}
	return removed, nil
}
