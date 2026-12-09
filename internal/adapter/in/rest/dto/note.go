package dto

import "time"

// Note is an unverified fact shared by a developer or an agent.
type Note struct {
	ID        string     `json:"id"`
	Text      string     `json:"text"`
	Tags      []string   `json:"tags"`
	Status    string     `json:"status"`
	AuthorID  string     `json:"author_id"`
	Author    string     `json:"author,omitempty"`
	Via       string     `json:"via"`
	Label     string     `json:"label,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ChangedAt *time.Time `json:"status_changed_at,omitzero"`
}

// AddNoteRequest shares a note.
type AddNoteRequest struct {
	Text string   `json:"text"`
	Tags []string `json:"tags,omitempty"`
}

// DismissNoteRequest dismisses a note.
type DismissNoteRequest struct {
	Reason string `json:"reason,omitempty"`
}

// DismissNotesRequest dismisses several notes with one reason.
type DismissNotesRequest struct {
	IDs    []string `json:"ids"`
	Reason string   `json:"reason,omitempty"`
}

// DismissedNotes says how many notes were dismissed.
type DismissedNotes struct {
	Dismissed int `json:"dismissed"`
}
