// Package config loads Teubby's configuration from environment variables.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	PublicOrigin        string // normalized, e.g. "https://teubby.example.com"
	PublicHost          string // host[:port] of PublicOrigin
	ListenAddr          string
	TrustedProxies      []netip.Prefix
	OIDCIssuer          string
	OIDCClientID        string
	OIDCClientSecret    string
	AdminSubs           map[string]bool
	AdminEmails         map[string]bool
	AdminGroup          string // OIDC group whose members are admins; checked at login
	DBPath              string // SQLite file; "" when DatabaseURL is set
	DatabaseURL         string // postgres:// URL; empty: SQLite. Never log it.
	YtDlpPath           string
	PresenceGrace       time.Duration
	StartTimeout        time.Duration
	StallTimeout        time.Duration
	FailureBreaker      int
	PlayerReload        time.Duration
	LongTrackWarn       time.Duration
	MaxQueue            int
	MaxFolders          int // per user
	MaxFolderItems      int // per folder
	PlaysRetention      time.Duration
	NavidromeURL        string // normalized, no trailing slash; empty: the nd source is disabled
	NavidromeUser       string
	NavidromePassword   string
	SpotifyClientID     string // empty: Spotify imports are disabled
	SpotifyClientSecret string
	TokenKey            string  // TEUBBY_TOKEN_KEY_FILE content; empty: per-user Spotify connect is disabled
	TokenKeyIssue       string  // why TokenKey is empty (logged at startup, never the key)
	NDDefaultGainDB     float64 // player gain of Navidrome songs without ReplayGain data
	Policy              Policy  // TEUBBY_CONFIG_FILE; zero value: the defaults
}

// Load reads the full server configuration. Any invalid value is an error.
func Load() (Config, error) {
	var c Config
	var errs []error
	get := func(name, def string, required bool) string {
		v := os.Getenv(name)
		if v == "" {
			if required {
				errs = append(errs, fmt.Errorf("%s is required", name))
			}
			return def
		}
		return v
	}
	dur := func(name, def string) time.Duration {
		d, err := time.ParseDuration(get(name, def, false))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: must be a positive duration", name))
		}
		return d
	}
	posInt := func(name, def string) int {
		n, err := strconv.Atoi(get(name, def, false))
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Errorf("%s: must be a positive integer", name))
		}
		return n
	}

	origin, host, err := NormalizeOrigin(get("TEUBBY_PUBLIC_ORIGIN", "", true))
	if err != nil && os.Getenv("TEUBBY_PUBLIC_ORIGIN") != "" {
		errs = append(errs, fmt.Errorf("TEUBBY_PUBLIC_ORIGIN: %w", err))
	}
	c.PublicOrigin, c.PublicHost = origin, host
	c.ListenAddr = get("TEUBBY_LISTEN_ADDR", "127.0.0.1:8080", false)
	for _, s := range strings.Split(get("TEUBBY_TRUSTED_PROXIES", "127.0.0.1/32,::1/128", false), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			errs = append(errs, fmt.Errorf("TEUBBY_TRUSTED_PROXIES: invalid CIDR %q", s))
			continue
		}
		c.TrustedProxies = append(c.TrustedProxies, p.Masked())
	}
	c.OIDCIssuer = get("TEUBBY_OIDC_ISSUER", "", true)
	c.OIDCClientID = get("TEUBBY_OIDC_CLIENT_ID", "", true)
	if f := get("TEUBBY_OIDC_CLIENT_SECRET_FILE", "", true); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			errs = append(errs, fmt.Errorf("TEUBBY_OIDC_CLIENT_SECRET_FILE: %w", err))
		}
		c.OIDCClientSecret = strings.TrimSpace(string(b))
	}
	c.AdminSubs, c.AdminEmails, err = ParseAdmins(os.Getenv("TEUBBY_ADMINS"))
	if err != nil {
		errs = append(errs, err)
	}
	c.AdminGroup = os.Getenv("TEUBBY_ADMIN_GROUP")
	if c.DatabaseURL, c.DBPath, err = loadDatabase(); err != nil {
		errs = append(errs, err)
	}
	c.YtDlpPath = get("TEUBBY_YTDLP_PATH", "", true)
	c.PresenceGrace = dur("TEUBBY_PRESENCE_GRACE", "150s")
	c.StartTimeout = dur("TEUBBY_START_TIMEOUT", "45s")
	c.StallTimeout = dur("TEUBBY_STALL_TIMEOUT", "30s")
	c.FailureBreaker = posInt("TEUBBY_FAILURE_BREAKER", "3")
	c.PlayerReload = dur("TEUBBY_PLAYER_RELOAD", "4h")
	c.LongTrackWarn = dur("TEUBBY_LONG_TRACK_WARN", "600s")
	c.MaxQueue = posInt("TEUBBY_MAX_QUEUE", "500")
	c.MaxFolders = posInt("TEUBBY_MAX_FOLDERS", "20")
	c.MaxFolderItems = posInt("TEUBBY_MAX_FOLDER_ITEMS", "200")
	c.PlaysRetention = dur("TEUBBY_PLAYS_RETENTION", "2160h")
	c.NavidromeURL, c.NavidromeUser, c.NavidromePassword, err = loadNavidrome()
	if err != nil {
		errs = append(errs, err)
	}
	c.SpotifyClientID, c.SpotifyClientSecret = loadSpotify()
	c.TokenKey, c.TokenKeyIssue = loadTokenKey()
	g, err := strconv.ParseFloat(get("TEUBBY_ND_DEFAULT_GAIN_DB", "-6", false), 64)
	if err != nil || g < -20 || g > 0 {
		errs = append(errs, errors.New("TEUBBY_ND_DEFAULT_GAIN_DB: must be a number between -20 and 0"))
	}
	c.NDDefaultGainDB = g
	if c.Policy, err = LoadPolicy(os.Getenv("TEUBBY_CONFIG_FILE")); err != nil {
		errs = append(errs, err)
	}
	return c, errors.Join(errs...)
}

// LoadCLI reads only what the CLI subcommands need, so `kubectl exec … teubby player …`
// works without the OIDC secret.
func LoadCLI() (Config, error) {
	c := Config{PlaysRetention: 2160 * time.Hour}
	var err error
	if c.DatabaseURL, c.DBPath, err = loadDatabase(); err != nil {
		return c, err
	}
	if v := os.Getenv("TEUBBY_PLAYS_RETENTION"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return c, errors.New("TEUBBY_PLAYS_RETENTION: must be a positive duration")
		}
		c.PlaysRetention = d
	}
	return c, nil
}

// loadDatabase picks the engine. Postgres: TEUBBY_DATABASE_URL, the trimmed
// content of TEUBBY_DATABASE_URL_FILE, or else the URL built from
// TEUBBY_DATABASE_HOST and its parts. SQLite at TEUBBY_DB_PATH otherwise.
// Errors never include the URL or the password.
func loadDatabase() (dbURL, path string, err error) {
	dbURL = os.Getenv("TEUBBY_DATABASE_URL")
	if f := os.Getenv("TEUBBY_DATABASE_URL_FILE"); f != "" {
		if dbURL != "" {
			return "", "", errors.New("TEUBBY_DATABASE_URL and TEUBBY_DATABASE_URL_FILE are exclusive")
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return "", "", fmt.Errorf("TEUBBY_DATABASE_URL_FILE: %w", err)
		}
		dbURL = strings.TrimSpace(string(b))
	}
	if dbURL == "" && os.Getenv("TEUBBY_DATABASE_HOST") != "" {
		if dbURL, err = postgresURL(); err != nil {
			return "", "", err
		}
	}
	if dbURL != "" {
		if !strings.HasPrefix(dbURL, "postgres://") && !strings.HasPrefix(dbURL, "postgresql://") {
			return "", "", errors.New("TEUBBY_DATABASE_URL: must start with postgres:// or postgresql://")
		}
		return dbURL, "", nil
	}
	if path = os.Getenv("TEUBBY_DB_PATH"); path == "" {
		return "", "", errors.New("TEUBBY_DB_PATH is required (or TEUBBY_DATABASE_URL for Postgres)")
	}
	return "", path, nil
}

// postgresURL builds the URL from TEUBBY_DATABASE_HOST, _PORT (5432), _NAME,
// _USER, _SSLMODE (require) and _PASSWORD_FILE, escaping user and password.
func postgresURL() (string, error) {
	name, user, file := os.Getenv("TEUBBY_DATABASE_NAME"), os.Getenv("TEUBBY_DATABASE_USER"), os.Getenv("TEUBBY_DATABASE_PASSWORD_FILE")
	if name == "" || user == "" || file == "" {
		return "", errors.New("TEUBBY_DATABASE_HOST needs TEUBBY_DATABASE_NAME, TEUBBY_DATABASE_USER and TEUBBY_DATABASE_PASSWORD_FILE")
	}
	port := cmp.Or(os.Getenv("TEUBBY_DATABASE_PORT"), "5432")
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", errors.New("TEUBBY_DATABASE_PORT: must be a port number")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("TEUBBY_DATABASE_PASSWORD_FILE: %w", err)
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, strings.TrimRight(string(b), "\r\n")), // spaces may belong to the password
		Host:     net.JoinHostPort(os.Getenv("TEUBBY_DATABASE_HOST"), port),
		Path:     "/" + name,
		RawQuery: url.Values{"sslmode": {cmp.Or(os.Getenv("TEUBBY_DATABASE_SSLMODE"), "require")}}.Encode(),
	}
	return u.String(), nil
}

// NormalizeOrigin lowercases scheme and host, strips a trailing slash and
// rejects anything else than https (or http on localhost).
func NormalizeOrigin(raw string) (origin, host string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", err
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.Host == "" {
		return "", "", errors.New("must be scheme://host[:port] only")
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if scheme != "https" && !(scheme == "http" && strings.ToLower(u.Hostname()) == "localhost") {
		return "", "", errors.New("must use https (http allowed only for localhost)")
	}
	return scheme + "://" + host, host, nil
}

// ParseAdmins parses "sub:<value>,email:<value>,...".
func ParseAdmins(s string) (subs, emails map[string]bool, err error) {
	subs, emails = map[string]bool{}, map[string]bool{}
	for _, e := range strings.Split(s, ",") {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		kind, val, ok := strings.Cut(e, ":")
		switch {
		case ok && kind == "sub" && val != "":
			subs[val] = true
		case ok && kind == "email" && val != "":
			emails[strings.ToLower(val)] = true
		default:
			return nil, nil, fmt.Errorf("TEUBBY_ADMINS: invalid entry %q (want sub:<v> or email:<v>)", e)
		}
	}
	return subs, emails, nil
}

// loadNavidrome reads the optional Navidrome source: all three variables or none.
func loadNavidrome() (base, user, password string, err error) {
	base, user, file := os.Getenv("TEUBBY_NAVIDROME_URL"), os.Getenv("TEUBBY_NAVIDROME_USER"), os.Getenv("TEUBBY_NAVIDROME_PASSWORD_FILE")
	if base == "" && user == "" && file == "" {
		return "", "", "", nil
	}
	if base == "" || user == "" || file == "" {
		return "", "", "", errors.New("TEUBBY_NAVIDROME_URL, TEUBBY_NAVIDROME_USER and TEUBBY_NAVIDROME_PASSWORD_FILE go together")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", errors.New("TEUBBY_NAVIDROME_URL: must be http(s)://host[:port][/path]")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", "", "", fmt.Errorf("TEUBBY_NAVIDROME_PASSWORD_FILE: %w", err)
	}
	if password = strings.TrimSpace(string(b)); password == "" {
		return "", "", "", errors.New("TEUBBY_NAVIDROME_PASSWORD_FILE: empty")
	}
	return strings.TrimSuffix(u.String(), "/"), user, password, nil
}

// loadSpotify reads the optional Spotify credentials. Both may be missing in
// the cluster (the secret file appears once created): Spotify is enabled only
// with a client id and a non-empty secret file, and never fails startup.
func loadSpotify() (id, secret string) {
	id = os.Getenv("TEUBBY_SPOTIFY_CLIENT_ID")
	if secret = optionalFile("TEUBBY_SPOTIFY_CLIENT_SECRET_FILE"); id == "" || secret == "" {
		return "", ""
	}
	return id, secret
}

// optionalFile returns the trimmed content of the file named by env, or ""
// when unset, unreadable or empty: never a startup error.
func optionalFile(env string) string {
	f := os.Getenv(env)
	if f == "" {
		return ""
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// minTokenKey is the shortest accepted TEUBBY_TOKEN_KEY_FILE content (trimmed):
// the cluster's generated value is 48 alphanumerics (~285 bits).
const minTokenKey = 32

// loadTokenKey reads TEUBBY_TOKEN_KEY_FILE. A missing, unreadable or short
// key disables Spotify connect (never a startup error); why says which.
func loadTokenKey() (key, why string) {
	f := os.Getenv("TEUBBY_TOKEN_KEY_FILE")
	if f == "" {
		return "", "TEUBBY_TOKEN_KEY_FILE not set"
	}
	b, err := os.ReadFile(f)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "TEUBBY_TOKEN_KEY_FILE: file missing"
	} else if err != nil {
		return "", "TEUBBY_TOKEN_KEY_FILE: unreadable: " + err.Error()
	}
	if key = strings.TrimSpace(string(b)); len(key) < minTokenKey {
		return "", fmt.Sprintf("TEUBBY_TOKEN_KEY_FILE: shorter than %d bytes", minTokenKey)
	}
	return key, ""
}
