// Package storetest picks the database engine of the tests.
package storetest

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// PostgresURL returns "" (SQLite) unless TEUBBY_TEST_DATABASE_URL is set. Then
// it creates a fresh schema, dropped at cleanup, and returns the URL with
// search_path set to it: every test gets an empty database.
func PostgresURL(t testing.TB) string {
	t.Helper()
	base := os.Getenv("TEUBBY_TEST_DATABASE_URL")
	if base == "" {
		return ""
	}
	db, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 8)
	rand.Read(b)
	schema := "t_" + hex.EncodeToString(b)
	if _, err := db.Exec(`CREATE SCHEMA ` + schema); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		db.Close()
	})
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + "search_path=" + schema
}
