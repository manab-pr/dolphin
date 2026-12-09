package errmsg

// The REST API.
const (
	// WebDismissedSome: how many were dismissed, the error.
	WebDismissedSome = "dismissed %d, then stopped: %s"
	// BodyTooLarge: the limit in bytes.
	BodyTooLarge = "request body is larger than %d bytes"
	// BodyNotJSON: the decoder's error.
	BodyNotJSON = "request body is not valid JSON for this endpoint: %v"
	// NotANumber: the parameter name.
	NotANumber = "%s must be a number"
	// NotABool: the parameter name.
	NotABool    = "%s must be true or false"
	RateLimited = "too many requests; slow down and retry"
)

// The web page.
const (
	WebPageNotFound = "there is no such page"
	WebFormInvalid  = "the form could not be read"
	// WebNoteStatusInvalid: the status.
	WebNoteStatusInvalid = "status must be active, promoted, dismissed or all, got %q"
	WebConfirmEmail      = "type the person's email address to confirm"
	WebConfirmSlug       = "type the project's slug to confirm"
	WebChoosePerson      = "choose a person"
	WebOutcomeInvalid    = "outcome must be ok or denied"
	WebLifetimeInvalid   = "choose one of the lifetimes offered"
	WebRevokeOwnSession  = "this is the session you are using; sign out to end it"
	// WebStatusInvalid: the value given.
	WebStatusInvalid = "status must be pending, approved, rejected, withdrawn or all, got %q"
	WebSSOCLIInvalid = "this sign-in link is not one dolphin login makes; run dolphin login --sso again"
)
