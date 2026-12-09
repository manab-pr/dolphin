package errmsg

// Notes.
const (
	NoNotesGiven = "name at least one note"
	// TooManyNotes: the most at once.
	TooManyNotes = "at most %d notes at once"
	// NotesPerHourReached: the limit.
	NotesPerHourReached = "this token has added %d notes in the last hour, which is the most one token may; keep the rest for later, or put what belongs together in one note"
	// NoteNotFound: the note id, the project slug.
	NoteNotFound = "note %s in project %q"
	// NoteNotActive: the note id, its status.
	NoteNotActive = "note %s is %s, not active"
	// NoteClosed: the note id.
	NoteClosed = "note %s is no longer active"
)
