package sqlite_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/sqlite"
	"github.com/manab-pr/dolphin/internal/app/port/porttest"
	"github.com/manab-pr/dolphin/internal/domain"
)

// store joins the adapter's parts into the shape the contract tests expect.
type store struct {
	*sqlite.DB
	*sqlite.AccessStore
	*sqlite.AuditLog
	*sqlite.KnowledgeStore
}

func open(t *testing.T) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "dolphin.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db
}

func newStore(t *testing.T) store {
	db := open(t)
	return store{DB: db, AccessStore: sqlite.NewAccessStore(db), AuditLog: sqlite.NewAuditLog(db), KnowledgeStore: sqlite.NewKnowledgeStore(db)}
}

func TestAccessStoreContract(t *testing.T) {
	porttest.RunAccessStore(t, func(t *testing.T) porttest.AccessStore { return newStore(t) })
}

func TestRecordStoreContract(t *testing.T) {
	porttest.RunRecordStore(t, func(t *testing.T) porttest.RecordStore { return newStore(t) })
}

func TestMigrateIsIdempotent(t *testing.T) {
	db := open(t) // already migrated once
	applied, err := db.Migrate(t.Context())
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if applied != 0 {
		t.Errorf("second migrate applied %d migrations, want 0", applied)
	}
}

// In local mode each agent runs its own process on the same file. Two
// handles stand in for two processes: concurrent transactions must wait
// for each other, never fail with "database is locked".
func TestConcurrentWritersFromTwoHandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dolphin.db")
	handles := make([]*sqlite.DB, 2)
	for i := range handles {
		db, err := sqlite.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		handles[i] = db
	}
	ctx := t.Context()
	org := domain.Org{ID: domain.NewID(), Slug: "acme", Name: "Acme", CreatedAt: time.Now()}
	if err := sqlite.NewAccessStore(handles[0]).CreateOrg(ctx, org); err != nil {
		t.Fatal(err)
	}
	const perHandle = 40
	var wg sync.WaitGroup
	errs := make(chan error, 2*perHandle)
	for i, db := range handles {
		store := sqlite.NewAccessStore(db)
		for j := range perHandle {
			wg.Go(func() {
				// Read, then write, in one transaction: the pattern that
				// fails without an immediate write lock.
				errs <- db.WithinTx(ctx, func(ctx context.Context) error {
					if _, err := store.UsersByOrg(ctx, org.ID); err != nil {
						return err
					}
					return store.CreateUser(ctx, domain.User{
						ID: domain.NewID(), OrgID: org.ID, Email: fmt.Sprintf("u%d-%d@acme.test", i, j), Name: "U", CreatedAt: time.Now(),
					})
				})
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	users, err := sqlite.NewAccessStore(handles[1]).UsersByOrg(ctx, org.ID)
	if err != nil || len(users) != 2*perHandle {
		t.Fatalf("users = %d, %v; want %d", len(users), err, 2*perHandle)
	}
}
