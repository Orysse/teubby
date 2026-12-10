package store

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"sort"
)

// Every schema change needs one file per engine: migrations/sqlite/NNN_x.sql
// and migrations/postgres/NNN_x.sql. Postgres 001 is the SQLite schema after
// its 007, so the next change is sqlite/008 and postgres/002.
//
//go:embed migrations/sqlite/*.sql migrations/postgres/*.sql
var migrationFS embed.FS

func migrations(engine string) ([]string, error) {
	names, err := fs.Glob(migrationFS, "migrations/"+engine+"/*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []string
	for _, n := range names {
		b, err := migrationFS.ReadFile(n)
		if err != nil {
			return nil, err
		}
		out = append(out, string(b))
	}
	return out, nil
}

// migrateSQLite applies pending migrations, versioned by PRAGMA user_version.
// Before the first one it backs the database up to <db>.bak-<version> and
// refuses to overwrite an existing backup.
func (s *Store) migrateSQLite(ctx context.Context) error {
	ms, err := migrations("sqlite")
	if err != nil {
		return err
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(ms) {
		return fmt.Errorf("database schema version %d is newer than this binary (%d)", version, len(ms))
	}
	if version == len(ms) {
		return nil
	}
	bak := fmt.Sprintf("%s.bak-%d", s.path, version)
	if _, err := os.Stat(bak); err == nil {
		return fmt.Errorf("pre-migration backup %s already exists, move it away first", bak)
	}
	if err := s.Backup(ctx, bak); err != nil {
		return fmt.Errorf("pre-migration backup: %w", err)
	}
	for i := version; i < len(ms); i++ {
		err := s.WithTx(ctx, func(tx *Store) error {
			if _, err := tx.q.ExecContext(ctx, ms[i]); err != nil {
				return err
			}
			_, err := tx.q.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1))
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	return nil
}

// migrationLock is the pg_advisory_xact_lock key: concurrent starts migrate one at a time.
const migrationLock = 0x7465756262 // "teubb"

// migratePostgres applies pending migrations, versioned by schema_migrations,
// in one READ COMMITTED transaction holding an advisory lock (each statement
// then sees what a previous holder committed). No backup: that is the database's job.
func (s *Store) migratePostgres(ctx context.Context) error {
	ms, err := migrations("postgres")
	if err != nil {
		return err
	}
	return s.runTx(ctx, nil, func(tx *Store) error {
		var version int
		if _, err := tx.q.ExecContext(ctx, fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", migrationLock)); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
			return err
		}
		if err := tx.q.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
			return err
		}
		if version > len(ms) {
			return fmt.Errorf("database schema version %d is newer than this binary (%d)", version, len(ms))
		}
		for i := version; i < len(ms); i++ {
			if _, err := tx.q.ExecContext(ctx, ms[i]); err != nil {
				return fmt.Errorf("migration %d: %w", i+1, err)
			}
			if _, err := tx.q.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, i+1); err != nil {
				return err
			}
		}
		return nil
	})
}
