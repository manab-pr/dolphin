package main

import (
	"bytes"
	"cmp"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

// fakeHub answers like the hub and records what the CLI sent.
type fakeHub struct {
	t        *testing.T
	requests []string
	bodies   []string
	// meKind is the kind of the caller's token; empty means human.
	meKind string
	tokens []dto.Token
	// projects are the caller's; notReady makes /readyz fail.
	projects []dto.Project
	notReady bool
	// pinned and omitted are what "core" gives as context.
	pinned  []dto.Pinned
	omitted []dto.Omitted
	// docs and notes are those of the project "core".
	docs  []dto.Document
	notes []dto.Note
}

func (h *fakeHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	h.requests = append(h.requests, r.Method+" "+r.URL.RequestURI())
	h.bodies = append(h.bodies, string(raw))
	switch r.URL.Path {
	case "/healthz", "/readyz":
		if r.URL.Path == "/readyz" && h.notReady {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.MarshalWrite(w, dto.Status{Status: "ok"})
		return
	}
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.MarshalWrite(w, dto.Error{Error: dto.ErrorDetail{Code: dto.CodeUnauthenticated, Message: "unauthenticated"}})
		return
	}
	var out any
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/projects/core/proposals":
		var req dto.ProposeRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.t.Errorf("proposal body: %v", err)
		}
		out = dto.Proposal{ID: "p1", Action: req.Action, Document: dto.Document{Path: req.Path}}
	case "GET /v1/proposals/p1":
		decided := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		out = dto.ProposalView{
			Proposal: dto.Proposal{ID: "p1", Action: "create", Status: "approved", Project: "core", ProposedVia: "agent",
				Document: dto.Document{Path: "errors.md"}, DecidedAt: &decided},
			Proposer: dto.Person{Name: "Dev", Email: "dev@acme.test"},
			Reviewer: &dto.Person{Name: "Lead", Email: "lead@acme.test"},
			Diff:     "+hello\n",
		}
	case "POST /v1/users":
		var req dto.CreateUserRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.t.Errorf("user body: %v", err)
		}
		out = dto.User{ID: "u1", Email: req.Email, Name: req.Name}
	case "PUT /v1/projects/core/members/u1":
		var req dto.SetMemberRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.t.Errorf("member body: %v", err)
		}
		out = dto.Member{UserID: "u1", Role: req.Role}
	case "GET /v1/projects/core/documents/errors.md":
		out = dto.DocumentView{Document: dto.Document{ID: "d1", Path: "errors.md", Body: "# Errors\n\n- wrap them"}}
	case "GET /v1/projects/core/documents/evil.md":
		out = dto.DocumentView{Document: dto.Document{ID: "d2", Path: "evil.md", Body: "shown\x1b[1A\x1b[2Khidden\r\n"}}
	case "GET /v1/projects/core/documents":
		out = dto.DocumentList{Items: h.docs}
	case "GET /v1/projects/core/proposals":
		out = dto.List[dto.Proposal]{}
	case "GET /v1/projects/core/notes":
		out = dto.List[dto.Note]{Items: h.notes}
	case "POST /v1/projects/core/notes":
		var req dto.AddNoteRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.t.Errorf("note body: %v", err)
		}
		h.notes = append(h.notes, dto.Note{ID: "n" + strconv.Itoa(len(h.notes)+1), Text: req.Text, Tags: req.Tags})
		out = h.notes[len(h.notes)-1]
	case "POST /v1/projects/core/context":
		out = dto.Context{Project: "core", Pinned: h.pinned, Omitted: h.omitted}
	case "GET /v1/me":
		out = dto.Me{User: dto.User{ID: "u0", Name: "Ada", Email: "ada@acme.test"},
			Token: dto.MeToken{ID: "login", Kind: cmp.Or(h.meKind, "human"), Label: "laptop"}}
	case "GET /v1/projects":
		out = dto.List[dto.Project]{Items: h.projects}
	case "GET /v1/tokens":
		out = dto.List[dto.Token]{Items: h.tokens}
	case "POST /v1/tokens":
		var req dto.IssueTokenRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.t.Errorf("token body: %v", err)
		}
		n := strconv.Itoa(len(h.tokens) + 1)
		tok := dto.Token{ID: "t" + n, Kind: req.Kind, Label: req.Label}
		h.tokens = append(h.tokens, tok)
		w.WriteHeader(http.StatusCreated)
		tok.Secret = "dph_secret" + n
		out = tok
	case "DELETE /v1/projects/old":
		out = dto.DeletedProject{Project: dto.Project{Slug: "old", Name: "Old docs"}, Documents: 3}
	case "POST /v1/proposals/p1/reject":
		w.WriteHeader(http.StatusConflict)
		out = dto.Error{Error: dto.ErrorDetail{Code: dto.CodeConflict, Message: "proposal p1 is approved, not pending"}}
	default:
		if id, ok := strings.CutPrefix(r.URL.Path, "/v1/tokens/"); ok && r.Method == "DELETE" {
			for i := range h.tokens {
				if h.tokens[i].ID == id {
					h.tokens[i].RevokedAt = new(time.Now())
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
		}
		w.WriteHeader(http.StatusNotFound)
		out = dto.Error{Error: dto.ErrorDetail{Code: dto.CodeNotFound, Message: "no route"}}
	}
	_ = json.MarshalWrite(w, out)
}

// run executes the CLI against the fake hub.
func run(t *testing.T, hub *fakeHub, env map[string]string, args ...string) (string, error) {
	t.Helper()
	return runWith(t, hub, env, nil, args...)
}

// runWith is run with a fake machine for connect; nil means the real one.
func runWith(t *testing.T, hub *fakeHub, env map[string]string, sys *system, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	// Never the real ~/.dolphin: it may hold a login.
	home := t.TempDir()
	getenv := func(k string) string {
		switch {
		case k == "DOLPHIN_URL":
			return srv.URL
		case k == "DOLPHIN_HOME" && env["DOLPHIN_HOME"] == "":
			return home
		}
		return env[k]
	}
	var out bytes.Buffer
	if sys == nil {
		sys = osSystem(getenv)
	}
	cmd, a := newRoot(getenv, sys)
	t.Cleanup(a.close)
	cmd.SetIn(strings.NewReader("")) // never the terminal running the tests
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestPushSendsAProposal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "Errors.md")
	if err := os.WriteFile(file, []byte("# Errors\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hub := &fakeHub{t: t}
	env := map[string]string{"DOLPHIN_TOKEN": "tok", "DOLPHIN_PROJECT": "core"}
	// Flags may come before or after the file.
	out, err := run(t, hub, env, "push", "--title", "Errors", file, "--type", "convention", "--tags", "go,errors", "--pin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Proposal p1 created (create errors.md)") {
		t.Errorf("output = %q", out)
	}
	var sent dto.ProposeRequest
	if err := json.Unmarshal([]byte(hub.bodies[0]), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Action != "create" || sent.Path != "errors.md" || sent.Title != "Errors" || sent.Type != "convention" ||
		strings.Join(sent.Tags, ",") != "go,errors" || sent.Pinned == nil || !*sent.Pinned || sent.Body != "# Errors\n" {
		t.Errorf("sent = %+v", sent)
	}
}

func TestReviewShowsPeople(t *testing.T) {
	out, err := run(t, &fakeHub{t: t}, map[string]string{"DOLPHIN_TOKEN": "tok"}, "review", "p1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"proposed by: Dev <dev@acme.test> via agent token", "approved by: Lead <lead@acme.test>", "+hello"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		args []string
		want string
	}{
		{"no token", nil, []string{"docs", "-p", "core"}, "no token for this hub; run dolphin login"},
		{"no project", map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"docs"}, "give --project or set DOLPHIN_PROJECT"},
		{"bad status", map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"proposals", "-p", "core", "--status", "open"}, "--status must be one of"},
		{"reject needs a reason", map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"reject", "p1"}, `"reason" not set`},
		{"hub error", map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"reject", "p1", "--reason", "x"}, "proposal p1 is approved, not pending (conflict)"},
		{"bad token", map[string]string{"DOLPHIN_TOKEN": "nope"}, []string{"whoami"}, "unauthenticated (unauthenticated)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := run(t, &fakeHub{t: t}, tt.env, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestHelpNeverShowsTheToken(t *testing.T) {
	out, err := run(t, &fakeHub{t: t}, map[string]string{"DOLPHIN_TOKEN": "supersecret"}, "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "supersecret") {
		t.Error("help printed the token")
	}
}

func TestAdminCommands(t *testing.T) {
	hub := &fakeHub{t: t}
	env := map[string]string{"DOLPHIN_TOKEN": "tok"}
	out, err := run(t, hub, env, "users", "add", "--email", "alice@acme.test", "--name", "Alice")
	if err != nil || !strings.Contains(out, "Added Alice <alice@acme.test> as user u1.") {
		t.Fatalf("users add = %q, %v", out, err)
	}
	out, err = run(t, hub, env, "project", "add-member", "u1", "--role", "contributor", "-p", "core")
	if err != nil || !strings.Contains(out, "User u1 is now contributor in core.") {
		t.Fatalf("add-member = %q, %v", out, err)
	}
	if hub.bodies[0] != `{"email":"alice@acme.test","name":"Alice"}` || hub.bodies[1] != `{"role":"contributor"}` {
		t.Errorf("bodies = %q", hub.bodies)
	}
}

func TestHubTextCannotControlTheTerminal(t *testing.T) {
	hub := &fakeHub{t: t}
	out, err := run(t, hub, map[string]string{"DOLPHIN_TOKEN": "tok", "DOLPHIN_PROJECT": "core"}, "doc", "evil.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "\x1b") || !strings.Contains(out, "shown\uFFFD[1A\uFFFD[2Khidden") {
		t.Errorf("doc = %q", out)
	}
}

func TestProjectDeleteNeedsConfirmation(t *testing.T) {
	hub := &fakeHub{t: t}
	env := map[string]string{"DOLPHIN_TOKEN": "tok"}

	// Without a terminal to ask on, it needs --confirm.
	_, err := run(t, hub, env, "project", "delete", "old")
	if err == nil || !strings.Contains(err.Error(), "--confirm old") {
		t.Errorf("without --confirm: %v", err)
	}
	_, err = run(t, hub, env, "project", "delete", "old", "--confirm", "other")
	if err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Errorf("with the wrong slug: %v", err)
	}
	if len(hub.requests) != 0 {
		t.Fatalf("requests before confirming = %q", hub.requests)
	}

	out, err := run(t, hub, env, "project", "delete", "old", "--confirm", "old")
	if err != nil || !strings.Contains(out, "Deleted project old (Old docs) and its 3 documents.") {
		t.Errorf("delete = %q, %v", out, err)
	}
	if len(hub.requests) != 1 || hub.requests[0] != "DELETE /v1/projects/old" {
		t.Errorf("requests = %q", hub.requests)
	}
}

func TestDocBodyEndsWithANewline(t *testing.T) {
	out, err := run(t, &fakeHub{t: t}, map[string]string{"DOLPHIN_TOKEN": "tok", "DOLPHIN_PROJECT": "core"}, "doc", "errors.md", "--body")
	if err != nil {
		t.Fatal(err)
	}
	if out != "# Errors\n\n- wrap them\n" {
		t.Errorf("output = %q, want the body alone, ending in a newline", out)
	}
}
