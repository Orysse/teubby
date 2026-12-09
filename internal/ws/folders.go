package ws

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"teubby/internal/room"
	"teubby/internal/store"
)

// sendFolders sends sub's folders to only (one connection) or, if only is nil,
// to every connection of that user.
func (h *Hub) sendFolders(ctx context.Context, sub string, only *conn) {
	fs, err := h.Store.Folders(ctx, sub)
	if err != nil {
		slog.Error("ws: load folders", "sub", sub, "err", err)
		return
	}
	msg := FoldersMsg{hdr("folders"), make([]FolderView, 0, len(fs))}
	for _, f := range fs {
		v := FolderView{f.ID, f.Name, make([]FolderItemView, 0, len(f.Items))}
		for _, it := range f.Items {
			v.Items = append(v.Items, FolderItemView{it.ID, trackView(it.Track)})
		}
		msg.Folders = append(msg.Folders, v)
	}
	if only != nil {
		only.enqueue(msg)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if c.user.Sub == sub {
			c.enqueue(msg)
		}
	}
}

// handleFolder runs folder.* commands. Folders are not room state: they go
// straight to the store, filtered by user_sub. Only to_queue calls the room.
func (h *Hub) handleFolder(ctx context.Context, c *conn, m *FolderCmd) {
	sub := c.user.Sub
	fail := func(err error) { h.sendError(c, m.RequestID, err) }
	if m.Type != "folder.create" && m.FolderID == 0 {
		fail(ErrBadMessage)
		return
	}
	var err error
	switch m.Type {
	case "folder.create":
		_, err = h.Store.CreateFolder(ctx, sub, m.Name, h.Cfg.MaxFolders, h.Now().Unix())
	case "folder.rename":
		err = h.Store.RenameFolder(ctx, sub, m.FolderID, m.Name)
	case "folder.delete":
		err = h.Store.DeleteFolder(ctx, sub, m.FolderID)
	case "folder.remove":
		err = h.Store.RemoveFolderItem(ctx, sub, m.FolderID, m.EntryID)
	case "folder.add":
		if (m.Track == "") == (m.URL == "") {
			fail(ErrBadMessage)
			return
		}
		if m.URL != "" {
			h.exclusive(c, m.RequestID, func() {
				if err := h.addToFolder(ctx, sub, m, ""); err != nil {
					fail(err)
				}
			})
			return
		}
		err = h.addToFolder(ctx, sub, m, m.Track)
	case "folder.to_queue":
		h.folderToQueue(ctx, c, m)
		return
	}
	if err != nil {
		fail(err)
		return
	}
	h.sendFolders(ctx, sub, nil)
}

// addToFolder saves the track `key`, or the one resolved from m.URL when key is empty, then pushes the folders.
func (h *Hub) addToFolder(ctx context.Context, sub string, m *FolderCmd, key string) error {
	if key != "" {
		if _, err := h.Store.Track(ctx, key); err != nil {
			return err
		}
	} else {
		t, err := h.resolve(ctx, m.URL)
		if err != nil {
			return err
		}
		if err := h.Store.UpsertTrack(ctx, t); err != nil {
			return err
		}
		key = t.Key
	}
	if err := h.Store.AddFolderItem(ctx, sub, m.FolderID, key, h.Cfg.MaxFolderItems, h.Now().Unix()); err != nil {
		return err
	}
	h.sendFolders(ctx, sub, nil)
	return nil
}

func (h *Hub) folderToQueue(ctx context.Context, c *conn, m *FolderCmd) {
	fs, err := h.Store.Folders(ctx, c.user.Sub)
	if err != nil {
		h.sendError(c, m.RequestID, err)
		return
	}
	var items []store.FolderItem
	found := false
	for _, f := range fs {
		if f.ID == m.FolderID {
			items, found = f.Items, true
		}
	}
	if !found {
		h.sendError(c, m.RequestID, store.ErrNotFound)
		return
	}
	add := func(it store.FolderItem) error {
		return h.Room.Do(ctx, room.AddItem{Sub: c.user.Sub, Name: c.user.Name, Track: it.Track})
	}
	if m.EntryID != 0 {
		for _, it := range items {
			if it.ID == m.EntryID {
				if err := add(it); err != nil {
					h.sendError(c, m.RequestID, err)
				}
				return
			}
		}
		h.sendError(c, m.RequestID, store.ErrNotFound)
		return
	}
	added := 0
	for _, it := range items {
		if err = add(it); err != nil {
			break
		}
		added++
	}
	full := errors.Is(err, room.ErrQueueFull)
	if err != nil && (!full || added == 0) {
		h.sendError(c, m.RequestID, err)
		return
	}
	msg := fmt.Sprintf("%d morceau(x) ajouté(s) à ta file", added)
	if full {
		msg += " (file pleine)"
	}
	c.enqueue(NoticeMsg{hdr("notice"), "info", "folder_queued", msg})
}
