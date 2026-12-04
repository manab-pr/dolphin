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
	db  database
	// memory is nil when Mem0 is off.
	memory port.NoteMemory
	// home is the directory of a local-mode App, and empty for the hub.
	home      string
	locker    port.Locker
	closeDB   func()
	Access    *access.Service
	Knowledge *knowledge.Service
	Notes     *note.Service
	Assembly  *assembly.Service
}

// database is what the App needs from its database besides the ports.
type database interface {
	port.Transactor
	Ping(ctx context.Context) error
	Migrate(ctx context.Context) (int, error)
}

// accessStore and recordStore are the ports one database adapter provides.
type accessStore interface {
	port.OrgRepo
	port.UserRepo
	port.ProjectRepo
	port.MembershipRepo
	port.TokenRepo
}

type recordStore interface {
	port.SearchIndex
	port.ProposalRepo
	port.NoteStore
}

// storage is one choice of adapters for the App.
type storage struct {
	db        database
	access    accessStore
	audit     port.AuditLog
	records   recordStore
	knowledge port.KnowledgeStore
	locker    port.Locker
	memory    port.NoteMemory // nil when off
	close     func()
}

// New connects to PostgreSQL and wires the hub's use cases. Call Close
// when done.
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
	// The interface stays nil, not a nil *mem0.Client, when Mem0 is off.
	var memory port.NoteMemory
	if cfg.Mem0URL != "" {
		memory = mem0.New(mem0.Config{URL: cfg.Mem0URL, APIKey: cfg.Mem0APIKey})
	}
	records := postgres.NewKnowledgeStore(db)
	return wire(cfg, log, storage{
		db:        db,
		access:    postgres.NewAccessStore(db),
		audit:     postgres.NewAuditLog(db),
		records:   records,
		knowledge: repos,
		locker:    locallock.New(),
		memory:    memory,
		close:     db.Close,
	}), nil
}

// wire builds the use cases on top of the chosen adapters.
func wire(cfg Config, log *slog.Logger, st storage) *App {
	clock := systemClock{}
	acc := access.NewService(access.Deps{
		Tx:       st.db,
		Orgs:     st.access,
		Users:    st.access,
		Projects: st.access,
		Members:  st.access,
		Tokens:   st.access,
		Audit:    st.audit,
		Clock:    clock,
	})
	return &App{
		cfg:    cfg,
		log:    log,
		db:     st.db,
		locker: st.locker,
		Access: acc,
		Knowledge: knowledge.NewService(knowledge.Deps{
			Tx:        st.db,
			Access:    acc,
			Orgs:      st.access,
			Users:     st.access,
			Projects:  st.access,
			Store:     st.knowledge,
			Index:     st.records,
			Proposals: st.records,
			Notes:     st.records,
			Locker:    st.locker,
			Clock:     clock,
			Logger:    log,
		}),
		Notes: note.NewService(note.Deps{
			Tx: st.db, Access: acc, Notes: st.records, Clock: clock, Memory: st.memory, Locker: st.locker, Logger: log,
		}),
		Assembly: assembly.NewService(assembly.Deps{
			Access: acc, Index: st.records, Notes: st.records, Users: st.access, Memory: st.memory, Logger: log,
		}),
		memory:  st.memory,
		closeDB: st.close,
	}
}

// Close releases the App's resources.
func (a *App) Close() { a.closeDB() }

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
