package errmsg

// Semantic memory (Mem0).
const (
	// Mem0Status: the HTTP method, the path, the status, the server's message.
	Mem0Status = "mem0 %s %s answered %s: %s"
	// Mem0NoResult: the note id.
	Mem0NoResult = "mem0 stored nothing for note %s"
	Mem0Off      = "mem0 is off: set DOLPHIN_MEM0_URL and DOLPHIN_MEM0_API_KEY"
	// Mem0NotFound is internal: a delete of a memory that is already gone.
	Mem0NotFound = "mem0: not found"
)
