package rest

import (
	"net/http"
	"strconv"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
)

func (s *server) handleMe(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	user, err := s.access.Whoami(r.Context(), p)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, meBody{
		User:  toUserBody(user),
		Token: meTokenBody{ID: p.TokenID, Kind: string(p.TokenKind), Label: p.Label, ProjectID: p.TokenProjectID},
	})
	return nil
}

func (s *server) handleListUsers(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	users, err := s.access.ListUsers(r.Context(), p)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(users, toUserBody))
	return nil
}

func (s *server) handleCreateUser(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req createUserRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	user, err := s.access.CreateUser(r.Context(), p, access.CreateUserInput{Email: req.Email, Name: req.Name, OrgAdmin: req.OrgAdmin})
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, toUserBody(user))
	return nil
}

func (s *server) handleListProjects(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	projects, err := s.access.ListProjects(r.Context(), p)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(projects, toProjectBody))
	return nil
}

func (s *server) handleCreateProject(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req createProjectRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	project, err := s.access.CreateProject(r.Context(), p, access.CreateProjectInput{
		Slug: req.Slug, Name: req.Name, AllowSelfApproval: req.AllowSelfApproval,
	})
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, toProjectBody(project))
	return nil
}

func (s *server) handleListMembers(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	members, err := s.access.ListMembers(r.Context(), p, r.PathValue("project"))
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(members, toMemberBody))
	return nil
}

func (s *server) handleSetMember(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	userID, err := domain.ParseID(r.PathValue("user"))
	if err != nil {
		return err
	}
	var req setMemberRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	role, err := domain.ParseRole(req.Role)
	if err != nil {
		return err
	}
	member, err := s.access.SetMember(r.Context(), p, r.PathValue("project"), userID, role)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toMemberBody(member))
	return nil
}

func (s *server) handleRemoveMember(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	userID, err := domain.ParseID(r.PathValue("user"))
	if err != nil {
		return err
	}
	if err := s.access.RemoveMember(r.Context(), p, r.PathValue("project"), userID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) handleListTokens(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	tokens, err := s.access.ListTokens(r.Context(), p)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(tokens, toTokenBody))
	return nil
}

// maxTokenLifetimeDays keeps the lifetime well inside time.Duration's range.
const maxTokenLifetimeDays = 3650

func (s *server) handleIssueToken(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req issueTokenRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	kind, err := domain.ParseTokenKind(req.Kind)
	if err != nil {
		return err
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > maxTokenLifetimeDays {
		return domain.Invalidf("expires_in_days must be between 0 and %d", maxTokenLifetimeDays)
	}
	in := access.IssueTokenInput{
		Kind:        kind,
		Label:       req.Label,
		ProjectSlug: req.Project,
		TTL:         time.Duration(req.ExpiresInDays) * 24 * time.Hour,
	}
	if req.UserID != nil {
		in.UserID = *req.UserID
	}
	token, secret, err := s.access.IssueToken(r.Context(), p, in)
	if err != nil {
		return err
	}
	body := toTokenBody(token)
	body.Secret = secret
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, body)
	return nil
}

func (s *server) handleRevokeToken(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	tokenID, err := domain.ParseID(r.PathValue("token"))
	if err != nil {
		return err
	}
	if err := s.access.RevokeToken(r.Context(), p, tokenID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) handleListAudit(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var filter domain.AuditFilter
	query := r.URL.Query()
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil {
			return domain.Invalidf("limit must be a number")
		}
		filter.Limit = limit
	}
	if raw := query.Get("before"); raw != "" {
		before, err := domain.ParseID(raw)
		if err != nil {
			return err
		}
		filter.Before = &before
	}
	events, err := s.access.ListAudit(r.Context(), p, filter)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(events, toAuditBody))
	return nil
}
