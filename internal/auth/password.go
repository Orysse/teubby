package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// argonParams are argon2id's cost parameters; memory is in KiB.
type argonParams struct {
	Memory  uint32
	Time    uint32
	Threads uint8
}

const (
	saltLen = 16
	keyLen  = 32
)

var (
	// hashParams are written into every new PHC string. Raise them freely:
	// older hashes keep verifying and are rehashed at the next login.
	hashParams = argonParams{Memory: 64 * 1024, Time: 3, Threads: 1}
	// hashSem caps unauthenticated hashing (login, register) at 2 x 64 MiB (the pod has 1 GiB, yt-dlp needs some).
	hashSem = make(chan struct{}, 2)
	// pwSem is 1 more slot kept for authenticated password changes, so
	// unauthenticated login and register traffic cannot starve them.
	pwSem    = make(chan struct{}, 1)
	hashWait = 2 * time.Second
	// hashRuns counts argon2 derivations (tests assert unknown users hash too).
	hashRuns atomic.Int64
	// ctEqual is subtle.ConstantTimeCompare; a variable so tests can check it is used.
	ctEqual = subtle.ConstantTimeCompare

	ErrHashBusy  = errors.New("password hashing busy")
	errBadPHC    = errors.New("malformed argon2id hash")
	dummyOnce    sync.Once
	dummyHashStr string
)

var b64phc = base64.RawStdEncoding

func derive(pw string, salt []byte, p argonParams, n uint32) []byte {
	hashRuns.Add(1)
	return argon2.IDKey([]byte(pw), salt, p.Time, p.Memory, p.Threads, n)
}

// acquire takes a slot of sem, waiting at most hashWait.
func acquire(ctx context.Context, sem chan struct{}) (func(), error) {
	t := time.NewTimer(hashWait)
	defer t.Stop()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-t.C:
		return nil, ErrHashBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func formatPHC(p argonParams, salt, key []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.Memory, p.Time, p.Threads,
		b64phc.EncodeToString(salt), b64phc.EncodeToString(key))
}

// parsePHC reads "$argon2id$v=19$m=…,t=…,p=…$salt$hash", refusing parameters
// that would let a corrupted row exhaust memory or CPU.
func parsePHC(s string) (argonParams, []byte, []byte, error) {
	var p argonParams
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return p, nil, nil, errBadPHC
	}
	var m, t, th uint64
	if n, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &th); n != 3 || err != nil ||
		fmt.Sprintf("m=%d,t=%d,p=%d", m, t, th) != parts[3] {
		return p, nil, nil, errBadPHC
	}
	if th < 1 || th > 16 || t < 1 || t > 16 || m < 8*th || m > 256*1024 {
		return p, nil, nil, errBadPHC
	}
	salt, err1 := b64phc.DecodeString(parts[4])
	key, err2 := b64phc.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(salt) < 8 || len(key) < 16 || len(key) > 64 {
		return p, nil, nil, errBadPHC
	}
	return argonParams{uint32(m), uint32(t), uint8(th)}, salt, key, nil
}

// HashPassword returns a PHC string with the current parameters and a fresh salt.
func HashPassword(ctx context.Context, pw string) (string, error) {
	return hashPassword(ctx, hashSem, pw)
}

func hashPassword(ctx context.Context, sem chan struct{}, pw string) (string, error) {
	release, err := acquire(ctx, sem)
	if err != nil {
		return "", err
	}
	defer release()
	salt := make([]byte, saltLen)
	rand.Read(salt)
	return formatPHC(hashParams, salt, derive(pw, salt, hashParams, keyLen)), nil
}

// VerifyPassword checks pw against a PHC string in constant time. rehash is
// true when the hash matched but was made with other parameters.
func VerifyPassword(ctx context.Context, phc, pw string) (ok, rehash bool, err error) {
	return verifyPassword(ctx, hashSem, phc, pw)
}

func verifyPassword(ctx context.Context, sem chan struct{}, phc, pw string) (ok, rehash bool, err error) {
	p, salt, key, err := parsePHC(phc)
	if err != nil {
		return false, false, err
	}
	release, err := acquire(ctx, sem)
	if err != nil {
		return false, false, err
	}
	defer release()
	ok = ctEqual(derive(pw, salt, p, uint32(len(key))), key) == 1
	return ok, ok && (p != hashParams || len(salt) != saltLen || len(key) != keyLen), nil
}

// dummyHash is a hash of a random password with the current parameters:
// unknown usernames and locked accounts verify against it so they cost the same.
func dummyHash() string {
	dummyOnce.Do(func() {
		salt, key := make([]byte, saltLen), make([]byte, keyLen)
		rand.Read(salt)
		rand.Read(key)
		dummyHashStr = formatPHC(hashParams, salt, key)
	})
	return dummyHashStr
}

// burnHash runs a full verification that always fails.
func burnHash(ctx context.Context, pw string) error {
	_, _, err := VerifyPassword(ctx, dummyHash(), pw)
	return err
}

// --- input rules ---

var (
	usernameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)
	reserved   = map[string]bool{"admin": true, "root": true, "teubby": true, "system": true}

	//go:embed common_passwords.txt
	commonPasswordsTxt string
	commonPasswords    = func() map[string]bool {
		m := map[string]bool{}
		for _, l := range strings.Split(commonPasswordsTxt, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				m[strings.ToLower(l)] = true
			}
		}
		return m
	}()
)

// NormalizeUsername trims and lowercases; usernames are stored this way.
func NormalizeUsername(u string) string { return strings.ToLower(strings.TrimSpace(u)) }

// ValidUsername expects a normalized username.
func ValidUsername(u string) bool { return usernameRE.MatchString(u) && !reserved[u] }

// ValidPassword: 10 to 128 characters, not the username, not a common password. No composition rules.
func ValidPassword(pw, username string) bool {
	n := utf8.RuneCountInString(pw)
	return n >= 10 && n <= 128 && !strings.EqualFold(pw, username) && !commonPasswords[strings.ToLower(pw)]
}
