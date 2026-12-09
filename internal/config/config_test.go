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
		c.VoteRatio != 0.5 || c.VoteMin != 2 || c.StartTimeout != 45*time.Second || c.StallTimeout != 30*time.Second ||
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
		"TEUBBY_VOTE_RATIO":              "1.5",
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
	setRequired(t)
	t.Setenv("TEUBBY_VOTE_RATIO", "0")
	if _, err := Load(); err == nil {
		t.Fatal("ratio 0 accepted")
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
