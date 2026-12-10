package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"teubby/internal/config"
	"teubby/internal/store"
)

const oidcCookie = "teubby_oidc"

// OIDC implements the authorization code flow with PKCE S256.
type OIDC struct {
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	sessions *Sessions
	// OnLogin runs after the user row is written and before the session is
	// issued (declarative rooms sync); an error fails the login.
	OnLogin func(ctx context.Context, sub string, groups []string) error
}

var errAccessDenied = errors.New("not in any access group")

// NewOIDC runs discovery; an unreachable issuer fails startup.
func NewOIDC(ctx context.Context, sessions *Sessions) (*OIDC, error) {
	cfg := sessions.Cfg
	p, err := oidc.NewProvider(ctx, cfg.OIDCIssuer)
	if err != nil {
		return nil, err
	}
	scopes := []string{oidc.ScopeOpenID, "profile", "email"}
	if p := cfg.Policy; cfg.AdminGroup != "" || len(p.AdminGroups) > 0 || len(p.AccessGroups) > 0 || p.Declarative {
		scopes = append(scopes, "groups")
	}
	return &OIDC{
		oauth: oauth2.Config{
			ClientID: cfg.OIDCClientID, ClientSecret: cfg.OIDCClientSecret, Endpoint: p.Endpoint(),
			RedirectURL: cfg.PublicOrigin + "/auth/callback", Scopes: scopes,
		},
		verifier: p.Verifier(&oidc.Config{ClientID: cfg.OIDCClientID, Now: sessions.Now}),
		sessions: sessions,
	}, nil
}

// Login handles GET /auth/login.
func (o *OIDC) Login(w http.ResponseWriter, r *http.Request) {
	state, nonce, verifier := randomToken(), randomToken(), oauth2.GenerateVerifier()
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: state + "." + nonce + "." + verifier, Path: "/auth",
		MaxAge: 300, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, o.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

// Callback handles GET /auth/callback. Errors get a generic 400; the cause is only logged.
func (o *OIDC) Callback(w http.ResponseWriter, r *http.Request) {
	if err := o.callback(w, r); errors.Is(err, errAccessDenied) {
		http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: "", Path: "/auth", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, "/login?error=access_denied", http.StatusFound)
	} else if err != nil {
		slog.Warn("oidc callback failed", "err", err)
		http.Error(w, "login failed", http.StatusBadRequest)
	}
}

func eq(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (o *OIDC) callback(w http.ResponseWriter, r *http.Request) error {
	c, err := r.Cookie(oidcCookie)
	if err != nil {
		return errors.New("missing oidc cookie")
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 {
		return errors.New("malformed oidc cookie")
	}
	state, nonce, verifier := parts[0], parts[1], parts[2]
	q := r.URL.Query()
	if !eq(q.Get("state"), state) {
		return errors.New("state mismatch")
	}
	if e := q.Get("error"); e != "" {
		return errors.New("provider error: " + e)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tok, err := o.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		return err
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := o.verifier.Verify(ctx, raw)
	if err != nil {
		return err
	}
	if !eq(idt.Nonce, nonce) {
		return errors.New("nonce mismatch")
	}
	if IsLocalSub(idt.Subject) {
		return errors.New("oidc subject in the local: namespace") // would log in as a local account
	}
	var claims struct {
		Name              string `json:"name"`
		PreferredUsername string `json:"preferred_username"`
		Email             string `json:"email"`
		EmailVerified     any    `json:"email_verified"`
	}
	var all map[string]json.RawMessage
	if err := idt.Claims(&claims); err != nil {
		return err
	}
	if err := idt.Claims(&all); err != nil {
		return err
	}
	cfg := o.sessions.Cfg
	groups := groupsClaim(all[groupsClaimName(cfg.Policy.GroupsClaim)])
	u := store.User{Sub: idt.Subject, Name: claims.Name, Email: claims.Email, EmailVerified: claims.EmailVerified == true}
	u.OIDCAdmin = (cfg.AdminGroup != "" && slices.Contains(groups, cfg.AdminGroup)) || config.InAnyGroup(groups, cfg.Policy.AdminGroups)
	// Admins (admin groups or TEUBBY_ADMINS) always get in, so access_groups cannot lock them out.
	if len(cfg.Policy.AccessGroups) > 0 && !config.InAnyGroup(groups, cfg.Policy.AccessGroups) && !IsAdmin(cfg, u) {
		slog.Warn("oidc login denied", "reason", "access_groups", "sub", u.Sub)
		return errAccessDenied
	}
	for _, n := range []string{claims.PreferredUsername, claims.Email, idt.Subject} {
		if u.Name == "" {
			u.Name = n
		}
	}
	if err := o.sessions.Store.UpsertUser(r.Context(), u, o.sessions.Now().Unix()); err != nil {
		return err
	}
	if o.OnLogin != nil {
		if err := o.OnLogin(r.Context(), u.Sub, groups); err != nil {
			return err
		}
	}
	sc, err := o.sessions.NewUser(r.Context(), u.Sub)
	if err != nil {
		return err
	}
	http.SetCookie(w, sc)
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: "", Path: "/auth", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	slog.Info("login", "sub", u.Sub)
	http.Redirect(w, r, "/", http.StatusFound)
	return nil
}

func groupsClaimName(n string) string {
	if n == "" {
		return "groups"
	}
	return n
}

// groupsClaim reads a groups claim: an array of strings (other elements are
// skipped) or a single string. Anything else is no group.
func groupsClaim(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var list []any
	json.Unmarshal(raw, &list)
	out := make([]string, 0, len(list))
	for _, g := range list {
		if s, ok := g.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
