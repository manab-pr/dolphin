// Package webhook implements port.Notifier by posting to a chat webhook:
// Slack and others that take {"text": ...}, Discord, Microsoft Teams
// workflows, or any service that takes a plain JSON event.
//
// Notices wait in a bounded queue and are posted by one goroutine, with a
// few retries. They are best effort: a full queue, an unreachable service
// or a hub restart drops them, and the proposal list stays the source of
// truth.
package webhook

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// Format is the shape of the JSON the webhook receives.
type Format string

const (
	// FormatSlack is {"text": ...}, which Slack, Mattermost, Rocket.Chat
	// and Google Chat take.
	FormatSlack Format = "slack"
	// FormatDiscord is {"content": ...}, with mentions turned off.
	FormatDiscord Format = "discord"
	// FormatTeams is an Adaptive Card, for a Microsoft Teams workflow that
	// posts webhook requests to a channel.
	FormatTeams Format = "teams"
	// FormatJSON is the event itself, for services of your own.
	FormatJSON Format = "json"
)

// ParseFormat validates a format name.
func ParseFormat(s string) (Format, bool) {
	switch f := Format(s); f {
	case FormatSlack, FormatDiscord, FormatTeams, FormatJSON:
		return f, true
	}
	return "", false
}

// Config locates the webhook.
type Config struct {
	// URL is the webhook's address. It usually holds a secret, so it is
	// never logged.
	URL    string
	Format Format
	// PublicURL, when set, is the hub's address; notices then link to the
	// proposal on the web page.
	PublicURL string
	// Timeout bounds each attempt. Zero means 10 seconds.
	Timeout time.Duration
	// Backoff is the wait before each retry. Nil means 1 s, 5 s and 30 s.
	Backoff []time.Duration
	// QueueSize bounds the notices waiting to be sent. Zero means 256.
	QueueSize int
}

// Notifier posts proposal notices to a webhook.
type Notifier struct {
	cfg    Config
	host   string // the URL's host, safe to log
	http   *http.Client
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	closed bool
	queue  chan notice
}

// notice is what waits to be sent: an event about a proposal, or a digest.
type notice struct {
	event  port.ProposalEvent
	digest *port.Digest
}

// name says which notice a log line is about.
func (n notice) name() string {
	if n.digest != nil {
		return "digest"
	}
	return string(n.event.Kind) + " " + n.event.Proposal.ID.String()
}

var (
	_ port.Notifier     = (*Notifier)(nil)
	_ port.DigestSender = (*Notifier)(nil)
)

// New starts a notifier. Call Close to send what is queued and stop.
func New(cfg Config, log *slog.Logger) *Notifier {
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.Backoff == nil {
		cfg.Backoff = []time.Duration{time.Second, 5 * time.Second, 30 * time.Second}
	}
	if cfg.QueueSize == 0 {
		cfg.QueueSize = 256
	}
	host := "the webhook"
	if u, err := url.Parse(cfg.URL); err == nil && u.Host != "" {
		host = u.Host
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &Notifier{
		cfg: cfg, host: host, http: &http.Client{Timeout: cfg.Timeout}, log: log.With("webhook", host),
		ctx: ctx, cancel: cancel, done: make(chan struct{}), queue: make(chan notice, cfg.QueueSize),
	}
	go n.run()
	return n
}

// Notify queues a notice. When the queue is full, the notice is dropped.
func (n *Notifier) Notify(e port.ProposalEvent) { n.enqueue(notice{event: e}) }

// SendDigest queues a digest of what waits. One with nothing in it is not
// sent.
func (n *Notifier) SendDigest(d port.Digest) {
	if len(d.Projects) > 0 {
		n.enqueue(notice{digest: &d})
	}
}

func (n *Notifier) enqueue(e notice) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	select {
	case n.queue <- e:
	default:
		n.log.Warn("notice dropped: too many waiting", "notice", e.name())
	}
}

// Close sends what is queued, waiting until ctx is done at most, then
// stops. Notices after Close are dropped.
func (n *Notifier) Close(ctx context.Context) {
	n.mu.Lock()
	if !n.closed {
		n.closed = true
		close(n.queue)
	}
	n.mu.Unlock()
	select {
	case <-n.done:
	case <-ctx.Done():
		n.cancel()
		<-n.done
	}
	n.cancel()
}

func (n *Notifier) run() {
	defer close(n.done)
	for e := range n.queue {
		if n.ctx.Err() != nil {
			n.log.Warn("notice dropped: shutting down", "notice", e.name())
			continue
		}
		n.send(e)
	}
}

// send posts one notice, retrying failures that may pass.
func (n *Notifier) send(e notice) {
	var body []byte
	var err error
	if e.digest != nil {
		body, err = renderDigest(n.cfg.Format, *e.digest, n.cfg.PublicURL)
	} else {
		body, err = render(n.cfg.Format, e.event, n.cfg.PublicURL)
	}
	if err != nil {
		n.log.Error("notice not sent", "notice", e.name(), "error", err)
		return
	}
	for attempt := 0; ; attempt++ {
		retry, err := n.post(body)
		if err == nil {
			return
		}
		if !retry || attempt == len(n.cfg.Backoff) {
			n.log.Warn("notice not sent", "notice", e.name(), "attempts", attempt+1, "error", err)
			return
		}
		select {
		case <-time.After(n.cfg.Backoff[attempt]):
		case <-n.ctx.Done():
			n.log.Warn("notice not sent: shutting down", "notice", e.name(), "error", err)
			return
		}
	}
}

// post sends the body once, and reports whether a failure is worth
// retrying. Errors never include the URL.
func (n *Notifier) post(body []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(n.ctx, n.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return false, errors.New("the webhook URL is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "dolphin-hub")
	resp, err := n.http.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return true, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode < 300:
		return false, nil
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return true, fmt.Errorf("the webhook answered %s", resp.Status)
	}
	return false, fmt.Errorf("the webhook answered %s", resp.Status)
}

// --- messages ---

// maxExcerpt bounds the rationale or review note quoted in a notice.
const maxExcerpt = 300

// render builds the request body for a format.
func render(f Format, e port.ProposalEvent, publicURL string) ([]byte, error) {
	lines := message(e, publicURL)
	if f == FormatJSON {
		body := eventBody(e, strings.Join(lines, "\n"))
		if publicURL != "" {
			body.URL = proposalURL(publicURL, e.Proposal.ID)
		}
		return json.Marshal(body)
	}
	return renderLines(f, lines)
}

// renderDigest builds the request body of a digest.
func renderDigest(f Format, d port.Digest, publicURL string) ([]byte, error) {
	lines := digestMessage(d, publicURL)
	if f == FormatJSON {
		body := digestEvent{Event: "digest", Text: strings.Join(lines, "\n"), NoteAgeDays: int(d.NoteAge / (24 * time.Hour))}
		if publicURL != "" {
			body.URL = publicURL + "/web/"
		}
		for _, p := range d.Projects {
			item := digestProject{Project: p.Project, Proposals: p.Proposals, Notes: p.Notes, Overdue: p.Overdue, Flagged: p.Flagged, More: p.More}
			if p.Proposals > 0 {
				item.OldestProposalAt = &p.OldestProposal
			}
			body.Projects = append(body.Projects, item)
		}
		return json.Marshal(body)
	}
	return renderLines(f, lines)
}

// renderLines builds a chat message from lines of plain text, the first
// of which is the summary.
func renderLines(f Format, lines []string) ([]byte, error) {
	switch f {
	case FormatSlack:
		escaped := make([]string, len(lines))
		for i, l := range lines {
			escaped[i] = slackEscape(l)
		}
		return json.Marshal(slackBody{Text: strings.Join(escaped, "\n")})
	case FormatDiscord:
		return json.Marshal(discordBody{Content: plainLinks(strings.Join(lines, "\n")), AllowedMentions: discordMentions{Parse: []string{}}})
	case FormatTeams:
		blocks := make([]teamsBlock, len(lines))
		for i, l := range lines {
			blocks[i] = teamsBlock{Type: "TextBlock", Text: plainLinks(l), Wrap: true}
		}
		blocks[0].Weight = "Bolder"
		return json.Marshal(teamsBody{Type: "message", Attachments: []teamsAttachment{{
			ContentType: "application/vnd.microsoft.card.adaptive",
			Content: teamsCard{
				Schema: "http://adaptivecards.io/schemas/adaptive-card.json", Type: "AdaptiveCard", Version: "1.4", Body: blocks,
			},
		}}})
	}
	return nil, fmt.Errorf("unknown webhook format %q", f)
}

// maxDigestProjects bounds the projects a digest names, so that the
// message stays within what chat services take.
const maxDigestProjects = 20

// digestMessage is the digest as lines of plain text: a summary, then a
// line for each project.
func digestMessage(d port.Digest, publicURL string) []string {
	proposals, notes, overdue, flagged := 0, 0, 0, 0
	for _, p := range d.Projects {
		proposals += p.Proposals
		notes += p.Notes
		overdue += p.Overdue
		flagged += p.Flagged
	}
	days := int(d.NoteAge / (24 * time.Hour))
	var parts []string
	if proposals > 0 {
		parts = append(parts, count(proposals, "proposal waits", "proposals wait")+" for review")
	}
	if notes > 0 {
		parts = append(parts, fmt.Sprintf("%s older than %d days %s neither a document nor dismissed",
			count(notes, "note", "notes"), days, map[bool]string{true: "is", false: "are"}[notes == 1]))
	}
	if overdue > 0 {
		parts = append(parts, count(overdue, "document is", "documents are")+" past the review date")
	}
	if flagged > 0 {
		parts = append(parts, count(flagged, "document describes", "documents describe")+" code that changed")
	}
	lines := []string{"Waiting in dolphin: " + strings.Join(parts, ", and ") + "."}
	for i, p := range d.Projects {
		if i == maxDigestProjects {
			lines = append(lines, fmt.Sprintf("And %d more projects.", len(d.Projects)-i))
			break
		}
		var what []string
		if p.Proposals > 0 {
			what = append(what, fmt.Sprintf("%s, the oldest since %s", count(p.Proposals, "proposal", "proposals"), p.OldestProposal.UTC().Format(time.DateOnly)))
		}
		if p.Notes > 0 {
			what = append(what, count(p.Notes, "old note", "old notes"))
		}
		if p.Overdue > 0 {
			what = append(what, count(p.Overdue, "document to review", "documents to review"))
		}
		if p.Flagged > 0 {
			what = append(what, count(p.Flagged, "document whose code changed", "documents whose code changed"))
		}
		more := ""
		if p.More {
			more = " (or more)"
		}
		lines = append(lines, fmt.Sprintf("%s: %s%s", p.Project, strings.Join(what, "; "), more))
	}
	if publicURL != "" {
		return append(lines, "Review them: "+publicURL+"/web/")
	}
	return append(lines, "Review them: dolphin proposals -p <project>, and dolphin notes -p <project>")
}

// count says a number with the right word.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// digestEvent is the body of FormatJSON for a digest.
type digestEvent struct {
	Event       string          `json:"event"`
	Text        string          `json:"text"`
	NoteAgeDays int             `json:"note_age_days"`
	Projects    []digestProject `json:"projects"`
	// URL is the web page, when the hub knows its address.
	URL string `json:"url,omitempty"`
}

type digestProject struct {
	Project          string     `json:"project"`
	Proposals        int        `json:"proposals"`
	OldestProposalAt *time.Time `json:"oldest_proposal_at,omitzero"`
	Notes            int        `json:"notes"`
	Overdue          int        `json:"overdue_documents"`
	Flagged          int        `json:"flagged_documents"`
	More             bool       `json:"more,omitempty"`
}

// message is the notice as lines of plain text: a summary, then details.
func message(e port.ProposalEvent, publicURL string) []string {
	p := e.Proposal
	doc := p.Document.Path
	if p.Document.Title != "" {
		doc += " (" + p.Document.Title + ")"
	}
	var lines []string
	switch e.Kind {
	case port.ProposalProposed:
		via := ""
		if p.ProposedTokenKind == domain.TokenAgent {
			via = ", through an agent"
		}
		lines = append(lines, fmt.Sprintf("%s proposes to %s %s in %s%s. It waits for review.",
			e.Actor.Name, verb(p.Kind), doc, e.Project, via))
		if p.Rationale != "" {
			lines = append(lines, "Why: "+excerpt(p.Rationale))
		}
		if publicURL != "" {
			return append(lines, "Review it: "+proposalURL(publicURL, p.ID))
		}
		return append(lines, "Review it: dolphin review "+p.ID.String())
	case port.ProposalApproved:
		lines = append(lines, fmt.Sprintf("%s approved the change to %s in %s.", e.Actor.Name, doc, e.Project))
		if p.ReviewNote != "" {
			lines = append(lines, "Note: "+excerpt(p.ReviewNote))
		}
	case port.ProposalRejected:
		lines = append(lines, fmt.Sprintf("%s rejected the change to %s in %s.", e.Actor.Name, doc, e.Project))
		if p.ReviewNote != "" {
			lines = append(lines, "Reason: "+excerpt(p.ReviewNote))
		}
	case port.ProposalWithdrawn:
		lines = append(lines, fmt.Sprintf("%s withdrew the proposal to change %s in %s.", e.Actor.Name, doc, e.Project))
	default:
		lines = append(lines, fmt.Sprintf("Proposal %s in %s: %s.", p.ID, e.Project, e.Kind))
	}
	if publicURL != "" {
		return append(lines, "Proposal: "+proposalURL(publicURL, p.ID))
	}
	return append(lines, "Proposal: "+p.ID.String())
}

// proposalURL is the proposal's page.
func proposalURL(publicURL string, id domain.ID) string {
	return publicURL + "/web/proposals/" + id.String()
}

func verb(k domain.ProposalKind) string {
	switch k {
	case domain.ProposeCreate:
		return "add"
	case domain.ProposeDelete:
		return "delete"
	}
	return "update"
}

// excerpt shortens text to one line of at most maxExcerpt characters.
func excerpt(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxExcerpt {
		return string(r[:maxExcerpt-1]) + "…"
	}
	return s
}

// plainLinks keeps text from holding a Markdown link, [words](address),
// which Discord and Teams show as the words alone: a title or rationale
// could otherwise send reviewers somewhere else under "Review it". An
// address written out is still shown, as itself.
func plainLinks(s string) string {
	return strings.ReplaceAll(s, "](", "] (")
}

// slackEscape keeps text from being read as a link or a mention such as
// <!channel>.
func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

type slackBody struct {
	Text string `json:"text"`
}

type discordBody struct {
	Content         string          `json:"content"`
	AllowedMentions discordMentions `json:"allowed_mentions"`
}

type discordMentions struct {
	Parse []string `json:"parse"`
}

type teamsBody struct {
	Type        string            `json:"type"`
	Attachments []teamsAttachment `json:"attachments"`
}

type teamsAttachment struct {
	ContentType string    `json:"contentType"`
	Content     teamsCard `json:"content"`
}

type teamsCard struct {
	Schema  string       `json:"$schema"`
	Type    string       `json:"type"`
	Version string       `json:"version"`
	Body    []teamsBlock `json:"body"`
}

type teamsBlock struct {
	Type   string `json:"type"`
	Text   string `json:"text"`
	Wrap   bool   `json:"wrap"`
	Weight string `json:"weight,omitempty"`
}

// event is the body of FormatJSON.
type event struct {
	Event    string        `json:"event"`
	Project  string        `json:"project"`
	Proposal eventProposal `json:"proposal"`
	Actor    eventPerson   `json:"actor"`
	Text     string        `json:"text"`
	// URL is the proposal's web page, when the hub knows its address.
	URL string `json:"url,omitempty"`
}

type eventProposal struct {
	ID             string     `json:"id"`
	Kind           string     `json:"kind"`
	Status         string     `json:"status"`
	Path           string     `json:"path"`
	Title          string     `json:"title,omitempty"`
	Rationale      string     `json:"rationale,omitempty"`
	ProposedVia    string     `json:"proposed_via"`
	ReviewNote     string     `json:"review_note,omitempty"`
	CommitRevision string     `json:"commit_revision,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	DecidedAt      *time.Time `json:"decided_at,omitzero"`
}

type eventPerson struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

func eventBody(e port.ProposalEvent, text string) event {
	p := e.Proposal
	return event{
		Event: string(e.Kind), Project: e.Project, Text: text,
		Actor: eventPerson{Name: e.Actor.Name, Email: e.Actor.Email},
		Proposal: eventProposal{
			ID: p.ID.String(), Kind: string(p.Kind), Status: string(p.Status), Path: p.Document.Path, Title: p.Document.Title,
			Rationale: p.Rationale, ProposedVia: string(p.ProposedTokenKind), ReviewNote: p.ReviewNote,
			CommitRevision: p.CommitRevision, CreatedAt: p.CreatedAt, DecidedAt: p.DecidedAt,
		},
	}
}
