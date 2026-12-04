package errmsg

// The dolphin and hub command-line tools.
const (
	TokenNotSet     = "DOLPHIN_TOKEN is not set; give --token or ask an admin for a human token"
	LocalOneProject = "local mode has one project; -p applies only to a team hub"
	NoHubOrLocal    = "no hub given and dolphin is not set up on this machine: set DOLPHIN_URL to use your team's hub, or run dolphin init to use dolphin on your own"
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

	// ServerNameInvalid: the name.
	ServerNameInvalid = "--name %q may hold only letters, digits, - and _"
	NoAgentsFound     = "found none of Claude Code, Codex, Cursor or Antigravity here; name the agent, for example: dolphin connect codex"
	// AgentUnknown: the name given, the known agents.
	AgentUnknown = "unknown agent %q; use one of %s"
	// AgentNotInstalled: the agent's name, its program.
	AgentNotInstalled = "%s is not installed here: %q is not on your PATH"
	ConnectNeedsHuman = "connect needs your human token in DOLPHIN_TOKEN, not an agent token"
	// TokenLeftActive: the token id, the error.
	TokenLeftActive = "token %s could not be revoked and is still active; revoke it with dolphin token revoke: %v"
	// InstructionsUnclosed: the begin marker, the end marker.
	InstructionsUnclosed = "found %s without %s; fix the file, then run again"
	// HubInitMissing: the flag.
	HubInitMissing = "give --%s"
	// HubInitBadValue: the flag, the value.
	HubInitBadValue        = "%s %q is not valid"
	HubInitACMENeedsDomain = "--acme-email needs --domain"
	HubInitNoDocker        = "this needs Docker with the Compose plugin; install it from https://docs.docker.com/engine/install/"
	// HubInitStartFailed: the error, the directory.
	HubInitStartFailed = "the stack did not start: %v\nSee: cd %s && docker compose ps && docker compose logs"
)

// dolphin embeddings.
const (
	EmbeddingsLocalOnly = "a team hub's embeddings are set on the server, with DOLPHIN_EMBEDDINGS_MODEL and related variables; see docs/operations.md"
	// EmbeddingsCheckFailed: the URL, the error.
	EmbeddingsCheckFailed = "the embeddings API at %s did not work, so nothing was saved: %v"
)
