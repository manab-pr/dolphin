// Package embedding keeps the vector index in step with the search index
// and the notes: it embeds every section and active note that has no
// vector for the configured model yet, and removes vectors nothing needs.
package embedding

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Deps are the ports the embedding use cases need.
type Deps struct {
	Vectors port.VectorIndex
	// Embedder turns texts into vectors. Nil turns embeddings off.
	Embedder port.Embedder
	// Locker serialises syncs, also across processes in local mode.
	Locker port.Locker
	Logger *slog.Logger
}

// Service implements the embedding use cases.
type Service struct {
	d Deps
	// kick asks Run to sync now.
	kick chan struct{}

	mu sync.Mutex
	// refused holds the keys of texts the embedder refused, which are not
	// sent again until the process restarts.
	refused map[string]bool
}

// NewService returns the embedding use cases wired to their ports.
func NewService(d Deps) *Service {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	return &Service{d: d, kick: make(chan struct{}, 1), refused: map[string]bool{}}
}

// Enabled reports whether an embedder is configured.
func (s *Service) Enabled() bool { return s.d.Embedder != nil }

// Model names the embedding model, or "" when embeddings are off.
func (s *Service) Model() string {
	if s.d.Embedder == nil {
		return ""
	}
	return s.d.Embedder.Model()
}

// Check embeds a short text to see that the embedder answers.
func (s *Service) Check(ctx context.Context) error {
	if s.d.Embedder == nil {
		return nil
	}
	v, err := s.d.Embedder.Embed(ctx, []string{"dolphin"})
	if err != nil {
		return err
	}
	if len(v) != 1 || len(v[0]) == 0 {
		return errors.New(errmsg.EmbeddingsEmpty)
	}
	return nil
}

// SyncResult counts what one sync did.
type SyncResult struct {
	Embedded int
	// Refused counts texts the embedder would not take, for example
	// because they are too long for the model. They stay findable by
	// keyword.
	Refused int
	Pruned  int
}

const (
	// batchSize is how many texts go in one request to the embedder.
	batchSize  = 64
	maxBatches = 1000
	lockKey    = "embeddings"
)

// Sync embeds every section and active note that has no vector for the
// model, and removes vectors that are no longer needed. It is safe to run
// at any time; a failure leaves the rest for the next run.
func (s *Service) Sync(ctx context.Context) (SyncResult, error) {
	var res SyncResult
	if s.d.Embedder == nil {
		return res, nil
	}
	unlock, err := s.d.Locker.Lock(ctx, lockKey)
	if err != nil {
		return res, err
	}
	defer unlock()

	model := s.d.Embedder.Model()
	if res.Pruned, err = s.d.Vectors.PruneVectors(ctx, model); err != nil {
		return res, fmt.Errorf("prune vectors: %w", err)
	}
	for range maxBatches {
		todo, err := s.pending(ctx, model)
		if err != nil {
			return res, err
		}
		if len(todo) == 0 {
			return res, nil
		}
		done, refused, err := s.embed(ctx, todo)
		res.Refused += refused
		if len(done) > 0 {
			if err := s.d.Vectors.SaveVectors(ctx, model, done); err != nil {
				return res, fmt.Errorf("save vectors: %w", err)
			}
			res.Embedded += len(done)
		}
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

// pending returns the next batch of texts to embed, without those the
// embedder refused before.
func (s *Service) pending(ctx context.Context, model string) ([]port.TextToEmbed, error) {
	s.mu.Lock()
	skip := len(s.refused)
	s.mu.Unlock()
	todo, err := s.d.Vectors.TextsToEmbed(ctx, model, batchSize+skip)
	if err != nil {
		return nil, fmt.Errorf("list texts to embed: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := todo[:0]
	for _, t := range todo {
		if !s.refused[t.Key] {
			out = append(out, t)
		}
	}
	return out[:min(len(out), batchSize)], nil
}

// embed embeds a batch. If the embedder refuses the batch's input, it
// embeds the texts one at a time and remembers the ones it refuses.
func (s *Service) embed(ctx context.Context, todo []port.TextToEmbed) (done []port.EmbeddedText, refused int, err error) {
	texts := make([]string, len(todo))
	for i, t := range todo {
		texts[i] = t.Text
	}
	vectors, err := s.d.Embedder.Embed(ctx, texts)
	if err == nil && len(vectors) != len(todo) {
		return nil, 0, fmt.Errorf("embed: got %d vectors for %d texts", len(vectors), len(todo))
	}
	if err == nil {
		for i, t := range todo {
			done = append(done, port.EmbeddedText{Key: t.Key, Vector: vectors[i]})
		}
		return done, 0, nil
	}
	if !errors.Is(err, domain.ErrInvalid) {
		return nil, 0, fmt.Errorf("embed: %w", err)
	}
	if len(todo) == 1 {
		s.refuse(ctx, todo[0], err)
		return nil, 1, nil
	}
	for _, t := range todo {
		v, err := s.d.Embedder.Embed(ctx, []string{t.Text})
		switch {
		case errors.Is(err, domain.ErrInvalid):
			s.refuse(ctx, t, err)
			refused++
		case err != nil:
			return done, refused, fmt.Errorf("embed: %w", err)
		default:
			done = append(done, port.EmbeddedText{Key: t.Key, Vector: v[0]})
		}
	}
	return done, refused, nil
}

// refuse remembers a text the embedder refused.
func (s *Service) refuse(ctx context.Context, t port.TextToEmbed, err error) {
	s.mu.Lock()
	s.refused[t.Key] = true
	s.mu.Unlock()
	s.d.Logger.WarnContext(ctx, "the embedder refused a text; it stays findable by keyword only",
		"key", t.Key, "length", len(t.Text), "error", err)
}

// Run syncs every interval, and soon after Changed is called, until ctx is
// done.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	if s.d.Embedder == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		res, err := s.Sync(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			s.d.Logger.WarnContext(ctx, "embedding sync failed; will retry; search uses keywords for what is not embedded",
				"error", err, "embedded", res.Embedded)
		case res != SyncResult{}:
			s.d.Logger.InfoContext(ctx, "embeddings synced", "model", s.Model(),
				"embedded", res.Embedded, "refused", res.Refused, "pruned", res.Pruned)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.kick:
		}
	}
}

// Changed asks Run to sync soon. It never blocks.
func (s *Service) Changed() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}
