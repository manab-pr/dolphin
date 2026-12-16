// Package bootstrap is the composition root: it reads configuration, builds
// the concrete adapters and wires them into the use cases.
//
// It is the only package that knows which adapter implements which port.
// Swapping a database or provider is a change here and nowhere else.
package bootstrap

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/manab-pr/dolphin/internal/adapter/out/webhook"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Config is the hub's runtime configuration, read from the environment.
type Config struct {
	HTTPAddr    string
	DatabaseURL string
	// AutoMigrate applies pending schema migrations when the hub starts.
	AutoMigrate bool
	LogLevel    slog.Level
	LogFormat   string // "json" or "text"
	// DataDir holds the knowledge repositories. Back it up together with
	// the database.
	DataDir string
	// RateLimit is the sustained requests per second allowed per token,
	// with bursts of twice that. Zero turns limiting off.
	RateLimit float64
	// Embeddings configures finding knowledge by meaning. Its zero value
	// turns that off.
	Embeddings EmbeddingsConfig
	// Notify configures notices about proposals. Its zero value turns
	// them off.
	Notify NotifyConfig
	// PublicURL is the address people reach the hub at, such as
	// https://hub.acme.com. Notices link to the web page with it. Empty
	// means unknown.
	PublicURL string
	// OIDC configures single sign-on. Its zero value turns it off.
	OIDC OIDCConfig
	// TrustedProxies are the proxies in front of the hub, such as a load
	// balancer, whose X-Forwarded-For header names the client.
	TrustedProxies []netip.Prefix
	// MaxTokenDays, when set, is the longest any new token lives, in days.
	// A token asked to live longer, or forever, gets this lifetime.
	MaxTokenDays int
	// WebSessionHours is how long a web page session lasts at most, and
	// WebSessionIdleHours how long it may go unused; 0 there means no
	// idle limit.
	WebSessionHours, WebSessionIdleHours int
	// NotesPerHour is how many notes one token may add in an hour; 0
	// means no limit.
	NotesPerHour int
	// AllowSecrets turns off the refusal of notes and proposals that look
	// as if they hold a credential.
	AllowSecrets bool
	// AuditRetentionDays, when set, is how long audit events are kept.
	// Zero keeps them for good.
	AuditRetentionDays int
	// FirstAdmin, when set, is the org and admin the hub makes sure exist
	// when it starts, for hosts where nobody can run `hub bootstrap`.
	FirstAdmin *access.BootstrapInput
}

// HTTPAddr is the listen address: DOLPHIN_HTTP_ADDR, or else the port in
// PORT, which hosts such as Render, Heroku and Railway set, or else :8080.
func HTTPAddr(getenv func(string) string) string {
	if addr := getenv("DOLPHIN_HTTP_ADDR"); addr != "" {
		return addr
	}
	if port := strings.TrimSpace(getenv("PORT")); port != "" {
		return ":" + port
	}
	return ":8080"
}

// loadTrustedProxies reads DOLPHIN_TRUSTED_PROXIES: comma-separated
// addresses or CIDR ranges, such as 10.0.0.0/8.
func loadTrustedProxies(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for v := range strings.SplitSeq(raw, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		p, err := netip.ParsePrefix(v)
		if err != nil {
			a, aerr := netip.ParseAddr(v)
			if aerr != nil {
				return nil, fmt.Errorf(errmsg.TrustedProxyInvalid, v)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// loadFirstAdmin reads DOLPHIN_BOOTSTRAP_*: all four, or none.
func loadFirstAdmin(getenv func(string) string) (*access.BootstrapInput, error) {
	in := access.BootstrapInput{
		OrgSlug: strings.TrimSpace(getenv("DOLPHIN_BOOTSTRAP_ORG_SLUG")),
		OrgName: strings.TrimSpace(getenv("DOLPHIN_BOOTSTRAP_ORG_NAME")),
		Email:   strings.TrimSpace(getenv("DOLPHIN_BOOTSTRAP_ADMIN_EMAIL")),
		Name:    strings.TrimSpace(getenv("DOLPHIN_BOOTSTRAP_ADMIN_NAME")),
	}
	if in == (access.BootstrapInput{}) {
		if getenv("DOLPHIN_BOOTSTRAP_RECOVER") != "" {
			return nil, errors.New(errmsg.FirstAdminIncomplete)
		}
		return nil, nil
	}
	if in.OrgSlug == "" || in.OrgName == "" || in.Email == "" || in.Name == "" {
		return nil, errors.New(errmsg.FirstAdminIncomplete)
	}
	if raw := strings.TrimSpace(getenv("DOLPHIN_BOOTSTRAP_RECOVER")); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf(errmsg.BootstrapRecoverInvalid, raw)
		}
		in.Recover = v
	}
	return &in, nil
}

// OIDCConfig locates an OpenID Connect provider and says who it lets in.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	// Org is the slug of the org people sign in to; empty means the only
	// one.
	Org string
	// AllowedDomains are email domains, in lower case, whose people get
	// an account when they first sign in.
	AllowedDomains []string
	// TrustEmail accepts email addresses the provider does not say it
	// verified.
	TrustEmail bool
}

// Enabled reports whether single sign-on is on.
func (o OIDCConfig) Enabled() bool { return o.Issuer != "" }

// RedirectPath is the hub's callback for the provider, under its public
// URL.
const RedirectPath = "/web/sso/callback"

// emailDomain is a lower-case DNS name.
var emailDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// loadOIDC reads and checks the single sign-on settings. They need the
// public URL, which the provider sends people back to.
func loadOIDC(getenv func(string) string, publicURL string) (OIDCConfig, error) {
	o := OIDCConfig{
		Issuer:       strings.TrimRight(strings.TrimSpace(getenv("DOLPHIN_OIDC_ISSUER")), "/"),
		ClientID:     strings.TrimSpace(getenv("DOLPHIN_OIDC_CLIENT_ID")),
		ClientSecret: getenv("DOLPHIN_OIDC_CLIENT_SECRET"),
		Org:          strings.TrimSpace(getenv("DOLPHIN_OIDC_ORG")),
	}
	for d := range strings.SplitSeq(getenv("DOLPHIN_OIDC_ALLOWED_DOMAINS"), ",") {
		d = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "@"))
		if d == "" {
			continue
		}
		if !emailDomain.MatchString(d) {
			return OIDCConfig{}, fmt.Errorf(errmsg.OIDCDomainInvalid, d)
		}
		o.AllowedDomains = append(o.AllowedDomains, d)
	}
	if raw := strings.TrimSpace(getenv("DOLPHIN_OIDC_TRUST_EMAIL")); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return OIDCConfig{}, fmt.Errorf(errmsg.OIDCTrustEmailInvalid, raw)
		}
		o.TrustEmail = v
	}
	if o.Issuer == "" {
		if o.ClientID != "" || o.ClientSecret != "" || o.Org != "" || len(o.AllowedDomains) > 0 || o.TrustEmail {
			return OIDCConfig{}, errors.New(errmsg.OIDCIssuerRequired)
		}
		return OIDCConfig{}, nil
	}
	u, err := url.Parse(o.Issuer)
	loopback := err == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && (u.Scheme != "http" || !loopback)) {
		return OIDCConfig{}, fmt.Errorf(errmsg.OIDCIssuerInvalid, redactedURL(o.Issuer, u, err))
	}
	if o.ClientID == "" {
		return OIDCConfig{}, errors.New(errmsg.OIDCClientIDRequired)
	}
	if publicURL == "" {
		return OIDCConfig{}, errors.New(errmsg.OIDCPublicURLRequired)
	}
	return o, nil
}

// redactedURL is raw as an error message may show it: without the password
// someone put in it. u and err are what url.Parse made of raw.
func redactedURL(raw string, u *url.URL, err error) string {
	if err == nil {
		return u.Redacted()
	}
	// It did not parse, so cut by hand: everything between the scheme and
	// the last "@" is the user and password.
	_, rest, ok := strings.Cut(raw, "://")
	at := strings.LastIndex(rest, "@")
	if !ok || at < 0 {
		return raw
	}
	return raw[:len(raw)-len(rest)] + "xxxxx" + rest[at:]
}

// loadPublicURL reads DOLPHIN_PUBLIC_URL: a scheme and host, and no path,
// since the hub serves at the root.
func loadPublicURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf(errmsg.PublicURLInvalid, redactedURL(raw, u, err))
	}
	return raw, nil
}

// NotifyConfig locates the webhook that is told about proposals.
type NotifyConfig struct {
	// WebhookURL turns notices on when set. It usually holds a secret.
	WebhookURL string
	// Format is the body the webhook takes: slack, discord, teams or json.
	Format webhook.Format
	// DigestHours, when not zero, is how often a digest of what waits is
	// sent, and DigestNoteDays how old a note must be to count in it.
	DigestHours    int
	DigestNoteDays int
}

const (
	maxDigestHours        = 7 * 24
	defaultDigestNoteDays = 14
	maxDigestNoteDays     = 365
)

// Enabled reports whether notices are on.
func (n NotifyConfig) Enabled() bool { return n.WebhookURL != "" }

// loadNotify reads and checks the notice settings.
func loadNotify(getenv func(string) string) (NotifyConfig, error) {
	raw := strings.TrimSpace(getenv("DOLPHIN_NOTIFY_WEBHOOK_URL"))
	format := strings.ToLower(strings.TrimSpace(getenv("DOLPHIN_NOTIFY_WEBHOOK_FORMAT")))
	digest, noteDays := strings.TrimSpace(getenv("DOLPHIN_NOTIFY_DIGEST_HOURS")), strings.TrimSpace(getenv("DOLPHIN_NOTIFY_DIGEST_NOTE_DAYS"))
	if raw == "" {
		if format != "" {
			return NotifyConfig{}, errors.New(errmsg.NotifyFormatWithoutURL)
		}
		if digest != "" && digest != "0" {
			return NotifyConfig{}, errors.New(errmsg.NotifyDigestWithoutURL)
		}
		return NotifyConfig{}, nil
	}
	cfg := NotifyConfig{DigestNoteDays: defaultDigestNoteDays}
	if digest != "" {
		v, err := strconv.Atoi(digest)
		if err != nil || v < 0 || v > maxDigestHours {
			return NotifyConfig{}, fmt.Errorf(errmsg.NotifyDigestHoursInvalid, maxDigestHours, digest)
		}
		cfg.DigestHours = v
	}
	if noteDays != "" {
		v, err := strconv.Atoi(noteDays)
		if err != nil || v < 1 || v > maxDigestNoteDays {
			return NotifyConfig{}, fmt.Errorf(errmsg.NotifyDigestNoteDaysInvalid, maxDigestNoteDays, noteDays)
		}
		cfg.DigestNoteDays = v
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		// The URL usually holds a secret, so the message does not repeat it.
		return NotifyConfig{}, errors.New(errmsg.NotifyURLInvalid)
	}
	f, ok := webhook.ParseFormat(cmp.Or(format, string(webhook.FormatSlack)))
	if !ok {
		return NotifyConfig{}, fmt.Errorf(errmsg.NotifyFormatInvalid, format)
	}
	cfg.WebhookURL, cfg.Format = raw, f
	return cfg, nil
}

// EmbeddingsConfig locates an OpenAI-compatible embeddings API.
type EmbeddingsConfig struct {
	// URL is the API's base address. Empty means OpenAI's.
	URL string `json:"url,omitzero"`
	// Model turns embeddings on when set.
	Model  string `json:"model,omitzero"`
	APIKey string `json:"api_key,omitzero"`
}

// Enabled reports whether embeddings are on.
func (e EmbeddingsConfig) Enabled() bool { return e.Model != "" }

// OpenAIURL is the embeddings API used when no URL is given.
const OpenAIURL = "https://api.openai.com/v1"

// modelName accepts the names providers use, such as
// text-embedding-3-small, nomic-embed-text:latest or BAAI/bge-m3.
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,199}$`)

// Check validates the settings and fills in the default URL.
func (e EmbeddingsConfig) Check() (EmbeddingsConfig, error) {
	e.URL = strings.TrimRight(strings.TrimSpace(e.URL), "/")
	e.Model = strings.TrimSpace(e.Model)
	if e.Model == "" {
		if e.URL != "" {
			return e, errors.New(errmsg.EmbeddingsModelRequired)
		}
		return EmbeddingsConfig{}, nil
	}
	if !modelName.MatchString(e.Model) {
		return e, fmt.Errorf(errmsg.EmbeddingsModelInvalid, e.Model)
	}
	if e.URL == "" {
		e.URL = OpenAIURL
	}
	u, err := url.Parse(e.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return e, fmt.Errorf(errmsg.EmbeddingsURLInvalid, redactedURL(e.URL, u, err))
	}
	if u.Hostname() == "api.openai.com" && e.APIKey == "" {
		return e, fmt.Errorf(errmsg.EmbeddingsKeyRequired, e.URL)
	}
	return e, nil
}

// maxTokenDays keeps DOLPHIN_MAX_TOKEN_DAYS inside what the API accepts.
const maxTokenDays = 3650

// defaultNotesPerHour is more than a working agent adds, and few enough
// that a token gone wrong cannot bury a project's notes.
const (
	defaultNotesPerHour = 60
	maxNotesPerHour     = 10000
)

// A web page session lasts 30 days and ends after 7 days without use,
// unless set otherwise; 90 days is the most.
const (
	defaultWebSessionHours     = 30 * 24
	defaultWebSessionIdleHours = 7 * 24
	maxWebSessionHours         = 90 * 24
)

// minAuditRetentionDays keeps a mistyped setting from erasing the trail
// of something that has only just happened.
const minAuditRetentionDays = 30

// KnowledgeDir is where the org knowledge repositories live.
func (c Config) KnowledgeDir() string { return filepath.Join(c.DataDir, "knowledge") }

// LoadConfig reads configuration through getenv, which is os.Getenv outside
// tests.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		HTTPAddr:    HTTPAddr(getenv),
		DatabaseURL: getenv("DOLPHIN_DATABASE_URL"),
		AutoMigrate: true,
		LogFormat:   cmp.Or(strings.ToLower(getenv("DOLPHIN_LOG_FORMAT")), "json"),
		DataDir:     cmp.Or(getenv("DOLPHIN_DATA_DIR"), "./data"),
		RateLimit:   20,
	}
	if raw := getenv("DOLPHIN_RATE_LIMIT"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return Config{}, fmt.Errorf(errmsg.RateLimitInvalid, raw)
		}
		cfg.RateLimit = v
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New(errmsg.DatabaseURLRequired)
	}
	if raw := getenv("DOLPHIN_AUTO_MIGRATE"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf(errmsg.AutoMigrateInvalid, raw)
		}
		cfg.AutoMigrate = v
	}
	if raw := getenv("DOLPHIN_LOG_LEVEL"); raw != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(raw)); err != nil {
			return Config{}, fmt.Errorf(errmsg.LogLevelInvalid, raw)
		}
	}
	if cfg.LogFormat != "json" && cfg.LogFormat != "text" {
		return Config{}, fmt.Errorf(errmsg.LogFormatInvalid, cfg.LogFormat)
	}
	emb, err := EmbeddingsConfig{
		URL:    getenv("DOLPHIN_EMBEDDINGS_URL"),
		Model:  getenv("DOLPHIN_EMBEDDINGS_MODEL"),
		APIKey: getenv("DOLPHIN_EMBEDDINGS_API_KEY"),
	}.Check()
	if err != nil {
		return Config{}, err
	}
	cfg.Embeddings = emb
	if cfg.Notify, err = loadNotify(getenv); err != nil {
		return Config{}, err
	}
	// Render gives each web service its address.
	if cfg.PublicURL, err = loadPublicURL(cmp.Or(getenv("DOLPHIN_PUBLIC_URL"), getenv("RENDER_EXTERNAL_URL"))); err != nil {
		return Config{}, err
	}
	if cfg.OIDC, err = loadOIDC(getenv, cfg.PublicURL); err != nil {
		return Config{}, err
	}
	if cfg.TrustedProxies, err = loadTrustedProxies(getenv("DOLPHIN_TRUSTED_PROXIES")); err != nil {
		return Config{}, err
	}
	if raw := strings.TrimSpace(getenv("DOLPHIN_MAX_TOKEN_DAYS")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > maxTokenDays {
			return Config{}, fmt.Errorf(errmsg.MaxTokenDaysInvalid, maxTokenDays, raw)
		}
		cfg.MaxTokenDays = v
	}
	cfg.WebSessionHours, cfg.WebSessionIdleHours = defaultWebSessionHours, defaultWebSessionIdleHours
	if raw := strings.TrimSpace(getenv("DOLPHIN_WEB_SESSION_HOURS")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > maxWebSessionHours {
			return Config{}, fmt.Errorf(errmsg.WebSessionHoursInvalid, maxWebSessionHours, raw)
		}
		cfg.WebSessionHours = v
	}
	if raw := strings.TrimSpace(getenv("DOLPHIN_WEB_SESSION_IDLE_HOURS")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > maxWebSessionHours {
			return Config{}, fmt.Errorf(errmsg.WebSessionIdleHoursInvalid, maxWebSessionHours, raw)
		}
		cfg.WebSessionIdleHours = v
	}
	cfg.NotesPerHour = defaultNotesPerHour
	if raw := strings.TrimSpace(getenv("DOLPHIN_NOTES_PER_HOUR")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > maxNotesPerHour {
			return Config{}, fmt.Errorf(errmsg.NotesPerHourInvalid, maxNotesPerHour, raw)
		}
		cfg.NotesPerHour = v
	}
	switch raw := strings.ToLower(strings.TrimSpace(getenv("DOLPHIN_SECRET_SCAN"))); raw {
	case "", "refuse":
	case "off":
		cfg.AllowSecrets = true
	default:
		return Config{}, fmt.Errorf(errmsg.SecretScanInvalid, raw)
	}
	if raw := strings.TrimSpace(getenv("DOLPHIN_AUDIT_RETENTION_DAYS")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v != 0 && (v < minAuditRetentionDays || v > maxTokenDays) {
			return Config{}, fmt.Errorf(errmsg.AuditRetentionInvalid, minAuditRetentionDays, maxTokenDays, raw)
		}
		cfg.AuditRetentionDays = v
	}
	if cfg.FirstAdmin, err = loadFirstAdmin(getenv); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
