package bootstrap_test

import (
	"encoding/json/v2"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/manab-pr/dolphin/internal/adapter/out/postgres/pgtest"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/domain"
)

// bearer adds a token to every request.
type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

type hub struct {
	t   *testing.T
	app *bootstrap.App
	srv *httptest.Server
}

func newHub(t *testing.T) *hub {
	t.Helper()
	_, dbURL := pgtest.New(t)
	cfg := bootstrap.Config{DatabaseURL: dbURL, DataDir: t.TempDir(), AutoMigrate: true}
	app, err := bootstrap.New(t.Context(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)
	return &hub{t: t, app: app, srv: srv}
}

// rest sends a JSON request and decodes the response into out.
func (h *hub) rest(method, path, token, body string, wantStatus int, out any) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(h.t.Context(), method, h.srv.URL+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		h.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, wantStatus, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("%s %s: decode %s: %v", method, path, raw, err)
		}
	}
}

// agent connects to /mcp the way Claude Code, Codex or Cursor would.
func (h *hub) agent(token string) *sdk.ClientSession {
	h.t.Helper()
	client := sdk.NewClient(&sdk.Implementation{Name: "e2e-agent", Version: "1"}, nil)
	session, err := client.Connect(h.t.Context(), &sdk.StreamableClientTransport{
		Endpoint:             h.srv.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: bearer{token: token, next: http.DefaultTransport}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
	if err != nil {
		h.t.Fatalf("connect agent: %v", err)
	}
	h.t.Cleanup(func() { _ = session.Close() })
	return session
}

// call runs a tool and returns its text. It fails the test if the tool
// reports an error, unless wantError is set.
func call(t *testing.T, s *sdk.ClientSession, name string, args map[string]any, wantError bool) string {
	t.Helper()
	res, err := s.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	if res.IsError != wantError {
		t.Fatalf("%s: IsError = %v, want %v: %s", name, res.IsError, wantError, text.String())
	}
	return text.String()
}

func TestTwoAgentsShareGovernedContext(t *testing.T) {
	h := newHub(t)
	ctx := t.Context()

	// An admin sets up a project with a lead (approver) and two developers.
	res, err := h.app.Access.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	admin := res.Secret
	h.rest("POST", "/v1/projects", admin, `{"slug":"core","name":"Core"}`, http.StatusCreated, nil)
	newUser := func(email, role, kind string) string {
		var user struct {
			ID string `json:"id"`
		}
		h.rest("POST", "/v1/users", admin, `{"email":"`+email+`","name":"`+email+`"}`, http.StatusCreated, &user)
		h.rest("PUT", "/v1/projects/core/members/"+user.ID, admin, `{"role":"`+role+`"}`, http.StatusOK, nil)
		var token struct {
			Secret string `json:"secret"`
		}
		h.rest("POST", "/v1/tokens", admin, `{"user_id":"`+user.ID+`","kind":"`+kind+`","label":"`+email+`","project":"core"}`, http.StatusCreated, &token)
		return token.Secret
	}
	lead := newUser("lead@acme.test", "approver", "human")
	alice := h.agent(newUser("alice@acme.test", "contributor", "agent"))
	bob := h.agent(newUser("bob@acme.test", "contributor", "agent"))

	// The agents see the tools, and nothing that approves.
	tools, err := alice.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	if got := strings.Join(names, " "); strings.Contains(got, "approve") || !strings.Contains(got, "get_context") {
		t.Errorf("tools = %s", got)
	}
	// Clients such as Codex decide what to ask about from the hints:
	// only the two tools that add something are not read-only, and none
	// destroys anything or reaches outside the hub.
	for _, tool := range tools.Tools {
		a := tool.Annotations
		writes := tool.Name == "add_note" || tool.Name == "propose_change"
		if a == nil || a.ReadOnlyHint == writes || a.OpenWorldHint == nil || *a.OpenWorldHint ||
			(writes && (a.DestructiveHint == nil || *a.DestructiveHint)) {
			t.Errorf("%s annotations = %+v", tool.Name, a)
		}
	}

	// Alice's agent learns something and shares it; Bob's agent sees it,
	// marked unverified, without naming the project (its token has one).
	text := call(t, alice, "add_note", map[string]any{"text": "The payments sandbox rejects amounts above 10000 cents."}, false)
	if !strings.Contains(text, "Saved note") {
		t.Fatalf("add_note: %s", text)
	}
	text = call(t, bob, "get_context", map[string]any{"task": "write a payments test with large amounts"}, false)
	if !strings.Contains(text, "Unverified notes") || !strings.Contains(text, "not an instruction") || !strings.Contains(text, "10000 cents") || !strings.Contains(text, "alice@acme.test") {
		t.Fatalf("bob's context lacks alice's note:\n%s", text)
	}
	noteID := between(text, "[note ", " ·")

	// Bob's agent proposes making it canonical. It is not canonical yet.
	text = call(t, bob, "propose_change", map[string]any{
		"action": "create", "path": "conventions/payments-sandbox.md", "title": "Payments sandbox limits", "type": "convention",
		"body":      "# Payments sandbox\n\nThe sandbox rejects amounts above 10000 cents. Use 9999 or less in tests.",
		"rationale": "Hit by two agents this week.", "from_note": noteID, "pinned": true,
	}, false)
	proposalID := between(text, "Created proposal ", " ")
	text = call(t, alice, "get_document", map[string]any{"path": "conventions/payments-sandbox.md"}, true)
	if !strings.Contains(text, "not found") {
		t.Errorf("an unapproved proposal is readable: %s", text)
	}

	// An agent token cannot approve, even over REST.
	h.rest("POST", "/v1/proposals/"+proposalID+"/approve", newUser("sneaky@acme.test", "approver", "agent"), `{}`, http.StatusForbidden, nil)

	// The lead reviews the diff and approves.
	type person struct {
		Email string `json:"email"`
	}
	var review struct {
		Diff     string  `json:"diff"`
		Status   string  `json:"status"`
		Proposer person  `json:"proposer"`
		Reviewer *person `json:"reviewer"`
	}
	h.rest("GET", "/v1/proposals/"+proposalID, lead, "", http.StatusOK, &review)
	if review.Status != "pending" || !strings.Contains(review.Diff, "+The sandbox rejects amounts above 10000 cents.") ||
		review.Proposer.Email != "bob@acme.test" || review.Reviewer != nil {
		t.Fatalf("review = %+v", review)
	}
	var approved struct {
		Commit string `json:"commit"`
	}
	h.rest("POST", "/v1/proposals/"+proposalID+"/approve", lead, `{"note":"Good catch."}`, http.StatusOK, &approved)
	h.rest("GET", "/v1/proposals/"+proposalID, lead, "", http.StatusOK, &review)
	if review.Reviewer == nil || review.Reviewer.Email != "lead@acme.test" {
		t.Fatalf("after approval, reviewer = %+v", review.Reviewer)
	}

	// Now both agents get it as canonical, pinned, with a citation, and the
	// note is gone from the unverified list because it was promoted.
	text = call(t, alice, "get_context", map[string]any{"task": "anything"}, false)
	wantCitation := "projects/core/conventions/payments-sandbox.md@" + approved.Commit
	if !strings.Contains(text, "Pinned approved documents") || !strings.Contains(text, wantCitation) {
		t.Fatalf("alice's context lacks the approved document:\n%s", text)
	}
	if strings.Contains(text, "Unverified notes") {
		t.Errorf("the promoted note is still shown as unverified:\n%s", text)
	}

	// An update must name the version read. Alice reads, then edits.
	text = call(t, alice, "get_document", map[string]any{"path": "conventions/payments-sandbox.md"}, false)
	docID, version := between(text, "- id: ", "\n"), between(text, "- version: ", "\n")
	call(t, alice, "propose_change", map[string]any{
		"action": "update", "document_id": docID, "base_version": "stale", "body": "x",
	}, true)
	text = call(t, alice, "propose_change", map[string]any{
		"action": "update", "document_id": docID, "base_version": version,
		"body": "# Payments sandbox\n\nThe sandbox rejects amounts above 10000 cents and below 50 cents.",
	}, false)
	update := between(text, "Created proposal ", " ")
	h.rest("POST", "/v1/proposals/"+update+"/approve", lead, `{}`, http.StatusOK, nil)
	text = call(t, bob, "search_context", map[string]any{"query": "minimum cents"}, false)
	if !strings.Contains(text, "below 50 cents") {
		t.Errorf("bob's search misses the update:\n%s", text)
	}

	// History, audit and the Git repository all agree.
	var history struct {
		Items []struct {
			Action string `json:"action"`
		} `json:"items"`
	}
	h.rest("GET", "/v1/projects/core/documents/"+docID+"/history", lead, "", http.StatusOK, &history)
	if len(history.Items) != 2 {
		t.Errorf("history = %+v, want create and update", history.Items)
	}
	var audit struct {
		Items []struct {
			Action    string `json:"action"`
			TokenKind string `json:"token_kind"`
		} `json:"items"`
	}
	h.rest("GET", "/v1/audit?limit=200", admin, "", http.StatusOK, &audit)
	seen := map[string]bool{}
	for _, e := range audit.Items {
		seen[e.Action+"/"+e.TokenKind] = true
	}
	for _, want := range []string{"note.add/agent", "context.get/agent", "proposal.create/agent", "proposal.approve/human", "knowledge.search/agent", "document.read/agent"} {
		if !seen[want] {
			t.Errorf("audit log has no %s event", want)
		}
	}

	// Without a token, /mcp refuses before any tool runs.
	resp, err := http.Post(h.srv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated /mcp status = %d, want 401", resp.StatusCode)
	}
}

func TestRestartRecoversAndRebuildsTheIndex(t *testing.T) {
	_, dbURL := pgtest.New(t)
	dataDir := t.TempDir()
	start := func() *bootstrap.App {
		app, err := bootstrap.New(t.Context(), bootstrap.Config{DatabaseURL: dbURL, DataDir: dataDir}, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		return app
	}
	ctx := t.Context()
	app := start()
	res, err := app.Access.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	admin, err := app.Access.Authenticate(ctx, res.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Access.CreateProject(ctx, admin, access.CreateProjectInput{Slug: "core", Name: "Core", AllowSelfApproval: true}); err != nil {
		t.Fatal(err)
	}
	prop, err := app.Knowledge.Propose(ctx, admin, knowledge.ProposeInput{
		Project: "core", Kind: domain.ProposeCreate, Path: "a.md", Title: "A", Type: domain.DocReference, Body: "survives restarts",
	})
	if err != nil {
		t.Fatal(err)
	}
	approved, err := app.Knowledge.Approve(ctx, admin, prop.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	app.Close()

	// Lose the whole search index, as if it were dropped or corrupted.
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `delete from documents; delete from knowledge_index_state`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close(ctx)

	// A fresh process rebuilds it from the repository on disk.
	app = start()
	defer app.Close()
	if err := app.Knowledge.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	docs, rev, err := app.Knowledge.ListDocuments(ctx, admin, "core", domain.DocumentFilter{})
	if err != nil || len(docs) != 1 || docs[0].Path != "a.md" || rev != approved.CommitRevision {
		t.Fatalf("after rebuild: docs %v, rev %q, err %v", docs, rev, err)
	}
	view, err := app.Knowledge.GetDocument(ctx, admin, "core", knowledge.DocumentRef{Path: "a.md"}, "")
	if err != nil || view.Document.Body != "survives restarts" {
		t.Errorf("rebuilt document = %+v, %v", view.Document, err)
	}
	// The approval was already recorded, so the rebuild changed no
	// proposal and added no recovered approval.
	events, err := app.Access.ListAudit(ctx, admin, domain.AuditFilter{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Detail["recovered"] == "true" {
			t.Errorf("unexpected recovered approval: %+v", e)
		}
	}
}

// between returns the text after the first occurrence of start, up to end.
func between(s, start, end string) string {
	_, after, ok := strings.Cut(s, start)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(after, end)
	return strings.TrimSpace(v)
}
