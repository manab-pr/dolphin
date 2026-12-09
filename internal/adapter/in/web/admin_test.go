package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
)

var inviteInPage = regexp.MustCompile(`dpi_[A-Za-z0-9_-]+`)

func TestAdminPagesAreForOrgAdmins(t *testing.T) {
	e := newEnv(t, false)
	approver := e.signIn(e.approver)
	for _, path := range []string{"/web/admin/people", "/web/admin/projects", "/web/admin/audit", "/web/admin/people/" + e.reader.UserID.String()} {
		want(t, e.do("GET", path, approver, nil), http.StatusForbidden)
	}
	posts := map[string]url.Values{
		"/web/admin/invites":                                         {"email": {"x@acme.test"}, "name": {"X"}},
		"/web/admin/projects":                                        {"slug": {"mine"}, "name": {"Mine"}},
		"/web/admin/projects/core/delete":                            {"confirm": {"core"}},
		"/web/admin/people/" + e.reader.UserID.String() + "/disable": {"confirm": {"rita@acme.test"}},
		"/web/admin/people/" + e.reader.UserID.String() + "/revoke":  {"token": {e.reader.TokenID.String()}},
		"/web/admin/invites/" + domain.NewID().String() + "/revoke":  {},
	}
	for path, form := range posts {
		if res := e.do("POST", path, approver, form); res.status != http.StatusForbidden {
			t.Errorf("POST %s as an approver: status %d, want 403", path, res.status)
		}
	}
	if _, err := e.access.Authenticate(t.Context(), e.readerSecret); err != nil {
		t.Errorf("a non-admin changed something: %v", err)
	}
	// The navigation offers Admin to org admins only.
	if res := e.do("GET", "/web/", approver, nil); strings.Contains(res.body, "/web/admin/") {
		t.Error("someone who is not an org admin is offered the admin pages")
	}
	want(t, e.do("GET", "/web/", e.signIn(e.admin), nil), http.StatusOK, `href="/web/admin/people"`)
}

func TestInviteAndPeople(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	admin := e.signIn(e.admin)
	want(t, e.do("GET", "/web/admin/people", admin, nil), http.StatusOK, "Ada", "rita@acme.test", "org admin", "Invite someone")

	// An invite is shown once, and its link signs the person in.
	res := e.do("POST", "/web/admin/invites", admin, url.Values{"email": {"New@Acme.test"}, "name": {`Nia "New" & Co`}, "project": {"core"}, "role": {"approver"}})
	want(t, res, http.StatusOK, "Invite for new@acme.test", "https://hub.acme.test/web/signin?code=dpi_", "approver in core")
	if res.header.Get("Cache-Control") != "no-store" {
		t.Error("the page with the invite code may be cached")
	}
	code := inviteInPage.FindString(res.body)
	res = e.do("GET", "/web/admin/people", admin, nil)
	want(t, res, http.StatusOK, "new@acme.test", "pending")
	if strings.Contains(res.body, code) {
		t.Error("the invite code is shown a second time")
	}
	in := e.do("POST", "/web/signin", "", url.Values{"code": {code}, "next": {"/web/"}})
	want(t, in, http.StatusSeeOther)
	want(t, e.do("GET", "/web/projects/core/members", in.cookie.Value, nil), http.StatusOK, "Nia &#34;New&#34; &amp; Co")

	// A bad invite says why and keeps what was typed; a pending one can be revoked.
	want(t, e.do("POST", "/web/admin/invites", admin, url.Values{"email": {"nobody"}, "name": {"Kept"}}), http.StatusBadRequest, `class="error"`, "Kept")
	res = e.do("POST", "/web/admin/invites", admin, url.Values{"email": {"late@acme.test"}, "name": {"Late"}})
	late := inviteInPage.FindString(res.body)
	invites, err := e.access.ListInvites(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	for _, inv := range invites {
		if inv.Email == "late@acme.test" {
			want(t, e.do("POST", "/web/admin/invites/"+inv.ID.String()+"/revoke", admin, nil), http.StatusSeeOther)
		}
	}
	want(t, e.do("POST", "/web/signin", "", url.Values{"code": {late}}), http.StatusUnauthorized)

	// One person: their tokens, revoking one, and disabling them.
	person := "/web/admin/people/" + e.reader.UserID.String()
	want(t, e.do("GET", person, admin, nil), http.StatusOK, "Rita", "rita@acme.test", "Disable Rita")
	// A token of someone else is not revoked through this person's page.
	want(t, e.do("POST", person+"/revoke", admin, url.Values{"token": {e.approver.TokenID.String()}}), http.StatusNotFound)
	want(t, e.do("POST", person+"/revoke", admin, url.Values{"token": {e.reader.TokenID.String()}}), http.StatusSeeOther)
	if _, err := e.access.Authenticate(ctx, e.readerSecret); err == nil {
		t.Error("the revoked token still works")
	}
	// Disabling needs the address typed.
	want(t, e.do("POST", person+"/disable", admin, url.Values{"confirm": {"wrong@acme.test"}}), http.StatusBadRequest, "type the person")
	want(t, e.do("POST", person+"/disable", admin, url.Values{"confirm": {" Rita@acme.test "}}), http.StatusSeeOther)
	want(t, e.do("GET", "/web/admin/people?done=disable", admin, nil), http.StatusOK, "Disabled.", "disabled")
	want(t, e.do("GET", person, admin, nil), http.StatusOK, "Enable Rita")
	want(t, e.do("POST", person+"/enable", admin, url.Values{}), http.StatusSeeOther)
	// Nobody disables themselves from their own page.
	self := "/web/admin/people/" + e.admin.UserID.String()
	if res := e.do("GET", self, admin, nil); strings.Contains(res.body, "/disable") {
		t.Error("an admin is offered to disable themselves")
	}
}

func TestMembers(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	admin := e.signIn(e.admin)
	want(t, e.do("GET", "/web/projects/core/members", admin, nil), http.StatusOK, "Ada", "Rita", `aria-current="page">Members</a>`)

	role := func(user domain.ID) domain.Role {
		t.Helper()
		members, err := e.access.ListMembers(ctx, e.admin, "core")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range members {
			if m.UserID == user {
				return m.Role
			}
		}
		return ""
	}
	members := "/web/projects/core/members"
	want(t, e.do("POST", members, admin, url.Values{"user": {e.reader.UserID.String()}, "role": {"approver"}}), http.StatusSeeOther)
	if got := role(e.reader.UserID); got != domain.RoleApprover {
		t.Errorf("role = %q, want approver", got)
	}
	want(t, e.do("POST", members, admin, url.Values{"user": {e.reader.UserID.String()}, "role": {"owner"}}), http.StatusBadRequest)
	want(t, e.do("POST", members, admin, url.Values{"user": {""}, "role": {"reader"}}), http.StatusBadRequest, "choose a person")
	want(t, e.do("POST", members, admin, url.Values{"user": {e.reader.UserID.String()}, "remove": {"1"}}), http.StatusSeeOther)
	if got := role(e.reader.UserID); got != "" {
		t.Errorf("after removing: role = %q", got)
	}
	// Someone who is not a member is offered in the form to add.
	want(t, e.do("GET", members, admin, nil), http.StatusOK, "Add a member", "Rita (rita@acme.test)")

	// An approver sees the members but changes none.
	approver := e.signIn(e.approver)
	want(t, e.do("GET", members, approver, nil), http.StatusOK, "Ada")
	want(t, e.do("POST", members, approver, url.Values{"user": {e.approver.UserID.String()}, "role": {"admin"}}), http.StatusForbidden)
	if got := role(e.approver.UserID); got != domain.RoleApprover {
		t.Errorf("an approver made themselves %q", got)
	}
}

func TestAdminProjects(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	admin := e.signIn(e.admin)
	want(t, e.do("GET", "/web/admin/projects", admin, nil), http.StatusOK, "Core", "Create a project", "Delete Core (core)")

	res := e.do("POST", "/web/admin/projects", admin, url.Values{"slug": {"payments"}, "name": {"Payments"}})
	want(t, res, http.StatusSeeOther)
	if loc := res.header.Get("Location"); loc != "/web/projects/payments/members" {
		t.Errorf("Location = %q", loc)
	}
	want(t, e.do("POST", "/web/admin/projects", admin, url.Values{"slug": {"Bad Slug"}, "name": {"Kept name"}}), http.StatusBadRequest, "Kept name")
	want(t, e.do("POST", "/web/admin/projects", admin, url.Values{"slug": {"payments"}, "name": {"Again"}}), http.StatusConflict)

	// Deleting needs the slug typed.
	e.approve("# Errors\n\nWrap them.")
	want(t, e.do("POST", "/web/admin/projects/core/delete", admin, url.Values{"confirm": {"payments"}}), http.StatusBadRequest, "type the project")
	if _, err := e.access.AuthorizeProject(ctx, e.admin, "core", domain.RoleReader); err != nil {
		t.Fatalf("the project is gone without confirmation: %v", err)
	}
	res = e.do("POST", "/web/admin/projects/core/delete", admin, url.Values{"confirm": {"core"}, "purge": {"1"}})
	want(t, res, http.StatusSeeOther)
	want(t, e.do("GET", res.header.Get("Location"), admin, nil), http.StatusOK, "removed from the knowledge history")
	projects, err := e.access.ListProjects(ctx, e.admin)
	if err != nil || len(projects) != 1 || projects[0].Slug != "payments" {
		t.Errorf("projects = %+v, %v", projects, err)
	}
	want(t, e.do("POST", "/web/admin/projects/core/delete", admin, url.Values{"confirm": {"core"}}), http.StatusNotFound)
}

func TestAuditPage(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	// A refusal, a read by an agent, and a token to find.
	if _, err := e.access.CreateProject(ctx, e.approver, access.CreateProjectInput{Slug: "x", Name: "X"}); err == nil {
		t.Fatal("an approver created a project")
	}
	e.approve("# Errors\n\nWrap them.")
	admin := e.signIn(e.admin)

	res := e.do("GET", "/web/admin/audit", admin, nil)
	want(t, res, http.StatusOK, "project.create", "denied", "proposal.approve", "Ada", "core")
	res = e.do("GET", "/web/admin/audit?outcome=denied", admin, nil)
	want(t, res, http.StatusOK, "project.create")
	if strings.Contains(res.body, "proposal.approve") {
		t.Error("the outcome filter let an allowed action through")
	}
	res = e.do("GET", "/web/admin/audit?action=proposal.&person="+e.approver.UserID.String(), admin, nil)
	want(t, res, http.StatusOK, "proposal.approve")
	if strings.Contains(res.body, "project.create") || strings.Contains(res.body, "<code>proposal.create") {
		t.Errorf("the filters let other events through:\n%s", res.body)
	}
	want(t, e.do("GET", "/web/admin/audit?action=nothing.like.this", admin, nil), http.StatusOK, "No events match")
	want(t, e.do("GET", "/web/admin/audit?outcome=maybe", admin, nil), http.StatusBadRequest)
	want(t, e.do("GET", "/web/admin/audit?person=nobody", admin, nil), http.StatusBadRequest)

	// More events than a page holds: the link leads to the older ones, once each.
	for range 130 {
		if _, _, err := e.knowledge.ListDocuments(ctx, e.dev, "core", domain.DocumentFilter{}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.notes.Add(ctx, e.dev, "core", "a fact", nil); err != nil {
			t.Fatal(err)
		}
	}
	res = e.do("GET", "/web/admin/audit?action=note.add", admin, nil)
	want(t, res, http.StatusOK, "Older events")
	if n := strings.Count(res.body, "<code>note.add</code>"); n != 100 {
		t.Errorf("first page has %d events, want 100", n)
	}
	older := regexp.MustCompile(`href="(/web/admin/audit\?before=[^"]+)"`).FindStringSubmatch(res.body)
	if older == nil {
		t.Fatal("no link to older events")
	}
	res = e.do("GET", strings.ReplaceAll(older[1], "&amp;", "&"), admin, nil)
	want(t, res, http.StatusOK)
	if n := strings.Count(res.body, "<code>note.add</code>"); n != 30 {
		t.Errorf("second page has %d events, want the remaining 30", n)
	}
}

// Someone who can sign in but is in no project is shown to org admins,
// who add them where they see them.
func TestPeopleWaitingForAProject(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	admin := e.signIn(e.admin)
	res := e.do("GET", "/web/admin/people", admin, nil)
	if strings.Contains(res.body, "Waiting for a project") {
		t.Fatal("someone is listed as waiting though everyone has a project")
	}
	// As single sign-on does it: an account, and nothing else.
	waiting, err := e.access.CreateUser(ctx, e.admin, access.CreateUserInput{Email: "sam@acme.test", Name: "Sam"})
	if err != nil {
		t.Fatal(err)
	}
	// An org admin sees every project, and a disabled person cannot sign in: neither waits.
	if _, err := e.access.CreateUser(ctx, e.admin, access.CreateUserInput{Email: "boss@acme.test", Name: "Boss", OrgAdmin: true}); err != nil {
		t.Fatal(err)
	}
	gone, err := e.access.CreateUser(ctx, e.admin, access.CreateUserInput{Email: "gone@acme.test", Name: "Gone"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.access.DisableUser(ctx, e.admin, gone.ID); err != nil {
		t.Fatal(err)
	}

	want(t, e.do("GET", "/web/", admin, nil), http.StatusOK, "<strong>1</strong> person waits to be added to a project")
	res = e.do("GET", "/web/admin/people", admin, nil)
	want(t, res, http.StatusOK, "Waiting for a project", "/web/admin/people/"+waiting.ID.String()+"/member")
	if strings.Contains(res.body, "/web/admin/people/"+gone.ID.String()+"/member") {
		t.Error("a disabled person is listed as waiting")
	}
	// Others are not told, and cannot add anyone.
	approver := e.signIn(e.approver)
	if res := e.do("GET", "/web/", approver, nil); strings.Contains(res.body, "waits to be added") {
		t.Error("someone who is not an org admin is told who waits")
	}
	member := "/web/admin/people/" + waiting.ID.String() + "/member"
	want(t, e.do("POST", member, approver, url.Values{"project": {"core"}, "role": {"admin"}}), http.StatusForbidden)

	want(t, e.do("POST", member, admin, url.Values{"project": {"core"}, "role": {"owner"}}), http.StatusBadRequest)
	want(t, e.do("POST", member, admin, url.Values{"project": {"core"}, "role": {"reader"}}), http.StatusSeeOther)
	res = e.do("GET", "/web/admin/people?done=member", admin, nil)
	want(t, res, http.StatusOK, "Added to the project.")
	if strings.Contains(res.body, "Waiting for a project") {
		t.Error("the person still waits after being added")
	}
	members, err := e.access.ListMembers(ctx, e.admin, "core")
	if err != nil || !slices.ContainsFunc(members, func(m domain.Membership) bool { return m.UserID == waiting.ID && m.Role == domain.RoleReader }) {
		t.Errorf("members = %+v, %v", members, err)
	}
}

// A session lasts as long as the hub is set up for, and carries its idle limit.
func TestSessionLifetime(t *testing.T) {
	e := newEnv(t, false)
	session := e.auth(e.signIn(e.approver))
	left := time.Until(*session.TokenExpiresAt)
	if left < access.WebSessionTTL-time.Minute || left > access.WebSessionTTL {
		t.Errorf("the session expires in %v, want %v", left, access.WebSessionTTL)
	}
	tokens, err := e.access.ListUserTokens(t.Context(), session, session.UserID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range tokens {
		if idle := tok.IdleTimeout; (tok.ID == session.TokenID) != (idle == access.WebSessionIdle) {
			t.Errorf("token %q has idle limit %v", tok.Label, idle)
		}
	}
}

// The actions that could take a hub over need a session from the last
// hour; everything else goes on working in an older one.
func TestDangerousActionsNeedARecentSignIn(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "old", Name: "Old"}); err != nil {
		t.Fatal(err)
	}
	admin := e.signIn(e.admin)
	ada := "/web/admin/people/" + e.approver.UserID.String()
	dangerous := []struct {
		path string
		form url.Values
	}{
		{ada + "/disable", url.Values{"confirm": {"ada@acme.test"}}},
		{ada + "/member", url.Values{"project": {"old"}, "role": {"admin"}}},
		{"/web/projects/core/members", url.Values{"user": {e.approver.UserID.String()}, "role": {"admin"}}},
		{"/web/admin/invites", url.Values{"email": {"new@acme.test"}, "name": {"New"}, "org_admin": {"on"}}},
		{"/web/admin/invites", url.Values{"email": {"root@acme.test"}}},
		{"/web/admin/projects/old/delete", url.Values{"confirm": {"old"}}},
	}
	e.clock.ahead.Store(int64(access.RecentSignInWindow + time.Minute))
	for _, d := range dangerous {
		res := e.do("POST", d.path, admin, d.form)
		want(t, res, http.StatusForbidden, "Sign in again first", "Nothing was changed", `href="/web/signin?next=`)
	}
	members, err := e.access.ListMembers(ctx, e.admin, "core")
	if err != nil || !slices.ContainsFunc(members, func(m domain.Membership) bool { return m.UserID == e.approver.UserID && m.Role == domain.RoleApprover }) {
		t.Fatalf("a refused action changed the members: %+v, %v", members, err)
	}
	events, err := e.access.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 1})
	if err != nil || len(events) != 1 || events[0].Outcome != domain.AuditDenied {
		t.Errorf("the refusal is not in the audit log: %+v, %v", events, err)
	}
	// Everyday administration is not held up.
	want(t, e.do("GET", "/web/admin/people", admin, nil), http.StatusOK)
	want(t, e.do("POST", ada+"/member", admin, url.Values{"project": {"old"}, "role": {"reader"}}), http.StatusSeeOther)
	want(t, e.do("POST", "/web/admin/invites", admin, url.Values{"email": {"new@acme.test"}, "name": {"New"}, "project": {"core"}, "role": {"contributor"}}), http.StatusOK, "dpi_")

	// Signing in again replaces the session, and then they work.
	res := e.do("POST", "/web/signin", admin, url.Values{"code": {e.code(e.admin)}, "next": {"/web/admin/projects"}})
	want(t, res, http.StatusSeeOther)
	if _, err := e.access.Authenticate(ctx, admin); err == nil {
		t.Error("the session that was replaced still works")
	}
	fresh := res.cookie.Value
	for _, d := range dangerous {
		if res := e.do("POST", d.path, fresh, d.form); res.status == http.StatusForbidden {
			t.Errorf("%s is refused right after signing in:\n%s", d.path, res.body)
		}
	}
}

// People see which browsers are signed in as them and from where, and can
// end all of those at once.
func TestSessionsAreShownAndEndedTogether(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	signIn := func(agent string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", e.server.URL+"/web/signin",
			strings.NewReader(url.Values{"code": {e.code(e.approver)}}.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("User-Agent", agent)
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		for _, c := range res.Cookies() {
			return c.Value
		}
		t.Fatalf("no session: status %d", res.StatusCode)
		return ""
	}
	mac := signIn("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36")
	phone := signIn("Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1 <script>")

	want(t, e.do("GET", "/web/", mac, nil), http.StatusOK, "<strong>1</strong> other browser is signed in as you")
	res := e.do("GET", "/web/tokens", mac, nil)
	want(t, res, http.StatusOK, "Chrome on macOS", "Safari on iOS", "from 127.0.0.1", "Sign out of every browser")
	if strings.Contains(res.body, "<script>") {
		t.Error("what a browser calls itself reaches the page unescaped")
	}
	want(t, e.do("GET", "/web/admin/people/"+e.approver.UserID.String(), e.signIn(e.admin), nil), http.StatusOK, "Safari on iOS", "from 127.0.0.1")

	res = e.do("POST", "/web/signout-everywhere", mac, url.Values{})
	want(t, res, http.StatusSeeOther)
	for name, session := range map[string]string{"this": mac, "the other": phone} {
		if _, err := e.access.Authenticate(ctx, session); err == nil {
			t.Errorf("%s session still works", name)
		}
	}
	// The CLI login is not a browser session.
	tokens, err := e.access.ListUserTokens(ctx, e.approver, e.approver.UserID)
	if err != nil || !slices.ContainsFunc(tokens, func(tok domain.Token) bool { return tok.ID == e.approver.TokenID && tok.Usable(time.Now()) }) {
		t.Errorf("signing out of every browser ended the CLI login: %+v, %v", tokens, err)
	}
}
