package web

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

// unchangedDays is how long a document goes without an approved change
// before the usage page lists it as old.
const unchangedDays = 180

// usagePeriods are the periods the usage page offers, in days.
var usagePeriods = []int{7, 30, 90, 365}

type usageData struct {
	Project domain.Project
	Report  knowledge.Report
	Periods []int
	// Unread are the documents nobody was given in the period, and Old
	// those with no approved change for UnchangedDays.
	Unread, Old   []knowledge.DocumentUsage
	UnchangedDays int
	// Due are the documents past their review-by day, the longest first.
	Due []knowledge.DocumentUsage
	// Changed are the documents whose code was reported as changed.
	Changed []knowledge.DocumentUsage
}

// handleUsage shows how a project's knowledge was used. The use case
// lets approvers only see it.
func (s *server) handleUsage(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ctx := r.Context()
	me, err := s.access.Whoami(ctx, p)
	if err != nil {
		s.renderError(w, r, nil, err)
		return
	}
	project, err := s.access.AuthorizeProject(ctx, p, r.PathValue("project"), domain.RoleReader)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	// A period that is no number is read as the default one.
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	rep, err := s.knowledge.Usage(ctx, p, project.Slug, days)
	if err != nil {
		s.renderError(w, r, &me, err)
		return
	}
	data := usageData{Project: project, Report: rep, Periods: usagePeriods, UnchangedDays: unchangedDays}
	cutoff := time.Now().Add(-unchangedDays * 24 * time.Hour)
	today := time.Now().UTC().Format(time.DateOnly)
	for _, d := range rep.Documents {
		if d.Document.ReviewBy != "" && d.Document.ReviewBy < today {
			data.Due = append(data.Due, d)
		}
		if d.Flag != nil {
			data.Changed = append(data.Changed, d)
		}
		if d.Reads == 0 {
			data.Unread = append(data.Unread, d)
		}
		if d.LastChangedAt != nil && d.LastChangedAt.Before(cutoff) {
			data.Old = append(data.Old, d)
		}
	}
	slices.SortStableFunc(data.Due, func(a, b knowledge.DocumentUsage) int {
		return cmp.Compare(a.Document.ReviewBy, b.Document.ReviewBy)
	})
	s.render(w, r, http.StatusOK, "usage", &me, data)
}
