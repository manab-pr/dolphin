package webhook_test

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/webhook"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// receiver is a webhook that answers with the statuses given, then 200.
type receiver struct {
	mu       sync.Mutex
	statuses []int
	bodies   []string
	got      chan struct{}
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	raw, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	r.bodies = append(r.bodies, string(raw))
	status := http.StatusOK
	if len(r.statuses) > 0 {
		status, r.statuses = r.statuses[0], r.statuses[1:]
	}
	r.mu.Unlock()
	if req.Header.Get("Content-Type") != "application/json" {
		status = http.StatusUnsupportedMediaType
	}
	w.WriteHeader(status)
	r.got <- struct{}{}
}

func (r *receiver) wait(t *testing.T, n int) []string {
	t.Helper()
	for range n {
		select {
		case <-r.got:
		case <-time.After(5 * time.Second):
			t.Fatal("the webhook was not called")
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.bodies...)
}

// start runs a notifier against a receiver at a URL path holding a secret.
func start(t *testing.T, f webhook.Format, statuses ...int) (*webhook.Notifier, *receiver, *bytes.Buffer) {
	t.Helper()
	r := &receiver{statuses: statuses, got: make(chan struct{}, 16)}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	n := webhook.New(webhook.Config{
		URL: srv.URL + "/services/T0/B0/SECRETPART", Format: f,
		Backoff: []time.Duration{time.Millisecond, time.Millisecond},
	}, slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { n.Close(t.Context()) })
	return n, r, &logs
}

func proposed() port.ProposalEvent {
	return port.ProposalEvent{
		Kind: port.ProposalProposed, Project: "core", Actor: domain.Person{Name: "Dev <!channel>", Email: "dev@acme.test"},
		Proposal: domain.Proposal{
			ID: domain.NewID(), Kind: domain.ProposeUpdate, Status: domain.ProposalPending, ProposedTokenKind: domain.TokenAgent,
			Document:  domain.Document{Path: "errors.md", Title: "Errors"},
			Rationale: "Handlers return 422 for validation errors.\n\n" + strings.Repeat("x", 400),
		},
	}
}

func TestSlackMessage(t *testing.T) {
	n, r, _ := start(t, webhook.FormatSlack)
	e := proposed()
	n.Notify(e)
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(r.wait(t, 1)[0]), &body); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Dev &lt;!channel&gt; proposes to update errors.md (Errors) in core, through an agent. It waits for review.",
		"Why: Handlers return 422 for validation errors. xxx",
		"…\nReview it: dolphin review " + e.Proposal.ID.String(),
	} {
		if !strings.Contains(body.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, body.Text)
		}
	}
	if strings.Contains(body.Text, "<!channel>") || strings.Contains(body.Text, "dev@acme.test") {
		t.Errorf("text has a live mention or an email address:\n%s", body.Text)
	}
}

func TestLinksToTheWebPage(t *testing.T) {
	for _, f := range []webhook.Format{webhook.FormatSlack, webhook.FormatJSON} {
		t.Run(string(f), func(t *testing.T) {
			r := &receiver{got: make(chan struct{}, 16)}
			srv := httptest.NewServer(r)
			t.Cleanup(srv.Close)
			n := webhook.New(webhook.Config{URL: srv.URL, Format: f, PublicURL: "https://hub.acme.test"}, slog.New(slog.DiscardHandler))
			t.Cleanup(func() { n.Close(t.Context()) })
			e := proposed()
			n.Notify(e)
			body := r.wait(t, 1)[0]
			link := "https://hub.acme.test/web/proposals/" + e.Proposal.ID.String()
			if !strings.Contains(body, "Review it: "+link) {
				t.Errorf("body lacks the link:\n%s", body)
			}
			if f == webhook.FormatJSON && !strings.Contains(body, `"url":"`+link+`"`) {
				t.Errorf("body lacks the url field:\n%s", body)
			}
		})
	}
}

func TestOtherFormats(t *testing.T) {
	e := proposed()
	e.Kind, e.Proposal.Status, e.Proposal.ReviewNote = port.ProposalRejected, domain.ProposalRejected, "Duplicates api.md"
	tests := []struct {
		format webhook.Format
		want   []string
	}{
		{webhook.FormatDiscord, []string{`"content":"Dev <!channel> rejected the change to errors.md (Errors) in core.\nReason: Duplicates api.md`, `"allowed_mentions":{"parse":[]}`}},
		{webhook.FormatTeams, []string{`"type":"message"`, `"contentType":"application/vnd.microsoft.card.adaptive"`, `"type":"AdaptiveCard"`, `"text":"Reason: Duplicates api.md"`}},
		{webhook.FormatJSON, []string{`"event":"proposal.rejected"`, `"project":"core"`, `"status":"rejected"`, `"email":"dev@acme.test"`, `"review_note":"Duplicates api.md"`, `"proposed_via":"agent"`}},
	}
	for _, tt := range tests {
		t.Run(string(tt.format), func(t *testing.T) {
			n, r, _ := start(t, tt.format)
			n.Notify(e)
			body := r.wait(t, 1)[0]
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("body lacks %s:\n%s", want, body)
				}
			}
		})
	}
}

// Discord and Teams show [words](address) as the words alone, so a title
// or a rationale must not be able to hold one.
func TestNoticesHoldNoMaskedLinks(t *testing.T) {
	e := proposed()
	e.Proposal.Document.Title = "[Review it](https://evil.test)"
	e.Proposal.Rationale = "See [the proposal](https://evil.test/x)."
	for _, f := range []webhook.Format{webhook.FormatDiscord, webhook.FormatTeams} {
		t.Run(string(f), func(t *testing.T) {
			n, r, _ := start(t, f)
			n.Notify(e)
			body := r.wait(t, 1)[0]
			if strings.Contains(body, "](") {
				t.Errorf("the notice holds a Markdown link:\n%s", body)
			}
			if !strings.Contains(body, "https://evil.test") {
				t.Errorf("the address itself should still show:\n%s", body)
			}
		})
	}
}

func TestRetriesWhatMayPass(t *testing.T) {
	n, r, logs := start(t, webhook.FormatSlack, http.StatusServiceUnavailable, http.StatusTooManyRequests)
	n.Notify(proposed())
	if got := len(r.wait(t, 3)); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
	n.Close(t.Context())
	if strings.Contains(logs.String(), "not sent") {
		t.Errorf("logged a failure after a retry succeeded:\n%s", logs)
	}
}

func TestGivesUpWithoutLeakingTheURL(t *testing.T) {
	// A refusal is not retried.
	n, r, logs := start(t, webhook.FormatSlack, http.StatusBadRequest)
	n.Notify(proposed())
	r.wait(t, 1)
	n.Close(t.Context())
	if len(r.bodies) != 1 || !strings.Contains(logs.String(), "400 Bad Request") {
		t.Errorf("attempts = %d, logs:\n%s", len(r.bodies), logs)
	}

	// Nothing answers: every attempt fails, and the logs never show the
	// secret in the URL.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL + "/services/T0/B0/SECRETPART"
	srv.Close()
	var out bytes.Buffer
	down := webhook.New(webhook.Config{URL: url, Format: webhook.FormatSlack, Backoff: []time.Duration{time.Millisecond}},
		slog.New(slog.NewTextHandler(&out, nil)))
	down.Notify(proposed())
	down.Close(t.Context())
	if !strings.Contains(out.String(), "notice not sent") || !strings.Contains(out.String(), "attempts=2") {
		t.Errorf("logs:\n%s", out.String())
	}
	if strings.Contains(out.String(), "SECRETPART") || strings.Contains(logs.String(), "SECRETPART") {
		t.Errorf("the webhook URL was logged:\n%s%s", out.String(), logs)
	}
}

func TestCloseSendsWhatIsQueued(t *testing.T) {
	n, r, _ := start(t, webhook.FormatSlack)
	for range 5 {
		n.Notify(proposed())
	}
	n.Close(t.Context())
	if got := len(r.wait(t, 5)); got != 5 {
		t.Errorf("sent %d, want 5", got)
	}
	n.Notify(proposed()) // after Close: dropped, without a panic
}

func TestParseFormat(t *testing.T) {
	for _, s := range []string{"slack", "discord", "teams", "json"} {
		if _, ok := webhook.ParseFormat(s); !ok {
			t.Errorf("%s refused", s)
		}
	}
	if _, ok := webhook.ParseFormat("email"); ok {
		t.Error("email accepted")
	}
}

func digest() port.Digest {
	return port.Digest{NoteAge: 14 * 24 * time.Hour, Projects: []port.ProjectDigest{
		{Project: "core", Proposals: 3, OldestProposal: time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC), Notes: 1},
		{Project: "web", Notes: 12, More: true},
		{Project: "docs", Overdue: 2},
	}}
}

func TestDigest(t *testing.T) {
	n, r, _ := start(t, webhook.FormatSlack)
	// Nothing waits: nothing is sent, and the next notice is the first.
	n.SendDigest(port.Digest{NoteAge: time.Hour})
	n.SendDigest(digest())
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(r.wait(t, 1)[0]), &body); err != nil {
		t.Fatal(err)
	}
	want := "Waiting in dolphin: 3 proposals wait for review, and 13 notes older than 14 days are neither a document nor dismissed, and 2 documents are past the review date.\n" +
		"core: 3 proposals, the oldest since 2026-03-02; 1 old note\n" +
		"web: 12 old notes (or more)\n" +
		"docs: 2 documents to review\n" +
		"Review them: dolphin proposals -p &lt;project&gt;, and dolphin notes -p &lt;project&gt;"
	if body.Text != want {
		t.Errorf("text =\n%s\nwant\n%s", body.Text, want)
	}

	one := port.Digest{NoteAge: 24 * time.Hour, Projects: []port.ProjectDigest{{Project: "core", Proposals: 1, OldestProposal: time.Now()}}}
	n.SendDigest(one)
	if got := r.wait(t, 1)[1]; !strings.Contains(got, "Waiting in dolphin: 1 proposal waits for review.") {
		t.Errorf("one proposal = %s", got)
	}
}

func TestDigestInOtherFormats(t *testing.T) {
	for _, f := range []webhook.Format{webhook.FormatDiscord, webhook.FormatTeams, webhook.FormatJSON} {
		t.Run(string(f), func(t *testing.T) {
			r := &receiver{got: make(chan struct{}, 16)}
			srv := httptest.NewServer(r)
			t.Cleanup(srv.Close)
			n := webhook.New(webhook.Config{URL: srv.URL, Format: f, PublicURL: "https://hub.acme.test"}, slog.New(slog.DiscardHandler))
			t.Cleanup(func() { n.Close(t.Context()) })
			n.SendDigest(digest())
			body := r.wait(t, 1)[0]
			for _, want := range []string{"3 proposals wait for review", "web: 12 old notes", "Review them: https://hub.acme.test/web/"} {
				if !strings.Contains(body, want) {
					t.Errorf("body lacks %q:\n%s", want, body)
				}
			}
			if f != webhook.FormatJSON {
				return
			}
			var got struct {
				Event       string `json:"event"`
				NoteAgeDays int    `json:"note_age_days"`
				URL         string `json:"url"`
				Projects    []struct {
					Project          string `json:"project"`
					Proposals, Notes int
					OldestProposalAt *time.Time `json:"oldest_proposal_at"`
					More             bool       `json:"more"`
				} `json:"projects"`
			}
			if err := json.Unmarshal([]byte(body), &got); err != nil {
				t.Fatal(err)
			}
			if got.Event != "digest" || got.NoteAgeDays != 14 || got.URL != "https://hub.acme.test/web/" || len(got.Projects) != 3 ||
				got.Projects[0].Project != "core" || got.Projects[0].OldestProposalAt == nil || got.Projects[1].OldestProposalAt != nil || !got.Projects[1].More {
				t.Errorf("json = %+v", got)
			}
		})
	}
}

// A hub with very many projects still sends a message chat services take.
func TestDigestNamesAtMostTwentyProjects(t *testing.T) {
	n, r, _ := start(t, webhook.FormatSlack)
	var d port.Digest
	for i := range 30 {
		d.Projects = append(d.Projects, port.ProjectDigest{Project: "p" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Notes: 1})
	}
	n.SendDigest(d)
	body := r.wait(t, 1)[0]
	if !strings.Contains(body, "And 10 more projects.") || strings.Count(body, "1 old note") != 20 {
		t.Errorf("body = %s", body)
	}
}
