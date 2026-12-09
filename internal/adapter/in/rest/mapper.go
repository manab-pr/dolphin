package rest

import (
	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/adapter/in/review"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// This file maps between use-case values and the DTOs of package dto. It is
// the only place that knows both.

func toList[In, Out any](in []In, convert func(In) Out) dto.List[Out] {
	out := make([]Out, 0, len(in))
	for _, v := range in {
		out = append(out, convert(v))
	}
	return dto.List[Out]{Items: out}
}

// idString renders an optional ID; nil becomes empty.
func idString(id *domain.ID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

// parseOptionalID parses an ID that may be absent.
func parseOptionalID(raw string) (*domain.ID, error) {
	if raw == "" {
		return nil, nil
	}
	id, err := domain.ParseID(raw)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// --- access ---

func toUser(u domain.User) dto.User {
	return dto.User{ID: u.ID.String(), Email: u.Email, Name: u.Name, OrgAdmin: u.OrgAdmin, CreatedAt: u.CreatedAt, DisabledAt: u.DisabledAt, SSOLinked: u.SSOSubject != ""}
}

func toProject(p domain.Project) dto.Project {
	return dto.Project{ID: p.ID.String(), Slug: p.Slug, Name: p.Name, AllowSelfApproval: !p.RequireDistinctApprover, CreatedAt: p.CreatedAt}
}

func toMember(m domain.Membership) dto.Member {
	return dto.Member{UserID: m.UserID.String(), Role: string(m.Role), CreatedAt: m.CreatedAt}
}

func toToken(t domain.Token) dto.Token {
	return dto.Token{
		ID: t.ID.String(), UserID: t.UserID.String(), Kind: string(t.Kind), Label: t.Label, ProjectID: idString(t.ProjectID),
		CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, RevokedAt: t.RevokedAt, LastUsedAt: t.LastUsedAt,
	}
}

func toInvite(v access.InviteView) dto.Invite {
	return dto.Invite{
		ID: v.ID.String(), Email: v.Email, Name: v.Name, OrgAdmin: v.OrgAdmin, Project: v.Project, Role: string(v.Role),
		State: string(v.State), CreatedBy: v.CreatedBy.String(), CreatedAt: v.CreatedAt, ExpiresAt: v.ExpiresAt,
		UsedAt: v.UsedAt, UsedBy: idString(v.UsedBy), RevokedAt: v.RevokedAt,
	}
}

func toAuditEvent(e domain.AuditEvent) dto.AuditEvent {
	return dto.AuditEvent{
		ID: e.ID.String(), OccurredAt: e.OccurredAt, ActorUserID: e.ActorUserID.String(), TokenID: e.TokenID.String(),
		TokenKind: string(e.TokenKind), Action: e.Action, Outcome: string(e.Outcome), ProjectID: idString(e.ProjectID),
		TargetType: e.TargetType, TargetID: e.TargetID, Detail: e.Detail, RequestID: e.RequestID,
	}
}

// --- knowledge ---

func toDocument(d domain.Document) dto.Document {
	return dto.Document{
		ID: d.ID.String(), Project: d.Project, Path: d.Path, Title: d.Title, Type: string(d.Type), Owner: d.Owner,
		Tags: nonNil(d.Tags), Pinned: d.Pinned, ReviewBy: d.ReviewBy, CodePaths: d.CodePaths, Version: d.Version, Body: d.Body,
	}
}

func toDocumentView(v knowledge.DocumentView) dto.DocumentView {
	return dto.DocumentView{
		Document: toDocument(v.Document), Revision: v.Revision,
		Citation: domain.Citation(v.Document.Project, v.Document.Path, v.Revision),
		Flag:     toFlag(v.Flag),
	}
}

func toFlag(f *domain.DocumentFlag) *dto.DocumentFlag {
	if f == nil {
		return nil
	}
	return &dto.DocumentFlag{FlaggedAt: f.FlaggedAt, Ref: f.Ref, Paths: nonNil(f.Paths)}
}

func toProposal(p domain.Proposal) dto.Proposal {
	var more []string
	for _, id := range p.MoreNoteIDs {
		more = append(more, id.String())
	}
	return dto.Proposal{
		MoreNotes: more,
		ID:        p.ID.String(), Project: p.Document.Project, Action: string(p.Kind), Status: string(p.Status),
		Document: toDocument(p.Document), BaseVersion: p.BaseVersion, BasePath: p.BasePath, Rationale: p.Rationale,
		FromNote: idString(p.SourceNoteID), ProposedBy: p.ProposedBy.String(), ProposedVia: string(p.ProposedTokenKind),
		CreatedAt: p.CreatedAt, ReviewedBy: idString(p.ReviewedBy), ReviewNote: p.ReviewNote, Commit: p.CommitRevision,
		DecidedAt: p.DecidedAt,
	}
}

// toProposalSummary drops the body, which listings do not need.
func toProposalSummary(p domain.Proposal) dto.Proposal {
	b := toProposal(p)
	b.Document.Body = ""
	return b
}

func toPerson(p domain.Person) dto.Person { return dto.Person{Name: p.Name, Email: p.Email} }

func toProposalView(v knowledge.ProposalView) dto.ProposalView {
	out := dto.ProposalView{Proposal: toProposal(v.Proposal), Proposer: toPerson(v.Proposer), Diff: review.ProposalDiff(v)}
	if v.Reviewer != nil {
		out.Reviewer = new(toPerson(*v.Reviewer))
	}
	return out
}

// toProposeInput checks the enumerations and IDs of a proposal request.
func toProposeInput(project string, req dto.ProposeRequest) (knowledge.ProposeInput, error) {
	kind, err := domain.ParseProposalKind(req.Action)
	if err != nil {
		return knowledge.ProposeInput{}, err
	}
	in := knowledge.ProposeInput{
		Project: project, Kind: kind, BaseVersion: req.BaseVersion, Path: req.Path, Title: req.Title,
		Owner: req.Owner, Tags: req.Tags, Pinned: req.Pinned, ReviewBy: req.ReviewBy, CodePaths: req.CodePaths, Body: req.Body, Rationale: req.Rationale,
	}
	if in.DocumentID, err = parseOptionalID(req.DocumentID); err != nil {
		return knowledge.ProposeInput{}, err
	}
	if in.FromNote, err = parseOptionalID(req.FromNote); err != nil {
		return knowledge.ProposeInput{}, err
	}
	for _, raw := range req.MoreNotes {
		id, err := domain.ParseID(raw)
		if err != nil {
			return knowledge.ProposeInput{}, err
		}
		in.MoreNotes = append(in.MoreNotes, id)
	}
	if req.Type != "" {
		if in.Type, err = domain.ParseDocType(req.Type); err != nil {
			return knowledge.ProposeInput{}, err
		}
	}
	return in, nil
}

func toSection(h port.ChunkHit, revision string) dto.Section {
	return dto.Section{
		Document: toDocument(h.Document), Heading: h.Chunk.Heading, Text: h.Chunk.Text,
		Citation: domain.Citation(h.Document.Project, h.Document.Path, revision), Score: h.Score,
	}
}

func toSearchResult(r assembly.SearchResult) dto.SearchResult {
	out := dto.SearchResult{Revision: r.Revision, Sections: make([]dto.Section, 0, len(r.Sections))}
	for _, h := range r.Sections {
		out.Sections = append(out.Sections, toSection(h, r.Revision))
	}
	for _, n := range r.Notes {
		out.Notes = append(out.Notes, toNoteView(n))
	}
	return out
}

func toContext(b assembly.Bundle) dto.Context {
	out := dto.Context{
		Project: b.Project, Revision: b.Revision, EstimatedTokens: b.EstimatedTokens,
		Pinned: []dto.Pinned{}, Sections: []dto.Section{}, Notes: []dto.Note{}, Omitted: []dto.Omitted{},
	}
	for _, d := range b.Pinned {
		out.Pinned = append(out.Pinned, dto.Pinned{Document: toDocument(d), Citation: domain.Citation(d.Project, d.Path, b.Revision)})
	}
	for _, h := range b.Sections {
		out.Sections = append(out.Sections, toSection(h, b.Revision))
	}
	for _, n := range b.Notes {
		out.Notes = append(out.Notes, toNoteView(n))
	}
	for _, o := range b.Omitted {
		out.Omitted = append(out.Omitted, dto.Omitted{Kind: o.Kind, ID: o.ID.String(), Path: o.Path, Title: o.Title})
	}
	return out
}

// --- notes ---

func toNote(n domain.Note) dto.Note {
	return dto.Note{
		ID: n.ID.String(), Text: n.Text, Tags: nonNil(n.Tags), Status: string(n.Status), AuthorID: n.AuthorID.String(),
		Via: string(n.TokenKind), Label: n.TokenLabel, CreatedAt: n.CreatedAt, ChangedAt: n.StatusChangedAt,
	}
}

func toNoteView(v assembly.NoteView) dto.Note {
	b := toNote(v.Note)
	b.Author = v.AuthorEmail
	return b
}
