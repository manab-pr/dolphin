package memory

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

type indexedDoc struct {
	orgID     domain.ID
	projectID domain.ID
	doc       domain.Document
	chunks    []domain.Chunk
}

// --- search index ---

func (s *Store) IndexedRevision(_ context.Context, orgID domain.ID) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.indexState[orgID], nil
}

func (s *Store) ReplaceDocuments(_ context.Context, orgID domain.ID, revision string, docs []port.IndexedDocument) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := map[domain.ID]indexedDoc{}
	paths := map[string]bool{}
	for id, d := range s.st.documents {
		if d.orgID != orgID {
			next[id] = d
		}
	}
	for _, d := range docs {
		if _, ok := s.st.projects[d.ProjectID]; !ok {
			return domain.ErrNotFound
		}
		key := d.ProjectID.String() + "/" + d.Document.Path
		if _, dup := next[d.Document.ID]; dup || paths[key] {
			return domain.ErrConflict
		}
		paths[key] = true
		doc := d.Document
		doc.Tags, doc.CodePaths = slices.Clone(doc.Tags), slices.Clone(doc.CodePaths)
		next[doc.ID] = indexedDoc{orgID: orgID, projectID: d.ProjectID, doc: doc, chunks: slices.Clone(d.Chunks)}
	}
	s.st.documents = next
	s.st.indexState[orgID] = revision
	return nil
}

func (s *Store) DocumentByID(_ context.Context, projectID, docID domain.ID) (domain.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.st.documents[docID]
	if !ok || d.projectID != projectID {
		return domain.Document{}, domain.ErrNotFound
	}
	return d.doc, nil
}

func (s *Store) DocumentByPath(_ context.Context, projectID domain.ID, path string) (domain.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.st.documents {
		if d.projectID == projectID && d.doc.Path == path {
			return d.doc, nil
		}
	}
	return domain.Document{}, domain.ErrNotFound
}

func (s *Store) ListDocuments(_ context.Context, projectID domain.ID, f domain.DocumentFilter) ([]domain.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Document
	for _, d := range s.st.documents {
		if d.projectID != projectID ||
			(f.Type != "" && d.doc.Type != f.Type) ||
			(f.Tag != "" && !slices.Contains(d.doc.Tags, f.Tag)) ||
			(f.PinnedOnly && !d.doc.Pinned) {
			continue
		}
		doc := d.doc
		doc.Body = ""
		out = append(out, doc)
	}
	slices.SortFunc(out, func(a, b domain.Document) int { return cmp.Compare(a.Path, b.Path) })
	return out, nil
}

func (s *Store) SearchChunks(_ context.Context, projectID domain.ID, query string, limit int) ([]port.ChunkHit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	terms := words(query)
	var hits []port.ChunkHit
	for _, d := range s.st.documents {
		if d.projectID != projectID {
			continue
		}
		for _, c := range d.chunks {
			score := 3*matches(terms, d.doc.Title) + 2*matches(terms, c.Heading) + matches(terms, c.Text)
			if score == 0 {
				continue
			}
			doc := d.doc
			doc.Body = ""
			hits = append(hits, port.ChunkHit{Document: doc, Chunk: c, Score: float64(score)})
		}
	}
	slices.SortFunc(hits, func(a, b port.ChunkHit) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Document.Path, b.Document.Path),
			cmp.Compare(a.Chunk.Ordinal, b.Chunk.Ordinal))
	})
	return hits[:min(len(hits), limit)], nil
}

// words returns the lower-cased words of text, without stop words.
func words(text string) []string {
	all := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return slices.DeleteFunc(all, func(w string) bool { return stopWords[w] })
}

// matches counts how many of the terms occur as words in text.
func matches(terms []string, text string) int {
	have := words(text)
	n := 0
	for _, t := range terms {
		if slices.Contains(have, t) {
			n++
		}
	}
	return n
}

// --- proposals ---

func (s *Store) CreateProposal(_ context.Context, p domain.Proposal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.st.proposals[p.ID]; dup {
		return domain.ErrConflict
	}
	if _, ok := s.st.projects[p.ProjectID]; !ok {
		return domain.ErrNotFound
	}
	if _, ok := s.st.users[p.ProposedBy]; !ok {
		return domain.ErrNotFound
	}
	if p.SourceNoteID != nil {
		if _, ok := s.st.notes[*p.SourceNoteID]; !ok {
			return domain.ErrNotFound
		}
	}
	for _, id := range p.MoreNoteIDs {
		if _, ok := s.st.notes[id]; !ok {
			return domain.ErrNotFound
		}
	}
	p.Document.Tags, p.Document.CodePaths = slices.Clone(p.Document.Tags), slices.Clone(p.Document.CodePaths)
	p.MoreNoteIDs = slices.Clone(p.MoreNoteIDs)
	p.Document.Version = ""
	s.st.proposals[p.ID] = p
	return nil
}

func (s *Store) ProposalByID(_ context.Context, id domain.ID) (domain.Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.st.proposals[id]
	if !ok {
		return domain.Proposal{}, domain.ErrNotFound
	}
	p.Document.Project = s.st.projects[p.ProjectID].Slug
	return p, nil
}

func (s *Store) ListProposals(_ context.Context, projectID domain.ID, f domain.ProposalFilter) ([]domain.Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Proposal
	for _, p := range s.st.proposals {
		if p.ProjectID != projectID || (f.Status != "" && p.Status != f.Status) ||
			(f.Before != nil && p.ID.Compare(*f.Before) >= 0) {
			continue
		}
		p.Document.Project = s.st.projects[p.ProjectID].Slug
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b domain.Proposal) int { return b.ID.Compare(a.ID) })
	return out[:min(len(out), f.Limit)], nil
}

func (s *Store) DecideProposal(_ context.Context, id domain.ID, d domain.ProposalDecision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.st.proposals[id]
	if !ok {
		return domain.ErrNotFound
	}
	if p.Status != domain.ProposalPending {
		return domain.Conflictf(errmsg.ProposalClosed, id)
	}
	p.Status, p.ReviewedBy, p.ReviewNote, p.CommitRevision, p.DecidedAt = d.Status, d.ReviewedBy, d.ReviewNote, d.CommitRevision, new(d.At)
	s.st.proposals[id] = p
	return nil
}

func (s *Store) SetProposalRevision(_ context.Context, id domain.ID, revision string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.st.proposals[id]
	if !ok {
		return domain.ErrNotFound
	}
	p.CommitRevision = revision
	s.st.proposals[id] = p
	return nil
}

func (s *Store) ApprovedProposalsForDocument(_ context.Context, docID domain.ID) ([]domain.Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Proposal
	for _, p := range s.st.proposals {
		if p.Document.ID == docID && p.Status == domain.ProposalApproved {
			p.Document.Project = s.st.projects[p.ProjectID].Slug
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b domain.Proposal) int {
		return cmp.Or(a.DecidedAt.Compare(*b.DecidedAt), a.ID.Compare(b.ID))
	})
	return out, nil
}

// --- notes ---

func (s *Store) CountNotesByToken(_ context.Context, tokenID domain.ID, since time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, n := range s.st.notes {
		if n.TokenID == tokenID && !n.CreatedAt.Before(since) {
			count++
		}
	}
	return count, nil
}

func (s *Store) CreateNote(_ context.Context, n domain.Note) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.st.notes[n.ID]; dup {
		return domain.ErrConflict
	}
	if _, ok := s.st.projects[n.ProjectID]; !ok {
		return domain.ErrNotFound
	}
	if _, ok := s.st.users[n.AuthorID]; !ok {
		return domain.ErrNotFound
	}
	n.Tags = slices.Clone(n.Tags)
	s.st.notes[n.ID] = n
	return nil
}

func (s *Store) NoteByID(_ context.Context, id domain.ID) (domain.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.st.notes[id]
	if !ok {
		return domain.Note{}, domain.ErrNotFound
	}
	return n, nil
}

func (s *Store) ListNotes(_ context.Context, projectID domain.ID, f domain.NoteFilter) ([]domain.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Note
	for _, n := range s.st.notes {
		if n.ProjectID != projectID || (f.Status != "" && n.Status != f.Status) ||
			(f.Before != nil && n.ID.Compare(*f.Before) >= 0) {
			continue
		}
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b domain.Note) int { return b.ID.Compare(a.ID) })
	return out[:min(len(out), f.Limit)], nil
}

func (s *Store) SearchNotes(_ context.Context, projectID domain.ID, query string, limit int) ([]port.NoteHit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	terms := words(query)
	var hits []port.NoteHit
	for _, n := range s.st.notes {
		if n.ProjectID != projectID || n.Status != domain.NoteActive {
			continue
		}
		if score := matches(terms, n.Text); score > 0 {
			hits = append(hits, port.NoteHit{Note: n, Score: float64(score)})
		}
	}
	slices.SortFunc(hits, func(a, b port.NoteHit) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), b.Note.ID.Compare(a.Note.ID))
	})
	return hits[:min(len(hits), limit)], nil
}

func (s *Store) SetNoteStatus(_ context.Context, id domain.ID, status domain.NoteStatus, by domain.ID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.st.notes[id]
	if !ok {
		return domain.ErrNotFound
	}
	if n.Status != domain.NoteActive {
		return domain.Conflictf(errmsg.NoteClosed, id)
	}
	n.Status, n.StatusChangedBy, n.StatusChangedAt = status, new(by), new(at)
	s.st.notes[id] = n
	return nil
}

// --- flags ---

func (s *Store) SetFlag(_ context.Context, f domain.DocumentFlag) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.projects[f.ProjectID]; !ok {
		return domain.ErrNotFound
	}
	f.Paths = slices.Clone(f.Paths)
	s.st.flags[f.DocumentID] = f
	return nil
}

func (s *Store) ClearFlag(_ context.Context, projectID, docID domain.ID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.st.flags[docID]
	if !ok || f.ProjectID != projectID {
		return false, nil
	}
	delete(s.st.flags, docID)
	return true, nil
}

func (s *Store) ListFlags(_ context.Context, projectID domain.ID) ([]domain.DocumentFlag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.DocumentFlag
	for _, f := range s.st.flags {
		if f.ProjectID == projectID {
			f.Paths = slices.Clone(f.Paths)
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b domain.DocumentFlag) int {
		return cmp.Or(a.FlaggedAt.Compare(b.FlaggedAt), cmp.Compare(a.DocumentID.String(), b.DocumentID.String()))
	})
	return out, nil
}
