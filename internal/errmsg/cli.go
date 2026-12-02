package errmsg

// The dolphin and hub command-line tools.
const (
	TokenNotSet = "DOLPHIN_TOKEN is not set; give --token or ask an admin for a human token"
	// HubURLInvalid: the URL.
	HubURLInvalid = "%q is not an http(s) URL; give --url or set DOLPHIN_URL"
	ProjectNotSet = "give --project or set DOLPHIN_PROJECT"
	PinAndUnpin   = "give --pin or --unpin, not both"
	// HubAnswered: the HTTP status.
	HubAnswered = "hub answered %s"
	// HubError: the message, the code.
	HubError = "%s (%s)"
	// FlagOneOf: the flag name, the allowed values, the value given.
	FlagOneOf = "--%s must be one of %s, got %q"
	// DaysRange: the maximum.
	DaysRange = "--days must be between 0 and %d"
)
