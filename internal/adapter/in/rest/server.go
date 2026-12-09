// Package rest exposes the hub's use cases over HTTP and JSON.
//
// Handlers translate requests into use-case calls and results back into
// responses. They hold no business rules.
package rest

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/app/reqctx"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Deps are what the HTTP adapter needs.
type Deps struct {
	Access    *access.Service
	Knowledge *knowledge.Service
	Notes     *note.Service
	Assembly  *assembly.Service
	// MCP, when set, is served at /mcp. It does its own authentication.
	MCP http.Handler
	// Web, when set, is served at /web/. It does its own authentication.
	Web http.Handler
	// Ready reports whether the hub can serve requests.
	Ready  func(ctx context.Context) error
	Logger *slog.Logger
	// TrustedProxies are the addresses of proxies in front of the hub, such
	// as a load balancer, whose X-Forwarded-For header names the client.
	TrustedProxies []netip.Prefix
	// RateLimit is the sustained requests per second allowed per client.
	// Zero turns limiting off.
	RateLimit float64
}

type server struct {
	access    *access.Service
	knowledge *knowledge.Service
	notes     *note.Service
	assembly  *assembly.Service
	ready     func(ctx context.Context) error
	log       *slog.Logger
	// trustedProxies name the client in X-Forwarded-For.
	trustedProxies []netip.Prefix
}

// NewHandler returns the hub's HTTP API.
func NewHandler(d Deps) http.Handler {
	s := &server{access: d.Access, knowledge: d.Knowledge, notes: d.Notes, assembly: d.Assembly, ready: d.Ready, log: d.Logger,
		trustedProxies: d.TrustedProxies}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)

	mux.HandleFunc("GET /v1/me", s.authed(s.handleMe))
	mux.HandleFunc("GET /v1/users", s.authed(s.handleListUsers))
	mux.HandleFunc("POST /v1/users", s.authed(s.handleCreateUser))
	mux.HandleFunc("POST /v1/users/{user}/disable", s.authed(s.handleDisableUser))
	mux.HandleFunc("POST /v1/users/{user}/enable", s.authed(s.handleEnableUser))
	mux.HandleFunc("POST /v1/users/{user}/sso-unlink", s.authed(s.handleUnlinkSSO))
	mux.HandleFunc("GET /v1/projects", s.authed(s.handleListProjects))
	mux.HandleFunc("POST /v1/projects", s.authed(s.handleCreateProject))
	mux.HandleFunc("DELETE /v1/projects/{project}", s.authed(s.handleDeleteProject))
	mux.HandleFunc("GET /v1/projects/{project}/members", s.authed(s.handleListMembers))
	mux.HandleFunc("PUT /v1/projects/{project}/members/{user}", s.authed(s.handleSetMember))
	mux.HandleFunc("DELETE /v1/projects/{project}/members/{user}", s.authed(s.handleRemoveMember))
	mux.HandleFunc("GET /v1/tokens", s.authed(s.handleListTokens))
	mux.HandleFunc("POST /v1/tokens", s.authed(s.handleIssueToken))
	mux.HandleFunc("DELETE /v1/tokens/{token}", s.authed(s.handleRevokeToken))
	mux.HandleFunc("GET /v1/audit", s.authed(s.handleListAudit))
	mux.HandleFunc("GET /v1/invites", s.authed(s.handleListInvites))
	mux.HandleFunc("POST /v1/invites", s.authed(s.handleCreateInvite))
	mux.HandleFunc("DELETE /v1/invites/{invite}", s.authed(s.handleRevokeInvite))
	mux.HandleFunc("POST /v1/login", s.handleLogin)
	mux.HandleFunc("GET /v1/login/options", s.handleLoginOptions)
	mux.HandleFunc("POST /v1/signin-codes", s.authed(s.handleCreateSignInCode))

	mux.HandleFunc("GET /v1/projects/{project}/documents", s.authed(s.handleListDocuments))
	mux.HandleFunc("GET /v1/projects/{project}/documents/{document}", s.authed(s.handleGetDocument))
	mux.HandleFunc("GET /v1/projects/{project}/documents/{document}/history", s.authed(s.handleDocumentHistory))
	mux.HandleFunc("POST /v1/projects/{project}/documents/{document}/reviewed", s.authed(s.handleMarkReviewed))
	mux.HandleFunc("POST /v1/projects/{project}/code-changes", s.authed(s.handleCodeChange))
	mux.HandleFunc("GET /v1/projects/{project}/search", s.authed(s.handleSearch))
	mux.HandleFunc("POST /v1/projects/{project}/context", s.authed(s.handleContext))
	mux.HandleFunc("GET /v1/projects/{project}/notes", s.authed(s.handleListNotes))
	mux.HandleFunc("POST /v1/projects/{project}/notes", s.authed(s.handleAddNote))
	mux.HandleFunc("POST /v1/projects/{project}/notes/{note}/dismiss", s.authed(s.handleDismissNote))
	mux.HandleFunc("POST /v1/projects/{project}/notes/dismiss", s.authed(s.handleDismissNotes))
	mux.HandleFunc("GET /v1/projects/{project}/usage", s.authed(s.handleUsage))
	mux.HandleFunc("GET /v1/projects/{project}/proposals", s.authed(s.handleListProposals))
	mux.HandleFunc("POST /v1/projects/{project}/proposals", s.authed(s.handlePropose))
	mux.HandleFunc("GET /v1/proposals/{proposal}", s.authed(s.handleGetProposal))
	mux.HandleFunc("POST /v1/proposals/{proposal}/approve", s.authed(s.handleApprove))
	mux.HandleFunc("POST /v1/proposals/{proposal}/reject", s.authed(s.handleReject))
	mux.HandleFunc("POST /v1/proposals/{proposal}/withdraw", s.authed(s.handleWithdraw))

	if d.MCP != nil {
		mux.Handle("/mcp", d.MCP)
	}
	if d.Web != nil {
		mux.Handle("/web/", d.Web)
		mux.Handle("GET /{$}", http.RedirectHandler("/web/", http.StatusFound))
	}

	var lim *limiter
	if d.RateLimit > 0 {
		lim = newLimiter(d.RateLimit)
	}
	return s.withRequestID(s.withRecovery(s.withAccessLog(s.withClient(s.withRateLimit(lim, mux)))))
}

// authedHandler is a handler that runs only for an authenticated caller.
type authedHandler func(w http.ResponseWriter, r *http.Request, p domain.Principal) error

// authed authenticates the bearer token and turns a returned error into a
// response.
func (s *server) authed(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			s.writeError(w, r, domain.ErrUnauthenticated)
			return
		}
		p, err := s.access.Authenticate(r.Context(), strings.TrimSpace(secret))
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		if err := next(w, r, p); err != nil {
			s.writeError(w, r, err)
		}
	}
}

func (s *server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, dto.Status{Status: "ok"})
}

func (s *server) handleReady(w http.ResponseWriter, r *http.Request) {
	if err := s.ready(r.Context()); err != nil {
		s.log.WarnContext(r.Context(), "not ready", "error", err)
		s.writeJSON(w, http.StatusServiceUnavailable, dto.Status{Status: "unavailable"})
		return
	}
	s.writeJSON(w, http.StatusOK, dto.Status{Status: "ok"})
}

// maxBodyBytes bounds every request body.
const maxBodyBytes = 1 << 20

// readJSON decodes the request body into v, rejecting unknown fields.
func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.UnmarshalRead(body, v, json.RejectUnknownMembers(true)); err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			return domain.Invalidf(errmsg.BodyTooLarge, maxBodyBytes)
		}
		return domain.Invalidf(errmsg.BodyNotJSON, err)
	}
	return nil
}

func (s *server) writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		s.log.Error("encode response", "error", err)
		http.Error(w, `{"error":{"code":"`+dto.CodeInternal+`","message":"`+errmsg.Internal+`"}}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(body) //nolint:gosec // JSON, sent as application/json with nosniff
}

// writeError maps a use-case error onto a status code. Domain errors carry
// messages written for the caller. Anything else is logged and hidden.
func (s *server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, code := http.StatusInternalServerError, dto.CodeInternal
	switch {
	case errors.Is(err, domain.ErrInvalid):
		status, code = http.StatusBadRequest, dto.CodeInvalid
	case errors.Is(err, domain.ErrUnauthenticated):
		status, code = http.StatusUnauthorized, dto.CodeUnauthenticated
		w.Header().Set("WWW-Authenticate", `Bearer realm="dolphin"`)
	case errors.Is(err, domain.ErrForbidden):
		status, code = http.StatusForbidden, dto.CodeForbidden
	case errors.Is(err, domain.ErrNotFound):
		status, code = http.StatusNotFound, dto.CodeNotFound
	case errors.Is(err, domain.ErrConflict):
		status, code = http.StatusConflict, dto.CodeConflict
	}
	message := err.Error()
	if status == http.StatusInternalServerError {
		s.log.ErrorContext(r.Context(), "request failed", "error", err, "method", r.Method, "path", r.URL.Path)
		message = errmsg.Internal
	}
	s.writeJSON(w, status, dto.Error{Error: dto.ErrorDetail{Code: code, Message: message}})
}

// withClient tells the use cases where the request came from, so that a
// token can show where it is used from.
func (s *server) withClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := reqctx.WithClient(r.Context(), reqctx.Client{Address: clientAddr(r, s.trustedProxies), Agent: r.UserAgent()})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
