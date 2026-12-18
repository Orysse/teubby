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
	h.sendUser(sub, msg)
}

// sendUser sends msg to every connection of sub.
func (h *Hub) sendUser(sub string, msg any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if c.user.Sub == sub {
			c.enqueue(msg)
		}
	}
}

// handleFolder runs folder.* commands. Folders are not room state: they go
// straight to the store, filtered by user_sub. folder.to_queue is room-scoped:
// handleClient routes it to folderToQueue.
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
		if err == nil {
			h.cancelImportInto(sub, m.FolderID)
			for _, rm := range h.allRooms() { // the database row is gone already (cascade)
				rm.Post(room.FolderDeleted{Sub: sub, FolderID: m.FolderID})
			}
		}
	case "folder.remove":
		err = h.Store.RemoveFolderItem(ctx, sub, m.FolderID, m.EntryID)
	case "folder.add":
		if (m.Track == "") == (m.URL == "") {
			fail(ErrBadMessage)
			return
		}
		h.exclusive(c, m.RequestID, h.adding, func() { // a key may need resolving too
			if err := h.addToFolder(ctx, sub, m); err != nil {
				fail(err)
			}
		})
		return
	}
	if err != nil {
		fail(err)
		return
	}
	h.sendFolders(ctx, sub, nil)
}

// addToFolder saves the track of m.URL or m.Track, then pushes the folders.
func (h *Hub) addToFolder(ctx context.Context, sub string, m *FolderCmd) error {
	t, err := h.trackFor(ctx, m.URL, m.Track)
	if err != nil {
		return err
	}
	if err := h.Store.UpsertTrack(ctx, t); err != nil {
		return err
	}
	if err := h.Store.AddFolderItem(ctx, sub, m.FolderID, t.Key, h.Cfg.MaxFolderItems, h.Now().Unix()); err != nil {
		return err
	}
	h.sendFolders(ctx, sub, nil)
	return nil
}

// folderToQueue adds folder tracks to the socket's room (rm).
func (h *Hub) folderToQueue(ctx context.Context, c *conn, m *FolderCmd, rm *room.Room, isAdmin bool) {
	if m.FolderID == 0 {
		h.sendError(c, m.RequestID, ErrBadMessage)
		return
	}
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
		return rm.Do(ctx, room.AddItem{Sub: c.user.Sub, Name: c.user.Name, IsAdmin: isAdmin, Track: it.Track})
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
