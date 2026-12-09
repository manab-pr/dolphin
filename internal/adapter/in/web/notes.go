package web

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// --- notes ---

type noteRow struct {
	Note   domain.Note
	Author string
	// Mine marks a note the person wrote, which they may dismiss.
	Mine bool
	// Same are the other active notes that say the same thing, and IDs
	// this note's id and theirs, as the bulk form sends them.
	Same int
	IDs  string
}

type notesData struct {
	Project  domain.Project
	Status   string
	Statuses []string
	Rows     []noteRow
	Error    string
	Done     string
	// Text and Tags are what was typed, to show again after an error.
	Text, Tags string
	// CanPlace is false on a hub without a search service.
	CanPlace bool
}

// maxNotesListed bounds the notes on the page.
const maxNotesListed = 100

func (s *server) handleNotes(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	done := ""
	switch r.URL.Query().Get("done") {
	case "add":
		done = "Added. Agents in this project now see it, marked as unverified."
	case "dismiss":
		done = "Dismissed. Agents no longer see it."
	case "dismissed":
		if n, err := strconv.Atoi(r.URL.Query().Get("n")); err == nil && n > 0 && n <= note.MaxDismissMany {
			done = fmt.Sprintf("Dismissed %d. Agents no longer see them.", n)
		}
	}
	s.showNotes(w, r, p, http.StatusOK, notesData{Done: done})
}

// showNotes renders a project's notes, with data's message or error.
func (s *server) showNotes(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, data notesData) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	if data.Project, err = s.access.AuthorizeProject(ctx, p, r.PathValue("project"), domain.RoleReader); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	data.Statuses = []string{"active", "promoted", "dismissed", "all"}
	data.CanPlace = s.assembly != nil
	data.Status = cmp.Or(r.URL.Query().Get("status"), string(domain.NoteActive))
	if !slices.Contains(data.Statuses, data.Status) {
		s.renderError(w, r, &me, domain.Invalidf(errmsg.WebNoteStatusInvalid, data.Status))
		return
	}
	filter := domain.NoteFilter{Limit: maxNotesListed}
	if data.Status != "all" {
		filter.Status = domain.NoteStatus(data.Status)
	}
	notes, err := s.notes.List(ctx, p, data.Project.Slug, filter)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	names, err := s.names(r, p)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	// Active notes that say the same thing are shown once, the earliest,
	// with how many repeat it.
	at := map[string]int{}
	for _, n := range slices.Backward(notes) { // oldest first
		key := domain.NoteKey(n.Text)
		if i, ok := at[key]; ok && n.Status == domain.NoteActive && data.Rows[i].Note.Status == domain.NoteActive {
			data.Rows[i].Same++
			data.Rows[i].IDs += "," + n.ID.String()
			continue
		}
		at[key] = len(data.Rows)
		data.Rows = append(data.Rows, noteRow{Note: n, Author: cmp.Or(names[n.AuthorID], "unknown"), Mine: n.AuthorID == p.UserID, IDs: n.ID.String()})
	}
	slices.Reverse(data.Rows) // newest first again
	s.render(w, r, status, "notes", &me, data)
}

func (s *server) handleAddNote(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return
	}
	project := r.PathValue("project")
	text, tags := r.PostFormValue("text"), r.PostFormValue("tags")
	if _, err := s.notes.Add(r.Context(), p, project, text, splitTags(tags)); err != nil {
		s.showNotes(w, r, p, httpStatus(err), notesData{Error: s.message(r, err), Text: text, Tags: tags})
		return
	}
	http.Redirect(w, r, "/web/projects/"+project+"/notes?done=add", http.StatusSeeOther) //nolint:gosec // the project was just authorized, so it is a slug
}

func (s *server) handleDismissNote(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	id, err := domain.ParseID(r.PathValue("id"))
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return
	}
	project := r.PathValue("project")
	if _, err := s.notes.Dismiss(r.Context(), p, project, id, strings.TrimSpace(r.PostFormValue("reason"))); err != nil {
		s.showNotes(w, r, p, httpStatus(err), notesData{Error: s.message(r, err)})
		return
	}
	http.Redirect(w, r, "/web/projects/"+project+"/notes?done=dismiss", http.StatusSeeOther) //nolint:gosec // the project was just authorized, so it is a slug
}

// handleDismissNotes dismisses the notes ticked on the page, and with each
// the notes that repeat it.
func (s *server) handleDismissNotes(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return
	}
	project := r.PathValue("project")
	var ids []domain.ID
	for _, group := range r.PostForm["ids"] {
		for raw := range strings.SplitSeq(group, ",") {
			id, err := domain.ParseID(raw)
			if err != nil {
				s.showNotes(w, r, p, httpStatus(err), notesData{Error: s.message(r, err)})
				return
			}
			ids = append(ids, id)
		}
	}
	n, err := s.notes.DismissMany(r.Context(), p, project, ids, strings.TrimSpace(r.PostFormValue("reason")))
	if err != nil {
		msg := s.message(r, err)
		if n > 0 {
			msg = fmt.Sprintf(errmsg.WebDismissedSome, n, msg)
		}
		s.showNotes(w, r, p, httpStatus(err), notesData{Error: msg})
		return
	}
	http.Redirect(w, r, "/web/projects/"+project+"/notes?done=dismissed&n="+strconv.Itoa(n), http.StatusSeeOther) //nolint:gosec // the project was just authorized, so it is a slug
}

// splitTags reads tags typed with commas or spaces between them.
func splitTags(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
}

// --- proposing a change from a form ---

type proposeData struct {
	Project domain.Project
	// Editing is the document being changed; nil for a new one.
	Editing *domain.Document
	// FromNotes are the ids of the notes the document is made from, with
	// commas between them, and NoteCount how many they are.
	FromNotes string
	NoteCount int
	Types     []domain.DocType
	Error     string
	// What was typed, or what the document holds now.
	Path, Title, Type, Tags, Body, Rationale, ReviewBy string
	// CodePaths has one path on a line.
	CodePaths string
	Pinned    bool
	// Version is the version of the document the form was filled from.
	Version string
}

func (s *server) handleProposePage(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	q := r.URL.Query()
	data := proposeData{Type: string(domain.DocReference)}
	project := r.PathValue("project")
	if path := q.Get("doc"); path != "" {
		view, err := s.knowledge.GetDocument(ctx, p, project, knowledge.DocumentRef{Path: path}, "")
		if err != nil {
			s.renderError(w, r, nil, err)
			return
		}
		d := view.Document
		data.Editing = &d
		data.Path, data.Title, data.Type, data.Tags, data.Body, data.Pinned, data.Version, data.ReviewBy =
			d.Path, d.Title, string(d.Type), strings.Join(d.Tags, ", "), d.Body, d.Pinned, d.Version, d.ReviewBy
		data.CodePaths = strings.Join(d.CodePaths, "\n")
	}
	if raw := slices.Concat(q["ids"], q["note"]); len(raw) > 0 {
		// One note from its own link, or the notes ticked on the page.
		notes, err := s.projectNotes(r, p, project, raw)
		if err != nil {
			s.renderError(w, r, nil, err)
			return
		}
		data.FromNotes, data.NoteCount = noteIDs(notes), len(notes)
		// Notes that say the same thing go in once.
		var texts, keys, tags []string
		for _, n := range notes {
			if key := domain.NoteKey(n.Text); !slices.Contains(keys, key) {
				keys, texts = append(keys, key), append(texts, n.Text)
			}
			for _, t := range n.Tags {
				if !slices.Contains(tags, t) {
					tags = append(tags, t)
				}
			}
		}
		added, why := texts[0]+"\n", "Promotes a note that proved right."
		if len(texts) > 1 {
			added, why = "- "+strings.Join(texts, "\n- ")+"\n", "Promotes notes that proved right."
		}
		if data.Editing != nil {
			// Into a document there is: at its end, for the person to
			// move to where it belongs. The document keeps its tags.
			data.Body = strings.TrimRight(data.Body, "\n") + "\n\n" + added
		} else {
			data.Body, data.Tags = added, strings.Join(tags, ", ")
		}
		data.Rationale = why
	}
	s.showPropose(w, r, p, http.StatusOK, data)
}

// projectNotes finds the notes named in raw, each an id or several with
// commas between them, among the active notes the page lists. It refuses
// when none is named.
func (s *server) projectNotes(r *http.Request, p domain.Principal, project string, raw []string) ([]domain.Note, error) {
	listed, err := s.notes.List(r.Context(), p, project, domain.NoteFilter{Status: domain.NoteActive, Limit: maxNotesListed})
	if err != nil {
		return nil, err
	}
	var notes []domain.Note
	for _, group := range raw {
		for one := range strings.SplitSeq(group, ",") {
			id, err := domain.ParseID(one)
			if err != nil {
				return nil, err
			}
			i := slices.IndexFunc(listed, func(n domain.Note) bool { return n.ID == id })
			if i < 0 {
				return nil, domain.NotFoundf(errmsg.NoteNotFound, id, project)
			}
			if !slices.ContainsFunc(notes, func(n domain.Note) bool { return n.ID == id }) {
				notes = append(notes, listed[i])
			}
		}
	}
	if len(notes) > knowledge.MaxNotesPerProposal {
		return nil, domain.Invalidf(errmsg.TooManyNotes, knowledge.MaxNotesPerProposal)
	}
	return notes, nil
}

// noteIDs is the notes' ids with commas between them.
func noteIDs(notes []domain.Note) string {
	ids := make([]string, len(notes))
	for i, n := range notes {
		ids[i] = n.ID.String()
	}
	return strings.Join(ids, ",")
}

func (s *server) showPropose(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, data proposeData) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	if data.Project, err = s.access.AuthorizeProject(ctx, p, r.PathValue("project"), domain.RoleReader); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	data.Types = docTypes
	s.render(w, r, status, "propose", &me, data)
}

func (s *server) handlePropose(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return
	}
	project := r.PathValue("project")
	data := proposeData{
		Path: strings.TrimSpace(r.PostFormValue("path")), Title: strings.TrimSpace(r.PostFormValue("title")),
		Type: r.PostFormValue("type"), Tags: r.PostFormValue("tags"), Body: strings.ReplaceAll(r.PostFormValue("body"), "\r\n", "\n"),
		Rationale: strings.TrimSpace(r.PostFormValue("rationale")), Pinned: r.PostFormValue("pinned") != "",
		Version: r.PostFormValue("version"), ReviewBy: strings.TrimSpace(r.PostFormValue("review_by")),
		CodePaths: strings.ReplaceAll(r.PostFormValue("code_paths"), "\r\n", "\n"),
	}
	tags := splitTags(data.Tags)
	if tags == nil {
		tags = []string{} // an emptied field removes the tags of a document being changed
	}
	in := knowledge.ProposeInput{
		Project: project, Kind: domain.ProposeCreate, Path: data.Path, Title: data.Title, Type: domain.DocType(data.Type),
		Tags: tags, Pinned: &data.Pinned, Body: data.Body, Rationale: data.Rationale,
		// The form always sends the field: an emptied one removes the day.
		ReviewBy: cmp.Or(data.ReviewBy, knowledge.NoReviewBy),
		// Likewise: an emptied field removes the code paths.
		CodePaths: append([]string{}, strings.Fields(data.CodePaths)...),
	}
	fail := func(err error) {
		data.Error = s.message(r, err)
		s.showPropose(w, r, p, httpStatus(err), data)
	}
	if editing := r.PostFormValue("doc"); editing != "" {
		// Read it again: the form's copy says what it was filled from,
		// and the hub refuses the change if the document moved on since.
		view, err := s.knowledge.GetDocument(ctx, p, project, knowledge.DocumentRef{Path: editing}, "")
		if err != nil {
			s.renderError(w, r, nil, err)
			return
		}
		d := view.Document
		data.Editing, data.Path = &d, d.Path
		in.Kind, in.DocumentID, in.BaseVersion, in.Path = domain.ProposeUpdate, &d.ID, data.Version, ""
	}
	if raw := r.PostFormValue("notes"); raw != "" {
		notes, err := s.projectNotes(r, p, project, []string{raw})
		if err != nil {
			fail(err)
			return
		}
		data.FromNotes, data.NoteCount = noteIDs(notes), len(notes)
		for _, n := range notes {
			in.MoreNotes = append(in.MoreNotes, n.ID)
		}
	}
	prop, err := s.knowledge.Propose(ctx, p, in)
	if err != nil {
		fail(err)
		return
	}
	http.Redirect(w, r, "/web/proposals/"+prop.ID.String()+"?done=propose", http.StatusSeeOther)
}

// --- where a note belongs ---

type placeData struct {
	Project domain.Project
	Note    domain.Note
	Places  []assembly.Placement
}

// handlePlaceNote suggests the documents a note may be added to.
func (s *server) handlePlaceNote(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	project, err := s.access.AuthorizeProject(ctx, p, r.PathValue("project"), domain.RoleReader)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	id, err := domain.ParseID(r.PathValue("id"))
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	data := placeData{Project: project}
	if s.assembly == nil {
		s.renderError(w, r, &me, domain.NotFoundf(errmsg.NoteNotFound, id, project.Slug))
		return
	}
	if data.Note, data.Places, err = s.assembly.Place(ctx, p, project.Slug, id); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	s.render(w, r, http.StatusOK, "place", &me, data)
}
