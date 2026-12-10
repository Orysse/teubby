package auth

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"teubby/internal/store"
)

const (
	LocalPrefix  = "local:"
	lockAfter    = 5                // consecutive failures before a lock
	lockBase     = 15 * time.Minute // first lock, doubled at every further 5 failures
	lockMax      = 24 * time.Hour
	localBodyMax = 4 << 10
)

// IsLocalSub reports whether sub belongs to a local (username/password) account.
func IsLocalSub(sub string) bool { return strings.HasPrefix(sub, LocalPrefix) }

func newLocalSub() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80 // UUID v4
	return fmt.Sprintf("%s%x-%x-%x-%x-%x", LocalPrefix, b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// CleanDisplayName trims name and checks it: 1 to 40 characters, no control
// or format characters (bidi overrides such as U+202E, zero-width characters).
func CleanDisplayName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	return name, n >= 1 && n <= 40 && strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

// lockFor returns how long to lock after failed consecutive failures (0: no lock).
func lockFor(failed int) time.Duration {
	if failed < lockAfter || failed%lockAfter != 0 {
		return 0
	}
	k := failed/lockAfter - 1
	if k >= 7 { // 15 min << 7 > 24 h
		return lockMax
	}
	return min(lockBase<<k, lockMax)
}

// lockouts counts wrong passwords per (username, source) in memory, the
// source being the client IP by /64 (IPv6) or /32 (IPv4): one source can only
// lock itself out, never the account's owner elsewhere. The failed_logins and
// locked_until columns of local_accounts are no longer read nor written.
type lockouts struct {
	mu        sync.Mutex
	m         map[string]lockout
	lastPurge time.Time
}

type lockout struct {
	fails       int
	until, last time.Time
}

func lockKey(username, ip string) string { return username + "\x00" + ipKey(ip) }

func (lo *lockouts) locked(key string, now time.Time) bool {
	lo.mu.Lock()
	defer lo.mu.Unlock()
	return now.Before(lo.m[key].until)
}

// fail counts one failure and returns the lock it starts (0: none).
func (lo *lockouts) fail(key string, now time.Time) time.Duration {
	lo.mu.Lock()
	defer lo.mu.Unlock()
	if lo.m == nil {
		lo.m = map[string]lockout{}
	}
	if now.Sub(lo.lastPurge) >= limitWindow {
		for k, e := range lo.m { // forgotten a day after the last failure, once unlocked
			if now.Sub(e.last) >= lockMax && !now.Before(e.until) {
				delete(lo.m, k)
			}
		}
		lo.lastPurge = now
	}
	e, known := lo.m[key]
	if !known && len(lo.m) >= limitEntries {
		evictOldest(lo.m, func(e lockout) time.Time { return e.last })
	}
	e.fails++
	e.last = now
	d := lockFor(e.fails)
	if d > 0 {
		e.until = now.Add(d)
	}
	lo.m[key] = e
	return d
}

func (lo *lockouts) reset(key string) {
	lo.mu.Lock()
	delete(lo.m, key)
	lo.mu.Unlock()
}

// CreateInvite stores an account invite (roomID 0: no room) and returns its
// token, shown once and never stored.
func CreateInvite(ctx context.Context, st *store.Store, createdBy string, now time.Time, days int, maxUses *int, note string, roomID int64) (int64, string, int64, error) {
	tok := randomToken()
	exp := now.Add(time.Duration(days) * 24 * time.Hour).Unix()
	id, err := st.CreateInvite(ctx, HashToken(tok), createdBy, now.Unix(), exp, maxUses, note, roomID)
	return id, tok, exp, err
}

// CreateRoomInvite stores an invite to a room and returns its 256-bit token,
// shown once and never stored.
func CreateRoomInvite(ctx context.Context, st *store.Store, roomID int64, createdBy string, now time.Time, days int, maxUses *int, note string) (int64, string, int64, error) {
	tok := randomToken()
	exp := now.Add(time.Duration(days) * 24 * time.Hour).Unix()
	id, err := st.CreateRoomInvite(ctx, roomID, HashToken(tok), createdBy, now.Unix(), exp, maxUses, note)
	return id, tok, exp, err
}

// Local serves /auth/local/*: username/password login, invites, registration
// and password change. Every POST needs an Origin equal to the public origin
// and a CSRF token in X-CSRF-Token (double-submit against teubby_csrf_local
// for login and register, the session token for password).
type Local struct {
	Sessions        *Sessions
	Trusted         []netip.Prefix
	LoginLimiter    *Limiter // 10/min per IP; also password changes
	RegisterLimiter *Limiter // 5/hour per IP
	InviteLimiter   *Limiter // 10/min per IP, POST /auth/local/invite
	FailBudget      *Limiter // 60 failed logins/min across all IPs (single key "")

	locks lockouts
}

// NewLocal wires the documented limits.
func NewLocal(s *Sessions, trusted []netip.Prefix) *Local {
	return &Local{Sessions: s, Trusted: trusted, LoginLimiter: NewLimiterN(10, time.Minute),
		RegisterLimiter: NewLimiterN(5, time.Hour), InviteLimiter: NewLimiterN(10, time.Minute),
		FailBudget: NewLimiterN(60, time.Minute)}
}

func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if v != nil {
		json.NewEncoder(w).Encode(v)
	}
}

func jsonErr(w http.ResponseWriter, code int, e string) {
	jsonOut(w, code, map[string]string{"error": e})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, localBodyMax)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		jsonErr(w, http.StatusBadRequest, "bad_request")
		return false
	}
	return true
}

func (l *Local) originOK(r *http.Request) bool {
	return r.Header.Get("Origin") == l.Sessions.Cfg.PublicOrigin
}

// preChecks: exact Origin and the double-submit token, then the IP limiter.
func (l *Local) preChecks(w http.ResponseWriter, r *http.Request, lim *Limiter) (string, bool) {
	ip := ClientIP(r, l.Trusted)
	if !l.originOK(r) || !checkDouble(r, localPreCookie, r.Header.Get("X-CSRF-Token")) {
		jsonErr(w, http.StatusForbidden, "forbidden")
		return ip, false
	}
	if !lim.Allow(ip) {
		jsonErr(w, http.StatusTooManyRequests, "rate_limited")
		return ip, false
	}
	return ip, true
}

func hashErr(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrHashBusy) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		jsonErr(w, http.StatusServiceUnavailable, "busy")
		return
	}
	slog.Error("local auth", "err", err)
	jsonErr(w, http.StatusInternalServerError, "internal_error")
}

// startSession rotates the browser's user session: the old one (if any) is
// deleted and its sockets closed, then a fresh one is issued.
func (l *Local) startSession(w http.ResponseWriter, r *http.Request, sub string) error {
	if c, err := r.Cookie(UserCookie); err == nil && c.Value != "" {
		h := HashToken(c.Value)
		if err := l.Sessions.Store.DeleteSession(r.Context(), h); err != nil {
			return err
		}
		if l.Sessions.OnLogout != nil {
			l.Sessions.OnLogout(h)
		}
	}
	sc, err := l.Sessions.NewUser(r.Context(), sub)
	if err != nil {
		return err
	}
	http.SetCookie(w, sc)
	http.SetCookie(w, &http.Cookie{Name: localPreCookie, Value: "", Path: localPath, MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	return nil
}

// Login handles POST /auth/local/login. Unknown user, locked source and wrong
// password all run one argon2id verification and give the same 401; the
// reason is only logged (never the password, nor an unknown username).
// Every refusal spends the global FailBudget; once it is spent, logins get
// 429 without hashing.
func (l *Local) Login(w http.ResponseWriter, r *http.Request) {
	ip, ok := l.preChecks(w, r, l.LoginLimiter)
	if !ok {
		return
	}
	var in struct{ Username, Password string }
	if !decodeBody(w, r, &in) {
		return
	}
	if l.FailBudget.Full("") {
		jsonErr(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	ctx := r.Context()
	now := l.Sessions.Now()
	username := NormalizeUsername(in.Username)
	lk := lockKey(username, ip)
	refuse := func(reason, sub string) {
		l.FailBudget.Allow("")
		slog.Warn("local login refused", "reason", reason, "sub", sub, "ip", ip)
		jsonErr(w, http.StatusUnauthorized, "invalid_credentials")
	}
	if utf8.RuneCountInString(in.Password) > 128 {
		refuse("password_too_long", "") // can never match: nothing to hide
		return
	}
	a, err := l.Sessions.Store.LocalAccountByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) || (err == nil && l.locks.locked(lk, now)) {
		if err := burnHash(ctx, in.Password); err != nil {
			hashErr(w, err)
			return
		}
		if a.Sub == "" {
			refuse("unknown_user", "")
		} else {
			refuse("locked", a.Sub)
		}
		return
	} else if err != nil {
		hashErr(w, err)
		return
	}
	match, rehash, err := VerifyPassword(ctx, a.PasswordHash, in.Password)
	if err != nil {
		hashErr(w, err)
		return
	}
	if !match {
		if d := l.locks.fail(lk, now); d > 0 {
			slog.Warn("local login source locked", "sub", a.Sub, "ip", ip, "for", d)
		}
		refuse("wrong_password", a.Sub)
		return
	}
	l.locks.reset(lk)
	if rehash {
		if h, err := HashPassword(ctx, in.Password); err != nil {
			slog.Warn("password rehash skipped", "sub", a.Sub, "err", err)
		} else if err := l.Sessions.Store.SetPasswordHash(ctx, a.Sub, h, now.Unix()); err != nil {
			slog.Warn("password rehash", "sub", a.Sub, "err", err)
		}
	}
	if err := l.startSession(w, r, a.Sub); err != nil {
		hashErr(w, err)
		return
	}
	slog.Info("local login", "sub", a.Sub, "ip", ip)
	w.WriteHeader(http.StatusNoContent)
}

// Invite handles POST /auth/local/invite {"code"}; the lookup is by SHA-256
// of the code. A POST body keeps the code out of URLs and access logs.
func (l *Local) Invite(w http.ResponseWriter, r *http.Request) {
	if _, ok := l.preChecks(w, r, l.InviteLimiter); !ok {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	exp, err := l.Sessions.Store.ValidInvite(r.Context(), HashToken(in.Code), l.Sessions.Now().Unix())
	if in.Code == "" || errors.Is(err, store.ErrInvalidInvite) {
		jsonOut(w, http.StatusNotFound, map[string]bool{"valid": false})
		return
	} else if err != nil {
		hashErr(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"valid": true, "expires_at": exp})
}

// Register handles POST /auth/local/register.
func (l *Local) Register(w http.ResponseWriter, r *http.Request) {
	ip := ClientIP(r, l.Trusted)
	if !l.originOK(r) || !checkDouble(r, localPreCookie, r.Header.Get("X-CSRF-Token")) {
		jsonErr(w, http.StatusForbidden, "forbidden")
		return
	}
	var in struct {
		Code        string `json:"code"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	// Input rules first: they touch no data, so they need no rate limit.
	username := NormalizeUsername(in.Username)
	name, nameOK := CleanDisplayName(in.DisplayName)
	switch {
	case !ValidUsername(username):
		jsonErr(w, http.StatusBadRequest, "invalid_username")
		return
	case !nameOK:
		jsonErr(w, http.StatusBadRequest, "invalid_display_name")
		return
	case !ValidPassword(in.Password, username):
		jsonErr(w, http.StatusBadRequest, "weak_password")
		return
	}
	if !l.RegisterLimiter.Allow(ip) {
		jsonErr(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	ctx, st, now := r.Context(), l.Sessions.Store, l.Sessions.Now().Unix()
	codeHash := HashToken(in.Code)
	// Cheap checks before hashing; RegisterLocal repeats them atomically.
	if _, err := st.ValidInvite(ctx, codeHash, now); in.Code == "" || err != nil {
		l.registerErr(w, ip, orInvalid(err))
		return
	}
	if taken, err := st.UsernameTaken(ctx, username); err != nil || taken {
		l.registerErr(w, ip, cmpErr(err, store.ErrUsernameTaken))
		return
	}
	if taken, err := st.DisplayNameTaken(ctx, name); err != nil || taken {
		l.registerErr(w, ip, cmpErr(err, store.ErrDisplayNameTaken))
		return
	}
	hash, err := HashPassword(ctx, in.Password)
	if err != nil {
		hashErr(w, err)
		return
	}
	a := store.LocalAccount{Sub: newLocalSub(), Username: username, PasswordHash: hash}
	if err := st.RegisterLocal(ctx, codeHash, a, name, now); err != nil {
		l.registerErr(w, ip, err)
		return
	}
	if err := l.startSession(w, r, a.Sub); err != nil {
		hashErr(w, err)
		return
	}
	slog.Info("local account registered", "sub", a.Sub, "ip", ip)
	w.WriteHeader(http.StatusCreated)
}

func orInvalid(err error) error {
	if err == nil {
		return store.ErrInvalidInvite
	}
	return err
}

func cmpErr(err, dflt error) error {
	if err != nil {
		return err
	}
	return dflt
}

func (l *Local) registerErr(w http.ResponseWriter, ip string, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidInvite):
		slog.Warn("local register refused", "reason", "invalid_invite", "ip", ip)
		jsonErr(w, http.StatusBadRequest, "invalid_invite")
	case errors.Is(err, store.ErrUsernameTaken):
		jsonErr(w, http.StatusConflict, "username_taken")
	case errors.Is(err, store.ErrDisplayNameTaken):
		jsonErr(w, http.StatusConflict, "display_name_taken")
	default:
		hashErr(w, err)
	}
}

// Password handles POST /auth/local/password: a local user session, the
// session's CSRF token in X-CSRF-Token and the current password. Every
// session of the user is deleted and a fresh one issued; the other tabs'
// sockets close (4003) at the next 5 s session check.
func (l *Local) Password(w http.ResponseWriter, r *http.Request) {
	se, err := l.Sessions.FromRequest(r, KindUser)
	if errors.Is(err, ErrNoSession) {
		jsonErr(w, http.StatusUnauthorized, "unauthorized")
		return
	} else if err != nil {
		hashErr(w, err)
		return
	}
	ip := ClientIP(r, l.Trusted)
	if !l.originOK(r) || !CheckCSRF(se, r.Header.Get("X-CSRF-Token")) {
		jsonErr(w, http.StatusForbidden, "forbidden")
		return
	}
	ctx := r.Context()
	a, err := l.Sessions.Store.LocalAccountBySub(ctx, se.UserSub)
	if errors.Is(err, store.ErrNotFound) {
		jsonErr(w, http.StatusForbidden, "forbidden") // OIDC users have no password here
		return
	} else if err != nil {
		hashErr(w, err)
		return
	}
	if !l.LoginLimiter.Allow(ip) {
		jsonErr(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	if !ValidPassword(in.New, a.Username) {
		jsonErr(w, http.StatusBadRequest, "weak_password")
		return
	}
	if utf8.RuneCountInString(in.Current) > 128 {
		jsonErr(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	match, _, err := verifyPassword(ctx, pwSem, a.PasswordHash, in.Current)
	if err != nil {
		hashErr(w, err)
		return
	}
	if !match {
		slog.Warn("password change refused", "reason", "wrong_password", "sub", a.Sub, "ip", ip)
		jsonErr(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	hash, err := hashPassword(ctx, pwSem, in.New)
	if err != nil {
		hashErr(w, err)
		return
	}
	if err := l.Sessions.Store.ChangePassword(ctx, a.Sub, hash, l.Sessions.Now().Unix()); err != nil {
		hashErr(w, err)
		return
	}
	sc, err := l.Sessions.NewUser(ctx, a.Sub)
	if err != nil {
		hashErr(w, err)
		return
	}
	http.SetCookie(w, sc)
	slog.Info("password changed", "sub", a.Sub, "ip", ip)
	w.WriteHeader(http.StatusNoContent)
}
