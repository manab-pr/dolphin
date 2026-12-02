package rest

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// --- wire format ---

type documentBody struct {
	ID      domain.ID `json:"id"`
	Project string    `json:"project"`
	Path    string    `json:"path"`
	Title   string    `json:"title"`
	Type    string    `json:"type"`
	Owner   string    `json:"owner,omitempty"`
	Tags    []string  `json:"tags"`
	Pinned  bool      `json:"pinned"`
	Version string    `json:"version,omitempty"`
	Body    string    `json:"body,omitempty"`
}

func toDocumentBody(d domain.Document) documentBody {
	return documentBody{
		ID: d.ID, Project: d.Project, Path: d.Path, Title: d.Title, Type: string(d.Type), Owner: d.Owner,
		Tags: nonNilTags(d.Tags), Pinned: d.Pinned, Version: d.Version, Body: d.Body,
	}
}

func nonNilTags(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

// citation is how an agent should refer to approved knowledge: the file in
// the knowledge repository at a revision.
func citation(project, path, revision string) string {
	return fmt.Sprintf("projects/%s/%s@%s", project, path, revision)
}

type documentViewBody struct {
	Document documentBody `json:"document"`
	Revision string       `json:"revision"`
	Citation string       `json:"citation"`
}

type documentListBody struct {
	Items    []documentBody `json:"items"`
	Revision string         `json:"revision"`
}

type proposalBody struct {
	ID          domain.ID    `json:"id"`
	Project     string       `json:"project"`
	Action      string       `json:"action"`
	Status      string       `json:"status"`
	Document    documentBody `json:"document"`
	BaseVersion string       `json:"base_version,omitempty"`
	BasePath    string       `json:"base_path,omitempty"`
	Rationale   string       `json:"rationale,omitempty"`
	FromNote    *domain.ID   `json:"from_note,omitzero"`
	ProposedBy  domain.ID    `json:"proposed_by"`
	ProposedVia string       `json:"proposed_via"`
	CreatedAt   time.Time    `json:"created_at"`
	ReviewedBy  *domain.ID   `json:"reviewed_by,omitzero"`
	ReviewNote  string       `json:"review_note,omitempty"`
	Commit      string       `json:"commit,omitempty"`
	DecidedAt   *time.Time   `json:"decided_at,omitzero"`
}

func toProposalBody(p domain.Proposal) proposalBody {
	return proposalBody{
		ID: p.ID, Project: p.Document.Project, Action: string(p.Kind), Status: string(p.Status),
		Document: toDocumentBody(p.Document), BaseVersion: p.BaseVersion, BasePath: p.BasePath, Rationale: p.Rationale,
		FromNote: p.SourceNoteID, ProposedBy: p.ProposedBy, ProposedVia: string(p.ProposedTokenKind), CreatedAt: p.CreatedAt,
		ReviewedBy: p.ReviewedBy, ReviewNote: p.ReviewNote, Commit: p.CommitRevision, DecidedAt: p.DecidedAt,
	}
}

// toProposalSummary drops the body, which listings do not need.
func toProposalSummary(p domain.Proposal) proposalBody {
	b := toProposalBody(p)
	b.Document.Body = ""
	return b
}

type proposalViewBody struct {
	proposalBody
	Proposer personBody  `json:"proposer"`
	Reviewer *personBody `json:"reviewer,omitzero"`
	// Diff shows the change against the current document, as a unified
	// diff of the document's fields and body.
	Diff string `json:"diff"`
}

type personBody struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type proposeRequest struct {
	Action      string     `json:"action"`
	DocumentID  *domain.ID `json:"document_id"`
	BaseVersion string     `json:"base_version"`
	Path        string     `json:"path"`
	Title       string     `json:"title"`
	Type        string     `json:"type"`
	Owner       string     `json:"owner"`
	Tags        []string   `json:"tags"`
	Pinned      *bool      `json:"pinned"`
	Body        string     `json:"body"`
	Rationale   string     `json:"rationale"`
	FromNote    *domain.ID `json:"from_note"`
}

type reviewRequest struct {
	Note string `json:"note"`
}

type rejectRequest struct {
	Reason string `json:"reason"`
}

type noteBody struct {
	ID        domain.ID  `json:"id"`
	Text      string     `json:"text"`
	Tags      []string   `json:"tags"`
	Status    string     `json:"status"`
	AuthorID  domain.ID  `json:"author_id"`
	Author    string     `json:"author,omitempty"`
	Via       string     `json:"via"`
	Label     string     `json:"label,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ChangedAt *time.Time `json:"status_changed_at,omitzero"`
}

func toNoteBody(n domain.Note) noteBody {
	return noteBody{
		ID: n.ID, Text: n.Text, Tags: nonNilTags(n.Tags), Status: string(n.Status), AuthorID: n.AuthorID,
		Via: string(n.TokenKind), Label: n.TokenLabel, CreatedAt: n.CreatedAt, ChangedAt: n.StatusChangedAt,
	}
}

func toNoteView(v assembly.NoteView) noteBody {
	b := toNoteBody(v.Note)
	b.Author = v.AuthorEmail
	return b
}

type addNoteRequest struct {
	Text string   `json:"text"`
	Tags []string `json:"tags"`
}

type dismissRequest struct {
	Reason string `json:"reason"`
}

type sectionBody struct {
	Document documentBody `json:"document"`
	Heading  string       `json:"heading,omitempty"`
	Text     string       `json:"text"`
	Citation string       `json:"citation"`
	Score    float64      `json:"score"`
}

func toSectionBody(h port.ChunkHit, revision string) sectionBody {
	return sectionBody{
		Document: toDocumentBody(h.Document), Heading: h.Chunk.Heading, Text: h.Chunk.Text,
		Citation: citation(h.Document.Project, h.Document.Path, revision), Score: h.Score,
	}
}

type searchBody struct {
	Revision string        `json:"revision"`
	Sections []sectionBody `json:"sections"`
	Notes    []noteBody    `json:"notes,omitempty"`
}

type contextRequest struct {
	Task      string `json:"task"`
	MaxTokens int    `json:"max_tokens"`
}

type omittedBody struct {
	Kind  string    `json:"kind"`
	ID    domain.ID `json:"id"`
	Path  string    `json:"path,omitempty"`
	Title string    `json:"title,omitempty"`
}

type pinnedBody struct {
	Document documentBody `json:"document"`
	Citation string       `json:"citation"`
}

type contextBody struct {
	Project         string        `json:"project"`
	Revision        string        `json:"revision"`
	Pinned          []pinnedBody  `json:"pinned"`
	Sections        []sectionBody `json:"sections"`
	Notes           []noteBody    `json:"notes"`
	Omitted         []omittedBody `json:"omitted"`
	EstimatedTokens int           `json:"estimated_tokens"`
}

// toContextBody converts an assembled bundle to its wire form.
func toContextBody(b assembly.Bundle) contextBody {
	out := contextBody{
		Project: b.Project, Revision: b.Revision, EstimatedTokens: b.EstimatedTokens,
		Pinned: []pinnedBody{}, Sections: []sectionBody{}, Notes: []noteBody{}, Omitted: []omittedBody{},
	}
	for _, d := range b.Pinned {
		out.Pinned = append(out.Pinned, pinnedBody{Document: toDocumentBody(d), Citation: citation(d.Project, d.Path, b.Revision)})
	}
	for _, h := range b.Sections {
		out.Sections = append(out.Sections, toSectionBody(h, b.Revision))
	}
	for _, n := range b.Notes {
		out.Notes = append(out.Notes, toNoteView(n))
	}
	for _, o := range b.Omitted {
		out.Omitted = append(out.Omitted, omittedBody{Kind: o.Kind, ID: o.ID, Path: o.Path, Title: o.Title})
	}
	return out
}

// --- handlers ---

func (s *server) handleListDocuments(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	q := r.URL.Query()
	filter := domain.DocumentFilter{Tag: q.Get("tag"), PinnedOnly: q.Get("pinned") == "true"}
	if raw := q.Get("type"); raw != "" {
		t, err := domain.ParseDocType(raw)
		if err != nil {
			return err
		}
		filter.Type = t
	}
	docs, rev, err := s.knowledge.ListDocuments(r.Context(), p, r.PathValue("project"), filter)
	if err != nil {
		return err
	}
	out := documentListBody{Items: make([]documentBody, 0, len(docs)), Revision: rev}
	for _, d := range docs {
		out.Items = append(out.Items, toDocumentBody(d))
	}
	s.writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *server) handleGetDocument(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	ref, err := documentRef(r.PathValue("document"))
	if err != nil {
		return err
	}
	view, err := s.knowledge.GetDocument(r.Context(), p, r.PathValue("project"), ref, r.URL.Query().Get("revision"))
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, documentViewBody{
		Document: toDocumentBody(view.Document), Revision: view.Revision,
		Citation: citation(view.Document.Project, view.Document.Path, view.Revision),
	})
	return nil
}

// documentRef accepts a document ID, or a path for convenience.
func documentRef(raw string) (knowledge.DocumentRef, error) {
	if strings.HasSuffix(raw, ".md") {
		return knowledge.DocumentRef{Path: raw}, nil
	}
	id, err := domain.ParseID(raw)
	if err != nil {
		return knowledge.DocumentRef{}, err
	}
	return knowledge.DocumentRef{ID: &id}, nil
}

func (s *server) handleDocumentHistory(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("document"))
	if err != nil {
		return err
	}
	history, err := s.knowledge.History(r.Context(), p, r.PathValue("project"), id)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(history, toProposalSummary))
	return nil
}

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	q := r.URL.Query()
	limit, err := intParam(q.Get("limit"), "limit")
	if err != nil {
		return err
	}
	res, err := s.assembly.Search(r.Context(), p, r.PathValue("project"), q.Get("q"), limit, q.Get("notes") == "true")
	if err != nil {
		return err
	}
	out := searchBody{Revision: res.Revision, Sections: make([]sectionBody, 0, len(res.Sections))}
	for _, h := range res.Sections {
		out.Sections = append(out.Sections, toSectionBody(h, res.Revision))
	}
	for _, n := range res.Notes {
		out.Notes = append(out.Notes, toNoteView(n))
	}
	s.writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *server) handleContext(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req contextRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	b, err := s.assembly.Context(r.Context(), p, assembly.ContextInput{Project: r.PathValue("project"), Task: req.Task, MaxTokens: req.MaxTokens})
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toContextBody(b))
	return nil
}

func (s *server) handleListNotes(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	q := r.URL.Query()
	var filter domain.NoteFilter
	if raw := q.Get("status"); raw != "" {
		status, err := domain.ParseNoteStatus(raw)
		if err != nil {
			return err
		}
		filter.Status = status
	}
	var err error
	if filter.Limit, err = intParam(q.Get("limit"), "limit"); err != nil {
		return err
	}
	if filter.Before, err = idParam(q.Get("before")); err != nil {
		return err
	}
	notes, err := s.notes.List(r.Context(), p, r.PathValue("project"), filter)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(notes, toNoteBody))
	return nil
}

func (s *server) handleAddNote(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req addNoteRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	n, err := s.notes.Add(r.Context(), p, r.PathValue("project"), req.Text, req.Tags)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, toNoteBody(n))
	return nil
}

func (s *server) handleDismissNote(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("note"))
	if err != nil {
		return err
	}
	var req dismissRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	n, err := s.notes.Dismiss(r.Context(), p, r.PathValue("project"), id, req.Reason)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toNoteBody(n))
	return nil
}

func (s *server) handleListProposals(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	q := r.URL.Query()
	var filter domain.ProposalFilter
	if raw := q.Get("status"); raw != "" {
		status, err := domain.ParseProposalStatus(raw)
		if err != nil {
			return err
		}
		filter.Status = status
	}
	var err error
	if filter.Limit, err = intParam(q.Get("limit"), "limit"); err != nil {
		return err
	}
	if filter.Before, err = idParam(q.Get("before")); err != nil {
		return err
	}
	proposals, err := s.knowledge.ListProposals(r.Context(), p, r.PathValue("project"), filter)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(proposals, toProposalSummary))
	return nil
}

func (s *server) handlePropose(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req proposeRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	in, err := toProposeInput(r.PathValue("project"), req.Action, req.DocumentID, req.BaseVersion, req.Path, req.Title,
		req.Type, req.Owner, req.Tags, req.Pinned, req.Body, req.Rationale, req.FromNote)
	if err != nil {
		return err
	}
	prop, err := s.knowledge.Propose(r.Context(), p, in)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, toProposalBody(prop))
	return nil
}

// toProposeInput validates the enumerations of a proposal request.
func toProposeInput(project, action string, docID *domain.ID, baseVersion, path, title, docType, owner string,
	tags []string, pinned *bool, body, rationale string, fromNote *domain.ID) (knowledge.ProposeInput, error) {
	kind, err := domain.ParseProposalKind(action)
	if err != nil {
		return knowledge.ProposeInput{}, err
	}
	in := knowledge.ProposeInput{
		Project: project, Kind: kind, DocumentID: docID, BaseVersion: baseVersion, Path: path, Title: title,
		Owner: owner, Tags: tags, Pinned: pinned, Body: body, Rationale: rationale, FromNote: fromNote,
	}
	if docType != "" {
		if in.Type, err = domain.ParseDocType(docType); err != nil {
			return knowledge.ProposeInput{}, err
		}
	}
	return in, nil
}

func (s *server) handleGetProposal(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("proposal"))
	if err != nil {
		return err
	}
	view, err := s.knowledge.GetProposal(r.Context(), p, id)
	if err != nil {
		return err
	}
	body := proposalViewBody{
		proposalBody: toProposalBody(view.Proposal),
		Proposer:     personBody(view.Proposer),
		Diff:         proposalDiff(view),
	}
	if view.Reviewer != nil {
		body.Reviewer = new(personBody(*view.Reviewer))
	}
	s.writeJSON(w, http.StatusOK, body)
	return nil
}

func (s *server) handleApprove(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("proposal"))
	if err != nil {
		return err
	}
	var req reviewRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	prop, err := s.knowledge.Approve(r.Context(), p, id, req.Note)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toProposalSummary(prop))
	return nil
}

func (s *server) handleReject(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("proposal"))
	if err != nil {
		return err
	}
	var req rejectRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	prop, err := s.knowledge.Reject(r.Context(), p, id, req.Reason)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toProposalSummary(prop))
	return nil
}

func (s *server) handleWithdraw(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("proposal"))
	if err != nil {
		return err
	}
	prop, err := s.knowledge.Withdraw(r.Context(), p, id)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toProposalSummary(prop))
	return nil
}

// proposalDiff renders the change a proposal makes as a unified diff, for
// review.
func proposalDiff(v knowledge.ProposalView) string {
	prop := v.Proposal
	var before, after string
	fromName, toName := "(none)", "(none)"
	switch prop.Kind {
	case domain.ProposeCreate:
		after, toName = renderForDiff(prop.Document), prop.Document.Path
	case domain.ProposeUpdate:
		after, toName = renderForDiff(prop.Document), prop.Document.Path
		fromName = prop.BasePath
		if v.Current != nil && prop.Status == domain.ProposalPending {
			before = renderForDiff(*v.Current)
		}
	case domain.ProposeDelete:
		before, fromName = renderForDiff(prop.Document), prop.Document.Path
	}
	if prop.Kind == domain.ProposeUpdate && before == "" {
		return "(the version this proposal was based on is no longer current; the proposed document is shown in full)\n" + after
	}
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A: diffLines(before), B: diffLines(after), FromFile: fromName, ToFile: toName, Context: 3,
	})
	if err != nil {
		return after
	}
	return diff
}

// diffLines splits text into lines that keep their newline. Empty text has
// no lines, so a new document diffs as pure additions.
func diffLines(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func renderForDiff(d domain.Document) string {
	var b strings.Builder
	fmt.Fprintf(&b, "title: %s\ntype: %s\nowner: %s\ntags: %s\npinned: %t\n\n", d.Title, d.Type, d.Owner, strings.Join(d.Tags, ", "), d.Pinned)
	b.WriteString(strings.TrimRight(d.Body, "\n"))
	b.WriteString("\n")
	return b.String()
}

func intParam(raw, name string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, domain.Invalidf("%s must be a number", name)
	}
	return v, nil
}

func idParam(raw string) (*domain.ID, error) {
	if raw == "" {
		return nil, nil
	}
	id, err := domain.ParseID(raw)
	if err != nil {
		return nil, err
	}
	return &id, nil
}
