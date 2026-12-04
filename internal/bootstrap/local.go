package bootstrap

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	mcpadapter "github.com/manab-pr/dolphin/internal/adapter/in/mcp"
	"github.com/manab-pr/dolphin/internal/adapter/out/filelock"
	"github.com/manab-pr/dolphin/internal/adapter/out/gitstore"
	"github.com/manab-pr/dolphin/internal/adapter/out/sqlite"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Local mode runs dolphin for one person on one machine, with no server.
// Everything lives in one directory:
//
//	dolphin.db         SQLite: records, search index, notes, proposals
//	knowledge/         the Git history of approved documents
//	locks/             lock files shared by every dolphin process
//	credentials.json   the person's tokens, readable only by them
//	embeddings.json    the embeddings API, if any, readable only by them
//
// Each agent starts its own `dolphin mcp` process, and the CLI opens the
// same directory, so every write is guarded by cross-process locks.

// Local mode's fixed names.
const (
	LocalOrg     = "local"
	LocalProject = "default"
)

// Lock keys of local mode.
const (
	lockOpen        = "local:open"
	lockCredentials = "local:credentials"
)

// ErrLocalNotSetUp means the directory has not been set up with InitLocal.
var ErrLocalNotSetUp = errors.New(errmsg.LocalNotSetUp)

// localCredentials is credentials.json.
type localCredentials struct {
	// Human is the person's own token, used by the CLI.
	Human string `json:"human"`
	// Agents holds one token per agent, by the agent's name.
	Agents map[string]string `json:"agents,omitempty"`
}

// OpenLocal opens the local-mode directory, creating its database if
// needed. It does not set up the person; see InitLocal. Call Close when
// done.
func OpenLocal(ctx context.Context, home string, log *slog.Logger) (*App, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", home, err)
	}
	locker, err := filelock.New(filepath.Join(home, "locks"))
	if err != nil {
		return nil, err
	}
	db, err := openLocalDB(ctx, locker, filepath.Join(home, "dolphin.db"))
	if err != nil {
		return nil, err
	}
	repos, err := gitstore.New(filepath.Join(home, "knowledge"))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	emb, err := ReadLocalEmbeddings(home)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	app := wire(Config{DataDir: home, Embeddings: emb}, log, storage{
		db:        db,
		access:    sqlite.NewAccessStore(db),
		audit:     sqlite.NewAuditLog(db),
		records:   sqlite.NewKnowledgeStore(db),
		knowledge: repos,
		locker:    locker,
		embedder:  newEmbedder(emb),
		close:     func() { _ = db.Close() },
	})
	app.home = home
	// Brings the index up to date with approvals another process made, or
	// finishes one a crashed process left half done. Reads still work on
	// the last good index if it fails.
	if err := app.Knowledge.ReconcileAll(ctx); err != nil {
		log.WarnContext(ctx, "knowledge reconciliation failed", "error", err)
	}
	return app, nil
}

// openLocalDB opens and migrates the database. Agents often start
// together, and SQLite may refuse a second process at once while a new
// file switches to WAL mode, so one process at a time opens it here.
func openLocalDB(ctx context.Context, locker *filelock.Locker, path string) (*sqlite.DB, error) {
	unlock, err := locker.Lock(ctx, lockOpen)
	if err != nil {
		return nil, err
	}
	defer unlock()
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	// The database holds the person's knowledge and notes; SQLite gives its
	// journal files the same mode.
	if err := os.Chmod(path, 0o600); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// LocalSetUp reports whether InitLocal has run in the App's directory.
func (a *App) LocalSetUp() bool {
	_, err := a.readCredentials()
	return err == nil
}

// InitLocal sets up local mode for a person: an org, the person as its
// admin, and a project where they may approve their own proposals. It
// returns false if it was already set up.
func (a *App) InitLocal(ctx context.Context, name, email string) (bool, error) {
	unlock, err := a.locker.Lock(ctx, lockCredentials)
	if err != nil {
		return false, err
	}
	defer unlock()
	if _, err := a.readCredentials(); err == nil {
		return false, nil
	} else if !errors.Is(err, ErrLocalNotSetUp) {
		return false, err
	}
	res, err := a.Access.Bootstrap(ctx, access.BootstrapInput{OrgSlug: LocalOrg, OrgName: "Local", Email: email, Name: name})
	if err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return false, fmt.Errorf(errmsg.LocalCredentialsLost, a.credentialsPath(), a.home)
		}
		return false, err
	}
	p, err := a.Access.Authenticate(ctx, res.Secret)
	if err != nil {
		return false, err
	}
	if _, err := a.Access.CreateProject(ctx, p, access.CreateProjectInput{
		Slug: LocalProject, Name: "Default", AllowSelfApproval: true,
	}); err != nil {
		return false, err
	}
	return true, a.writeCredentials(localCredentials{Human: res.Secret})
}

// LocalHumanToken returns the person's own token.
func (a *App) LocalHumanToken() (string, error) {
	c, err := a.readCredentials()
	return c.Human, err
}

// LocalAgentToken returns the token of one agent, issuing it the first
// time. Agent tokens can read, add notes and propose, but never approve.
func (a *App) LocalAgentToken(ctx context.Context, agent string) (string, error) {
	if agent == "" {
		agent = "agent"
	}
	unlock, err := a.locker.Lock(ctx, lockCredentials)
	if err != nil {
		return "", err
	}
	defer unlock()
	c, err := a.readCredentials()
	if err != nil {
		return "", err
	}
	if secret, ok := c.Agents[agent]; ok {
		if _, err := a.Access.Authenticate(ctx, secret); err == nil {
			return secret, nil
		}
	}
	human, err := a.Access.Authenticate(ctx, c.Human)
	if err != nil {
		return "", fmt.Errorf(errmsg.LocalCredentialsInvalid, a.credentialsPath(), err)
	}
	_, secret, err := a.Access.IssueToken(ctx, human, access.IssueTokenInput{Kind: domain.TokenAgent, Label: "local " + agent})
	if err != nil {
		return "", err
	}
	if c.Agents == nil {
		c.Agents = map[string]string{}
	}
	c.Agents[agent] = secret
	return secret, a.writeCredentials(c)
}

// ForgetLocalAgent revokes an agent's token and forgets it. It reports
// whether the agent had one.
func (a *App) ForgetLocalAgent(ctx context.Context, agent string) (bool, error) {
	unlock, err := a.locker.Lock(ctx, lockCredentials)
	if err != nil {
		return false, err
	}
	defer unlock()
	c, err := a.readCredentials()
	if err != nil {
		return false, err
	}
	secret, ok := c.Agents[agent]
	if !ok {
		return false, nil
	}
	if p, err := a.Access.Authenticate(ctx, secret); err == nil {
		human, err := a.Access.Authenticate(ctx, c.Human)
		if err != nil {
			return false, err
		}
		if err := a.Access.RevokeToken(ctx, human, p.TokenID); err != nil {
			return false, err
		}
	}
	delete(c.Agents, agent)
	return true, a.writeCredentials(c)
}

// ServeMCPStdio serves one agent over r and w with the agent's token, and
// keeps the index in step with approvals other processes make.
func (a *App) ServeMCPStdio(ctx context.Context, secret string, r io.ReadCloser, w io.WriteCloser) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go a.reconcileLoop(ctx)
	if a.Embeddings.Enabled() {
		go a.Embeddings.Run(ctx, embeddingSyncInterval)
	}
	return mcpadapter.ServeStdio(ctx, mcpadapter.Deps{
		Access: a.Access, Knowledge: a.Knowledge, Notes: a.Notes, Assembly: a.Assembly, Logger: a.log, Version: Version,
	}, secret, r, w)
}

func (a *App) credentialsPath() string { return filepath.Join(a.home, "credentials.json") }

func embeddingsPath(home string) string { return filepath.Join(home, "embeddings.json") }

// ReadLocalEmbeddings returns the embeddings settings of a local-mode
// directory; none means embeddings are off.
func ReadLocalEmbeddings(home string) (EmbeddingsConfig, error) {
	var c EmbeddingsConfig
	raw, err := os.ReadFile(embeddingsPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf(errmsg.LocalEmbeddingsInvalid, embeddingsPath(home), err)
	}
	if c, err = c.Check(); err != nil {
		return c, fmt.Errorf(errmsg.LocalEmbeddingsInvalid, embeddingsPath(home), err)
	}
	return c, nil
}

// WriteLocalEmbeddings saves the embeddings settings of a local-mode
// directory, readable only by its owner. Settings that are off remove the
// file. Processes started afterwards use them.
func WriteLocalEmbeddings(home string, c EmbeddingsConfig) error {
	if !c.Enabled() {
		err := os.Remove(embeddingsPath(home))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return writePrivate(home, embeddingsPath(home), c)
}

// CheckEmbeddings sees that the embeddings API in c answers.
func CheckEmbeddings(ctx context.Context, c EmbeddingsConfig) error {
	v, err := newEmbedder(c).Embed(ctx, []string{"dolphin"})
	if err != nil {
		return err
	}
	if len(v) != 1 || len(v[0]) == 0 {
		return errors.New(errmsg.EmbeddingsEmpty)
	}
	return nil
}

func (a *App) readCredentials() (localCredentials, error) {
	var c localCredentials
	raw, err := os.ReadFile(a.credentialsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return c, ErrLocalNotSetUp
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c); err != nil || c.Human == "" {
		return c, fmt.Errorf(errmsg.LocalCredentialsInvalid, a.credentialsPath(), err)
	}
	return c, nil
}

// writeCredentials replaces credentials.json in one step, readable only by
// its owner.
func (a *App) writeCredentials(c localCredentials) error {
	return writePrivate(a.home, a.credentialsPath(), c)
}

// writePrivate replaces the JSON file at path, in dir, in one step,
// readable only by its owner.
func writePrivate(dir, path string, v any) error {
	raw, err := json.Marshal(v, jsontext.WithIndent("  "), json.Deterministic(true))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp.*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
