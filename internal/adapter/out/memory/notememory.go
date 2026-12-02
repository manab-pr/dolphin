package memory

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// NoteMemory is an in-process port.NoteMemory for tests. It ranks by the
// share of query words a note contains, ignoring stop words; a real
// provider ranks by meaning.
type NoteMemory struct {
	mu     sync.Mutex
	notes  map[string]domain.Note
	nextID int
}

// NewNoteMemory returns an empty NoteMemory.
func NewNoteMemory() *NoteMemory { return &NoteMemory{notes: map[string]domain.Note{}} }

func (m *NoteMemory) Remember(_ context.Context, n domain.Note) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	ref := "mem-" + strconv.Itoa(m.nextID)
	m.notes[ref] = n
	return ref, nil
}

func (m *NoteMemory) Forget(_ context.Context, ref string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.notes, ref)
	return nil
}

func (m *NoteMemory) Recall(_ context.Context, projectID domain.ID, query string, limit int) ([]port.MemoryMatch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := contentWords(query)
	var out []port.MemoryMatch
	for _, n := range m.notes {
		if n.ProjectID != projectID || len(want) == 0 {
			continue
		}
		have := contentWords(n.Text)
		shared := 0
		for w := range want {
			if have[w] {
				shared++
			}
		}
		if shared > 0 {
			out = append(out, port.MemoryMatch{NoteID: n.ID, Score: float64(shared) / float64(len(want))})
		}
	}
	slices.SortFunc(out, func(a, b port.MemoryMatch) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), a.NoteID.Compare(b.NoteID))
	})
	return out[:min(len(out), limit)], nil
}

// contentWords returns the lower-case words of s that are not stop words,
// with a trailing "s" removed so that plurals match.
func contentWords(s string) map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if stopWords[w] {
			continue
		}
		words[strings.TrimSuffix(w, "s")] = true
	}
	return words
}
