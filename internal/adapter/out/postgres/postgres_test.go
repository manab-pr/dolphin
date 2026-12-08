package postgres_test

import (
	"net"
	"net/url"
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

func TestUnreachable(t *testing.T) {
	ctx := t.Context()
	// Nothing listens here: worth waiting for.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()
	if _, err := postgres.Open(ctx, "postgres://u:p@"+closed+"/db?connect_timeout=2"); !postgres.Unreachable(err) {
		t.Errorf("closed port: Unreachable(%v) = false", err)
	}
	// A malformed URL never gets better.
	if _, err := postgres.Open(ctx, "postgres://u:p@host:notaport/db"); err == nil || postgres.Unreachable(err) {
		t.Errorf("bad URL: Unreachable(%v) = true", err)
	}

	// A wrong password or database, on a real server, does not either.
	_, dbURL := pgtest.New(t)
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	wrong := *u
	wrong.User = url.UserPassword(u.User.Username(), "wrong-password")
	if _, err := postgres.Open(ctx, wrong.String()); err == nil || postgres.Unreachable(err) {
		t.Errorf("wrong password: Unreachable(%v) = true", err)
	}
	missing := *u
	missing.Path = "/no_such_database"
	if _, err := postgres.Open(ctx, missing.String()); err == nil || postgres.Unreachable(err) {
		t.Errorf("missing database: Unreachable(%v) = true", err)
	}
}
