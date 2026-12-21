package ws

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"teubby/internal/room"
	"teubby/internal/store"
	"teubby/internal/track"
)

// shortcut: import jobs live in memory only and are lost on restart (the folder
// keeps what was imported so far); persist them if imports must survive deploys.
type importJob struct {
	id       string
	folderID int64           // 0 until the folder exists; guarded by h.mu
	prog     *ImportProgress // latest progress, resent on connect; guarded by h.mu
	cancel   context.CancelFunc
}

// importPlaylist starts a background import into a new folder, one job per
// user. The job outlives the connection: it runs until done, cancelled
// (playlist.import_cancel), its folder is deleted or the server stops.
func (h *Hub) importPlaylist(c *conn, m *PlaylistImport) {
	sub := c.user.Sub
	ref, err := track.ParsePlaylist(m.URL)
	if r, ok := track.ParseNDLink(m.URL); err != nil && ok {
		ref, err = r, nil
	}
	if err == nil && h.Import == nil {
		err = track.ErrSourceDisabled
	}
	if err != nil {
		h.sendError(c, m.RequestID, err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &importJob{id: rand.Text(), cancel: cancel}
	h.mu.Lock()
	busy := h.imports[sub] != nil
	if !busy {
		h.imports[sub] = job
	}
	h.mu.Unlock()
	if busy {
		cancel()
		h.sendError(c, m.RequestID, room.ErrBusy)
		return
	}
	go func() {
		defer func() { cancel(); h.mu.Lock(); delete(h.imports, sub); h.mu.Unlock() }()
		if err := h.runImport(ctx, sub, job, ref); err != nil {
			h.sendError(c, m.RequestID, err)
		}
	}()
}

func (h *Hub) cancelImport(c *conn, m *ImportCancel) {
	h.mu.Lock()
	j := h.imports[c.user.Sub]
	ok := j != nil && j.id == m.JobID
	if ok {
		j.cancel()
	}
	h.mu.Unlock()
	if !ok {
		h.sendError(c, m.RequestID, store.ErrNotFound)
	}
}

// cancelImportInto stops sub's import if it fills folderID (just deleted).
func (h *Hub) cancelImportInto(sub string, folderID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if j := h.imports[sub]; j != nil && j.folderID == folderID {
		j.cancel()
	}
}

// folderName trims the playlist name to fit 40 runes with the " (n)" suffix used on a clash.
func folderName(name string, n int) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name))
	if name == "" {
		name = "Playlist"
	}
	suffix := ""
	if n > 1 {
		suffix = fmt.Sprintf(" (%d)", n)
	}
	if r := []rune(name); len(r)+len(suffix) > 40 {
		name = strings.TrimSpace(string(r[:40-len(suffix)]))
	}
	return name + suffix
}

// runImport returns an error only before the folder exists; afterwards the
// outcome is reported by import_done.
func (h *Hub) runImport(ctx context.Context, sub string, job *importJob, ref track.PlaylistRef) error {
	p, err := h.Import.Fetch(ctx, ref, h.Cfg.MaxFolderItems, h.spotifyToken(ctx, sub, ref))
	if err != nil {
		return err
	}
	var fid int64
	var name string
	for n := 1; ; n++ { // at most MaxFolders names can be taken
		name = folderName(p.Name, n)
		fid, err = h.Store.CreateFolder(ctx, sub, name, h.Cfg.MaxFolders, h.Now().Unix())
		if !errors.Is(err, store.ErrNameTaken) || n > h.Cfg.MaxFolders {
			break
		}
	}
	if err != nil {
		return err
	}
	prog := ImportProgress{hdr("import_progress"), job.id, fid, name, ref.Source, len(p.Entries), 0, 0, 0}
	setProg := func() { cp := prog; h.mu.Lock(); job.folderID, job.prog = fid, &cp; h.mu.Unlock() }
	setProg()
	h.sendFolders(ctx, sub, nil)
	done := ImportDone{hdr("import_done"), job.id, fid, name, len(p.Entries), 0, []UnmatchedView{}, p.Truncated, false}
	h.sendUser(sub, prog)
	lastProg, lastFolders, progDone, dirty := time.Now(), time.Now(), 0, false
	for _, e := range p.Entries {
		t, ok := store.Track{}, false
		if ref.Source == "yt" { // already a video, or deleted / private: nothing to search
			if e.Track != nil {
				t, ok = *e.Track, true
			}
		} else {
			t, ok = h.Import.Match(ctx, e) // sequential: simple and polite to the upstreams
		}
		if ctx.Err() != nil {
			break
		}
		if ok {
			err = h.saveImported(ctx, sub, fid, t)
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrFolderFull) {
				break // folder deleted, or filled by hand meanwhile
			}
			ok = err == nil
		}
		prog.Done++
		if ok {
			prog.Matched++
			dirty = true
		} else {
			prog.Unmatched++
			done.Unmatched = append(done.Unmatched, UnmatchedView{e.Artist, e.Title})
		}
		setProg()
		if prog.Done-progDone >= 5 || time.Since(lastProg) >= time.Second {
			h.sendUser(sub, prog)
			lastProg, progDone = time.Now(), prog.Done
		}
		if dirty && time.Since(lastFolders) >= 2*time.Second {
			h.sendFolders(ctx, sub, nil)
			lastFolders, dirty = time.Now(), false
		}
	}
	done.Matched = prog.Matched
	done.Cancelled = ctx.Err() != nil || errors.Is(err, store.ErrNotFound)
	done.Truncated = done.Truncated || errors.Is(err, store.ErrFolderFull)
	slog.Info("playlist import done", "sub", sub, "source", ref.Source, "id", ref.ID, "total", done.Total,
		"matched", done.Matched, "truncated", done.Truncated, "cancelled", done.Cancelled)
	h.mu.Lock()
	job.prog = nil // finished: a reconnecting page must not see it as running
	h.mu.Unlock()
	h.sendFolders(context.WithoutCancel(ctx), sub, nil)
	h.sendUser(sub, done)
	return nil
}

// saveImported stores t unless the server already knows it (keeping a fully
// resolved row), then appends it to the folder; a duplicate is a no-op.
func (h *Hub) saveImported(ctx context.Context, sub string, fid int64, t store.Track) error {
	if _, err := h.Store.Track(ctx, t.Key); errors.Is(err, store.ErrNotFound) {
		if err := h.Store.UpsertTrack(ctx, t); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := h.Store.AddFolderItem(ctx, sub, fid, t.Key, h.Cfg.MaxFolderItems, h.Now().Unix()); err != nil {
		if !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrFolderFull) {
			slog.Error("import: save", "sub", sub, "err", err)
		}
		return err
	}
	return nil
}

// sendImportProgress sends c the progress of its user's running import, if
// any: the page rebuilds its job rows from it after a reconnect.
func (h *Hub) sendImportProgress(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if j := h.imports[c.user.Sub]; j != nil && j.prog != nil {
		c.enqueue(*j.prog)
	}
}
