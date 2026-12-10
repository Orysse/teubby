package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setRequired(t *testing.T) {
	t.Helper()
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEUBBY_PUBLIC_ORIGIN", "https://Teubby.Example.com/")
	t.Setenv("TEUBBY_OIDC_ISSUER", "https://idp.example.com")
	t.Setenv("TEUBBY_OIDC_CLIENT_ID", "teubby")
	t.Setenv("TEUBBY_OIDC_CLIENT_SECRET_FILE", secret)
	t.Setenv("TEUBBY_DB_PATH", "/tmp/x.db")
	t.Setenv("TEUBBY_YTDLP_PATH", "/bin/yt-dlp")
}

func TestDefaults(t *testing.T) {
	setRequired(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicOrigin != "https://teubby.example.com" || c.PublicHost != "teubby.example.com" {
		t.Errorf("origin = %q host = %q", c.PublicOrigin, c.PublicHost)
	}
	if c.OIDCClientSecret != "s3cret" {
		t.Errorf("secret = %q", c.OIDCClientSecret)
	}
	if c.ListenAddr != "127.0.0.1:8080" || len(c.TrustedProxies) != 2 || c.PresenceGrace != 150*time.Second ||
		c.NavidromeURL != "" || c.StartTimeout != 45*time.Second || c.StallTimeout != 30*time.Second ||
		c.FailureBreaker != 3 || c.PlayerReload != 4*time.Hour || c.LongTrackWarn != 600*time.Second ||
		c.MaxQueue != 30 || c.PlaysRetention != 2160*time.Hour {
		t.Errorf("bad defaults: %+v", c)
	}
}

func TestMissingRequired(t *testing.T) {
	setRequired(t)
	t.Setenv("TEUBBY_DB_PATH", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "TEUBBY_DB_PATH") {
		t.Fatalf("err = %v", err)
	}
}

func TestOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://A.example.com":     "https://a.example.com",
		"HTTPS://a.example.com/":    "https://a.example.com",
		"https://a.example:8443":    "https://a.example:8443",
		"http://localhost:8080":     "http://localhost:8080",
		"http://a.example.com":      "",
		"https://a.example.com/x":   "",
		"https://u@a.example.com":   "",
		"ftp://a.example.com":       "",
		"http://localhost.evil.com": "",
	} {
		got, _, err := NormalizeOrigin(raw)
		if (err == nil) != (want != "") || got != want {
			t.Errorf("NormalizeOrigin(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestInvalidValues(t *testing.T) {
	for name, val := range map[string]string{
		"TEUBBY_TRUSTED_PROXIES":         "10.0.0.0/33",
		"TEUBBY_PRESENCE_GRACE":          "-1s",
		"TEUBBY_OIDC_CLIENT_SECRET_FILE": "/nonexistent/secret",
		"TEUBBY_PUBLIC_ORIGIN":           "http://teubby.example.com",
	} {
		t.Run(name, func(t *testing.T) {
			setRequired(t)
			t.Setenv(name, val)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestAdmins(t *testing.T) {
	subs, emails, err := ParseAdmins(" sub:abc , email:Bob@Example.com,")
	if err != nil || !subs["abc"] || !emails["bob@example.com"] || len(subs)+len(emails) != 2 {
		t.Fatalf("subs=%v emails=%v err=%v", subs, emails, err)
	}
	for _, bad := range []string{"abc", "group:x", "sub:"} {
		if _, _, err := ParseAdmins(bad); err == nil {
			t.Errorf("ParseAdmins(%q) accepted", bad)
		}
	}
}

func TestNavidrome(t *testing.T) {
	setRequired(t)
	pw := filepath.Join(t.TempDir(), "nd")
	os.WriteFile(pw, []byte("pa ss\n"), 0o600)
	t.Setenv("TEUBBY_NAVIDROME_URL", "http://navidrome.music.svc:4533/")
	t.Setenv("TEUBBY_NAVIDROME_USER", "teubby")
	t.Setenv("TEUBBY_NAVIDROME_PASSWORD_FILE", pw)
	c, err := Load()
	if err != nil || c.NavidromeURL != "http://navidrome.music.svc:4533" || c.NavidromeUser != "teubby" || c.NavidromePassword != "pa ss" {
		t.Fatalf("%v %q %q %q", err, c.NavidromeURL, c.NavidromeUser, c.NavidromePassword)
	}
	for name, val := range map[string]string{"TEUBBY_NAVIDROME_URL": "ftp://x", "TEUBBY_NAVIDROME_USER": "", "TEUBBY_NAVIDROME_PASSWORD_FILE": "/nonexistent"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, val)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "NAVIDROME") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestSpotifyOptional(t *testing.T) {
	dir := t.TempDir()
	full, empty := filepath.Join(dir, "full"), filepath.Join(dir, "empty")
	os.WriteFile(full, []byte(" sp-secret\n"), 0o600)
	os.WriteFile(empty, []byte("\n"), 0o600)
	for name, c := range map[string]struct {
		id, file   string
		wantSecret string
	}{
		"enabled":      {"cid", full, "sp-secret"},
		"no id":        {"", full, ""},
		"missing file": {"cid", filepath.Join(dir, "nope"), ""},
		"empty file":   {"cid", empty, ""},
		"nothing set":  {"", "", ""},
	} {
		setRequired(t)
		t.Setenv("TEUBBY_SPOTIFY_CLIENT_ID", c.id)
		t.Setenv("TEUBBY_SPOTIFY_CLIENT_SECRET_FILE", c.file)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("%s: startup failed: %v", name, err)
		}
		if cfg.SpotifyClientSecret != c.wantSecret || (c.wantSecret == "") != (cfg.SpotifyClientID == "") {
			t.Errorf("%s: id %q secret %q", name, cfg.SpotifyClientID, cfg.SpotifyClientSecret)
		}
	}
}

func TestTokenKeyAndGain(t *testing.T) {
	setRequired(t)
	key := filepath.Join(t.TempDir(), "key")
	long := strings.Repeat("k", minTokenKey)
	os.WriteFile(key, []byte(long+"\n"), 0o600)
	t.Setenv("TEUBBY_TOKEN_KEY_FILE", key)
	t.Setenv("TEUBBY_ND_DEFAULT_GAIN_DB", "-4.5")
	if c, err := Load(); err != nil || c.TokenKey != long || c.TokenKeyIssue != "" || c.NDDefaultGainDB != -4.5 {
		t.Fatalf("%q %v %v", c.TokenKey, c.NDDefaultGainDB, err)
	}
	t.Setenv("TEUBBY_TOKEN_KEY_FILE", key+".missing") // never a startup error
	t.Setenv("TEUBBY_ND_DEFAULT_GAIN_DB", "")
	if c, err := Load(); err != nil || c.TokenKey != "" || !strings.Contains(c.TokenKeyIssue, "missing") || c.NDDefaultGainDB != -6 {
		t.Fatalf("%q %q %v %v", c.TokenKey, c.TokenKeyIssue, c.NDDefaultGainDB, err)
	}
	os.WriteFile(key, []byte(long[1:]+"\n"), 0o600) // one byte short
	t.Setenv("TEUBBY_TOKEN_KEY_FILE", key)
	if c, err := Load(); err != nil || c.TokenKey != "" || !strings.Contains(c.TokenKeyIssue, "shorter") || strings.Contains(c.TokenKeyIssue, long[1:]) {
		t.Fatalf("%q %q %v", c.TokenKey, c.TokenKeyIssue, err)
	}
	for _, bad := range []string{"3", "-21", "loud"} {
		t.Setenv("TEUBBY_ND_DEFAULT_GAIN_DB", bad)
		if _, err := Load(); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}
