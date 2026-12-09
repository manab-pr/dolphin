package rest

import (
	"net/http"
	"strconv"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

func (s *server) handleMe(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	user, err := s.access.Whoami(r.Context(), p)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, dto.Me{
		User:  toUser(user),
		Token: dto.MeToken{ID: p.TokenID.String(), Kind: string(p.TokenKind), Label: p.Label, ProjectID: idString(p.TokenProjectID)},
	})
	return nil
}

func (s *server) handleListUsers(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	users, err := s.access.ListUsers(r.Context(), p)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(users, toUser))
	return nil
}

func (s *server) handleCreateUser(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req dto.CreateUserRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	user, err := s.access.CreateUser(r.Context(), p, access.CreateUserInput{Email: req.Email, Name: req.Name, OrgAdmin: req.OrgAdmin})
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, toUser(user))
	return nil
}

func (s *server) handleListProjects(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	projects, err := s.access.ListProjects(r.Context(), p)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(projects, toProject))
	return nil
}

func (s *server) handleCreateProject(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req dto.CreateProjectRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	project, err := s.access.CreateProject(r.Context(), p, access.CreateProjectInput{
		Slug: req.Slug, Name: req.Name, AllowSelfApproval: req.AllowSelfApproval,
	})
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, toProject(project))
	return nil
}

// handleDeleteProject deletes a project and everything in it; with
// ?purge=true, from the knowledge history too.
func (s *server) handleDeleteProject(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	purge := false
	if raw := r.URL.Query().Get("purge"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return domain.Invalidf(errmsg.NotABool, "purge")
		}
		purge = v
	}
	deleted, err := s.knowledge.DeleteProject(r.Context(), p, r.PathValue("project"), purge)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, dto.DeletedProject{Project: toProject(deleted.Project), Documents: deleted.Documents, Purged: deleted.Purged})
	return nil
}

func (s *server) handleListMembers(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	members, err := s.access.ListMembers(r.Context(), p, r.PathValue("project"))
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(members, toMember))
	return nil
}

func (s *server) handleSetMember(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	userID, err := domain.ParseID(r.PathValue("user"))
	if err != nil {
		return err
	}
	var req dto.SetMemberRequest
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
	s.writeJSON(w, http.StatusOK, toMember(member))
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

// handleDisableUser cuts a user off and revokes their tokens.
func (s *server) handleDisableUser(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	userID, err := domain.ParseID(r.PathValue("user"))
	if err != nil {
		return err
	}
	user, revoked, err := s.access.DisableUser(r.Context(), p, userID)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, dto.DisabledUser{User: toUser(user), TokensRevoked: revoked})
	return nil
}

func (s *server) handleEnableUser(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	userID, err := domain.ParseID(r.PathValue("user"))
	if err != nil {
		return err
	}
	user, err := s.access.EnableUser(r.Context(), p, userID)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toUser(user))
	return nil
}

func (s *server) handleUnlinkSSO(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	userID, err := domain.ParseID(r.PathValue("user"))
	if err != nil {
		return err
	}
	user, err := s.access.UnlinkSSO(r.Context(), p, userID)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toUser(user))
	return nil
}

// handleListTokens lists the caller's tokens, or with ?user=<id> someone
// else's, for an org admin.
func (s *server) handleListTokens(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	userID := p.UserID
	if raw := r.URL.Query().Get("user"); raw != "" {
		id, err := domain.ParseID(raw)
		if err != nil {
			return err
		}
		userID = id
	}
	tokens, err := s.access.ListUserTokens(r.Context(), p, userID)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(tokens, toToken))
	return nil
}

// maxTokenLifetimeDays keeps the lifetime well inside time.Duration's range.
const maxTokenLifetimeDays = 3650

func (s *server) handleIssueToken(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req dto.IssueTokenRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	kind, err := domain.ParseTokenKind(req.Kind)
	if err != nil {
		return err
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > maxTokenLifetimeDays {
		return domain.Invalidf(errmsg.TokenLifetimeDays, maxTokenLifetimeDays)
	}
	in := access.IssueTokenInput{
		Kind:        kind,
		Label:       req.Label,
		ProjectSlug: req.Project,
		TTL:         time.Duration(req.ExpiresInDays) * 24 * time.Hour,
	}
	if req.UserID != "" {
		if in.UserID, err = domain.ParseID(req.UserID); err != nil {
			return err
		}
	}
	token, secret, err := s.access.IssueToken(r.Context(), p, in)
	if err != nil {
		return err
	}
	body := toToken(token)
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
	var err error
	if filter.Limit, err = intParam(query.Get("limit"), "limit"); err != nil {
		return err
	}
	if filter.Before, err = idParam(query.Get("before")); err != nil {
		return err
	}
	events, err := s.access.ListAudit(r.Context(), p, filter)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(events, toAuditEvent))
	return nil
}

// maxInviteLifetimeDays matches access.MaxInviteTTL.
const maxInviteLifetimeDays = int(access.MaxInviteTTL / (24 * time.Hour))

func (s *server) handleCreateInvite(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	var req dto.CreateInviteRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > maxInviteLifetimeDays {
		return domain.Invalidf(errmsg.InviteLifetime, maxInviteLifetimeDays)
	}
	view, code, err := s.access.CreateInvite(r.Context(), p, access.CreateInviteInput{
		Email: req.Email, Name: req.Name, OrgAdmin: req.OrgAdmin, ProjectSlug: req.Project, Role: domain.Role(req.Role),
		TTL: time.Duration(req.ExpiresInDays) * 24 * time.Hour,
	})
	if err != nil {
		return err
	}
	body := toInvite(view)
	body.Code = code
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, body)
	return nil
}

func (s *server) handleListInvites(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	invites, err := s.access.ListInvites(r.Context(), p)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, toList(invites, toInvite))
	return nil
}

func (s *server) handleRevokeInvite(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	id, err := domain.ParseID(r.PathValue("invite"))
	if err != nil {
		return err
	}
	if err := s.access.RevokeInvite(r.Context(), p, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) handleCreateSignInCode(w http.ResponseWriter, r *http.Request, p domain.Principal) error {
	code, expires, err := s.access.CreateSignInCode(r.Context(), p)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, dto.SignInCode{Code: code, ExpiresAt: expires})
	return nil
}

// handleLoginOptions says how to log in. It needs no token.
func (s *server) handleLoginOptions(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, dto.LoginOptions{SSO: s.access.SSOEnabled()})
}

// handleLogin trades an invite code or a sign-in code for a human token. It needs no bearer
// token: the code is the credential.
func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req dto.LoginRequest
	if err := readJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > maxTokenLifetimeDays {
		s.writeError(w, r, domain.Invalidf(errmsg.TokenLifetimeDays, maxTokenLifetimeDays))
		return
	}
	res, err := s.access.Login(r.Context(), access.LoginInput{
		Code: req.Code, Label: req.Label, TTL: time.Duration(req.ExpiresInDays) * 24 * time.Hour,
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	body := dto.Login{User: toUser(res.User), Token: toToken(res.Token)}
	body.Token.Secret = res.Secret
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, body)
}
