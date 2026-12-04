package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// Embedder is a port.Embedder for tests that stands in for a model that
// understands meaning: it has one dimension per concept, and a text points
// along every concept whose words it contains. So "ship" and "deploy" are
// near when the test puts them in one concept.
type Embedder struct {
	model    string
	concepts [][]string

	mu sync.Mutex
	// Calls counts calls to Embed, and Texts the texts sent.
	Calls int
	Texts int
	// Down makes every call fail, as if the provider were unreachable.
	Down bool
	// Refuse makes the provider refuse any text containing it, as if it
	// were too long.
	Refuse string
}

var _ port.Embedder = (*Embedder)(nil)

// NewEmbedder returns an Embedder for a model with the given concepts.
func NewEmbedder(model string, concepts ...[]string) *Embedder {
	return &Embedder{model: model, concepts: concepts}
}

func (e *Embedder) Model() string { return e.model }

// ErrDown is the error of an Embedder that is down.
var ErrDown = errors.New("embedder is down")

func (e *Embedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Calls++
	if e.Down {
		return nil, ErrDown
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		if e.Refuse != "" && strings.Contains(text, e.Refuse) {
			return nil, fmt.Errorf("%w: text %d is too long", domain.ErrInvalid, i)
		}
		v := make([]float32, len(e.concepts)+1)
		v[len(e.concepts)] = 0.01 // so that no text is the zero vector
		for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) }) {
			for d, words := range e.concepts {
				for _, cw := range words {
					if strings.HasPrefix(w, cw) {
						v[d]++
					}
				}
			}
		}
		out[i] = v
	}
	e.Texts += len(texts)
	return out, nil
}
