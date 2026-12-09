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
	// PgvectorMissing: the database's error.
	PgvectorMissing = "the database needs the pgvector extension: run the pgvector/pgvector:pg17-trixie image instead of postgres:17 (same data directory), install pgvector on your server, or have an administrator run \"create extension vector;\" (%v)"
	// EmbeddingsURLInvalid: the raw value.
	EmbeddingsURLInvalid    = "the embeddings URL must be an http(s) URL, got %q"
	EmbeddingsModelRequired = "the embeddings URL is set but the model is not; set DOLPHIN_EMBEDDINGS_MODEL (or --model)"
	// EmbeddingsKeyRequired: the URL.
	EmbeddingsKeyRequired = "%s needs an API key; set DOLPHIN_EMBEDDINGS_API_KEY"
	// PublicURLInvalid: the raw value.
	PublicURLInvalid       = "DOLPHIN_PUBLIC_URL must be the hub's address, such as https://hub.acme.com, with no path; got %q"
	NotifyURLInvalid       = "DOLPHIN_NOTIFY_WEBHOOK_URL must be an http(s) URL"
	NotifyFormatWithoutURL = "DOLPHIN_NOTIFY_WEBHOOK_FORMAT is set but DOLPHIN_NOTIFY_WEBHOOK_URL is not"
	// NotesPerHourInvalid: the most allowed, the raw value.
	NotesPerHourInvalid = "DOLPHIN_NOTES_PER_HOUR must be a whole number from 0 to %d, got %q"
	// SecretScanInvalid: the raw value.
	SecretScanInvalid      = "DOLPHIN_SECRET_SCAN must be refuse or off, got %q"
	NotifyDigestWithoutURL = "DOLPHIN_NOTIFY_DIGEST_HOURS is set but DOLPHIN_NOTIFY_WEBHOOK_URL is not"
	// NotifyDigestHoursInvalid: the maximum, the raw value.
	NotifyDigestHoursInvalid = "DOLPHIN_NOTIFY_DIGEST_HOURS must be a number of hours from 0 (no digest) to %d, got %q"
	// NotifyDigestNoteDaysInvalid: the maximum, the raw value.
	NotifyDigestNoteDaysInvalid = "DOLPHIN_NOTIFY_DIGEST_NOTE_DAYS must be a number of days from 1 to %d, got %q"
	// NotifyFormatInvalid: the raw value.
	NotifyFormatInvalid = "DOLPHIN_NOTIFY_WEBHOOK_FORMAT must be slack, discord, teams or json, got %q"
	// OIDCIssuerInvalid: the raw value.
	OIDCIssuerInvalid     = "DOLPHIN_OIDC_ISSUER must be the provider's https issuer URL, such as https://acme.okta.com; got %q"
	OIDCIssuerRequired    = "DOLPHIN_OIDC_* settings are set but DOLPHIN_OIDC_ISSUER is not"
	OIDCClientIDRequired  = "DOLPHIN_OIDC_ISSUER is set but DOLPHIN_OIDC_CLIENT_ID is not"
	OIDCPublicURLRequired = "single sign-on needs DOLPHIN_PUBLIC_URL, the address the provider sends people back to"
	// OIDCDomainInvalid: the domain.
	OIDCDomainInvalid = "DOLPHIN_OIDC_ALLOWED_DOMAINS has %q, which is not an email domain such as acme.com"
	// OIDCTrustEmailInvalid: the raw value.
	OIDCTrustEmailInvalid = "DOLPHIN_OIDC_TRUST_EMAIL must be true or false, got %q"
	// MaxTokenDaysInvalid: the maximum, the raw value.
	MaxTokenDaysInvalid = "DOLPHIN_MAX_TOKEN_DAYS must be a number of days from 0 to %d, got %q"
	// WebSessionHoursInvalid, WebSessionIdleHoursInvalid: the maximum, the raw value.
	WebSessionHoursInvalid     = "DOLPHIN_WEB_SESSION_HOURS must be a number of hours from 1 to %d, got %q"
	WebSessionIdleHoursInvalid = "DOLPHIN_WEB_SESSION_IDLE_HOURS must be a number of hours from 0 (no limit) to %d, got %q"
	// AuditRetentionInvalid: the minimum, the maximum, the raw value.
	AuditRetentionInvalid = "DOLPHIN_AUDIT_RETENTION_DAYS must be 0 (keep for good) or a number of days from %d to %d, got %q"
	// TrustedProxyInvalid: the value.
	TrustedProxyInvalid  = "DOLPHIN_TRUSTED_PROXIES must be addresses or CIDR ranges, such as 10.0.0.0/8; %q is neither"
	FirstAdminIncomplete = "set all of DOLPHIN_BOOTSTRAP_ORG_SLUG, _ORG_NAME, _ADMIN_EMAIL and _ADMIN_NAME, or none"
	// BootstrapRecoverInvalid: the raw value.
	BootstrapRecoverInvalid = "DOLPHIN_BOOTSTRAP_RECOVER must be true or false, got %q"
	// EmbeddingsModelInvalid: the raw value.
	EmbeddingsModelInvalid = "the embeddings model %q is not a valid model name"
)

// Local mode.
const (
	LocalNotSetUp = "dolphin is not set up on this machine; run: dolphin init"
	// LocalCredentialsLost: the credentials file, the directory.
	LocalCredentialsLost = "%s is missing but %s already holds data; restore the file, or move the directory away and run dolphin init again"
	// LocalCredentialsInvalid: the credentials file, the error.
	LocalCredentialsInvalid = "%s is not valid; restore it from a backup: %v"
	// LoginFileInvalid: the login file, the error.
	LoginFileInvalid = "%s is not valid; run dolphin login again, or delete it: %v"
	// LocalEmbeddingsInvalid: the settings file, the error.
	LocalEmbeddingsInvalid = "%s is not valid; fix it, or run dolphin embeddings off: %v"
)
