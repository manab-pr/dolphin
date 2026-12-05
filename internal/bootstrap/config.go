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
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/manab-pr/dolphin/internal/adapter/out/webhook"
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
		return "", fmt.Errorf(errmsg.PublicURLInvalid, raw)
	}
	return raw, nil
}

// NotifyConfig locates the webhook that is told about proposals.
type NotifyConfig struct {
	// WebhookURL turns notices on when set. It usually holds a secret.
	WebhookURL string
	// Format is the body the webhook takes: slack, discord, teams or json.
	Format webhook.Format
}

// Enabled reports whether notices are on.
func (n NotifyConfig) Enabled() bool { return n.WebhookURL != "" }

// loadNotify reads and checks the notice settings.
func loadNotify(getenv func(string) string) (NotifyConfig, error) {
	raw := strings.TrimSpace(getenv("DOLPHIN_NOTIFY_WEBHOOK_URL"))
	format := strings.ToLower(strings.TrimSpace(getenv("DOLPHIN_NOTIFY_WEBHOOK_FORMAT")))
	if raw == "" {
		if format != "" {
			return NotifyConfig{}, errors.New(errmsg.NotifyFormatWithoutURL)
		}
		return NotifyConfig{}, nil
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
	return NotifyConfig{WebhookURL: raw, Format: f}, nil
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
		return e, fmt.Errorf(errmsg.EmbeddingsURLInvalid, e.URL)
	}
	if u.Hostname() == "api.openai.com" && e.APIKey == "" {
		return e, fmt.Errorf(errmsg.EmbeddingsKeyRequired, e.URL)
	}
	return e, nil
}

// KnowledgeDir is where the org knowledge repositories live.
func (c Config) KnowledgeDir() string { return filepath.Join(c.DataDir, "knowledge") }

// LoadConfig reads configuration through getenv, which is os.Getenv outside
// tests.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		HTTPAddr:    cmp.Or(getenv("DOLPHIN_HTTP_ADDR"), ":8080"),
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
	if cfg.PublicURL, err = loadPublicURL(getenv("DOLPHIN_PUBLIC_URL")); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
