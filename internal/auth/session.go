// Package auth handles OIDC login, browser sessions, CSRF, player tokens and
// login rate limiting.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"teubby/internal/config"
	"teubby/internal/store"
)

const (
	userIdle     = 7 * 24 * time.Hour
	userMax      = 30 * 24 * time.Hour
	userRenew    = time.Hour
	playerTTL    = 365 * 24 * time.Hour
	UserCookie   = "teubby_session"
	PlayerCookie = "teubby_player"
	KindUser     = "user"
	KindPlayer   = "player"
	tokenLength  = 32
)

var ErrNoSession = errors.New("no valid session")

// randomToken returns 32 random bytes, base64url-encoded.
func randomToken() string {
	b := make([]byte, tokenLength)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashToken is the only form in which session ids and player tokens are stored.
func HashToken(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

type Sessions struct {
	Store    *store.Store
	Cfg      config.Config
	Now      func() time.Time
	OnLogout func(idHash []byte) // closes the session's WebSockets
}

func (s *Sessions) create(ctx context.Context, kind, sub string, playerID int64) (*http.Cookie, error) {
	id := randomToken()
	csrf := make([]byte, tokenLength)
	rand.Read(csrf)
	now := s.Now()
	se := store.Session{IDHash: HashToken(id), Kind: kind, UserSub: sub, PlayerID: playerID, CSRF: csrf, CreatedAt: now.Unix()}
	c := &http.Cookie{Value: id, Path: "/", HttpOnly: true, Secure: true}
	if kind == KindUser {
		se.ExpiresAt, se.AbsoluteExpiresAt = now.Add(userIdle).Unix(), now.Add(userMax).Unix()
		c.Name, c.SameSite = UserCookie, http.SameSiteLaxMode
	} else {
		se.ExpiresAt = now.Add(playerTTL).Unix()
		se.AbsoluteExpiresAt = se.ExpiresAt
		c.Name, c.SameSite = PlayerCookie, http.SameSiteStrictMode
	}
	c.Expires = time.Unix(se.AbsoluteExpiresAt, 0)
	if err := s.Store.CreateSession(ctx, se); err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Sessions) NewUser(ctx context.Context, sub string) (*http.Cookie, error) {
	return s.create(ctx, KindUser, sub, 0)
}

func (s *Sessions) NewPlayer(ctx context.Context, playerID int64) (*http.Cookie, error) {
	return s.create(ctx, KindPlayer, "", playerID)
}

// Check validates a session of the given kind: expiry, the 30-day absolute
// limit for users, revocation for players. It slides user sessions forward
// at most once per hour. Database errors are returned as-is (not
// ErrNoSession) so callers can tell a revoked session from an outage.
func (s *Sessions) Check(ctx context.Context, idHash []byte, kind string) (store.Session, error) {
	se, err := s.Store.SessionByHash(ctx, idHash)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, ErrNoSession
	} else if err != nil {
		return store.Session{}, err
	}
	now := s.Now().Unix()
	// With local accounts off, their sessions count as none (sockets close 4003 at the next check).
	if se.Kind != kind || now >= se.ExpiresAt || now >= se.AbsoluteExpiresAt || (s.Cfg.Policy.LocalAccountsOff && IsLocalSub(se.UserSub)) {
		return store.Session{}, ErrNoSession
	}
	if kind == KindPlayer {
		revoked, err := s.Store.PlayerRevoked(ctx, se.PlayerID)
		if err != nil {
			return store.Session{}, err
		}
		if revoked {
			return store.Session{}, ErrNoSession
		}
		return se, nil
	}
	if exp := min(now+int64(userIdle/time.Second), se.AbsoluteExpiresAt); exp-se.ExpiresAt >= int64(userRenew/time.Second) {
		if err := s.Store.TouchSession(ctx, idHash, exp); err != nil {
			slog.Warn("session renew failed", "err", err)
		}
		se.ExpiresAt = exp
	}
	return se, nil
}

func cookieName(kind string) string {
	if kind == KindUser {
		return UserCookie
	}
	return PlayerCookie
}

// FromRequest returns the valid session of this kind carried by the request.
func (s *Sessions) FromRequest(r *http.Request, kind string) (store.Session, error) {
	c, err := r.Cookie(cookieName(kind))
	if err != nil || c.Value == "" {
		return store.Session{}, ErrNoSession
	}
	return s.Check(r.Context(), HashToken(c.Value), kind)
}

type ctxKey struct{}

// SessionFrom returns the session stored by RequireUser or RequirePlayer.
func SessionFrom(ctx context.Context) store.Session {
	se, _ := ctx.Value(ctxKey{}).(store.Session)
	return se
}

func (s *Sessions) require(kind, loginPath string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		se, err := s.FromRequest(r, kind)
		if err != nil {
			if strings.Contains(r.Header.Get("Accept"), "text/html") {
				http.Redirect(w, r, loginPath, http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, se)))
	})
}

// RequireUser only accepts user sessions; a player session never passes.
func (s *Sessions) RequireUser(next http.Handler) http.Handler {
	return s.require(KindUser, "/auth/login", next)
}

// RequirePlayer only accepts player sessions; a user session never passes.
func (s *Sessions) RequirePlayer(next http.Handler) http.Handler {
	return s.require(KindPlayer, "/player/login", next)
}

// IsAdmin is computed from the current config on every request and command,
// never cached. Emails only count when the IdP marked them verified. A local
// account is never admin, whatever TEUBBY_ADMINS or the stored flags say.
func IsAdmin(cfg config.Config, u store.User) bool {
	if IsLocalSub(u.Sub) {
		return false
	}
	return u.OIDCAdmin || cfg.AdminSubs[u.Sub] || (u.EmailVerified && u.Email != "" && cfg.AdminEmails[strings.ToLower(u.Email)])
}

// Logout handles POST /auth/logout.
func (s *Sessions) Logout(w http.ResponseWriter, r *http.Request) {
	se, err := s.FromRequest(r, KindUser)
	if err != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if !CheckCSRF(se, r.PostFormValue("csrf")) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := s.Store.DeleteSession(r.Context(), se.IDHash); err != nil {
		slog.Error("logout", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if s.OnLogout != nil {
		s.OnLogout(se.IDHash)
	}
	http.SetCookie(w, &http.Cookie{Name: UserCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
