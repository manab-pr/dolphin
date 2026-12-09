package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

// approve proposes a document as the agent and approves it as the approver.
func (e *env) approve(body string) domain.Proposal {
	e.t.Helper()
	prop, err := e.knowledge.Approve(e.t.Context(), e.approver, e.propose(body).ID, "")
	if err != nil {
		e.t.Fatal(err)
	}
	return prop
}

func TestHome(t *testing.T) {
	e := newEnv(t, false)
	// Without a session, the home page asks to sign in and comes back.
	res := e.do("GET", "/web/", "", nil)
	want(t, res, http.StatusSeeOther)
	if loc := res.header.Get("Location"); loc != "/web/signin?next=%2Fweb%2F" {
		t.Errorf("Location = %q", loc)
	}

	e.propose("# Errors\n\nWrap them twice.")
	e.approve("# Errors\n\nWrap them.")
	session := e.signIn(e.approver)
	res = e.do("GET", "/web/", session, nil)
	want(t, res, http.StatusOK, `href="/web/projects/core"`, "Core", "<strong>1</strong> document", "1 pending",
		"<strong>1</strong> proposal waits", "No agent is connected as you yet", `aria-current="page">Knowledge</a>`)

	// Someone in no project is told what to do, and sees no project.
	user, err := e.access.CreateUser(t.Context(), e.admin, access.CreateUserInput{Email: "new@acme.test", Name: "New"})
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := e.access.IssueToken(t.Context(), e.admin, access.IssueTokenInput{UserID: user.ID, Kind: domain.TokenHuman, Label: "new"})
	if err != nil {
		t.Fatal(err)
	}
	res = e.do("GET", "/web/", e.signIn(e.auth(secret)), nil)
	want(t, res, http.StatusOK, "No projects yet", "Ask an admin")
	if strings.Contains(res.body, "/web/projects/core") {
		t.Error("a project the person is not in is listed")
	}
}

func TestBrowseDocuments(t *testing.T) {
	e := newEnv(t, false)
	approved := e.approve("# Errors\n\nWrap them with <script>alert(1)</script> context.\n\n## Rules\n\n- never panic\n- always wrap\n\n```go\nreturn fmt.Errorf(\"read: %w\", err)\n```\n")
	session := e.signIn(e.reader)

	res := e.do("GET", "/web/projects/core", session, nil)
	want(t, res, http.StatusOK, `href="/web/projects/core/docs/conventions/errors.md"`, "Errors", "convention", "1 approved document")

	res = e.do("GET", "/web/projects/core/docs/conventions/errors.md", session, nil)
	want(t, res, http.StatusOK, "<h1>Errors</h1>", "<h3>Rules</h3>", "<li>never panic</li>", `<pre class="code">return fmt.Errorf(`,
		"&lt;script&gt;alert(1)&lt;/script&gt;", `href="/web/proposals/`+approved.ID.String()+`"`, "Ada")
	if strings.Contains(res.body, "<script>") {
		t.Error("the document's markup reached the page")
	}

	// Search finds it; nothing found says so.
	res = e.do("GET", "/web/projects/core?q=panic", session, nil)
	want(t, res, http.StatusOK, "Results for", `href="/web/projects/core/docs/conventions/errors.md"`)
	res = e.do("GET", "/web/projects/core?q=kubernetes", session, nil)
	want(t, res, http.StatusOK, "Nothing in this project")

	// What does not exist, or is not the person's to see, is not found.
	want(t, e.do("GET", "/web/projects/core/docs/nope.md", session, nil), http.StatusNotFound)
	// The router cleans a path that climbs out before any handler sees it.
	if res := e.do("GET", "/web/projects/core/docs/../../../etc/passwd", session, nil); res.status == http.StatusOK {
		t.Errorf("a path that climbs out was served:\n%s", res.body)
	}
	if _, err := e.access.CreateProject(t.Context(), e.admin, access.CreateProjectInput{Slug: "secret", Name: "Secret"}); err != nil {
		t.Fatal(err)
	}
	want(t, e.do("GET", "/web/projects/secret", session, nil), http.StatusNotFound)
	want(t, e.do("GET", "/web/projects/secret/docs/a.md", session, nil), http.StatusNotFound)
	if res := e.do("GET", "/web/", session, nil); strings.Contains(res.body, "Secret") {
		t.Error("the home page names a project the person is not in")
	}
}

var secretInPage = regexp.MustCompile(`dph_[A-Za-z0-9_-]+`)

func TestMyAgents(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	session := e.signIn(e.approver)

	res := e.do("GET", "/web/tokens", session, nil)
	want(t, res, http.StatusOK, "No agent is connected as you", "this session", "ada@acme.test")

	// A new agent token is shown once, with how to use it.
	res = e.do("POST", "/web/tokens", session, url.Values{"label": {"Claude <b>laptop</b>"}, "project": {"core"}, "days": {"30"}})
	want(t, res, http.StatusOK, "Copy it now", "Claude &lt;b&gt;laptop&lt;/b&gt;", "https://hub.acme.test/mcp", "Authorization: Bearer dph_")
	if res.header.Get("Cache-Control") != "no-store" {
		t.Error("the page with the secret may be cached")
	}
	secret := secretInPage.FindString(res.body)
	agent := e.auth(secret)
	if agent.Human() || agent.UserID != e.approver.UserID || agent.TokenProjectID == nil || agent.TokenExpiresAt == nil {
		t.Fatalf("the new token = %+v, want an agent token of the person's, limited to core, that expires", agent)
	}
	res = e.do("GET", "/web/tokens", session, nil)
	want(t, res, http.StatusOK, "Claude &lt;b&gt;laptop&lt;/b&gt;", "/web/tokens/"+agent.TokenID.String()+"/revoke")
	if strings.Contains(res.body, secret) || strings.Contains(res.body, "Copy it now") {
		t.Error("the secret is shown a second time")
	}

	// What the form does not offer is refused, and never makes a human token.
	want(t, e.do("POST", "/web/tokens", session, url.Values{"label": {"x"}, "days": {"7"}}), http.StatusBadRequest, "choose one of the lifetimes")
	want(t, e.do("POST", "/web/tokens", session, url.Values{"label": {""}, "days": {"30"}}), http.StatusBadRequest)
	want(t, e.do("POST", "/web/tokens", session, url.Values{"label": {"x"}, "days": {"30"}, "project": {"nope"}}), http.StatusNotFound)
	res = e.do("POST", "/web/tokens", session, url.Values{"label": {"sneaky"}, "days": {"0"}, "kind": {"human"}})
	want(t, res, http.StatusOK)
	if e.auth(secretInPage.FindString(res.body)).Human() {
		t.Error("the page made a human token")
	}

	// Revoking cuts the agent off.
	res = e.do("POST", "/web/tokens/"+agent.TokenID.String()+"/revoke", session, nil)
	want(t, res, http.StatusSeeOther)
	if _, err := e.access.Authenticate(ctx, secret); err == nil {
		t.Error("the revoked token still works")
	}
	want(t, e.do("GET", "/web/tokens?done=revoke", session, nil), http.StatusOK, "Revoked.", "No longer working")

	// Not the session in use, and not someone else's token, even for an org admin.
	want(t, e.do("POST", "/web/tokens/"+e.approver.TokenID.String()+"/revoke", session, nil), http.StatusSeeOther)
	own := e.auth(session)
	want(t, e.do("POST", "/web/tokens/"+own.TokenID.String()+"/revoke", session, nil), http.StatusBadRequest, "sign out to end it")
	adminSession := e.signIn(e.admin)
	want(t, e.do("POST", "/web/tokens/"+e.reader.TokenID.String()+"/revoke", adminSession, nil), http.StatusNotFound)
	if _, err := e.access.Authenticate(ctx, e.readerSecret); err != nil {
		t.Errorf("someone else's token was revoked: %v", err)
	}
	// A reader sees only their own.
	res = e.do("GET", "/web/tokens", e.signIn(e.reader), nil)
	want(t, res, http.StatusOK, "rita@acme.test")
	if strings.Contains(res.body, "ada@acme.test") {
		t.Error("another person's tokens are listed")
	}
}

func issueFor(user domain.ID) access.IssueTokenInput {
	return access.IssueTokenInput{UserID: user, Kind: domain.TokenHuman, Label: "laptop"}
}

func docRef(path string) knowledge.DocumentRef { return knowledge.DocumentRef{Path: path} }
