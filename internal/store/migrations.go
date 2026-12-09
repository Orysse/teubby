package store

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"sort"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

func migrations() ([]string, error) {
	names, err := fs.Glob(migrationFS, "migrations/*.sql")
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

// migrate applies pending migrations. Before the first one it backs the
// database up to <db>.bak-<version> and refuses to overwrite an existing backup.
func (s *Store) migrate(ctx context.Context) error {
	ms, err := migrations()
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
