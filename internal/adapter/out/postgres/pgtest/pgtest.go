// Package pgtest gives tests a private, migrated PostgreSQL database.
package pgtest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/manab-pr/dolphin/internal/adapter/out/postgres"
	"github.com/manab-pr/dolphin/internal/domain"
)

// EnvURL names the environment variable holding the URL of a PostgreSQL
// server on which tests may create and drop databases.
const EnvURL = "DOLPHIN_TEST_DATABASE_URL"

// New creates an empty database with the current schema and returns a pool
// connected to it, plus its URL. The database is dropped when the test ends.
// The test is skipped when EnvURL is not set.
func New(t *testing.T) (*postgres.DB, string) {
	t.Helper()
	adminURL := os.Getenv(EnvURL)
	if adminURL == "" {
		t.Skipf("%s is not set; skipping PostgreSQL test", EnvURL)
	}
	ctx := context.Background()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect to test server: %v", err)
	}
	name := "dolphin_test_" + strings.ReplaceAll(domain.NewID().String(), "-", "")
	if _, err := admin.Exec(ctx, "create database "+name); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "drop database "+name+" with (force)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
		_ = admin.Close(ctx)
	})

	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse %s: %v", EnvURL, err)
	}
	u.Path = "/" + name
	dbURL := u.String()

	db, err := postgres.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Migrate(ctx); err != nil {
		t.Fatalf("migrate test database: %v", fmt.Errorf("%w", err))
	}
	return db, dbURL
}
