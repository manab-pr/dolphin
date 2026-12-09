package web

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// The pages under /web/admin/ are for org admins. Each calls a use case
// that refuses, and audits, anyone else.

// roles are the roles a member can be given, least first.
var roles = []domain.Role{domain.RoleReader, domain.RoleContributor, domain.RoleApprover, domain.RoleAdmin}

// form reads a posted form, or renders the error and reports false.
func (s *server) form(w http.ResponseWriter, r *http.Request) bool {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, nil, domain.Invalidf(errmsg.WebFormInvalid))
		return false
	}
	return true
}

// --- people and invites ---

type peopleData struct {
	Users []domain.User
	// Waiting are the people who can sign in but are in no project, so
	// see nothing yet: usually someone who came by single sign-on.
	Waiting  []domain.User
	Invites  []access.InviteView
	Projects []domain.Project
	Roles    []domain.Role
	Me       domain.ID
	Error    string
	Done     string
	// What was typed in the invite form.
	Email, Name, Project, Role string
	OrgAdmin                   bool
	// Code is an invite code that was just made, shown this once, for
	// Invited; Link signs them in on this page.
	Code    string
	Link    string
	Invited *access.InviteView
}

var peopleDone = map[string]string{
	"disable":       "Disabled. Their tokens are revoked, and their agents are cut off.",
	"enable":        "Enabled. They need a new invite or single sign-on to get back in.",
	"revoke-invite": "The invite no longer works.",
	"member":        "Added to the project.",
}

func (s *server) handlePeople(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	s.showPeople(w, r, p, http.StatusOK, peopleData{Done: peopleDone[r.URL.Query().Get("done")]})
}

func (s *server) showPeople(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, data peopleData) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	// The invites first: listing them is what only an org admin may do.
	if data.Invites, err = s.access.ListInvites(ctx, p); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	if data.Users, err = s.access.ListUsers(ctx, p); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	if data.Projects, err = s.access.ListProjects(ctx, p); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	slices.SortFunc(data.Users, func(a, b domain.User) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	if data.Waiting, err = s.waiting(r, p, data.Users, data.Projects); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	// Pending invites first; of the rest, only the latest.
	slices.SortStableFunc(data.Invites, func(a, b access.InviteView) int {
		return cmp.Compare(btoi(a.State != domain.InvitePending), btoi(b.State != domain.InvitePending))
	})
	data.Invites = data.Invites[:min(len(data.Invites), maxPerProject)]
	data.Roles, data.Me = roles, p.UserID
	data.Role = cmp.Or(data.Role, string(domain.RoleContributor))
	s.render(w, r, status, "people", &me, data)
}

// waiting returns the people among users who are in none of the projects:
// they can sign in, but nothing is theirs to see. Org admins see every
// project, and disabled people cannot sign in, so neither is waiting.
func (s *server) waiting(r *http.Request, p domain.Principal, users []domain.User, projects []domain.Project) ([]domain.User, error) {
	member := map[domain.ID]bool{}
	for _, project := range projects {
		members, err := s.access.ListMembers(r.Context(), p, project.Slug)
		if err != nil {
			return nil, err
		}
		for _, m := range members {
			member[m.UserID] = true
		}
	}
	var out []domain.User
	for _, u := range users {
		if !member[u.ID] && !u.OrgAdmin && u.DisabledAt == nil {
			out = append(out, u)
		}
	}
	return out, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *server) handleInvite(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if !s.form(w, r) {
		return
	}
	data := peopleData{
		Email: strings.TrimSpace(r.PostFormValue("email")), Name: strings.TrimSpace(r.PostFormValue("name")),
		Project: r.PostFormValue("project"), Role: r.PostFormValue("role"), OrgAdmin: r.PostFormValue("org_admin") != "",
	}
	in := access.CreateInviteInput{Email: data.Email, Name: data.Name, OrgAdmin: data.OrgAdmin}
	if data.Project != "" {
		in.ProjectSlug, in.Role = data.Project, domain.Role(data.Role)
	}
	inv, code, err := s.access.CreateInvite(r.Context(), p, in)
	if s.signInAgain(w, r, p, err, "/web/admin/people") {
		return
	}
	if err != nil {
		data.Error = s.message(r, err)
		s.showPeople(w, r, p, httpStatus(err), data)
		return
	}
	// Shown in this response only, which is never cached. The link leads
	// to the sign-in form, which uses the code only when they press Continue.
	s.showPeople(w, r, p, http.StatusOK, peopleData{Code: code, Invited: &inv, Link: s.hubURL(r) + "/web/signin?code=" + code})
}

func (s *server) handleRevokeInvite(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	id, err := domain.ParseID(r.PathValue("id"))
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	if err := s.access.RevokeInvite(r.Context(), p, id); err != nil {
		s.showPeople(w, r, p, httpStatus(err), peopleData{Error: s.message(r, err)})
		return
	}
	http.Redirect(w, r, "/web/admin/people?done=revoke-invite", http.StatusSeeOther)
}

// --- one person ---

type personData struct {
	User   domain.User
	Tokens []tokenRow
	Past   int
	Self   bool
	Error  string
	Done   string
}

func (s *server) handlePerson(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	done := ""
	if r.URL.Query().Get("done") == "revoke" {
		done = "Revoked. Whatever used that token can no longer reach the hub."
	}
	s.showPerson(w, r, p, http.StatusOK, personData{Done: done})
}

func (s *server) showPerson(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, data personData) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	id, err := domain.ParseID(r.PathValue("id"))
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	// Org admins only: reading one's own tokens here would otherwise work
	// for anyone.
	if !p.OrgWide() {
		s.renderError(w, r, &me, s.access.Deny(ctx, p, "token.list", nil, "user", id.String(), access.ErrOrgAdminOnly))
		return
	}
	tokens, err := s.access.ListUserTokens(ctx, p, id)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	users, err := s.access.ListUsers(ctx, p)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	at := slices.IndexFunc(users, func(u domain.User) bool { return u.ID == id })
	if at < 0 {
		s.renderError(w, r, &me, domain.NotFoundf(errmsg.WebPageNotFound))
		return
	}
	data.User, data.Self = users[at], id == p.UserID
	projects, err := s.access.ListProjects(ctx, p)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	slugs := make(map[domain.ID]string, len(projects))
	for _, project := range projects {
		slugs[project.ID] = project.Slug
	}
	slices.SortFunc(tokens, func(a, b domain.Token) int { return b.ID.Compare(a.ID) })
	now := time.Now()
	for _, t := range tokens {
		if !t.Usable(now) {
			data.Past++
			continue
		}
		row := tokenRow{Token: t, Current: t.ID == p.TokenID}
		if t.ProjectID != nil {
			row.Project = slugs[*t.ProjectID]
		}
		data.Tokens = append(data.Tokens, row)
	}
	s.render(w, r, status, "person", &me, data)
}

// handlePersonAction disables or enables a person, revokes one of their
// tokens, or adds them to a project.
func (s *server) handlePersonAction(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	id, err := domain.ParseID(r.PathValue("id"))
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	if !s.form(w, r) {
		return
	}
	switch action := r.PathValue("action"); action {
	case "disable":
		// Typing the address guards against the wrong row.
		users, err := s.access.ListUsers(ctx, p)
		if err != nil {
			s.renderError(w, r, nil, err)
			return
		}
		at := slices.IndexFunc(users, func(u domain.User) bool { return u.ID == id })
		if at < 0 || !strings.EqualFold(strings.TrimSpace(r.PostFormValue("confirm")), users[at].Email) {
			s.showPerson(w, r, p, http.StatusBadRequest, personData{Error: errmsg.WebConfirmEmail})
			return
		}
		_, _, err = s.access.DisableUser(ctx, p, id)
		if s.signInAgain(w, r, p, err, "/web/admin/people/"+id.String()) {
			return
		}
		if err != nil {
			s.showPerson(w, r, p, httpStatus(err), personData{Error: s.message(r, err)})
			return
		}
		http.Redirect(w, r, "/web/admin/people?done=disable", http.StatusSeeOther)
	case "member":
		// From the list of people waiting for a project.
		_, err := s.access.SetMember(ctx, p, r.PostFormValue("project"), id, domain.Role(r.PostFormValue("role")))
		if s.signInAgain(w, r, p, err, "/web/admin/people") {
			return
		}
		if err != nil {
			s.showPeople(w, r, p, httpStatus(err), peopleData{Error: s.message(r, err)})
			return
		}
		http.Redirect(w, r, "/web/admin/people?done=member", http.StatusSeeOther)
	case "enable":
		if _, err := s.access.EnableUser(ctx, p, id); err != nil {
			s.showPerson(w, r, p, httpStatus(err), personData{Error: s.message(r, err)})
			return
		}
		http.Redirect(w, r, "/web/admin/people?done=enable", http.StatusSeeOther)
	case "revoke":
		tokenID, err := domain.ParseID(r.PostFormValue("token"))
		if err != nil {
			s.renderError(w, r, nil, err)
			return
		}
		if tokenID == p.TokenID {
			s.showPerson(w, r, p, http.StatusBadRequest, personData{Error: errmsg.WebRevokeOwnSession})
			return
		}
		// Only a token of this person: the address says whose page it is.
		tokens, err := s.access.ListUserTokens(ctx, p, id)
		if err != nil {
			s.renderError(w, r, nil, err)
			return
		}
		if !slices.ContainsFunc(tokens, func(t domain.Token) bool { return t.ID == tokenID }) {
			s.renderError(w, r, nil, domain.NotFoundf(errmsg.WebPageNotFound))
			return
		}
		if err := s.access.RevokeToken(ctx, p, tokenID); err != nil {
			s.showPerson(w, r, p, httpStatus(err), personData{Error: s.message(r, err)})
			return
		}
		http.Redirect(w, r, "/web/admin/people/"+id.String()+"?done=revoke", http.StatusSeeOther) //nolint:gosec // a path on this page, built from a parsed id
	default:
		s.renderError(w, r, nil, domain.NotFoundf(errmsg.WebPageNotFound))
	}
}

// --- a project's members ---

type memberRow struct {
	Member domain.Membership
	User   domain.User
}

type membersData struct {
	Project domain.Project
	Rows    []memberRow
	// Others are the people who are not members yet.
	Others []domain.User
	Roles  []domain.Role
	Error  string
	Done   string
}

var membersDone = map[string]string{"set": "Saved.", "remove": "Removed from the project. Their tokens limited to it stop working there."}

func (s *server) handleMembers(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	s.showMembers(w, r, p, http.StatusOK, membersData{Done: membersDone[r.URL.Query().Get("done")]})
}

func (s *server) showMembers(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, data membersData) {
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
	members, err := s.access.ListMembers(ctx, p, data.Project.Slug)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	users, err := s.access.ListUsers(ctx, p)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	byID := make(map[domain.ID]domain.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	for _, m := range members {
		data.Rows = append(data.Rows, memberRow{Member: m, User: byID[m.UserID]})
		delete(byID, m.UserID)
	}
	slices.SortFunc(data.Rows, func(a, b memberRow) int {
		return cmp.Compare(strings.ToLower(a.User.Name), strings.ToLower(b.User.Name))
	})
	for _, u := range users {
		if _, ok := byID[u.ID]; ok && u.DisabledAt == nil {
			data.Others = append(data.Others, u)
		}
	}
	data.Roles = roles
	s.render(w, r, status, "members", &me, data)
}

func (s *server) handleSetMember(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if !s.form(w, r) {
		return
	}
	project := r.PathValue("project")
	id, err := domain.ParseID(r.PostFormValue("user"))
	if err != nil {
		s.showMembers(w, r, p, http.StatusBadRequest, membersData{Error: errmsg.WebChoosePerson})
		return
	}
	if r.PostFormValue("remove") != "" {
		err = s.access.RemoveMember(r.Context(), p, project, id)
	} else {
		_, err = s.access.SetMember(r.Context(), p, project, id, domain.Role(r.PostFormValue("role")))
	}
	if s.signInAgain(w, r, p, err, "/web/projects/"+project+"/members") {
		return
	}
	if err != nil {
		s.showMembers(w, r, p, httpStatus(err), membersData{Error: s.message(r, err)})
		return
	}
	done := "set"
	if r.PostFormValue("remove") != "" {
		done = "remove"
	}
	http.Redirect(w, r, "/web/projects/"+project+"/members?done="+done, http.StatusSeeOther) //nolint:gosec // the project was just authorized, so it is a slug
}

// --- projects ---

type adminProjectsData struct {
	Projects []domain.Project
	Error    string
	Done     string
	// What was typed in the form for a new project.
	Slug, Name    string
	SelfApproval  bool
	DeleteConfirm string
}

func (s *server) handleAdminProjects(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	done := ""
	switch r.URL.Query().Get("done") {
	case "delete":
		done = "Deleted, with its documents, proposals, notes and members."
	case "purge":
		done = "Deleted, and its documents are removed from the knowledge history. Backups made before still hold them."
	}
	s.showAdminProjects(w, r, p, http.StatusOK, adminProjectsData{Done: done})
}

func (s *server) showAdminProjects(w http.ResponseWriter, r *http.Request, p domain.Principal, status int, data adminProjectsData) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	if !p.OrgWide() {
		s.renderError(w, r, &me, s.access.Deny(ctx, p, "project.create", nil, "project", "", access.ErrOrgAdminOnly))
		return
	}
	if data.Projects, err = s.access.ListProjects(ctx, p); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	s.render(w, r, status, "adminprojects", &me, data)
}

func (s *server) handleCreateProject(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if !s.form(w, r) {
		return
	}
	data := adminProjectsData{
		Slug: strings.TrimSpace(r.PostFormValue("slug")), Name: strings.TrimSpace(r.PostFormValue("name")),
		SelfApproval: r.PostFormValue("self_approval") != "",
	}
	project, err := s.access.CreateProject(r.Context(), p, access.CreateProjectInput{
		Slug: data.Slug, Name: data.Name, AllowSelfApproval: data.SelfApproval,
	})
	if err != nil {
		data.Error = s.message(r, err)
		s.showAdminProjects(w, r, p, httpStatus(err), data)
		return
	}
	http.Redirect(w, r, "/web/projects/"+project.Slug+"/members", http.StatusSeeOther)
}

func (s *server) handleDeleteProject(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if !s.form(w, r) {
		return
	}
	slug := r.PathValue("project")
	// Typing the slug guards against the wrong row, as the CLI does.
	if strings.TrimSpace(r.PostFormValue("confirm")) != slug {
		s.showAdminProjects(w, r, p, http.StatusBadRequest, adminProjectsData{Error: errmsg.WebConfirmSlug, DeleteConfirm: slug})
		return
	}
	purge := r.PostFormValue("purge") != ""
	_, err := s.knowledge.DeleteProject(r.Context(), p, slug, purge)
	if s.signInAgain(w, r, p, err, "/web/admin/projects") {
		return
	}
	if err != nil {
		s.showAdminProjects(w, r, p, httpStatus(err), adminProjectsData{Error: s.message(r, err)})
		return
	}
	done := "delete"
	if purge {
		done = "purge"
	}
	http.Redirect(w, r, "/web/admin/projects?done="+done, http.StatusSeeOther)
}

// --- audit log ---

type auditRow struct {
	Event   domain.AuditEvent
	Actor   string
	Project string
	// Target is what the action was on: a person's name where it is one.
	Target  string
	Details []detail
}

type detail struct{ Key, Value string }

type auditData struct {
	Rows []auditRow
	// Filters, as typed.
	Action, Outcome, Person string
	Users                   []domain.User
	// Older, when set, is the event to continue after.
	Older string
	// Partial reports that the search stopped before the log's end.
	Partial bool
}

const (
	auditPageSize = 100
	// auditScanLimit bounds how many events one page view reads when a
	// filter leaves few of them.
	auditScanLimit = 5000
)

func (s *server) handleAudit(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	q := r.URL.Query()
	data := auditData{Action: strings.TrimSpace(q.Get("action")), Outcome: q.Get("outcome"), Person: q.Get("person")}
	var person *domain.ID
	if data.Person != "" {
		id, err := domain.ParseID(data.Person)
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		person = &id
	}
	if !slices.Contains([]string{"", "ok", "denied"}, data.Outcome) {
		s.renderError(w, r, &me, domain.Invalidf(errmsg.WebOutcomeInvalid))
		return
	}
	filter := domain.AuditFilter{Limit: 200}
	if raw := q.Get("before"); raw != "" {
		id, err := domain.ParseID(raw)
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		filter.Before = &id
	}
	var events []domain.AuditEvent
	for scanned := 0; len(events) < auditPageSize; {
		page, err := s.access.ListAudit(ctx, p, filter)
		if err != nil {
			s.renderError(w, r, &me, err)
			return
		}
		for i, e := range page {
			if (data.Action == "" || strings.HasPrefix(e.Action, data.Action)) &&
				(data.Outcome == "" || string(e.Outcome) == data.Outcome) && (person == nil || e.ActorUserID == *person) {
				events = append(events, e)
			}
			if len(events) == auditPageSize {
				// More may follow, in this page or the next.
				if i < len(page)-1 || len(page) == filter.Limit {
					data.Older = e.ID.String()
				}
				break
			}
		}
		scanned += len(page)
		if len(events) == auditPageSize || len(page) < filter.Limit {
			break
		}
		last := page[len(page)-1].ID
		filter.Before = &last
		if scanned >= auditScanLimit {
			data.Older, data.Partial = last.String(), true
			break
		}
	}
	if data.Users, err = s.access.ListUsers(ctx, p); err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	names := make(map[domain.ID]string, len(data.Users))
	for _, u := range data.Users {
		names[u.ID] = u.Name
	}
	projects, err := s.access.ListProjects(ctx, p)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	slugs := make(map[domain.ID]string, len(projects))
	for _, project := range projects {
		slugs[project.ID] = project.Slug
	}
	for _, e := range events {
		row := auditRow{Event: e, Actor: cmp.Or(names[e.ActorUserID], "unknown"), Target: e.TargetID}
		if id, err := domain.ParseID(e.TargetID); err == nil && e.TargetType == "user" {
			row.Target = cmp.Or(names[id], e.TargetID)
		}
		if e.ProjectID != nil {
			row.Project = cmp.Or(slugs[*e.ProjectID], "(deleted)")
		}
		for _, k := range slices.Sorted(maps.Keys(e.Detail)) {
			row.Details = append(row.Details, detail{Key: k, Value: e.Detail[k]})
		}
		data.Rows = append(data.Rows, row)
	}
	s.render(w, r, http.StatusOK, "audit", &me, data)
}
