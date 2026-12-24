package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// importTables is every table in foreign key order.
var importTables = []string{"users", "rooms", "room_state", "players", "sessions", "tracks", "invites", "local_accounts",
	"spotify_links", "room_members", "room_invites", "queue_items", "rotation", "plays", "folders", "folder_items", "active_playlists", "achievements", "user_xp"}

// identityTables have an identity id to move past the imported ids.
var identityTables = []string{"rooms", "players", "invites", "room_invites", "queue_items", "folders", "folder_items"}

type TableCount struct {
	Table string
	Rows  int64
}

// ImportSQLite copies a teubby SQLite database into dst, a freshly migrated
// Postgres store, in one transaction, then checks the row counts. dst must
// hold no data: only rooms and room_state may have rows, the ones serve
// creates at boot (room 1, declared rooms), which the import replaces.
// The SQLite file (and its -wal) is copied to a temporary directory first,
// so a read-only mount works and the original is never written.
func ImportSQLite(ctx context.Context, dst *Store, srcPath string) ([]TableCount, error) {
	if !dst.pg {
		return nil, errors.New("import-sqlite needs a Postgres target (TEUBBY_DATABASE_URL)")
	}
	tmp, err := os.MkdirTemp("", "teubby-import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	copyPath := filepath.Join(tmp, "teubby.db")
	if err := copyFile(srcPath, copyPath); err != nil {
		return nil, err
	}
	if err := copyFile(srcPath+"-wal", copyPath+"-wal"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	src, err := Open(ctx, copyPath) // brings an older schema up to date
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", srcPath, err)
	}
	defer src.Close()

	var counts []TableCount
	err = dst.runTx(ctx, nil, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx, `LOCK TABLE `+strings.Join(importTables, ", ")+` IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		var used []string
		for _, t := range importTables {
			var n int64
			if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&n); err != nil {
				return err
			}
			if n > 0 && t != "rooms" && t != "room_state" {
				used = append(used, fmt.Sprintf("%s (%d rows)", t, n))
			}
		}
		if len(used) > 0 {
			return fmt.Errorf("the Postgres database already holds data, refusing to import: %s", strings.Join(used, ", "))
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM rooms`); err != nil { // cascades to room_state
			return err
		}
		for _, t := range importTables {
			if err := copyTable(ctx, src, tx, t); err != nil {
				return fmt.Errorf("%s: %w", t, err)
			}
		}
		for _, t := range identityTables {
			if _, err := tx.q.ExecContext(ctx, `SELECT setval(pg_get_serial_sequence('`+t+`', 'id'), COALESCE((SELECT MAX(id) FROM `+t+`), 0) + 1, false)`); err != nil {
				return err
			}
		}
		for _, t := range importTables {
			var want, got int64
			if err := src.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&want); err != nil {
				return err
			}
			if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&got); err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("%s: %d rows in SQLite, %d in Postgres", t, want, got)
			}
			counts = append(counts, TableCount{t, got})
		}
		return nil
	})
	return counts, err
}

// copyTable inserts every row of table t. SQLite stores booleans as 0/1 and
// does not enforce text versus blob: values are converted to the Postgres column type.
func copyTable(ctx context.Context, src, dst *Store, t string) error {
	types := map[string]string{}
	rows, err := dst.q.QueryContext(ctx, `SELECT column_name, data_type FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = ?`, t)
	if err != nil {
		return err
	}
	for rows.Next() {
		var c, ty string
		if err := rows.Scan(&c, &ty); err != nil {
			rows.Close()
			return err
		}
		types[c] = ty
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = src.q.QueryContext(ctx, `SELECT * FROM `+t)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	insert := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, t, strings.Join(cols, ", "), strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", "))
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, c := range cols {
			switch v := vals[i].(type) {
			case int64:
				if types[c] == "boolean" {
					vals[i] = v != 0
				}
			case string:
				if types[c] == "bytea" {
					vals[i] = []byte(v)
				}
			case []byte:
				if types[c] == "text" {
					vals[i] = string(v)
				}
			}
		}
		if _, err := dst.q.ExecContext(ctx, insert, vals...); err != nil {
			return err
		}
	}
	return rows.Err()
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
