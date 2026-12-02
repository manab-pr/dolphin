package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	mcpadapter "github.com/manab-pr/dolphin/internal/adapter/in/mcp"
	"github.com/manab-pr/dolphin/internal/adapter/in/rest"
	"github.com/manab-pr/dolphin/internal/adapter/out/gitstore"
	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/mem0"
	"github.com/manab-pr/dolphin/internal/adapter/out/postgres"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/app/port"
)

// Version is the hub's version, set at build time with
// -ldflags "-X github.com/manab-pr/dolphin/internal/bootstrap.Version=v1.2.3".
var Version = "dev"

// systemClock tells the real time, in UTC, at the microsecond precision the
// database keeps.
type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// NewLogger builds the process logger from configuration.
func NewLogger(cfg Config, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "text" {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}

// App is the wired hub.
type App struct {
	cfg Config
	log *slog.Logger
	db  *postgres.DB
	// memory is nil when Mem0 is off.
	memory    port.NoteMemory
	Access    *access.Service
	Knowledge *knowledge.Service
	Notes     *note.Service
	Assembly  *assembly.Service
}

// New connects to storage and wires the use cases. Call Close when done.
func New(ctx context.Context, cfg Config, log *slog.Logger) (*App, error) {
	db, err := postgres.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	repos, err := gitstore.New(cfg.KnowledgeDir())
	if err != nil {
		db.Close()
		return nil, err
	}
	store := postgres.NewAccessStore(db)
	records := postgres.NewKnowledgeStore(db)
	clock := systemClock{}
	locker := locallock.New()

	// The interface stays nil, not a nil *mem0.Client, when Mem0 is off.
	var memory port.NoteMemory
	if cfg.Mem0URL != "" {
		memory = mem0.New(mem0.Config{URL: cfg.Mem0URL, APIKey: cfg.Mem0APIKey})
	}

	acc := access.NewService(access.Deps{
		Tx:       db,
		Orgs:     store,
		Users:    store,
		Projects: store,
		Members:  store,
		Tokens:   store,
		Audit:    postgres.NewAuditLog(db),
		Clock:    clock,
	})
	return &App{
		cfg:    cfg,
		log:    log,
		db:     db,
		Access: acc,
		Knowledge: knowledge.NewService(knowledge.Deps{
			Tx:        db,
			Access:    acc,
			Orgs:      store,
			Users:     store,
			Projects:  store,
			Store:     repos,
			Index:     records,
			Proposals: records,
			Notes:     records,
			Locker:    locker,
			Clock:     clock,
			Logger:    log,
		}),
		Notes: note.NewService(note.Deps{
			Tx: db, Access: acc, Notes: records, Clock: clock, Memory: memory, Locker: locker, Logger: log,
		}),
		Assembly: assembly.NewService(assembly.Deps{
			Access: acc, Index: records, Notes: records, Users: store, Memory: memory, Logger: log,
		}),
		memory: memory,
	}, nil
}

// Close releases the hub's resources.
func (a *App) Close() { a.db.Close() }

// Migrate applies pending schema migrations.
func (a *App) Migrate(ctx context.Context) error {
	applied, err := a.db.Migrate(ctx)
	if err != nil {
		return err
	}
	a.log.InfoContext(ctx, "schema is up to date", "applied", applied)
	return nil
}

// Handler returns the hub's HTTP API.
func (a *App) Handler() http.Handler {
	mcp := mcpadapter.NewHandler(mcpadapter.Deps{
		Access: a.Access, Knowledge: a.Knowledge, Notes: a.Notes, Assembly: a.Assembly, Logger: a.log, Version: Version,
	})
	return rest.NewHandler(rest.Deps{
		Access: a.Access, Knowledge: a.Knowledge, Notes: a.Notes, Assembly: a.Assembly, MCP: mcp,
		Ready: a.db.Ping, Logger: a.log, RateLimit: a.cfg.RateLimit,
	})
}

// shutdownGrace is how long in-flight requests get to finish on shutdown.
const shutdownGrace = 15 * time.Second

// Serve runs the HTTP server until ctx is cancelled, then shuts down
// gracefully.
func (a *App) Serve(ctx context.Context) error {
	if a.cfg.AutoMigrate {
		if err := a.Migrate(ctx); err != nil {
			return err
		}
	}
	// Records an approval that was committed but not recorded before the
	// last stop, and brings the search index up to date. A failure leaves
	// reads working on the last good index, so the hub still starts.
	if err := a.Knowledge.ReconcileAll(ctx); err != nil {
		a.log.ErrorContext(ctx, "knowledge reconciliation failed", "error", err)
	}
	go a.reconcileLoop(ctx)
	if a.memory != nil {
		a.checkMemory(ctx)
		go a.Notes.RunMemorySync(ctx, memorySyncInterval)
	}

	listener, err := net.Listen("tcp", a.cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", a.cfg.HTTPAddr, err)
	}
	srv := &http.Server{
		Handler:           a.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()
	a.log.InfoContext(ctx, "hub listening", "addr", listener.Addr().String())

	select {
	case err := <-serveErr:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	a.log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shut down http server: %w", err)
	}
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	return nil
}

// reconcileInterval is how often the hub checks that its records match the
// knowledge history.
const reconcileInterval = time.Minute

func (a *App) reconcileLoop(ctx context.Context) {
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.Knowledge.ReconcileAll(ctx); err != nil && ctx.Err() == nil {
				a.log.ErrorContext(ctx, "knowledge reconciliation failed", "error", err)
			}
		}
	}
}

// memorySyncInterval is how often notes are copied to and removed from Mem0
// when nothing else asks for it.
const memorySyncInterval = time.Minute

// checkMemory logs whether the Mem0 server answers. The hub runs either
// way: note search falls back to keywords until Mem0 is reachable.
func (a *App) checkMemory(ctx context.Context) {
	pinger, ok := a.memory.(interface{ Ping(context.Context) error })
	if !ok {
		return
	}
	if err := pinger.Ping(ctx); err != nil {
		a.log.WarnContext(ctx, "mem0 is not reachable; notes are searched by keyword until it is", "url", a.cfg.Mem0URL, "error", err)
		return
	}
	a.log.InfoContext(ctx, "mem0 connected; notes are searched by meaning and keyword", "url", a.cfg.Mem0URL)
}
