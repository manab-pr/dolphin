// Package assembly holds the use cases that put knowledge in front of an
// agent: search, and the assembled context for a task.
package assembly

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Deps are the ports the assembly use cases need.
type Deps struct {
	Access *access.Service
	Index  port.SearchIndex
	Notes  port.NoteStore
	Users  port.UserRepo
	// Vectors and Embedder, when Embedder is set, find sections and notes
	// by meaning as well as by words. A nil Embedder turns that off.
	Vectors  port.VectorIndex
	Embedder port.Embedder
	Logger   *slog.Logger
}

// Service implements the assembly use cases.
type Service struct {
	d Deps
}

// NewService returns the assembly use cases wired to their ports.
func NewService(d Deps) *Service {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	return &Service{d: d}
}

// NoteView is a note with the name of whoever wrote it. Notes are always
// unverified.
type NoteView struct {
	Note        domain.Note
	AuthorEmail string
	Score       float64
}

// SearchResult holds matches from approved knowledge and, if asked for,
// from notes.
type SearchResult struct {
	Revision string
	Sections []port.ChunkHit
	Notes    []NoteView
}

const (
	defaultSearchLimit = 10
	maxSearchLimit     = 50
)

// Search finds the sections of approved documents, and optionally the
// notes, that best match a query.
func (s *Service) Search(ctx context.Context, p domain.Principal, projectSlug, query string, limit int, includeNotes bool) (SearchResult, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, projectSlug, domain.RoleReader)
	if err != nil {
		return SearchResult{}, err
	}
	if strings.TrimSpace(query) == "" {
		return SearchResult{}, domain.Invalidf(errmsg.QueryEmpty)
	}
	if limit < 0 {
		return SearchResult{}, domain.Invalidf(errmsg.LimitNegative)
	}
	if limit == 0 {
		limit = defaultSearchLimit
	}
	limit = min(limit, maxSearchLimit)

	var res SearchResult
	if res.Revision, err = s.d.Index.IndexedRevision(ctx, p.OrgID); err != nil {
		return SearchResult{}, fmt.Errorf("read index revision: %w", err)
	}
	q := s.newQuery(ctx, query)
	if res.Sections, err = s.findSections(ctx, project.ID, q, limit); err != nil {
		return SearchResult{}, err
	}
	if includeNotes {
		hits, err := s.findNotes(ctx, project.ID, q, limit)
		if err != nil {
			return SearchResult{}, err
		}
		if res.Notes, err = s.noteViews(ctx, hits); err != nil {
			return SearchResult{}, err
		}
	}
	err = s.d.Access.Record(ctx, p, "knowledge.search", &project.ID, "project", project.Slug,
		map[string]string{"query": truncate(query, 200), "revision": res.Revision,
			"results": fmt.Sprint(len(res.Sections)), DetailDocs: deliveredDocs(nil, res.Sections)})
	if err != nil {
		return SearchResult{}, err
	}
	return res, nil
}

// ContextInput asks for the context an agent needs for a task.
type ContextInput struct {
	Project string
	// Task describes what the agent is about to do. It may be empty, in
	// which case only pinned documents and recent notes are returned.
	Task string
	// MaxTokens bounds the size of the result. Zero means the default.
	MaxTokens int
}

// Omitted names something that matched but did not fit in the budget, so
// the agent can fetch it separately.
type Omitted struct {
	Kind  string // "document", "section" or "note"
	ID    domain.ID
	Path  string // for documents and sections
	Title string
}

// Bundle is the context assembled for a task. Approved knowledge comes
// first and always outranks notes.
type Bundle struct {
	Project  string
	Revision string
	// Pinned documents, in full.
	Pinned []domain.Document
	// Sections of other approved documents that match the task.
	Sections []port.ChunkHit
	// Notes that match the task. They are unverified.
	Notes           []NoteView
	Omitted         []Omitted
	EstimatedTokens int
}

// Context budget, in tokens. A token is estimated as four bytes of text.
const (
	DefaultContextTokens = 4000
	MinContextTokens     = 500
	MaxContextTokens     = 32000
	bytesPerToken        = 4
	// itemOverhead allows for the title, citation and framing of each item.
	itemOverhead = 120
	maxSections  = 20
	maxNotes     = 10
)

// Context assembles the knowledge an agent should have before working on a
// task: pinned documents, then the best-matching approved sections, then
// matching notes, within a size budget. The same inputs over the same
// knowledge always give the same result, provided, when embeddings are on,
// that the embedder gives the same vector for the same text.
func (s *Service) Context(ctx context.Context, p domain.Principal, in ContextInput) (Bundle, error) {
	project, err := s.d.Access.AuthorizeProject(ctx, p, in.Project, domain.RoleReader)
	if err != nil {
		return Bundle{}, err
	}
	if in.MaxTokens == 0 {
		in.MaxTokens = DefaultContextTokens
	}
	if in.MaxTokens < MinContextTokens || in.MaxTokens > MaxContextTokens {
		return Bundle{}, domain.Invalidf(errmsg.MaxTokensRange, MinContextTokens, MaxContextTokens)
	}
	b := Bundle{Project: project.Slug}
	if b.Revision, err = s.d.Index.IndexedRevision(ctx, p.OrgID); err != nil {
		return Bundle{}, fmt.Errorf("read index revision: %w", err)
	}
	budget := in.MaxTokens * bytesPerToken
	used := 0
	fits := func(size int) bool {
		if used+size+itemOverhead > budget {
			return false
		}
		used += size + itemOverhead
		return true
	}

	// 1. Pinned documents, in full.
	pinned, err := s.d.Index.ListDocuments(ctx, project.ID, domain.DocumentFilter{PinnedOnly: true})
	if err != nil {
		return Bundle{}, fmt.Errorf("list pinned documents: %w", err)
	}
	pinnedIDs := map[domain.ID]bool{}
	for _, summary := range pinned {
		pinnedIDs[summary.ID] = true
		doc, err := s.d.Index.DocumentByID(ctx, project.ID, summary.ID)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return Bundle{}, fmt.Errorf("read pinned document: %w", err)
		}
		if fits(len(doc.Title) + len(doc.Body)) {
			b.Pinned = append(b.Pinned, doc)
		} else {
			b.Omitted = append(b.Omitted, Omitted{Kind: "document", ID: doc.ID, Path: doc.Path, Title: doc.Title})
		}
	}

	task := strings.TrimSpace(in.Task)
	var q query
	if task != "" {
		q = s.newQuery(ctx, task)
	}
	// 2. Matching sections of other approved documents.
	if task != "" {
		hits, err := s.findSections(ctx, project.ID, q, maxSections+len(pinnedIDs)*4)
		if err != nil {
			return Bundle{}, err
		}
		hits = slices.DeleteFunc(hits, func(h port.ChunkHit) bool { return pinnedIDs[h.Document.ID] })
		for _, h := range hits[:min(len(hits), maxSections)] {
			if fits(len(h.Document.Title) + len(h.Chunk.Heading) + len(h.Chunk.Text)) {
				b.Sections = append(b.Sections, h)
			} else {
				b.Omitted = append(b.Omitted, Omitted{Kind: "section", ID: h.Document.ID, Path: h.Document.Path, Title: h.Document.Title})
			}
		}
	}

	// 3. Notes: matching ones for a task, otherwise the most recent.
	var hits []port.NoteHit
	if task != "" {
		hits, err = s.findNotes(ctx, project.ID, q, maxNotes)
	} else {
		var notes []domain.Note
		notes, err = s.d.Notes.ListNotes(ctx, project.ID, domain.NoteFilter{Status: domain.NoteActive, Limit: maxNotes})
		for _, n := range notes {
			hits = append(hits, port.NoteHit{Note: n})
		}
	}
	if err != nil {
		return Bundle{}, fmt.Errorf("find notes: %w", err)
	}
	views, err := s.noteViews(ctx, hits)
	if err != nil {
		return Bundle{}, err
	}
	for _, v := range views {
		if fits(len(v.Note.Text)) {
			b.Notes = append(b.Notes, v)
		} else {
			b.Omitted = append(b.Omitted, Omitted{Kind: "note", ID: v.Note.ID})
		}
	}

	b.EstimatedTokens = (used + bytesPerToken - 1) / bytesPerToken
	err = s.d.Access.Record(ctx, p, "context.get", &project.ID, "project", project.Slug, map[string]string{
		"task": truncate(task, 200), "revision": b.Revision,
		"documents": fmt.Sprint(len(b.Pinned)), "sections": fmt.Sprint(len(b.Sections)), "notes": fmt.Sprint(len(b.Notes)),
		DetailDocs: deliveredDocs(b.Pinned, b.Sections),
	})
	if err != nil {
		return Bundle{}, err
	}
	return b, nil
}

// query is a search query, with its vector when embeddings are on.
type query struct {
	text   string
	vector []float32
}

// queryTimeout bounds embedding a query, so that a slow embedder delays
// an agent only so much before search falls back to keywords.
const queryTimeout = 10 * time.Second

// newQuery embeds the query text when embeddings are on. If the embedder
// fails, the query has no vector and search uses keywords alone.
func (s *Service) newQuery(ctx context.Context, text string) query {
	q := query{text: text}
	if s.d.Embedder == nil {
		return q
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	vectors, err := s.d.Embedder.Embed(ctx, []string{text})
	if err != nil || len(vectors) != 1 {
		s.d.Logger.WarnContext(ctx, "could not embed the query; searching by keyword only", "error", err)
		return q
	}
	q.vector = vectors[0]
	return q
}

// findSections returns the sections of a project's approved documents
// that best match a query: by words, and by meaning when the query has a
// vector, merged by rank.
func (s *Service) findSections(ctx context.Context, projectID domain.ID, q query, limit int) ([]port.ChunkHit, error) {
	byWords, err := s.d.Index.SearchChunks(ctx, projectID, q.text, limit)
	if err != nil {
		return nil, fmt.Errorf("search documents: %w", err)
	}
	if q.vector == nil {
		return byWords, nil
	}
	byMeaning, err := s.d.Vectors.NearestChunks(ctx, projectID, s.d.Embedder.Model(), q.vector, limit)
	if err != nil {
		s.d.Logger.WarnContext(ctx, "could not search documents by meaning; using keywords only", "error", err)
		return byWords, nil
	}
	byMeaning = closeEnough(byMeaning, func(h port.ChunkHit) float64 { return h.Score })
	return fuse(limit, func(h port.ChunkHit) chunkKey { return chunkKey{h.Document.ID, h.Chunk.Ordinal} },
		func(a, b port.ChunkHit) int {
			return cmp.Or(cmp.Compare(a.Document.Path, b.Document.Path), cmp.Compare(a.Chunk.Ordinal, b.Chunk.Ordinal))
		},
		func(h *port.ChunkHit, score float64) { h.Score = score },
		byWords, byMeaning), nil
}

// findNotes returns a project's active notes that best match a query, in
// the same way as findSections.
func (s *Service) findNotes(ctx context.Context, projectID domain.ID, q query, limit int) ([]port.NoteHit, error) {
	byWords, err := s.d.Notes.SearchNotes(ctx, projectID, q.text, limit)
	if err != nil {
		return nil, fmt.Errorf("search notes: %w", err)
	}
	if q.vector == nil {
		return byWords, nil
	}
	byMeaning, err := s.d.Vectors.NearestNotes(ctx, projectID, s.d.Embedder.Model(), q.vector, limit)
	if err != nil {
		s.d.Logger.WarnContext(ctx, "could not search notes by meaning; using keywords only", "error", err)
		return byWords, nil
	}
	byMeaning = closeEnough(byMeaning, func(h port.NoteHit) float64 { return h.Score })
	return fuse(limit, func(h port.NoteHit) domain.ID { return h.Note.ID },
		func(a, b port.NoteHit) int { return b.Note.ID.Compare(a.Note.ID) },
		func(h *port.NoteHit, score float64) { h.Score = score },
		byWords, byMeaning), nil
}

// minRelativeSimilarity drops matches by meaning that are much further
// from the query than the best one. Nearest-neighbour search always
// returns something, even for a question nothing answers; without a floor,
// unrelated sections would fill an agent's context. Similarities differ
// between models, so the floor is relative to the best match.
const minRelativeSimilarity = 0.8

// closeEnough keeps the hits, sorted best first, whose similarity is
// positive and at least minRelativeSimilarity of the best.
func closeEnough[T any](hits []T, score func(T) float64) []T {
	if len(hits) == 0 {
		return hits
	}
	floor := score(hits[0]) * minRelativeSimilarity
	for i, h := range hits {
		if s := score(h); s <= 0 || s < floor {
			return hits[:i]
		}
	}
	return hits
}

type chunkKey struct {
	doc     domain.ID
	ordinal int
}

// rrfK damps the weight of the first ranks in reciprocal rank fusion; 60
// is the value from the method's paper and works well without tuning.
const rrfK = 60

// fuse merges ranked lists by reciprocal rank fusion: each item scores
// the sum of 1/(rrfK+rank) over the lists it is in, so items ranked well
// by both words and meaning come first. Ties are broken by tie, so the
// result is deterministic. It returns at most limit items, with Score set
// to the fused score.
func fuse[T any, K comparable](limit int, key func(T) K, tie func(a, b T) int, setScore func(*T, float64), lists ...[]T) []T {
	scores := map[K]float64{}
	var items []T
	for _, list := range lists {
		for rank, item := range list {
			k := key(item)
			if _, seen := scores[k]; !seen {
				items = append(items, item)
			}
			scores[k] += 1 / float64(rrfK+rank+1)
		}
	}
	slices.SortFunc(items, func(a, b T) int {
		return cmp.Or(cmp.Compare(scores[key(b)], scores[key(a)]), tie(a, b))
	})
	items = items[:min(len(items), limit)]
	for i := range items {
		setScore(&items[i], scores[key(items[i])])
	}
	return items
}

// noteViews adds each note's author.
func (s *Service) noteViews(ctx context.Context, hits []port.NoteHit) ([]NoteView, error) {
	emails := map[domain.ID]string{}
	views := make([]NoteView, 0, len(hits))
	for _, h := range hits {
		email, ok := emails[h.Note.AuthorID]
		if !ok {
			user, err := s.d.Users.UserByID(ctx, h.Note.AuthorID)
			if err != nil {
				return nil, fmt.Errorf("look up note author: %w", err)
			}
			email = user.Email
			emails[h.Note.AuthorID] = email
		}
		views = append(views, NoteView{Note: h.Note, AuthorEmail: email, Score: h.Score})
	}
	return views, nil
}

// truncate shortens s to at most n bytes without splitting a character.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// DetailDocs is the audit detail that lists the documents a search or a
// context bundle gave the caller, as IDs separated by spaces. The usage
// report counts them as read.
const DetailDocs = "docs"

// maxDeliveredDocs bounds that list.
const maxDeliveredDocs = 60

func deliveredDocs(pinned []domain.Document, sections []port.ChunkHit) string {
	var ids []string
	add := func(id domain.ID) {
		if s := id.String(); len(ids) < maxDeliveredDocs && !slices.Contains(ids, s) {
			ids = append(ids, s)
		}
	}
	for _, d := range pinned {
		add(d.ID)
	}
	for _, h := range sections {
		add(h.Document.ID)
	}
	return strings.Join(ids, " ")
}
