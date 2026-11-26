// Package mcp exposes the hub to AI agents over the Model Context Protocol,
// using the streamable HTTP transport in stateless mode.
//
// Every request carries a bearer token. The adapter authenticates it, then
// builds a server whose tools act as that caller, so each tool call is
// scoped and audited like a REST call. Agents get read tools, notes and
// proposals; nothing here can approve a change.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/domain"
)

// Deps are what the MCP adapter needs.
type Deps struct {
	Access    *access.Service
	Knowledge *knowledge.Service
	Notes     *note.Service
	Assembly  *assembly.Service
	Logger    *slog.Logger
	Version   string
}

type principalKey struct{}

// NewHandler returns the MCP endpoint.
func NewHandler(d Deps) http.Handler {
	mcpHandler := sdk.NewStreamableHTTPHandler(func(r *http.Request) *sdk.Server {
		p, ok := r.Context().Value(principalKey{}).(domain.Principal)
		if !ok {
			return nil
		}
		return newServer(d, p)
	}, &sdk.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		Logger:       d.Logger,
		// The hub is normally reached through a reverse proxy, so the Host
		// header is not localhost even when the hub listens on it.
		DisableLocalhostProtection: true,
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var p domain.Principal
		err := domain.ErrUnauthenticated
		if ok {
			p, err = d.Access.Authenticate(r.Context(), strings.TrimSpace(secret))
		}
		if err != nil {
			if !errors.Is(err, domain.ErrUnauthenticated) {
				d.Logger.ErrorContext(r.Context(), "mcp authentication failed", "error", err)
				http.Error(w, `{"error":{"code":"internal","message":"internal error"}}`, http.StatusInternalServerError)
				return
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="dolphin"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthenticated","message":"unauthenticated"}}`))
			return
		}
		mcpHandler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}

const instructions = `This server is the team's shared, governed engineering context.

Approved knowledge is canonical: architecture, decisions, conventions and runbooks that a human approved. Notes are unverified observations from developers and agents. When they disagree, approved knowledge wins.

Workflow:
1. Before starting a task, call get_context with a short description of the task. Read the pinned documents and relevant sections, and cite them by their citation when you rely on them.
2. Use search_context and get_document to look up anything else.
3. When you learn something others should know (a gotcha, a fact about the system, a decision made in conversation), call add_note with one clear, self-contained fact.
4. When approved knowledge is wrong or missing, call propose_change. A human reviews every proposal; it is not canonical until approved. For an update or delete, pass the document's version from get_document.`

// tool runs a use case as the request's caller and turns errors into
// messages safe to show the agent.
func tool[In any](d Deps, p domain.Principal, run func(ctx context.Context, p domain.Principal, in In) (string, error)) sdk.ToolHandlerFor[In, any] {
	return func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
		text, err := run(ctx, p, in)
		if err != nil {
			return nil, nil, safeError(ctx, d.Logger, err)
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, nil, nil
	}
}

// safeError keeps messages written for callers and hides everything else.
func safeError(ctx context.Context, log *slog.Logger, err error) error {
	for _, known := range []error{domain.ErrInvalid, domain.ErrNotFound, domain.ErrConflict, domain.ErrForbidden, domain.ErrUnauthenticated} {
		if errors.Is(err, known) {
			return err
		}
	}
	log.ErrorContext(ctx, "mcp tool failed", "error", err)
	return errors.New("internal error; the hub's logs have the details")
}

func newServer(d Deps, p domain.Principal) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "dolphin", Title: "Dolphin context hub", Version: d.Version},
		&sdk.ServerOptions{Instructions: instructions})
	readOnly := &sdk.ToolAnnotations{ReadOnlyHint: true}

	sdk.AddTool(s, &sdk.Tool{
		Name:        "get_context",
		Description: "Get the approved knowledge and notes relevant to a task: pinned documents in full, the best-matching sections of other approved documents, then matching unverified notes, within a size budget. Call this before starting work.",
		Annotations: readOnly,
	}, tool(d, p, func(ctx context.Context, p domain.Principal, in getContextInput) (string, error) {
		project, err := resolveProject(ctx, d, p, in.Project)
		if err != nil {
			return "", err
		}
		b, err := d.Assembly.Context(ctx, p, assembly.ContextInput{Project: project, Task: in.Task, MaxTokens: in.MaxTokens})
		if err != nil {
			return "", err
		}
		return renderContext(b), nil
	}))

	sdk.AddTool(s, &sdk.Tool{
		Name:        "search_context",
		Description: "Search the project's approved documents, and optionally its unverified notes. Matches any of the query's words and ranks by relevance.",
		Annotations: readOnly,
	}, tool(d, p, func(ctx context.Context, p domain.Principal, in searchInput) (string, error) {
		project, err := resolveProject(ctx, d, p, in.Project)
		if err != nil {
			return "", err
		}
		res, err := d.Assembly.Search(ctx, p, project, in.Query, in.Limit, in.IncludeNotes)
		if err != nil {
			return "", err
		}
		return renderSearch(project, res), nil
	}))

	sdk.AddTool(s, &sdk.Tool{
		Name:        "get_document",
		Description: "Read one approved document in full, by id or by path. Returns its version, which propose_change needs for an update or delete.",
		Annotations: readOnly,
	}, tool(d, p, func(ctx context.Context, p domain.Principal, in getDocumentInput) (string, error) {
		project, err := resolveProject(ctx, d, p, in.Project)
		if err != nil {
			return "", err
		}
		ref := knowledge.DocumentRef{Path: in.Path}
		if in.ID != "" {
			id, err := domain.ParseID(in.ID)
			if err != nil {
				return "", err
			}
			ref.ID = &id
		}
		view, err := d.Knowledge.GetDocument(ctx, p, project, ref, in.Revision)
		if err != nil {
			return "", err
		}
		return renderDocument(view), nil
	}))

	sdk.AddTool(s, &sdk.Tool{
		Name:        "list_documents",
		Description: "List the project's approved documents, optionally filtered by type or tag.",
		Annotations: readOnly,
	}, tool(d, p, func(ctx context.Context, p domain.Principal, in listDocumentsInput) (string, error) {
		project, err := resolveProject(ctx, d, p, in.Project)
		if err != nil {
			return "", err
		}
		filter := domain.DocumentFilter{Tag: in.Tag}
		if in.Type != "" {
			if filter.Type, err = domain.ParseDocType(in.Type); err != nil {
				return "", err
			}
		}
		docs, rev, err := d.Knowledge.ListDocuments(ctx, p, project, filter)
		if err != nil {
			return "", err
		}
		return renderDocumentList(project, rev, docs), nil
	}))

	sdk.AddTool(s, &sdk.Tool{
		Name:        "list_projects",
		Description: "List the projects this token can use.",
		Annotations: readOnly,
	}, tool(d, p, func(ctx context.Context, p domain.Principal, _ struct{}) (string, error) {
		projects, err := d.Access.ListProjects(ctx, p)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		if len(projects) == 0 {
			b.WriteString("No projects are available to this token.\n")
		}
		for _, pr := range projects {
			fmt.Fprintf(&b, "- %s: %s\n", pr.Slug, pr.Name)
		}
		return b.String(), nil
	}))

	sdk.AddTool(s, &sdk.Tool{
		Name:        "add_note",
		Description: "Share one unverified fact with every developer's agents at once, for example a gotcha you hit or something decided in conversation. Keep it short and self-contained. Notes are shown as unverified until a human promotes them.",
	}, tool(d, p, func(ctx context.Context, p domain.Principal, in addNoteInput) (string, error) {
		project, err := resolveProject(ctx, d, p, in.Project)
		if err != nil {
			return "", err
		}
		n, err := d.Notes.Add(ctx, p, project, in.Text, in.Tags)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Saved note %s in project %s. It is visible to other agents now, marked unverified.", n.ID, project), nil
	}))

	sdk.AddTool(s, &sdk.Tool{
		Name:        "propose_change",
		Description: "Propose creating, updating or deleting an approved document. A human reviews it; nothing changes until they approve. For update and delete, pass document_id and the base_version you read with get_document. For an update, fields you leave out keep their current value.",
	}, tool(d, p, func(ctx context.Context, p domain.Principal, in proposeInput) (string, error) {
		project, err := resolveProject(ctx, d, p, in.Project)
		if err != nil {
			return "", err
		}
		docID, err := optionalID(in.DocumentID)
		if err != nil {
			return "", err
		}
		fromNote, err := optionalID(in.FromNote)
		if err != nil {
			return "", err
		}
		kind, err := domain.ParseProposalKind(in.Action)
		if err != nil {
			return "", err
		}
		pi := knowledge.ProposeInput{
			Project: project, Kind: kind, DocumentID: docID, BaseVersion: in.BaseVersion, Path: in.Path,
			Title: in.Title, Owner: in.Owner, Tags: in.Tags, Pinned: in.Pinned, Body: in.Body,
			Rationale: in.Rationale, FromNote: fromNote,
		}
		if in.Type != "" {
			if pi.Type, err = domain.ParseDocType(in.Type); err != nil {
				return "", err
			}
		}
		prop, err := d.Knowledge.Propose(ctx, p, pi)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Created proposal %s to %s %s (document %s). It is pending human review and is not canonical until approved.",
			prop.ID, prop.Kind, prop.Document.Path, prop.Document.ID), nil
	}))

	sdk.AddTool(s, &sdk.Tool{
		Name:        "list_proposals",
		Description: "List the project's proposals and their review status, newest first.",
		Annotations: readOnly,
	}, tool(d, p, func(ctx context.Context, p domain.Principal, in listProposalsInput) (string, error) {
		project, err := resolveProject(ctx, d, p, in.Project)
		if err != nil {
			return "", err
		}
		var filter domain.ProposalFilter
		if in.Status != "" {
			if filter.Status, err = domain.ParseProposalStatus(in.Status); err != nil {
				return "", err
			}
		}
		props, err := d.Knowledge.ListProposals(ctx, p, project, filter)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		if len(props) == 0 {
			b.WriteString("No proposals.\n")
		}
		for _, pr := range props {
			fmt.Fprintf(&b, "- %s: %s %s %q, %s", pr.ID, pr.Kind, pr.Document.Path, pr.Document.Title, pr.Status)
			if pr.ReviewNote != "" {
				fmt.Fprintf(&b, " (%s)", oneLine(pr.ReviewNote))
			}
			b.WriteString("\n")
		}
		return b.String(), nil
	}))
	return s
}

type getContextInput struct {
	Project   string `json:"project,omitempty" jsonschema:"Project slug. Optional when the token is limited to one project or the user has only one."`
	Task      string `json:"task,omitempty" jsonschema:"What you are about to do, in a sentence. Leave empty for just the pinned documents and recent notes."`
	MaxTokens int    `json:"max_tokens,omitempty" jsonschema:"Size budget for the result, 500 to 32000. Default 4000."`
}

type searchInput struct {
	Project      string `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Query        string `json:"query" jsonschema:"What to look for."`
	Limit        int    `json:"limit,omitempty" jsonschema:"Maximum results, up to 50. Default 10."`
	IncludeNotes bool   `json:"include_notes,omitempty" jsonschema:"Also search unverified notes."`
}

type getDocumentInput struct {
	Project  string `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	ID       string `json:"id,omitempty" jsonschema:"Document id. Give this or path."`
	Path     string `json:"path,omitempty" jsonschema:"Document path within the project, for example architecture/overview.md. Give this or id."`
	Revision string `json:"revision,omitempty" jsonschema:"Read the document as it was at this revision. Default: current."`
}

type listDocumentsInput struct {
	Project string `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Type    string `json:"type,omitempty" jsonschema:"Only documents of this type: architecture, decision, convention, runbook or reference."`
	Tag     string `json:"tag,omitempty" jsonschema:"Only documents with this tag."`
}

type addNoteInput struct {
	Project string   `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Text    string   `json:"text" jsonschema:"One self-contained fact, written so it makes sense without this conversation."`
	Tags    []string `json:"tags,omitempty" jsonschema:"Optional lower-case tags."`
}

type proposeInput struct {
	Project     string   `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Action      string   `json:"action" jsonschema:"create, update or delete."`
	DocumentID  string   `json:"document_id,omitempty" jsonschema:"The document to update or delete."`
	BaseVersion string   `json:"base_version,omitempty" jsonschema:"For update and delete: the version you read with get_document."`
	Path        string   `json:"path,omitempty" jsonschema:"For create, or to move a document: lower-case path ending in .md, for example decisions/0007-queues.md."`
	Title       string   `json:"title,omitempty" jsonschema:"Document title. Required for create."`
	Type        string   `json:"type,omitempty" jsonschema:"architecture, decision, convention, runbook or reference. Required for create."`
	Owner       string   `json:"owner,omitempty" jsonschema:"Who is accountable for the document. Defaults to you."`
	Tags        []string `json:"tags,omitempty" jsonschema:"Lower-case tags."`
	Pinned      *bool    `json:"pinned,omitempty" jsonschema:"Pinned documents are always included in get_context."`
	Body        string   `json:"body,omitempty" jsonschema:"The full Markdown body. Required for create. For an update, the complete new body, not a diff."`
	Rationale   string   `json:"rationale,omitempty" jsonschema:"Why this change is right. Reviewers read this."`
	FromNote    string   `json:"from_note,omitempty" jsonschema:"Id of a note this proposal makes canonical."`
}

type listProposalsInput struct {
	Project string `json:"project,omitempty" jsonschema:"Project slug. Optional when there is only one."`
	Status  string `json:"status,omitempty" jsonschema:"pending, approved, rejected or withdrawn. Default: all."`
}

// resolveProject fills in the project when the caller can only mean one.
func resolveProject(ctx context.Context, d Deps, p domain.Principal, slug string) (string, error) {
	if slug != "" {
		return slug, nil
	}
	projects, err := d.Access.ListProjects(ctx, p)
	if err != nil {
		return "", err
	}
	if len(projects) == 1 {
		return projects[0].Slug, nil
	}
	if len(projects) == 0 {
		return "", domain.NotFoundf("this token has no projects")
	}
	slugs := make([]string, 0, len(projects))
	for _, pr := range projects {
		slugs = append(slugs, pr.Slug)
	}
	slices.Sort(slugs)
	return "", domain.Invalidf("project is required; choose one of: %s", strings.Join(slugs, ", "))
}

func optionalID(raw string) (*domain.ID, error) {
	if raw == "" {
		return nil, nil
	}
	id, err := domain.ParseID(raw)
	if err != nil {
		return nil, err
	}
	return &id, nil
}
