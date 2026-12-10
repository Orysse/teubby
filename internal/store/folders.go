package store

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalidName = errors.New("invalid folder name")
	ErrNameTaken   = errors.New("folder name taken")
	ErrFolderLimit = errors.New("too many folders")
	ErrFolderFull  = errors.New("folder full")
)

type FolderItem struct {
	ID    int64
	Track Track
}

type Folder struct {
	ID    int64
	Name  string
	Items []FolderItem
}

// CleanFolderName trims name and checks it: 1 to 40 characters, no control or format characters.
func CleanFolderName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 40 || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return "", ErrInvalidName
	}
	return name, nil
}

// checkName fails with ErrNameTaken if sub already has another folder called name.
func (s *Store) checkName(ctx context.Context, sub, name string, exceptID int64) error {
	var n int
	if err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM folders WHERE user_sub = ? AND name = ? AND id != ?`,
		sub, name, exceptID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrNameTaken
	}
	return nil
}

func (s *Store) CreateFolder(ctx context.Context, sub, name string, maxFolders int, now int64) (int64, error) {
	name, err := CleanFolderName(name)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.WithTx(ctx, func(tx *Store) error {
		var n int
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM folders WHERE user_sub = ?`, sub).Scan(&n); err != nil {
			return err
		}
		if n >= maxFolders {
			return ErrFolderLimit
		}
		if err := tx.checkName(ctx, sub, name, 0); err != nil {
			return err
		}
		res, err := tx.q.ExecContext(ctx, `INSERT INTO folders (user_sub, name, position, created_at)
			VALUES (?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM folders WHERE user_sub = ?), ?)`, sub, name, sub, now)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// RenameFolder and the other folder methods return ErrNotFound when the folder is not sub's.
func (s *Store) RenameFolder(ctx context.Context, sub string, id int64, name string) error {
	name, err := CleanFolderName(name)
	if err != nil {
		return err
	}
	return s.WithTx(ctx, func(tx *Store) error {
		if err := tx.checkName(ctx, sub, name, id); err != nil {
			return err
		}
		return mustAffect(tx.q.ExecContext(ctx, `UPDATE folders SET name = ? WHERE id = ? AND user_sub = ?`, name, id, sub))
	})
}

func (s *Store) DeleteFolder(ctx context.Context, sub string, id int64) error {
	return mustAffect(s.q.ExecContext(ctx, `DELETE FROM folders WHERE id = ? AND user_sub = ?`, id, sub))
}

// AddFolderItem saves an existing track; saving it twice is a no-op.
func (s *Store) AddFolderItem(ctx context.Context, sub string, folderID int64, trackKey string, maxItems int, now int64) error {
	return s.WithTx(ctx, func(tx *Store) error {
		var n int
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM folders WHERE id = ? AND user_sub = ?`, folderID, sub).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM folder_items WHERE folder_id = ? AND track_key = ?`, folderID, trackKey).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		if err := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM folder_items WHERE folder_id = ?`, folderID).Scan(&n); err != nil {
			return err
		}
		if n >= maxItems {
			return ErrFolderFull
		}
		_, err := tx.q.ExecContext(ctx, `INSERT INTO folder_items (folder_id, track_key, position, added_at)
			VALUES (?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM folder_items WHERE folder_id = ?), ?)`,
			folderID, trackKey, folderID, now)
		return err
	})
}

func (s *Store) RemoveFolderItem(ctx context.Context, sub string, folderID, entryID int64) error {
	return mustAffect(s.q.ExecContext(ctx, `DELETE FROM folder_items WHERE id = ? AND folder_id = ?
		AND folder_id IN (SELECT id FROM folders WHERE user_sub = ?)`, entryID, folderID, sub))
}

// Folders returns sub's folders and their items, both ordered by position.
func (s *Store) Folders(ctx context.Context, sub string) ([]Folder, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT id, name FROM folders WHERE user_sub = ? ORDER BY position`, sub)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Folder{}
	byID := map[int64]int{}
	for rows.Next() {
		f := Folder{Items: []FolderItem{}}
		if err := rows.Scan(&f.ID, &f.Name); err != nil {
			return nil, err
		}
		byID[f.ID] = len(out)
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	items, err := s.q.QueryContext(ctx, `SELECT i.folder_id, i.id, `+trackCols+`
		FROM folder_items i JOIN folders f ON f.id = i.folder_id JOIN tracks t ON t.key = i.track_key
		WHERE f.user_sub = ? ORDER BY i.position`, sub)
	if err != nil {
		return nil, err
	}
	defer items.Close()
	for items.Next() {
		var fid int64
		var it FolderItem
		if it.Track, err = scanTrack(items, &fid, &it.ID); err != nil {
			return nil, err
		}
		f := &out[byID[fid]]
		f.Items = append(f.Items, it)
	}
	return out, items.Err()
}
