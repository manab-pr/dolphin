package errmsg

// Hub configuration from DOLPHIN_* environment variables.
const (
	DatabaseURLRequired = "DOLPHIN_DATABASE_URL is required"
	// RateLimitInvalid: the raw value.
	RateLimitInvalid = "DOLPHIN_RATE_LIMIT must be a number of requests per second, 0 or more, got %q"
	// AutoMigrateInvalid: the raw value.
	AutoMigrateInvalid = "DOLPHIN_AUTO_MIGRATE must be true or false, got %q"
	// LogLevelInvalid: the raw value.
	LogLevelInvalid = "DOLPHIN_LOG_LEVEL must be debug, info, warn or error, got %q"
	// LogFormatInvalid: the raw value.
	LogFormatInvalid = "DOLPHIN_LOG_FORMAT must be json or text, got %q"
	// Mem0URLInvalid: the raw value.
	Mem0URLInvalid  = "DOLPHIN_MEM0_URL must be an http(s) URL, got %q"
	Mem0KeyRequired = "DOLPHIN_MEM0_API_KEY is required when DOLPHIN_MEM0_URL is set"
)

// Local mode.
const (
	LocalNotSetUp = "dolphin is not set up on this machine; run: dolphin init"
	// LocalCredentialsLost: the credentials file, the directory.
	LocalCredentialsLost = "%s is missing but %s already holds data; restore the file, or move the directory away and run dolphin init again"
	// LocalCredentialsInvalid: the credentials file, the error.
	LocalCredentialsInvalid = "%s is not valid; restore it from a backup: %v"
)
