package errmsg

// The REST API.
const (
	// BodyTooLarge: the limit in bytes.
	BodyTooLarge = "request body is larger than %d bytes"
	// BodyNotJSON: the decoder's error.
	BodyNotJSON = "request body is not valid JSON for this endpoint: %v"
	// NotANumber: the parameter name.
	NotANumber  = "%s must be a number"
	RateLimited = "too many requests; slow down and retry"
)
