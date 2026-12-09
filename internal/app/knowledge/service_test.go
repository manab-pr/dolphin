package knowledge_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/gitstore"
	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(time.Second)
	return c.now
}

// flakyProposals fails the next DecideProposal when armed, to simulate the
// hub stopping between committing an approval and recording it.
type flakyProposals struct {
	port.ProposalRepo
	mu    sync.Mutex
	armed bool
}

func (f *flakyProposals) DecideProposal(ctx context.Context, id domain.ID, d domain.ProposalDecision) error {
	f.mu.Lock()
	armed := f.armed
	f.armed = false
	f.mu.Unlock()
	if armed {
		return errors.New("database went away")
	}
	return f.ProposalRepo.DecideProposal(ctx, id, d)
}

type env struct {
	t         *testing.T
	store     *memory.Store
	git       *gitstore.Store
	proposals *flakyProposals
	access    *access.Service
	knowledge *knowledge.Service
	notes     *note.Service
	admin     domain.Principal
	// approver and lead are humans with the approver role in "core"; dev
	// is a contributor using an agent token.
	approver, lead, dev domain.Principal
	clock               *clock
	// changes counts calls to the services' Changed hooks.
	changes int
	// events are the notices the knowledge service sent.
	events []port.ProposalEvent
}

// recorder is a port.Notifier that keeps what it is told.
type recorder struct{ e *env }

func (r recorder) Notify(ev port.ProposalEvent) { r.e.events = append(r.e.events, ev) }

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := t.Context()
	store := memory.NewStore()
	git, err := gitstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clk := &clock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	acc := access.NewService(access.Deps{
		Tx: store, Orgs: store, Users: store, Projects: store, Members: store, Tokens: store, Invites: store, Audit: store, Clock: clk,
	})
	proposals := &flakyProposals{ProposalRepo: store}
	e := &env{
		t: t, store: store, git: git, proposals: proposals, access: acc, clock: clk,
	}
	e.knowledge = knowledge.NewService(knowledge.Deps{
		Tx: store, Access: acc, Orgs: store, Users: store, Projects: store, Store: git, Index: store,
		Proposals: proposals, Notes: store, Flags: store, Locker: locallock.New(), Clock: clk, Logger: slog.New(slog.DiscardHandler),
		Changed: func() { e.changes++ }, Notifier: recorder{e},
	})
	e.notes = note.NewService(note.Deps{Tx: store, Access: acc, Notes: store, Clock: clk, Changed: func() { e.changes++ }})
	res, err := acc.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "root@acme.test", Name: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	e.admin = e.auth(res.Secret)
	if _, err := acc.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "core", Name: "Core"}); err != nil {
		t.Fatal(err)
	}
	e.approver = e.member("approver@acme.test", domain.TokenHuman, domain.RoleApprover)
	e.lead = e.member("lead@acme.test", domain.TokenHuman, domain.RoleApprover)
	e.dev = e.member("dev@acme.test", domain.TokenAgent, domain.RoleContributor)
	return e
}

func (e *env) auth(secret string) domain.Principal {
	e.t.Helper()
	p, err := e.access.Authenticate(e.t.Context(), secret)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) member(email string, kind domain.TokenKind, role domain.Role) domain.Principal {
	e.t.Helper()
	ctx := e.t.Context()
	user, err := e.access.CreateUser(ctx, e.admin, access.CreateUserInput{Email: email, Name: strings.Split(email, "@")[0]})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.access.SetMember(ctx, e.admin, "core", user.ID, role); err != nil {
		e.t.Fatal(err)
	}
	_, secret, err := e.access.IssueToken(ctx, e.admin, access.IssueTokenInput{UserID: user.ID, Kind: kind, Label: email})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.auth(secret)
}

func (e *env) propose(p domain.Principal, in knowledge.ProposeInput) domain.Proposal {
	e.t.Helper()
	in.Project = "core"
	prop, err := e.knowledge.Propose(e.t.Context(), p, in)
	if err != nil {
		e.t.Fatalf("propose: %v", err)
	}
	return prop
}

func (e *env) approve(prop domain.Proposal) domain.Proposal {
	e.t.Helper()
	approved, err := e.knowledge.Approve(e.t.Context(), e.approver, prop.ID, "")
	if err != nil {
		e.t.Fatalf("approve: %v", err)
	}
	return approved
}

func (e *env) get(id domain.ID) knowledge.DocumentView {
	e.t.Helper()
	view, err := e.knowledge.GetDocument(e.t.Context(), e.dev, "core", knowledge.DocumentRef{ID: &id}, "")
	if err != nil {
		e.t.Fatalf("get document: %v", err)
	}
	return view
}

func createInput(path, title, body string) knowledge.ProposeInput {
	return knowledge.ProposeInput{Kind: domain.ProposeCreate, Path: path, Title: title, Type: domain.DocDecision, Body: body}
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Errorf("error = %v, want %v", err, target)
	}
}

func TestProposeApproveRead(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()

	prop := e.propose(e.dev, createInput("decisions/auth.md", "Use bearer tokens", "# Auth\n\nAgents send bearer tokens."))
	if prop.Status != domain.ProposalPending || prop.Document.Owner != "dev@acme.test" {
		t.Errorf("proposal = %+v, want pending and owned by its proposer", prop)
	}
	// Nothing is canonical until approved.
	_, err := e.knowledge.GetDocument(ctx, e.dev, "core", knowledge.DocumentRef{ID: &prop.Document.ID}, "")
	wantErr(t, err, domain.ErrNotFound)

	approved := e.approve(prop)
	if approved.Status != domain.ProposalApproved || approved.CommitRevision == "" {
		t.Fatalf("approved = %+v", approved)
	}
	view := e.get(prop.Document.ID)
	if view.Revision != approved.CommitRevision || view.Document.Title != "Use bearer tokens" || view.Document.Version == "" {
		t.Errorf("view = %+v, want the approved document at the approval commit", view)
	}

	// The review shows who proposed and who approved, by name and email.
	pv, err := e.knowledge.GetProposal(ctx, e.lead, prop.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Proposer != (domain.Person{Name: "dev", Email: "dev@acme.test"}) ||
		pv.Reviewer == nil || *pv.Reviewer != (domain.Person{Name: "approver", Email: "approver@acme.test"}) {
		t.Errorf("proposer %+v, reviewer %+v", pv.Proposer, pv.Reviewer)
	}

	// The Git history records who proposed and who approved.
	log, err := e.git.Log(ctx, e.admin.OrgID, "")
	if err != nil || len(log) != 1 {
		t.Fatalf("log = %v, %v", log, err)
	}
	if log[0].Author.Email != "dev@acme.test" || log[0].Committer.Email != "approver@acme.test" {
		t.Errorf("commit author %v, committer %v", log[0].Author, log[0].Committer)
	}

	// Update against the version read, then delete.
	upd := e.propose(e.dev, knowledge.ProposeInput{
		Kind: domain.ProposeUpdate, DocumentID: &prop.Document.ID, BaseVersion: view.Document.Version,
		Body: "# Auth\n\nAgents send bearer tokens. Tokens expire.", Rationale: "add expiry",
	})
	if upd.Document.Title != "Use bearer tokens" {
		t.Errorf("update lost the title: %+v", upd.Document)
	}
	e.approve(upd)
	v2 := e.get(prop.Document.ID)
	if !strings.Contains(v2.Document.Body, "Tokens expire.") || v2.Document.Version == view.Document.Version {
		t.Errorf("after update: %+v", v2.Document)
	}

	// The old version is still readable at its revision.
	old, err := e.knowledge.GetDocument(ctx, e.dev, "core", knowledge.DocumentRef{ID: &prop.Document.ID}, view.Revision)
	if err != nil || strings.Contains(old.Document.Body, "Tokens expire.") {
		t.Errorf("old version = %+v, %v", old.Document, err)
	}

	del := e.propose(e.dev, knowledge.ProposeInput{Kind: domain.ProposeDelete, DocumentID: &prop.Document.ID, BaseVersion: v2.Document.Version})
	e.approve(del)
	_, err = e.knowledge.GetDocument(ctx, e.dev, "core", knowledge.DocumentRef{ID: &prop.Document.ID}, "")
	wantErr(t, err, domain.ErrNotFound)

	history, err := e.knowledge.History(ctx, e.dev, "core", prop.Document.ID)
	if err != nil || len(history) != 3 {
		t.Fatalf("history = %v, %v", history, err)
	}
	if history[0].Kind != domain.ProposeCreate || history[2].Kind != domain.ProposeDelete {
		t.Errorf("history kinds = %s ... %s", history[0].Kind, history[2].Kind)
	}
}

func TestStaleProposalsAreRefused(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	doc := e.approve(e.propose(e.dev, createInput("a.md", "A", "one"))).Document
	v1 := e.get(doc.ID).Document.Version

	// Two people edit the same version.
	first := e.propose(e.dev, knowledge.ProposeInput{Kind: domain.ProposeUpdate, DocumentID: &doc.ID, BaseVersion: v1, Body: "two"})
	second := e.propose(e.lead, knowledge.ProposeInput{Kind: domain.ProposeUpdate, DocumentID: &doc.ID, BaseVersion: v1, Body: "three"})
	e.approve(first)

	// The second would silently undo the first, so approval refuses it.
	_, err := e.knowledge.Approve(ctx, e.approver, second.ID, "")
	wantErr(t, err, domain.ErrConflict)
	if got := e.get(doc.ID).Document.Body; got != "two" {
		t.Errorf("body = %q, want the first edit kept", got)
	}
	// Proposing against an old version is refused straight away.
	_, err = e.knowledge.Propose(ctx, e.dev, knowledge.ProposeInput{Project: "core", Kind: domain.ProposeUpdate, DocumentID: &doc.ID, BaseVersion: v1, Body: "four"})
	wantErr(t, err, domain.ErrConflict)

	// Two creates at the same path: the second fails on approval.
	c1 := e.propose(e.dev, createInput("b.md", "B", "b"))
	c2 := e.propose(e.dev, createInput("b.md", "B again", "b2"))
	e.approve(c1)
	_, err = e.knowledge.Approve(ctx, e.approver, c2.ID, "")
	wantErr(t, err, domain.ErrConflict)
	// And proposing at a taken path is refused straight away.
	_, err = e.knowledge.Propose(ctx, e.dev, knowledge.ProposeInput{Project: "core", Kind: domain.ProposeCreate, Path: "b.md", Title: "B", Type: domain.DocDecision, Body: "x"})
	wantErr(t, err, domain.ErrConflict)
}

func TestRename(t *testing.T) {
	e := newEnv(t)
	doc := e.approve(e.propose(e.dev, createInput("old/name.md", "Doc", "body"))).Document
	cur := e.get(doc.ID).Document
	e.approve(e.propose(e.dev, knowledge.ProposeInput{Kind: domain.ProposeUpdate, DocumentID: &doc.ID, BaseVersion: cur.Version, Path: "new/name.md"}))

	moved := e.get(doc.ID).Document
	if moved.Path != "new/name.md" || moved.Body != "body" {
		t.Errorf("moved = %+v", moved)
	}
	docs, err := e.git.Documents(t.Context(), e.admin.OrgID, e.get(doc.ID).Revision)
	if err != nil || len(docs) != 1 || docs[0].Path != "new/name.md" {
		t.Errorf("repository holds %v, %v; want only the new path", docs, err)
	}
}

func TestReviewBy(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	in := createInput("runbooks/deploy.md", "Deploy", "body")
	in.ReviewBy = "2027-01-31"
	doc := e.approve(e.propose(e.dev, in)).Document
	// It is written to the knowledge history and read back from it.
	cur := e.get(doc.ID).Document
	if cur.ReviewBy != "2027-01-31" {
		t.Fatalf("review by = %q, want 2027-01-31", cur.ReviewBy)
	}
	update := func(by, body string) domain.Document {
		t.Helper()
		cur := e.get(doc.ID).Document
		e.approve(e.propose(e.dev, knowledge.ProposeInput{
			Kind: domain.ProposeUpdate, DocumentID: &doc.ID, BaseVersion: cur.Version, ReviewBy: by, Body: body,
		}))
		return e.get(doc.ID).Document
	}
	// A change that does not name the day keeps it; a new day alone is a change; "none" removes it.
	if got := update("", "new body"); got.ReviewBy != "2027-01-31" || got.Body != "new body" {
		t.Errorf("after a change of the text: %+v", got)
	}
	if got := update("2027-06-30", ""); got.ReviewBy != "2027-06-30" || got.Version == cur.Version {
		t.Errorf("after a new day: %+v", got)
	}
	if got := update(knowledge.NoReviewBy, ""); got.ReviewBy != "" {
		t.Errorf("after removing the day: %q", got.ReviewBy)
	}
	for _, bad := range []string{"next month", "2027-13-01", "31-01-2027", "2027-01-31T00:00:00Z"} {
		in := createInput("x.md", "X", "x")
		in.Project, in.ReviewBy = "core", bad
		_, err := e.knowledge.Propose(ctx, e.dev, in)
		wantErr(t, err, domain.ErrInvalid)
	}

	// The digest counts the documents past their day.
	update(e.clock.now.Add(-48*time.Hour).UTC().Format(time.DateOnly), "")
	d, err := e.knowledge.PendingDigest(ctx, time.Hour)
	if err != nil || len(d.Projects) != 1 || d.Projects[0].Overdue != 1 || d.Projects[0].Proposals != 0 {
		t.Errorf("digest = %+v, %v; want one document past its day", d, err)
	}
	update(e.clock.now.Add(48*time.Hour).UTC().Format(time.DateOnly), "")
	if d, err := e.knowledge.PendingDigest(ctx, time.Hour); err != nil || len(d.Projects) != 0 {
		t.Errorf("digest with the day ahead = %+v, %v", d, err)
	}
}

func TestProposalValidation(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	doc := e.approve(e.propose(e.dev, createInput("a.md", "A", "body"))).Document
	v := e.get(doc.ID).Document.Version
	cases := map[string]knowledge.ProposeInput{
		"bad path":             createInput("../a.md", "A", "x"),
		"not markdown":         createInput("a.txt", "A", "x"),
		"empty body":           createInput("c.md", "A", " "),
		"missing title":        createInput("c.md", "", "x"),
		"bad type":             {Kind: domain.ProposeCreate, Path: "c.md", Title: "C", Type: "essay", Body: "x"},
		"bad kind":             {Kind: "merge", Path: "c.md", Title: "C", Type: domain.DocDecision, Body: "x"},
		"create with id":       {Kind: domain.ProposeCreate, DocumentID: &doc.ID, Path: "c.md", Title: "C", Type: domain.DocDecision, Body: "x"},
		"update without base":  {Kind: domain.ProposeUpdate, DocumentID: &doc.ID, Body: "x"},
		"update changes none":  {Kind: domain.ProposeUpdate, DocumentID: &doc.ID, BaseVersion: v, Body: "body"},
		"multi-line title":     createInput("c.md", "A\nB", "x"),
		"too long rationale":   {Kind: domain.ProposeCreate, Path: "c.md", Title: "C", Type: domain.DocDecision, Body: "x", Rationale: strings.Repeat("r", domain.MaxRationaleLen+1)},
		"bad tag":              {Kind: domain.ProposeCreate, Path: "c.md", Title: "C", Type: domain.DocDecision, Body: "x", Tags: []string{"Not OK"}},
		"title way too long":   createInput("c.md", strings.Repeat("t", 201), "x"),
		"body way too long":    createInput("c.md", "C", strings.Repeat("b", domain.MaxDocBodyLen+1)),
		"git dir":              createInput(".git/hooks.md", "C", "x"),
		"absolute path":        createInput("/etc/passwd.md", "C", "x"),
		"upper-case path part": createInput("Docs/a.md", "C", "x"),
	}
	for name, in := range cases {
		in.Project = "core"
		_, err := e.knowledge.Propose(ctx, e.dev, in)
		wantErr(t, err, domain.ErrInvalid)
		if !errors.Is(err, domain.ErrInvalid) {
			t.Logf("case %q", name)
		}
	}
	missing := domain.NewID()
	_, err := e.knowledge.Propose(ctx, e.dev, knowledge.ProposeInput{Project: "core", Kind: domain.ProposeUpdate, DocumentID: &missing, BaseVersion: "x", Body: "y"})
	wantErr(t, err, domain.ErrNotFound)
}

func TestWhoMayDoWhat(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	reader := e.member("reader@acme.test", domain.TokenHuman, domain.RoleReader)

	// Readers cannot propose.
	_, err := e.knowledge.Propose(ctx, reader, knowledge.ProposeInput{Project: "core", Kind: domain.ProposeCreate, Path: "a.md", Title: "A", Type: domain.DocDecision, Body: "x"})
	wantErr(t, err, domain.ErrForbidden)

	prop := e.propose(e.dev, createInput("a.md", "A", "x"))

	// An agent token cannot approve, even one held by an approver.
	_, secret, err := e.access.IssueToken(ctx, e.approver, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "approver's agent"})
	if err != nil {
		t.Fatal(err)
	}
	approversAgent := e.auth(secret)
	_, err = e.knowledge.Approve(ctx, approversAgent, prop.ID, "")
	wantErr(t, err, domain.ErrForbidden)
	_, err = e.knowledge.Reject(ctx, approversAgent, prop.ID, "no")
	wantErr(t, err, domain.ErrForbidden)

	// A contributor and a reader cannot approve.
	_, err = e.knowledge.Approve(ctx, reader, prop.ID, "")
	wantErr(t, err, domain.ErrForbidden)

	// An approver cannot approve their own proposal...
	own := e.propose(e.lead, createInput("b.md", "B", "x"))
	_, err = e.knowledge.Approve(ctx, e.lead, own.ID, "")
	wantErr(t, err, domain.ErrForbidden)
	// ...but another approver can.
	e.approve(own)

	// Rejection needs a reason; withdrawal is for the proposer only.
	_, err = e.knowledge.Reject(ctx, e.approver, prop.ID, " ")
	wantErr(t, err, domain.ErrInvalid)
	_, err = e.knowledge.Withdraw(ctx, e.lead, prop.ID)
	wantErr(t, err, domain.ErrForbidden)
	withdrawn, err := e.knowledge.Withdraw(ctx, e.dev, prop.ID)
	if err != nil || withdrawn.Status != domain.ProposalWithdrawn {
		t.Fatalf("withdraw = %+v, %v", withdrawn, err)
	}
	// A closed proposal cannot be approved.
	_, err = e.knowledge.Approve(ctx, e.approver, prop.ID, "")
	wantErr(t, err, domain.ErrConflict)

	// Another org cannot see the proposal at all.
	res, err := e.access.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "rival", OrgName: "Rival", Email: "r@rival.test", Name: "R"})
	if err != nil {
		t.Fatal(err)
	}
	rival := e.auth(res.Secret)
	_, err = e.knowledge.GetProposal(ctx, rival, own.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, err = e.knowledge.Approve(ctx, rival, prop.ID, "")
	wantErr(t, err, domain.ErrNotFound)
}

func TestSelfApprovalWhenTheProjectAllowsIt(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "solo", Name: "Solo", AllowSelfApproval: true}); err != nil {
		t.Fatal(err)
	}
	prop, err := e.knowledge.Propose(ctx, e.admin, knowledge.ProposeInput{Project: "solo", Kind: domain.ProposeCreate, Path: "a.md", Title: "A", Type: domain.DocDecision, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.Approve(ctx, e.admin, prop.ID, ""); err != nil {
		t.Errorf("self-approval in a project that allows it: %v", err)
	}
}

func TestRecoveryAfterCrashBetweenCommitAndRecord(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	prop := e.propose(e.dev, createInput("a.md", "A", "recover me"))

	e.proposals.mu.Lock()
	e.proposals.armed = true
	e.proposals.mu.Unlock()
	_, err := e.knowledge.Approve(ctx, e.approver, prop.ID, "")
	if err == nil || !strings.Contains(err.Error(), "will be reconciled") {
		t.Fatalf("approve error = %v, want the recording failure reported", err)
	}
	// The change is in the history but not yet recorded or indexed.
	got, err := e.store.ProposalByID(ctx, prop.ID)
	if err != nil || got.Status != domain.ProposalPending {
		t.Fatalf("proposal = %+v, %v; want still pending", got, err)
	}

	if err := e.knowledge.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = e.store.ProposalByID(ctx, prop.ID)
	if err != nil || got.Status != domain.ProposalApproved || got.CommitRevision == "" {
		t.Fatalf("after reconcile proposal = %+v, %v", got, err)
	}
	if got.ReviewedBy == nil || *got.ReviewedBy != e.approver.UserID {
		t.Errorf("reviewer = %v, want the approver recovered from the commit", got.ReviewedBy)
	}
	if body := e.get(prop.Document.ID).Document.Body; body != "recover me" {
		t.Errorf("indexed body = %q", body)
	}
	events, err := e.access.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Action == "proposal.approve" && ev.Detail["recovered"] == "true" && ev.ActorUserID == e.approver.UserID {
			found = true
		}
	}
	if !found {
		t.Errorf("no recovered approval in the audit log: %+v", events)
	}

	// Approving again does not commit twice.
	_, err = e.knowledge.Approve(ctx, e.approver, prop.ID, "")
	wantErr(t, err, domain.ErrConflict)
	log, err := e.git.Log(ctx, e.admin.OrgID, "")
	if err != nil || len(log) != 1 {
		t.Errorf("history has %d commits, want 1 (%v)", len(log), err)
	}
}

func TestConcurrentApprovals(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()

	// Different proposals all succeed.
	var props []domain.Proposal
	for i := range 8 {
		props = append(props, e.propose(e.dev, createInput("doc-"+string(rune('a'+i))+".md", "Doc", "body")))
	}
	var wg sync.WaitGroup
	errs := make([]error, len(props))
	for i, prop := range props {
		wg.Go(func() { _, errs[i] = e.knowledge.Approve(ctx, e.approver, prop.ID, "") })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("approval %d: %v", i, err)
		}
	}
	docs, _, err := e.knowledge.ListDocuments(ctx, e.dev, "core", domain.DocumentFilter{})
	if err != nil || len(docs) != len(props) {
		t.Errorf("documents = %d, %v; want %d", len(docs), err, len(props))
	}

	// The same proposal approved twice at once commits once.
	prop := e.propose(e.dev, createInput("once.md", "Once", "body"))
	var ok, conflict int
	var mu sync.Mutex
	for range 5 {
		wg.Go(func() {
			_, err := e.knowledge.Approve(ctx, e.approver, prop.ID, "")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, domain.ErrConflict):
				conflict++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	if ok != 1 || conflict != 4 {
		t.Errorf("ok = %d, conflict = %d; want 1 and 4", ok, conflict)
	}
	log, err := e.git.Log(ctx, e.admin.OrgID, "")
	if err != nil || len(log) != len(props)+1 {
		t.Errorf("history has %d commits, want %d", len(log), len(props)+1)
	}
}

func TestPromoteNote(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	n, err := e.notes.Add(ctx, e.dev, "core", "Retries use exponential backoff capped at 30s.", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	in := createInput("conventions/retries.md", "Retries", "Retries use exponential backoff capped at 30s.")
	in.FromNote = &n.ID
	prop := e.propose(e.dev, in)

	// Still active while under review.
	got, err := e.store.NoteByID(ctx, n.ID)
	if err != nil || got.Status != domain.NoteActive {
		t.Fatalf("note = %+v, %v", got, err)
	}
	e.approve(prop)
	got, err = e.store.NoteByID(ctx, n.ID)
	if err != nil || got.Status != domain.NotePromoted {
		t.Errorf("note after approval = %+v, %v; want promoted", got, err)
	}

	// A dismissed note cannot be promoted.
	dismissed, err := e.notes.Add(ctx, e.dev, "core", "wrong", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.notes.Dismiss(ctx, e.dev, "core", dismissed.ID, "was wrong"); err != nil {
		t.Fatal(err)
	}
	in = createInput("x.md", "X", "x")
	in.FromNote = &dismissed.ID
	in.Project = "core"
	_, err = e.knowledge.Propose(ctx, e.dev, in)
	wantErr(t, err, domain.ErrConflict)
}

func TestPromoteSeveralNotes(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	add := func(text string) domain.Note {
		t.Helper()
		n, err := e.notes.Add(ctx, e.dev, "core", text, nil)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	a, b, c := add("Deploys freeze on Fridays."), add("Deploys need two approvals."), add("Deploys go out from main only.")
	left := add("Unrelated.")
	in := createInput("runbooks/deploys.md", "Deploys", "- Fridays\n- Two approvals\n- main only\n")
	// The same note named twice counts once, and without FromNote the first stands in for it.
	in.MoreNotes = []domain.ID{a.ID, b.ID, a.ID, c.ID}
	prop := e.propose(e.dev, in)
	if prop.SourceNoteID == nil || *prop.SourceNoteID != a.ID || !slices.Equal(prop.MoreNoteIDs, []domain.ID{b.ID, c.ID}) {
		t.Fatalf("source note %v, more %v; want %v, then %v and %v", prop.SourceNoteID, prop.MoreNoteIDs, a.ID, b.ID, c.ID)
	}
	// One dismissed while the proposal waits stays dismissed.
	if _, err := e.notes.Dismiss(ctx, e.dev, "core", b.ID, "wrong after all"); err != nil {
		t.Fatal(err)
	}
	e.approve(prop)
	for id, want := range map[domain.ID]domain.NoteStatus{
		a.ID: domain.NotePromoted, b.ID: domain.NoteDismissed, c.ID: domain.NotePromoted, left.ID: domain.NoteActive,
	} {
		if got, err := e.store.NoteByID(ctx, id); err != nil || got.Status != want {
			t.Errorf("note %q = %s, %v; want %s", got.Text, got.Status, err, want)
		}
	}

	// Every note must be an active one of the project, or nothing is proposed.
	in = createInput("x.md", "X", "x")
	in.Project = "core"
	in.FromNote, in.MoreNotes = &left.ID, []domain.ID{b.ID}
	_, err := e.knowledge.Propose(ctx, e.dev, in)
	wantErr(t, err, domain.ErrConflict)
	in.MoreNotes = []domain.ID{domain.NewID()}
	_, err = e.knowledge.Propose(ctx, e.dev, in)
	wantErr(t, err, domain.ErrNotFound)
	in.MoreNotes = make([]domain.ID, knowledge.MaxNotesPerProposal)
	for i := range in.MoreNotes {
		in.MoreNotes[i] = domain.NewID()
	}
	_, err = e.knowledge.Propose(ctx, e.dev, in)
	wantErr(t, err, domain.ErrInvalid)
}

func TestNotes(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	n, err := e.notes.Add(ctx, e.dev, "core", "  The cache is warmed at 06:00.  ", []string{"Ops", "ops"})
	if err != nil {
		t.Fatal(err)
	}
	if n.Text != "The cache is warmed at 06:00." || len(n.Tags) != 1 || n.TokenKind != domain.TokenAgent || n.TokenLabel != "dev@acme.test" {
		t.Errorf("note = %+v", n)
	}
	_, err = e.notes.Add(ctx, e.dev, "core", " ", nil)
	wantErr(t, err, domain.ErrInvalid)

	// Another contributor's agent cannot dismiss it; an approver can.
	other := e.member("other@acme.test", domain.TokenAgent, domain.RoleContributor)
	_, err = e.notes.Dismiss(ctx, other, "core", n.ID, "")
	wantErr(t, err, domain.ErrForbidden)
	if _, err := e.notes.Dismiss(ctx, e.approver, "core", n.ID, "outdated"); err != nil {
		t.Fatalf("approver dismiss: %v", err)
	}
	_, err = e.notes.Dismiss(ctx, e.approver, "core", n.ID, "again")
	wantErr(t, err, domain.ErrConflict)

	notes, err := e.notes.List(ctx, e.dev, "core", domain.NoteFilter{Status: domain.NoteActive})
	if err != nil || len(notes) != 0 {
		t.Errorf("active notes = %v, %v", notes, err)
	}
}

func TestDeleteProject(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()

	// core has an approved document, a pending proposal and a note; web
	// has an approved document of its own.
	doc := e.approve(e.propose(e.dev, createInput("decisions/auth.md", "Auth", "Bearer tokens.")))
	pending := e.propose(e.dev, createInput("decisions/db.md", "DB", "PostgreSQL."))
	n, err := e.notes.Add(ctx, e.dev, "core", "The billing test is flaky.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "web", Name: "Web", AllowSelfApproval: true}); err != nil {
		t.Fatal(err)
	}
	in := createInput("guides/style.md", "Style", "Tabs.")
	in.Project = "web"
	webProp, err := e.knowledge.Propose(ctx, e.admin, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.Approve(ctx, e.admin, webProp.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, scopedSecret, err := e.access.IssueToken(ctx, e.admin, access.IssueTokenInput{Kind: domain.TokenHuman, Label: "core only", ProjectSlug: "core"})
	if err != nil {
		t.Fatal(err)
	}
	_, agentSecret, err := e.access.IssueToken(ctx, e.admin, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "admin's agent"})
	if err != nil {
		t.Fatal(err)
	}

	// Only an org admin with an org-wide human token may delete.
	for name, p := range map[string]domain.Principal{
		"a project approver":             e.approver,
		"an agent":                       e.dev,
		"an org admin's agent":           e.auth(agentSecret),
		"a token limited to the project": e.auth(scopedSecret),
	} {
		_, err := e.knowledge.DeleteProject(ctx, p, "core", false)
		if !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("%s: error = %v, want forbidden", name, err)
		}
	}
	_, err = e.knowledge.DeleteProject(ctx, e.admin, "nope", false)
	wantErr(t, err, domain.ErrNotFound)

	changes := e.changes
	res, err := e.knowledge.DeleteProject(ctx, e.admin, "core", false)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if res.Project.Slug != "core" || res.Documents != 1 {
		t.Errorf("result = %+v, want core with 1 document", res)
	}
	if e.changes == changes {
		t.Error("the search index change was not announced")
	}

	// The project and what was in it are gone.
	_, _, err = e.knowledge.ListDocuments(ctx, e.admin, "core", domain.DocumentFilter{})
	wantErr(t, err, domain.ErrNotFound)
	_, err = e.knowledge.GetProposal(ctx, e.admin, pending.ID)
	wantErr(t, err, domain.ErrNotFound)
	if _, err := e.store.NoteByID(ctx, n.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("note: error = %v, want not found", err)
	}
	if _, err := e.access.Authenticate(ctx, scopedSecret); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("token limited to the project: error = %v, want unauthenticated", err)
	}
	head, err := e.git.Head(ctx, e.admin.OrgID)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := e.git.Documents(ctx, e.admin.OrgID, head)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].Project != "web" {
		t.Errorf("knowledge = %+v, want web's document only", docs)
	}
	log, err := e.git.Log(ctx, e.admin.OrgID, "")
	if err != nil {
		t.Fatal(err)
	}
	if last := log[len(log)-1]; last.Revision != head || last.ProposalID != nil || last.Committer.Email != "root@acme.test" {
		t.Errorf("last commit = %+v, want the admin's commit that deleted core", last)
	}
	// The history keeps the document's earlier version.
	if _, err := e.git.Documents(ctx, e.admin.OrgID, doc.CommitRevision); err != nil {
		t.Errorf("earlier revision: %v", err)
	}

	// web is untouched.
	webDocs, _, err := e.knowledge.ListDocuments(ctx, e.admin, "web", domain.DocumentFilter{})
	if err != nil || len(webDocs) != 1 {
		t.Errorf("web documents = %v, %v", webDocs, err)
	}

	// The deletion is audited.
	events, err := e.access.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if events[0].Action != "project.delete" || events[0].TargetID != "core" || events[0].Detail["documents"] != "1" {
		t.Errorf("last audit event = %+v", events[0])
	}

	// A new project with the same slug starts empty.
	if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "core", Name: "Core again"}); err != nil {
		t.Fatal(err)
	}
	again, _, err := e.knowledge.ListDocuments(ctx, e.admin, "core", domain.DocumentFilter{})
	if err != nil || len(again) != 0 {
		t.Errorf("new core documents = %v, %v; want none", again, err)
	}
	if err := e.knowledge.Reconcile(ctx, e.admin.OrgID); err != nil {
		t.Errorf("reconcile after delete: %v", err)
	}

	_, err = e.knowledge.DeleteProject(ctx, e.admin, "web", false)
	if err != nil {
		t.Errorf("delete web: %v", err)
	}
}

// An agent may take back what it proposed, but not what its person or
// their other agents proposed.
func TestAgentsWithdrawOnlyTheirOwnProposals(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	dev, err := e.access.Whoami(ctx, e.dev)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(kind domain.TokenKind, label string) domain.Principal {
		_, secret, err := e.access.IssueToken(ctx, e.admin, access.IssueTokenInput{UserID: dev.ID, Kind: kind, Label: label})
		if err != nil {
			t.Fatal(err)
		}
		return e.auth(secret)
	}
	human, other := issue(domain.TokenHuman, "laptop"), issue(domain.TokenAgent, "other agent")

	byHuman := e.propose(human, createInput("decisions/a.md", "A", "A."))
	_, err = e.knowledge.Withdraw(ctx, other, byHuman.ID)
	wantErr(t, err, domain.ErrForbidden)

	byAgent := e.propose(e.dev, createInput("decisions/b.md", "B", "B."))
	_, err = e.knowledge.Withdraw(ctx, other, byAgent.ID)
	wantErr(t, err, domain.ErrForbidden)
	if _, err := e.knowledge.Withdraw(ctx, e.dev, byAgent.ID); err != nil {
		t.Errorf("an agent could not withdraw its own proposal: %v", err)
	}
	if _, err := e.knowledge.Withdraw(ctx, human, byHuman.ID); err != nil {
		t.Errorf("a person could not withdraw their proposal: %v", err)
	}
}

// A project that reuses a deleted project's slug must not serve the old
// project's documents from the history.
func TestOldRevisionsOfADeletedProjectAreNotServed(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	old := e.approve(e.propose(e.dev, createInput("decisions/secret.md", "Secret", "The old project's secret.")))
	ref := knowledge.DocumentRef{Path: "decisions/secret.md"}
	if _, err := e.knowledge.GetDocument(ctx, e.admin, "core", ref, old.CommitRevision); err != nil {
		t.Fatalf("a revision of the project itself: %v", err)
	}

	if _, err := e.knowledge.DeleteProject(ctx, e.admin, "core", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "core", Name: "Core again", AllowSelfApproval: true}); err != nil {
		t.Fatal(err)
	}
	_, err := e.knowledge.GetDocument(ctx, e.admin, "core", ref, old.CommitRevision)
	wantErr(t, err, domain.ErrNotFound)

	// The new project's own revisions are served.
	in := createInput("decisions/new.md", "New", "The new project's.")
	in.Project = "core"
	prop, err := e.knowledge.Propose(ctx, e.admin, in)
	if err != nil {
		t.Fatal(err)
	}
	approved, err := e.knowledge.Approve(ctx, e.admin, prop.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.GetDocument(ctx, e.admin, "core", knowledge.DocumentRef{Path: "decisions/new.md"}, approved.CommitRevision); err != nil {
		t.Errorf("a revision of the new project: %v", err)
	}
	// A hash that is no revision at all.
	_, err = e.knowledge.GetDocument(ctx, e.admin, "core", ref, strings.Repeat("0", 40))
	wantErr(t, err, domain.ErrNotFound)
}

// Deleting with purge takes the project's documents out of the history,
// and the other projects' approvals follow their commits to new names.
func TestDeleteProjectWithPurge(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "web", Name: "Web", AllowSelfApproval: true}); err != nil {
		t.Fatal(err)
	}
	inWeb := func(path, body string) domain.Proposal {
		t.Helper()
		in := createInput(path, path, body)
		in.Project = "web"
		prop, err := e.knowledge.Propose(ctx, e.admin, in)
		if err != nil {
			t.Fatal(err)
		}
		approved, err := e.knowledge.Approve(ctx, e.admin, prop.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		return approved
	}
	before := inWeb("guides/one.md", "Web one.")
	secret := e.approve(e.propose(e.dev, createInput("decisions/secret.md", "Secret", "The key is hunter2.")))
	after := inWeb("guides/two.md", "Web two.")

	deleted, err := e.knowledge.DeleteProject(ctx, e.admin, "core", true)
	if err != nil || !deleted.Purged || deleted.Documents != 1 {
		t.Fatalf("delete = %+v, %v", deleted, err)
	}

	// The history holds web's two commits only, and no revision has the secret.
	log, err := e.git.Log(ctx, e.admin.OrgID, "")
	if err != nil || len(log) != 2 {
		t.Fatalf("log = %d commits, %v; want 2", len(log), err)
	}
	for _, c := range log {
		docs, err := e.git.Documents(ctx, e.admin.OrgID, c.Revision)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range docs {
			if d.Project == "core" || strings.Contains(d.Body, "hunter2") {
				t.Errorf("revision %s still holds %s/%s", c.Revision, d.Project, d.Path)
			}
		}
	}
	if _, err := e.git.Documents(ctx, e.admin.OrgID, secret.CommitRevision); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("the secret's revision is still in the repository: %v", err)
	}

	// The commit before the secret keeps its name; the one after has a new
	// one, which its approval now carries.
	got, err := e.knowledge.GetProposal(ctx, e.admin, before.ID)
	if err != nil || got.Proposal.CommitRevision != before.CommitRevision || got.Proposal.CommitRevision != log[0].Revision {
		t.Errorf("the earlier approval's revision = %q, %v; want unchanged %q", got.Proposal.CommitRevision, err, before.CommitRevision)
	}
	got, err = e.knowledge.GetProposal(ctx, e.admin, after.ID)
	if err != nil || got.Proposal.CommitRevision == after.CommitRevision || got.Proposal.CommitRevision != log[1].Revision {
		t.Errorf("the later approval's revision = %q, %v; want the new %q", got.Proposal.CommitRevision, err, log[1].Revision)
	}
	// Web's documents read as before, at the head and at their new revision.
	docs, rev, err := e.knowledge.ListDocuments(ctx, e.admin, "web", domain.DocumentFilter{})
	if err != nil || len(docs) != 2 || rev != log[1].Revision {
		t.Errorf("web has %d documents at %q, %v", len(docs), rev, err)
	}
	if _, err := e.knowledge.GetDocument(ctx, e.admin, "web", knowledge.DocumentRef{Path: "guides/two.md"}, log[1].Revision); err != nil {
		t.Errorf("web's document at its new revision: %v", err)
	}
	events, err := e.access.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 10})
	if err != nil || !slices.ContainsFunc(events, func(ev domain.AuditEvent) bool {
		return ev.Action == "project.delete" && ev.Detail["purged"] == "true"
	}) {
		t.Errorf("no audit event for the purge: %v", err)
	}

	// Nothing is out of step afterwards, and web takes new changes.
	if err := e.knowledge.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	inWeb("guides/three.md", "Web three.")
}

// A purge that stopped after the history was written, before the records
// were updated, is finished by the reconciler.
func TestReconcileFinishesAPurge(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.approve(e.propose(e.dev, createInput("decisions/secret.md", "Secret", "The key is hunter2.")))
	if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "web", Name: "Web", AllowSelfApproval: true}); err != nil {
		t.Fatal(err)
	}
	in := createInput("guides/one.md", "One", "Web one.")
	in.Project = "web"
	prop, err := e.knowledge.Propose(ctx, e.admin, in)
	if err != nil {
		t.Fatal(err)
	}
	approved, err := e.knowledge.Approve(ctx, e.admin, prop.ID, "")
	if err != nil {
		t.Fatal(err)
	}

	// The hub stops right after the store rewrote the history.
	head, err := e.git.Purge(ctx, e.admin.OrgID, "core")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.knowledge.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := e.knowledge.GetProposal(ctx, e.admin, approved.ID)
	if err != nil || got.Proposal.CommitRevision != head || head == approved.CommitRevision {
		t.Errorf("revision after reconcile = %q, %v; want the new head %q", got.Proposal.CommitRevision, err, head)
	}
	if docs, _, err := e.knowledge.ListDocuments(ctx, e.admin, "core", domain.DocumentFilter{}); err != nil || len(docs) != 0 {
		t.Errorf("core still lists %d documents, %v", len(docs), err)
	}
}
