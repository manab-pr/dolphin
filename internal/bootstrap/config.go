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
	"strconv"
	"strings"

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
	// Mem0URL, when set, is a Mem0 server that holds copies of notes so
	// that agents find them by meaning. Empty turns it off.
	Mem0URL string
	// Mem0APIKey is sent to the Mem0 server as X-API-Key.
	Mem0APIKey string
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
		Mem0URL:     strings.TrimRight(getenv("DOLPHIN_MEM0_URL"), "/"),
		Mem0APIKey:  getenv("DOLPHIN_MEM0_API_KEY"),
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
	if cfg.Mem0URL != "" {
		u, err := url.Parse(cfg.Mem0URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Config{}, fmt.Errorf(errmsg.Mem0URLInvalid, cfg.Mem0URL)
		}
		if cfg.Mem0APIKey == "" {
			return Config{}, errors.New(errmsg.Mem0KeyRequired)
		}
	}
	return cfg, nil
}
