package rest

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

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
	out := dto.DocumentList{Items: make([]dto.Document, 0, len(docs)), Revision: rev}
	for _, d := range docs {
		out.Items = append(out.Items, toDocument(d))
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
	s.writeJSON(w, http.StatusOK, toDocumentView(view))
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
	s.writeJSON(w, http.StatusOK, toSearchResult(res))
	return nil
}

func (s *server) handleContext(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req dto.ContextRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	b, err := s.assembly.Context(r.Context(), p, assembly.ContextInput{Project: r.PathValue("project"), Task: req.Task, MaxTokens: req.MaxTokens})
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toContext(b))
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
	s.writeJSON(w, http.StatusOK, toList(notes, toNote))
	return nil
}

func (s *server) handleAddNote(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req dto.AddNoteRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	n, err := s.notes.Add(r.Context(), p, r.PathValue("project"), req.Text, req.Tags)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, toNote(n))
	return nil
}

func (s *server) handleDismissNote(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("note"))
	if err != nil {
		return err
	}
	var req dto.DismissNoteRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	n, err := s.notes.Dismiss(r.Context(), p, r.PathValue("project"), id, req.Reason)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toNote(n))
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
	var req dto.ProposeRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	in, err := toProposeInput(r.PathValue("project"), req)
	if err != nil {
		return err
	}
	prop, err := s.knowledge.Propose(r.Context(), p, in)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, toProposal(prop))
	return nil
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
	s.writeJSON(w, http.StatusOK, toProposalView(view))
	return nil
}

func (s *server) handleApprove(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("proposal"))
	if err != nil {
		return err
	}
	var req dto.ApproveRequest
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
	var req dto.RejectRequest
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

func intParam(raw, name string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, domain.Invalidf(errmsg.NotANumber, name)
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

func (s *server) handleUsage(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	days, err := intParam(r.URL.Query().Get("days"), "days")
	if err != nil {
		return err
	}
	rep, err := s.knowledge.Usage(r.Context(), p, r.PathValue("project"), days)
	if err != nil {
		return err
	}
	out := dto.UsageReport{
		Days: rep.Days, Since: rep.Since, Searches: rep.Searches, Contexts: rep.Contexts, Truncated: rep.Truncated,
		Documents: make([]dto.DocumentUsage, 0, len(rep.Documents)), Misses: make([]dto.SearchMiss, 0, len(rep.Misses)),
	}
	for _, d := range rep.Documents {
		out.Documents = append(out.Documents, dto.DocumentUsage{
			Document: toDocument(d.Document), Reads: d.Reads, AgentReads: d.AgentReads,
			LastReadAt: d.LastReadAt, LastChangedAt: d.LastChangedAt, Flag: toFlag(d.Flag),
		})
	}
	for _, m := range rep.Misses {
		out.Misses = append(out.Misses, dto.SearchMiss{Query: m.Query, Count: m.Count, LastAt: m.LastAt})
	}
	s.writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *server) handleDismissNotes(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req dto.DismissNotesRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	ids := make([]domain.ID, 0, len(req.IDs))
	for _, raw := range req.IDs {
		id, err := domain.ParseID(raw)
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	n, err := s.notes.DismissMany(r.Context(), p, r.PathValue("project"), ids, req.Reason)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, dto.DismissedNotes{Dismissed: n})
	return nil
}

func (s *server) handleCodeChange(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req dto.CodeChangeRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	docs, err := s.knowledge.ReportCodeChange(r.Context(), p, r.PathValue("project"), knowledge.CodeChange{Paths: req.Paths, Ref: req.Ref})
	if err != nil {
		return err
	}
	out := dto.CodeChangeResult{Flagged: make([]dto.Document, 0, len(docs))}
	for _, d := range docs {
		out.Flagged = append(out.Flagged, toDocument(d))
	}
	s.writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *server) handleMarkReviewed(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	ref, err := documentRef(r.PathValue("document"))
	if err != nil {
		return err
	}
	doc, err := s.knowledge.MarkReviewed(r.Context(), p, r.PathValue("project"), ref)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toDocument(doc))
	return nil
}
