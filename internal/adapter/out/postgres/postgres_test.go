package postgres_test

import (
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/postgres"
	"github.com/manab-pr/dolphin/internal/adapter/out/postgres/pgtest"
	"github.com/manab-pr/dolphin/internal/app/port/porttest"
)

// store joins the adapter's parts into the shape the contract tests expect.
type store struct {
	*postgres.DB
	*postgres.AccessStore
	*postgres.AuditLog
	*postgres.KnowledgeStore
}

func newStore(t *testing.T) store {
	db, _ := pgtest.New(t)
	return store{DB: db, AccessStore: postgres.NewAccessStore(db), AuditLog: postgres.NewAuditLog(db), KnowledgeStore: postgres.NewKnowledgeStore(db)}
}

func TestRecordStoreContract(t *testing.T) {
	porttest.RunRecordStore(t, func(t *testing.T) porttest.RecordStore { return newStore(t) })
}

func TestAccessStoreContract(t *testing.T) {
	porttest.RunAccessStore(t, func(t *testing.T) porttest.AccessStore {
		return newStore(t)
	})
}

func TestMigrateIsIdempotent(t *testing.T) {
	db, _ := pgtest.New(t) // already migrated once
	applied, err := db.Migrate(t.Context())
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if applied != 0 {
		t.Errorf("second migrate applied %d migrations, want 0", applied)
	}
}
