package bootstrap

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	mcpadapter "github.com/manab-pr/dolphin/internal/adapter/in/mcp"
	"github.com/manab-pr/dolphin/internal/adapter/in/rest"
	webadapter "github.com/manab-pr/dolphin/internal/adapter/in/web"
	"github.com/manab-pr/dolphin/internal/adapter/out/embedhttp"
	"github.com/manab-pr/dolphin/internal/adapter/out/ephemeral"
	"github.com/manab-pr/dolphin/internal/adapter/out/gitstore"
	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/oidc"
	"github.com/manab-pr/dolphin/internal/adapter/out/postgres"
	"github.com/manab-pr/dolphin/internal/adapter/out/webhook"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/embedding"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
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
	// home is the directory of a local-mode App, and empty for the hub.
	home    string
	audit   port.AuditLog
	locker  port.Locker
	closeDB func()
	// notifier is nil when notices are off.
	notifier *webhook.Notifier
	// changed records that this process changed what is embedded.
	changed    atomic.Bool
	Access     *access.Service
	Knowledge  *knowledge.Service
	Notes      *note.Service
	Assembly   *assembly.Service
	Embeddings *embedding.Service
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
	port.InviteRepo
}

type recordStore interface {
	port.SearchIndex
	port.ProposalRepo
	port.FlagStore
	port.NoteStore
	port.VectorIndex
}

// storage is one choice of adapters for the App.
type storage struct {
	db        database
	access    accessStore
	audit     port.AuditLog
	records   recordStore
	knowledge port.KnowledgeStore
	locker    port.Locker
	// embedder is nil when embeddings are off.
	embedder port.Embedder
	// notifier is nil when notices are off.
	notifier *webhook.Notifier
	close    func()
}

// databaseStartupWait is how long the hub waits for a database it cannot
// reach yet. On Kubernetes or Compose the hub often starts first, and a
// managed database may be failing over.
const databaseStartupWait = time.Minute

// openDatabase connects to PostgreSQL, waiting up to databaseStartupWait
// while the database cannot be reached. A wrong password or database name
// fails at once.
func openDatabase(ctx context.Context, url string, log *slog.Logger) (*postgres.DB, error) {
	deadline := time.Now().Add(databaseStartupWait)
	for waited := false; ; waited = true {
		db, err := postgres.Open(ctx, url)
		if err == nil {
			if waited {
				log.InfoContext(ctx, "the database answers")
			}
			return db, nil
		}
		if !postgres.Unreachable(err) || time.Now().After(deadline) {
			return nil, err
		}
		if !waited {
			log.WarnContext(ctx, "waiting for the database", "error", err, "for_at_most", databaseStartupWait.String())
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// New connects to PostgreSQL and wires the hub's use cases. Call Close
// when done.
func New(ctx context.Context, cfg Config, log *slog.Logger) (*App, error) {
	db, err := openDatabase(ctx, cfg.DatabaseURL, log)
	if err != nil {
		return nil, err
	}
	repos, err := gitstore.New(cfg.KnowledgeDir())
	if err != nil {
		db.Close()
		return nil, err
	}
	records := postgres.NewKnowledgeStore(db)
	return wire(cfg, log, storage{
		db:        db,
		access:    postgres.NewAccessStore(db),
		audit:     postgres.NewAuditLog(db),
		records:   records,
		knowledge: repos,
		locker:    locallock.New(),
		embedder:  newEmbedder(cfg.Embeddings),
		notifier:  newNotifier(cfg.Notify, cfg.PublicURL, log),
		close:     db.Close,
	}), nil
}

// newNotifier starts the webhook notifier the settings name, or returns nil
// when they turn notices off.
func newNotifier(cfg NotifyConfig, publicURL string, log *slog.Logger) *webhook.Notifier {
	if !cfg.Enabled() {
		return nil
	}
	return webhook.New(webhook.Config{URL: cfg.WebhookURL, Format: cfg.Format, PublicURL: publicURL}, log)
}

// newEmbedder returns the embedder the settings name, or nil when they
// turn embeddings off. The interface stays nil, not a nil *Client.
func newEmbedder(cfg EmbeddingsConfig) port.Embedder {
	if !cfg.Enabled() {
		return nil
	}
	return embedhttp.New(embedhttp.Config{URL: cfg.URL, APIKey: cfg.APIKey, Model: cfg.Model})
}

// newIdentityProvider returns the single sign-on provider, or nil when
// single sign-on is off. The interface must stay nil, not a nil pointer.
func newIdentityProvider(cfg Config) port.IdentityProvider {
	if !cfg.OIDC.Enabled() {
		return nil
	}
	return oidc.New(oidc.Config{
		Issuer: cfg.OIDC.Issuer, ClientID: cfg.OIDC.ClientID, ClientSecret: cfg.OIDC.ClientSecret,
		RedirectURL: cfg.PublicURL + RedirectPath,
	})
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
		Invites:  st.access,
		// The hub is one process, so codes kept in its memory suffice.
		SignInCodes: ephemeral.NewSignInCodes(),
		Audit:       st.audit,
		Clock:       clock,
		SSO:         newIdentityProvider(cfg),
		SSOPolicy: access.SSOPolicy{
			OrgSlug: cfg.OIDC.Org, AllowedDomains: cfg.OIDC.AllowedDomains, TrustUnverifiedEmail: cfg.OIDC.TrustEmail,
		},
		MaxTokenTTL: time.Duration(cfg.MaxTokenDays) * 24 * time.Hour,
	})
	a := &App{cfg: cfg, log: log, db: st.db, audit: st.audit, locker: st.locker, closeDB: st.close, notifier: st.notifier, Access: acc}
	// The interface must stay nil, not a nil *webhook.Notifier.
	var notifier port.Notifier
	if st.notifier != nil {
		notifier = st.notifier
	}
	a.Embeddings = embedding.NewService(embedding.Deps{
		Vectors: st.records, Embedder: st.embedder, Locker: st.locker, Logger: log,
	})
	changed := func() {
		a.changed.Store(true)
		a.Embeddings.Changed()
	}
	a.Knowledge = knowledge.NewService(knowledge.Deps{
		Tx:           st.db,
		Access:       acc,
		Orgs:         st.access,
		Users:        st.access,
		Projects:     st.access,
		Store:        st.knowledge,
		Index:        st.records,
		Proposals:    st.records,
		Flags:        st.records,
		AllowSecrets: cfg.AllowSecrets,
		Notes:        st.records,
		Locker:       st.locker,
		Clock:        clock,
		Logger:       log,
		Changed:      changed,
		Notifier:     notifier,
	})
	a.Notes = note.NewService(note.Deps{
		Tx: st.db, Access: acc, Notes: st.records, Clock: clock, Logger: log, Changed: changed,
		MaxPerHour:   cfg.NotesPerHour,
		AllowSecrets: cfg.AllowSecrets,
	})
	a.Assembly = assembly.NewService(assembly.Deps{
		Access: acc, Index: st.records, Notes: st.records, Users: st.access,
		Vectors: st.records, Embedder: st.embedder, Logger: log,
	})
	return a
}

// Close releases the App's resources.
// Close releases the App's resources. In local mode, it first embeds what
// this process changed, so that agents find it by meaning at once; that
// waits at most closeSyncTimeout.
func (a *App) Close() {
	if a.home != "" && a.changed.Load() && a.Embeddings.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), closeSyncTimeout)
		if _, err := a.Embeddings.Sync(ctx); err != nil {
			a.log.Warn("could not embed the latest changes; they are embedded later", "error", err)
		}
		cancel()
	}
	if a.notifier != nil {
		ctx, cancel := context.WithTimeout(context.Background(), closeNotifyTimeout)
		a.notifier.Close(ctx)
		cancel()
	}
	a.closeDB()
}

// closeNotifyTimeout bounds how long Close waits for queued notices.
const closeNotifyTimeout = 10 * time.Second

// closeSyncTimeout bounds the embedding Close does in local mode.
const closeSyncTimeout = 30 * time.Second

// Migrate applies pending schema migrations.
func (a *App) Migrate(ctx context.Context) error {
	applied, err := a.db.Migrate(ctx)
	if err != nil {
		return err
	}
	a.log.InfoContext(ctx, "schema is up to date", "applied", applied)
	return nil
}

// webSessionIdle is the idle limit the web page is given: negative for
// none, because zero there means its default.
func webSessionIdle(hours int) time.Duration {
	if hours == 0 {
		return -1
	}
	return time.Duration(hours) * time.Hour
}

// Handler returns the hub's HTTP API.
func (a *App) Handler() http.Handler {
	mcp := mcpadapter.NewHandler(mcpadapter.Deps{
		Access: a.Access, Knowledge: a.Knowledge, Notes: a.Notes, Assembly: a.Assembly, Logger: a.log, Version: Version,
	})
	page := webadapter.NewHandler(webadapter.Deps{
		Access: a.Access, Knowledge: a.Knowledge, Assembly: a.Assembly, Notes: a.Notes, Logger: a.log, PublicURL: a.cfg.PublicURL,
		SessionTTL:    time.Duration(a.cfg.WebSessionHours) * time.Hour,
		SessionIdle:   webSessionIdle(a.cfg.WebSessionIdleHours),
		SecureCookies: strings.HasPrefix(a.cfg.PublicURL, "https://"),
	})
	return rest.NewHandler(rest.Deps{
		Access: a.Access, Knowledge: a.Knowledge, Notes: a.Notes, Assembly: a.Assembly, MCP: mcp, Web: page,
		Ready: a.db.Ping, Logger: a.log, RateLimit: a.cfg.RateLimit, TrustedProxies: a.cfg.TrustedProxies,
	})
}

// shutdownGrace is how long in-flight requests get to finish on shutdown.
const shutdownGrace = 15 * time.Second

// Serve runs the HTTP server until ctx is cancelled, then shuts down
// gracefully.
// ensureFirstAdmin creates the org and admin of DOLPHIN_BOOTSTRAP_*, and
// logs an invite while the admin cannot log in yet. A one-time invite is
// safe to log where a token is not: it is useless once used or expired.
func (a *App) ensureFirstAdmin(ctx context.Context) error {
	if a.cfg.FirstAdmin == nil {
		return nil
	}
	code, err := a.Access.EnsureFirstAdmin(ctx, *a.cfg.FirstAdmin)
	if err != nil {
		if errors.Is(err, domain.ErrInvalid) {
			return fmt.Errorf("DOLPHIN_BOOTSTRAP_*: %w", err)
		}
		a.log.WarnContext(ctx, "first admin not checked", "error", err)
		return nil
	}
	if code == "" {
		return nil
	}
	login := "dolphin login " + cmp.Or(a.cfg.PublicURL, "<hub-url>")
	a.log.InfoContext(ctx, "the first admin can log in: run the command and enter the code; it works once, within 7 days",
		"admin", a.cfg.FirstAdmin.Email, "command", login, "code", code)
	return nil
}

func (a *App) Serve(ctx context.Context) error {
	if a.cfg.AutoMigrate {
		if err := a.Migrate(ctx); err != nil {
			return err
		}
	}
	if err := a.ensureFirstAdmin(ctx); err != nil {
		return err
	}
	// Records an approval that was committed but not recorded before the
	// last stop, and brings the search index up to date. A failure leaves
	// reads working on the last good index, so the hub still starts.
	if err := a.Knowledge.ReconcileAll(ctx); err != nil {
		a.log.ErrorContext(ctx, "knowledge reconciliation failed", "error", err)
	}
	listener, err := net.Listen("tcp", a.cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", a.cfg.HTTPAddr, err)
	}
	go a.reconcileLoop(ctx)
	if a.cfg.AuditRetentionDays > 0 {
		go a.auditRetentionLoop(ctx)
	}
	if a.Embeddings.Enabled() {
		a.checkEmbedder(ctx)
		go a.Embeddings.Run(ctx, embeddingSyncInterval)
	}
	if a.cfg.Notify.Enabled() && a.cfg.Notify.DigestHours > 0 {
		go a.digestLoop(ctx, time.Duration(a.cfg.Notify.DigestHours)*time.Hour)
	}
	if a.cfg.Notify.Enabled() {
		a.log.InfoContext(ctx, "notices about proposals go to a webhook", "format", a.cfg.Notify.Format,
			"digest_hours", a.cfg.Notify.DigestHours)
	}
	if a.cfg.OIDC.Enabled() {
		a.log.InfoContext(ctx, "single sign-on is on", "issuer", a.cfg.OIDC.Issuer, "callback", a.cfg.PublicURL+RedirectPath)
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

// digestLoop sends a digest of what waits for people every interval. The
// first goes out one interval after the hub started, so that restarts do
// not repeat it; a hub restarted more often than that sends none.
func (a *App) digestLoop(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.sendDigest(ctx)
		}
	}
}

// sendDigest gathers what waits and hands it to the notifier, which sends
// nothing when nothing waits.
func (a *App) sendDigest(ctx context.Context) {
	d, err := a.Knowledge.PendingDigest(ctx, time.Duration(a.cfg.Notify.DigestNoteDays)*24*time.Hour)
	if err != nil {
		if ctx.Err() == nil {
			a.log.ErrorContext(ctx, "the digest of what waits could not be made", "error", err)
		}
		return
	}
	a.notifier.SendDigest(d)
}

// auditRetentionInterval is how often audit events past their retention
// are removed.
const auditRetentionInterval = time.Hour

func (a *App) auditRetentionLoop(ctx context.Context) {
	ticker := time.NewTicker(auditRetentionInterval)
	defer ticker.Stop()
	for {
		a.trimAudit(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// trimAudit removes the audit events older than the retention setting.
func (a *App) trimAudit(ctx context.Context, now time.Time) {
	cutoff := now.Add(-time.Duration(a.cfg.AuditRetentionDays) * 24 * time.Hour)
	n, err := a.audit.DeleteBefore(ctx, cutoff)
	switch {
	case err != nil && ctx.Err() == nil:
		a.log.ErrorContext(ctx, "removing old audit events failed", "error", err)
	case n > 0:
		a.log.InfoContext(ctx, "removed audit events past their retention", "events", n, "older_than", cutoff.UTC().Format(time.RFC3339))
	}
}

// embeddingSyncInterval is how often new sections and notes are embedded
// when nothing else asks for it.
const embeddingSyncInterval = time.Minute

// checkEmbedder logs whether the embedder answers. The hub runs either way:
// search uses keywords for whatever is not embedded yet.
func (a *App) checkEmbedder(ctx context.Context) {
	log := a.log.With("model", a.Embeddings.Model(), "url", a.cfg.Embeddings.URL)
	if err := a.Embeddings.Check(ctx); err != nil {
		log.WarnContext(ctx, "the embedder is not answering; search uses keywords until it does", "error", err)
		return
	}
	log.InfoContext(ctx, "embeddings on; knowledge and notes are searched by meaning and keyword")
}
