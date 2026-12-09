package errmsg

// The dolphin and hub command-line tools.
const (
	TokenNotSet     = "no token for this hub; run dolphin login, or set DOLPHIN_TOKEN"
	LocalOneProject = "local mode has one project; -p applies only to a team hub"
	NoHubOrLocal    = "no hub given and dolphin is not set up on this machine: run dolphin login to use your team's hub, or dolphin init to use dolphin on your own"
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
	ConnectNeedsHuman = "connect needs your human token, from dolphin login or DOLPHIN_TOKEN, not an agent token"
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

// dolphin login, logout and invites.
const (
	LoginNoHub = "give the hub's address: dolphin login https://hub.example.com"
	// LoginSecretInvalid: the invite prefix, the token prefix.
	LoginSecretInvalid = "that is neither an invite code (%s...) nor a token (%s...)"
	LoginNeedsHuman    = "that is an agent token; log in with an invite code or your human token"
	LoginNoSecret      = "no invite code or token given"
	InvitesNeedHub     = "invites are for a team hub; local mode has one person"
	// UserRefNotFound: the ID or email given.
	UserRefNotFound = "no user %q in your org; see dolphin users"
	LoginNoSSO      = "this hub has no single sign-on; log in with an invite code from an admin"
	// LoginSSOFailed: the hub's reason.
	LoginSSOFailed  = "single sign-on failed: %s"
	LoginSSOTimeout = "single sign-on did not finish within 10 minutes; run dolphin login --sso again"
	LoginSSOAnswer  = "the hub's answer to single sign-on had no sign-in code; run dolphin login --sso again"
	WebNeedsHub     = "the web page is served by a team hub; in local mode, use dolphin proposals and dolphin review"
)

// dolphin project delete.
const (
	ProjectDeleteNeedsHub = "local mode has one project, which cannot be deleted; remove ~/.dolphin to start over"
	// ProjectDeleteConfirm: the slug, the slug.
	ProjectDeleteConfirm = "deleting %q cannot be undone; run it in a terminal to confirm, or pass --confirm %s"
	// ProjectDeleteMismatch: the slug.
	ProjectDeleteMismatch = "that is not %q; nothing was deleted"
)

// dolphin embeddings.
const (
	EmbeddingsLocalOnly = "a team hub's embeddings are set on the server, with DOLPHIN_EMBEDDINGS_MODEL and related variables; see https://manab-pr.github.io/dolphin/guides/embeddings/"
	// EmbeddingsCheckFailed: the URL, the error.
	EmbeddingsCheckFailed = "the embeddings API at %s did not work, so nothing was saved: %v"
)

// dolphin import.
const (
	ImportNothing = "found no Markdown or agent instruction files there"
	// ImportTooMany: the number found, the most one run takes.
	ImportTooMany = "found %d files, more than the %d one run takes; import a directory at a time"
	// ImportSomeRefused: how many.
	ImportSomeRefused = "%d files were refused; see the reasons above"
	// ImportSamePath: the other file.
	ImportSamePath = "comes to the same document as %s"
	// ImportTooLarge: the file's size and the limit, in KiB.
	ImportTooLarge = "is %d KiB, over the %d KiB a document may be; split it"
	ImportNotText  = "is not UTF-8 text"
	ImportEmpty    = "is empty"
)

// dolphin doctor.
const (
	// DoctorFailed: how many checks.
	DoctorFailed = "%d checks failed; see the fixes above"
)

// dolphin migrate.
const (
	MigrateNeedsHub = "migrate sends the local store to a team hub: log in first with dolphin login <hub-url>"
	// MigrateNoLocal: the local store's directory, the error.
	MigrateNoLocal    = "the local store in %s does not open: %v"
	MigrateLocalEmpty = "dolphin was never set up on this machine, so there is nothing to send"
)

// dolphin dismiss.
const (
	DismissNothing         = "name the notes to dismiss, or give --duplicates"
	DismissDuplicatesOrIDs = "give note ids or --duplicates, not both"
)
