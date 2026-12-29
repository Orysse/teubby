// Package ws implements the WebSocket protocol between the server, the
// clients and the player. See docs/protocol.md.
package ws

import (
	"bytes"
	"encoding/json"
	"errors"

	"teubby/internal/store"
	"teubby/internal/track"
)

const ProtocolVersion = 1

var (
	ErrVersion    = errors.New("incompatible version")
	ErrBadMessage = errors.New("bad message")
	// ErrFeatureDisabled: the command is turned off by TEUBBY_CONFIG_FILE.
	ErrFeatureDisabled = errors.New("feature disabled")
)

type Header struct {
	V    int    `json:"v"`
	Type string `json:"type"`
}

func hdr(t string) Header { return Header{ProtocolVersion, t} }

// --- server -> client ---

type TrackView struct {
	Source       string `json:"source"`
	SourceID     string `json:"source_id"`
	Title        string `json:"title"`
	Uploader     string `json:"uploader"`
	DurationS    int    `json:"duration_s"`
	ThumbnailURL string `json:"thumbnail_url"`
	URL          string `json:"url"`
}

type Person struct {
	Sub  string `json:"sub"`
	Name string `json:"name"`
}

type MeView struct {
	Sub             string `json:"sub"`
	Name            string `json:"name"`
	IsAdmin         bool   `json:"is_admin"`
	Role            string `json:"role"`       // "member", "manager" or "admin" (global admin); empty for the player
	CanManage       bool   `json:"can_manage"` // global admin or manager of this room
	InRotation      bool   `json:"in_rotation"`
	ActivePlaylist  int64  `json:"active_playlist"` // folder id of my active playlist in this room, 0 if none
	GraceRemainingS *int   `json:"grace_remaining_s,omitempty"`
}

type NowView struct {
	PlayID     string    `json:"play_id"`
	Track      TrackView `json:"track"`
	Owner      Person    `json:"owner"`
	PositionS  float64   `json:"position_s"`
	PositionAt int64     `json:"position_at"` // server clock, Unix milliseconds
}

type RotationEntry struct {
	Sub      string     `json:"sub"`
	Name     string     `json:"name"`
	QueueLen int        `json:"queue_len"`
	Playlist bool       `json:"playlist"` // an active playlist plays when their queue is empty
	Next     *TrackView `json:"next"`     // head of that person's queue, else of their playlist; null if none
}

type QueueEntry struct {
	ItemID int64     `json:"item_id"`
	Track  TrackView `json:"track"`
}

type VoteView struct {
	Count     int      `json:"count"`
	Threshold int      `json:"threshold"`
	Voters    []string `json:"voters"` // display names
	IVoted    bool     `json:"i_voted"`
}

type RoomView struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	Paused        bool   `json:"paused"`
	PlayerOnline  bool   `json:"player_online"`
	PlayerStalled bool   `json:"player_stalled"`
	Karaoke       bool   `json:"karaoke"`
}

type State struct {
	Header
	ServerTime int64           `json:"server_time"` // Unix milliseconds
	Me         MeView          `json:"me"`
	Now        *NowView        `json:"now"`
	Rotation   []RotationEntry `json:"rotation"`
	MyQueue    []QueueEntry    `json:"my_queue,omitzero"` // absent: unchanged since the previous state of this socket
	Vote       VoteView        `json:"vote"`
	Room       RoomView        `json:"room"`
}

type NoticeMsg struct {
	Header
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type FolderItemView struct {
	EntryID int64     `json:"entry_id"`
	Track   TrackView `json:"track"`
}

type FolderView struct {
	ID    int64            `json:"id"`
	Name  string           `json:"name"`
	Items []FolderItemView `json:"items"`
}

type FoldersMsg struct {
	Header
	Folders []FolderView `json:"folders"`
}

type SearchResult struct {
	Key   string    `json:"key"`
	Track TrackView `json:"track"`
}

type SearchResults struct {
	Header
	RequestID string         `json:"request_id"`
	Source    string         `json:"source"`
	Results   []SearchResult `json:"results"`
	Albums    []AlbumResult  `json:"albums,omitempty"` // nd only; import one with playlist.import {url}
}

type AlbumResult struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Artist       string `json:"artist"`
	SongCount    int    `json:"song_count"`
	DurationS    int    `json:"duration_s"`
	Year         int    `json:"year,omitempty"`
	ThumbnailURL string `json:"thumbnail_url"`
	URL          string `json:"url"`
}

type ImportProgress struct {
	Header
	JobID     string `json:"job_id"`
	FolderID  int64  `json:"folder_id"`
	Name      string `json:"name"`
	Source    string `json:"source"` // yt, dz or sp
	Total     int    `json:"total"`
	Done      int    `json:"done"`
	Matched   int    `json:"matched"`
	Unmatched int    `json:"unmatched"`
}

type UnmatchedView struct {
	Artist string `json:"artist"`
	Title  string `json:"title"`
}

type ImportDone struct {
	Header
	JobID     string          `json:"job_id"`
	FolderID  int64           `json:"folder_id"`
	Name      string          `json:"name"`
	Total     int             `json:"total"`
	Matched   int             `json:"matched"`
	Unmatched []UnmatchedView `json:"unmatched"`
	Truncated bool            `json:"truncated"`
	Cancelled bool            `json:"cancelled"`
}

// SpotifyMsg is the user's Spotify connection state.
type SpotifyMsg struct {
	Header
	Enabled   bool   `json:"enabled"`
	Connected bool   `json:"connected"`
	Name      string `json:"name"`
}

type SpotifyPlaylists struct {
	Header
	RequestID string                  `json:"request_id"`
	Playlists []track.SpotifyPlaylist `json:"playlists"`
}

// RoomsMsg lists the rooms the user may open: their memberships, or every
// room for a global admin (role "admin" where not a member).
type RoomsMsg struct {
	Header
	Rooms []store.UserRoom `json:"rooms"`
}

type MemberView struct {
	Sub      string `json:"sub"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	JoinedAt int64  `json:"joined_at"`
}

type MembersMsg struct {
	Header
	RequestID string       `json:"request_id"`
	Members   []MemberView `json:"members"`
}

type ErrorMsg struct {
	Header
	RequestID string `json:"request_id"`
	Code      string `json:"code"`
	Message   string `json:"message"`
}

// --- client -> server ---

type QueueAdd struct {
	Header
	RequestID string `json:"request_id"`
	URL       string `json:"url,omitempty"`
	Track     string `json:"track,omitempty"` // "<source>:<source_id>"; exactly one of URL and Track
}

type Search struct {
	Header
	RequestID string `json:"request_id"`
	Source    string `json:"source"` // yt, sc or nd
	Query     string `json:"query"`
}

type QueueRemove struct {
	Header
	RequestID string `json:"request_id"`
	ItemID    int64  `json:"item_id"`
}

type QueueMove struct {
	Header
	RequestID string `json:"request_id"`
	ItemID    int64  `json:"item_id"`
	Index     int    `json:"index"` // 0-based target in the caller's queue, clamped
}

type RotationMove struct {
	Header
	RequestID string `json:"request_id"`
	Sub       string `json:"sub"`
	Index     int    `json:"index"` // 0-based target in the rotation (0 plays next), clamped
}

// PlayCmd is vote.skip, vote.unskip and skip.
type PlayCmd struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	PlayID    string `json:"play_id"`
}

// BareCmd is leave, room.leave, admin.pause, admin.resume, queue.clear,
// queue.shuffle and playlist.deactivate, karaoke.on and karaoke.off.
type BareCmd struct {
	Header
	RequestID string `json:"request_id,omitempty"`
}

// PlaylistActivate makes one of my folders my active playlist in the room.
type PlaylistActivate struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	FolderID  int64  `json:"folder_id"`
}

type ClearQueue struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	UserSub   string `json:"user_sub"`
}

// FolderCmd is every folder.* command; the hub checks which fields each one needs.
type FolderCmd struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	FolderID  int64  `json:"folder_id,omitempty"`
	EntryID   int64  `json:"entry_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Track     string `json:"track,omitempty"` // "<source>:<source_id>"
	URL       string `json:"url,omitempty"`
}

type PlaylistImport struct {
	Header
	RequestID string `json:"request_id"`
	URL       string `json:"url"`
}

type ImportCancel struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	JobID     string `json:"job_id"`
}

// SpotifyCmd is spotify.playlists and spotify.disconnect.
type SpotifyCmd struct {
	Header
	RequestID string `json:"request_id,omitempty"`
}

// InviteCreate is invite.create (admin). Days defaults to 7; MaxUses null is unlimited.
type InviteCreate struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	Days      *int   `json:"days,omitempty"`
	MaxUses   *int   `json:"max_uses"`
	Note      string `json:"note,omitempty"`
	Room      string `json:"room,omitempty"` // slug: registering also joins this room
}

// RoomInviteCreate is room_invite.create (manager), for the socket's room.
type RoomInviteCreate struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	Days      *int   `json:"days,omitempty"`
	MaxUses   *int   `json:"max_uses"`
	Note      string `json:"note,omitempty"`
}

// RoomCmd is room.create, room.rename, room.delete, room.set_role and room.members (global admin).
type RoomCmd struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	Slug      string `json:"slug"`
	Name      string `json:"name,omitempty"`
	Sub       string `json:"sub,omitempty"`
	Role      string `json:"role,omitempty"`
}

// AdminCmd is invite.list, invite.revoke, account.list and account.delete (admin),
// and room_invite.list, room_invite.revoke, member.list and member.remove (manager).
type AdminCmd struct {
	Header
	RequestID string `json:"request_id,omitempty"`
	ID        int64  `json:"id,omitempty"`  // invite.revoke, room_invite.revoke
	Sub       string `json:"sub,omitempty"` // account.delete, member.remove
}

type InviteCreated struct {
	Header
	RequestID string `json:"request_id"`
	ID        int64  `json:"id"`
	URL       string `json:"url"` // holds the token: shown once, never stored in clear
	ExpiresAt int64  `json:"expires_at"`
	MaxUses   *int   `json:"max_uses"`
}

type InviteView struct {
	ID            int64  `json:"id"`
	CreatedByName string `json:"created_by_name"`
	CreatedAt     int64  `json:"created_at"`
	ExpiresAt     int64  `json:"expires_at"`
	MaxUses       *int   `json:"max_uses"`
	Uses          int    `json:"uses"`
	Revoked       bool   `json:"revoked"`
	Note          string `json:"note"`
}

type InvitesMsg struct {
	Header
	RequestID string       `json:"request_id"`
	Invites   []InviteView `json:"invites"`
}

type AccountView struct {
	Sub         string `json:"sub"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	CreatedAt   int64  `json:"created_at"`
	InviteNote  string `json:"invite_note"`
}

type AccountsMsg struct {
	Header
	RequestID string        `json:"request_id"`
	Accounts  []AccountView `json:"accounts"`
}

// --- server -> player ---

type Play struct {
	Header
	PlayID   string   `json:"play_id"`
	Source   string   `json:"source"`
	SourceID string   `json:"source_id"`
	StartS   float64  `json:"start_s"`
	GainDB   *float64 `json:"gain_db,omitempty"` // nd only
}

type Stop struct {
	Header
	PlayID string `json:"play_id"`
}

// --- player -> server ---

type Hello struct {
	Header
	PlayID    string  `json:"play_id,omitempty"`
	Status    string  `json:"status"`
	PositionS float64 `json:"position_s,omitempty"`
}

// PlayerEvent is started and ended.
type PlayerEvent struct {
	Header
	PlayID string `json:"play_id"`
}

type Progress struct {
	Header
	PlayID    string  `json:"play_id"`
	PositionS float64 `json:"position_s"`
}

type Failed struct {
	Header
	PlayID string          `json:"play_id"`
	Code   json.RawMessage `json:"code"` // YouTube number, "sc_error" or "nd_error"
}

var clientTypes = map[string]func() any{
	"queue.add":              func() any { return &QueueAdd{} },
	"queue.remove":           func() any { return &QueueRemove{} },
	"queue.move":             func() any { return &QueueMove{} },
	"rotation.move":          func() any { return &RotationMove{} },
	"queue.clear":            func() any { return &BareCmd{} },
	"queue.shuffle":          func() any { return &BareCmd{} },
	"playlist.activate":      func() any { return &PlaylistActivate{} },
	"playlist.deactivate":    func() any { return &BareCmd{} },
	"vote.skip":              func() any { return &PlayCmd{} },
	"vote.unskip":            func() any { return &PlayCmd{} },
	"skip":                   func() any { return &PlayCmd{} },
	"leave":                  func() any { return &BareCmd{} },
	"admin.pause":            func() any { return &BareCmd{} },
	"admin.resume":           func() any { return &BareCmd{} },
	"karaoke.on":             func() any { return &BareCmd{} },
	"karaoke.off":            func() any { return &BareCmd{} },
	"admin.clear_queue":      func() any { return &ClearQueue{} },
	"folder.create":          func() any { return &FolderCmd{} },
	"folder.rename":          func() any { return &FolderCmd{} },
	"folder.delete":          func() any { return &FolderCmd{} },
	"folder.add":             func() any { return &FolderCmd{} },
	"folder.remove":          func() any { return &FolderCmd{} },
	"folder.to_queue":        func() any { return &FolderCmd{} },
	"search":                 func() any { return &Search{} },
	"playlist.import":        func() any { return &PlaylistImport{} },
	"playlist.import_cancel": func() any { return &ImportCancel{} },
	"spotify.playlists":      func() any { return &SpotifyCmd{} },
	"spotify.disconnect":     func() any { return &SpotifyCmd{} },
	"invite.create":          func() any { return &InviteCreate{} },
	"invite.list":            func() any { return &AdminCmd{} },
	"invite.revoke":          func() any { return &AdminCmd{} },
	"account.list":           func() any { return &AdminCmd{} },
	"account.delete":         func() any { return &AdminCmd{} },
	"room_invite.create":     func() any { return &RoomInviteCreate{} },
	"room_invite.list":       func() any { return &AdminCmd{} },
	"room_invite.revoke":     func() any { return &AdminCmd{} },
	"member.list":            func() any { return &AdminCmd{} },
	"member.remove":          func() any { return &AdminCmd{} },
	"room.leave":             func() any { return &BareCmd{} },
	"room.create":            func() any { return &RoomCmd{} },
	"room.rename":            func() any { return &RoomCmd{} },
	"room.delete":            func() any { return &RoomCmd{} },
	"room.set_role":          func() any { return &RoomCmd{} },
	"room.members":           func() any { return &RoomCmd{} },
}

var playerTypes = map[string]func() any{
	"hello":    func() any { return &Hello{} },
	"started":  func() any { return &PlayerEvent{} },
	"progress": func() any { return &Progress{} },
	"ended":    func() any { return &PlayerEvent{} },
	"failed":   func() any { return &Failed{} },
}

// Decode strictly decodes a client (player=false) or player message. It also
// returns the request_id when readable, to tag the error reply.
func Decode(data []byte, player bool) (msg any, requestID string, err error) {
	var h struct {
		Header
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return nil, "", ErrBadMessage
	}
	if h.V != ProtocolVersion {
		return nil, h.RequestID, ErrVersion
	}
	types := clientTypes
	if player {
		types = playerTypes
	}
	ctor, ok := types[h.Type]
	if !ok {
		return nil, h.RequestID, ErrBadMessage
	}
	msg = ctor()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(msg); err != nil || dec.More() {
		return nil, h.RequestID, ErrBadMessage
	}
	return msg, h.RequestID, nil
}
