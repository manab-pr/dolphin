package errmsg

// Embeddings.
const (
	// EmbeddingsStatus: the URL, the status, the provider's message.
	EmbeddingsStatus = "embedding endpoint %s answered %s: %s"
	// EmbeddingsCount: the number of texts sent, the number of vectors
	// returned.
	EmbeddingsCount = "embedding endpoint returned %d vectors for %d texts"
	// EmbeddingsIndex: the index the provider returned.
	EmbeddingsIndex = "embedding endpoint returned a vector for text %d, which was not sent"
	EmbeddingsEmpty = "embedding endpoint returned an empty vector"
	EmbeddingsOff   = "embeddings are off: set DOLPHIN_EMBEDDINGS_MODEL"
)
