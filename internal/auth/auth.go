// Package auth holds credential primitives: passwords, tokens, secrets and
// login throttling (design §7, §10.1, §17).
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// Cost is the bcrypt cost (12 in production; tests lower it).
var Cost = 12

var ErrPasswordRules = errors.New("密碼需 8～64 個字元，且 UTF-8 不超過 72 bytes。")

// ValidatePassword enforces 8–64 characters and bcrypt's 72-byte limit.
func ValidatePassword(p string) error {
	n := utf8.RuneCountInString(p)
	if !utf8.ValidString(p) || n < 8 || n > 64 || len(p) > 72 {
		return ErrPasswordRules
	}
	return nil
}

func HashPassword(p string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(p), Cost)
	return string(b), err
}

func VerifyPassword(hash, p string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(p)) == nil
}

// DummyVerify spends the same time as a real check, so unknown usernames
// are not distinguishable by timing.
func DummyVerify(p string) {
	dummyOnce.Do(func() { dummyHash, _ = bcrypt.GenerateFromPassword([]byte("pagehub-dummy"), Cost) })
	bcrypt.CompareHashAndPassword(dummyHash, []byte(p))
}

var (
	dummyOnce sync.Once
	dummyHash []byte
)

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// NewAPIToken returns "ph_" + base62 of 32 random bytes (§10.1).
func NewAPIToken() string {
	return "ph_" + new(big.Int).SetBytes(random(32)).Text(62)
}

// NewSecret returns 32 random bytes, base64url, for sessions and CSRF.
func NewSecret() string { return base64.RawURLEncoding.EncodeToString(random(32)) }

// Hash is the stored form of tokens and session ids (SHA-256, hex).
func Hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Equal compares secrets in constant time; empty never matches.
func Equal(a, b string) bool {
	return a != "" && b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// NewInitialPassword is a random one-time password without look-alike chars.
func NewInitialPassword() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	out := make([]byte, 12)
	for i := range out {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		out[i] = alphabet[n.Int64()]
	}
	return string(out)
}

// Throttle locks a key for window after max consecutive failures (§7).
type Throttle struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	now    func() time.Time
	fails  map[string]int
	until  map[string]time.Time
}

func NewThrottle(max int, window time.Duration, now func() time.Time) *Throttle {
	if now == nil {
		now = time.Now
	}
	return &Throttle{max: max, window: window, now: now, fails: map[string]int{}, until: map[string]time.Time{}}
}

func (t *Throttle) Locked(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	u, ok := t.until[key]
	if !ok {
		return false
	}
	if t.now().After(u) {
		delete(t.until, key)
		delete(t.fails, key)
		return false
	}
	return true
}

func (t *Throttle) Fail(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fails[key]++
	if t.fails[key] >= t.max {
		t.until[key] = t.now().Add(t.window)
	}
}

func (t *Throttle) Success(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.fails, key)
	delete(t.until, key)
}

// Limiter is a fixed-window request counter per key (login / API rate).
// Its table is bounded: when full, stale windows are reclaimed at most once
// per window and new keys are refused until there is room again.
type Limiter struct {
	mu        sync.Mutex
	max       int
	window    time.Duration
	now       func() time.Time
	start     map[string]time.Time
	count     map[string]int
	maxKeys   int
	lastPurge time.Time
}

func NewLimiter(max int, window time.Duration, now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{max: max, window: window, now: now, start: map[string]time.Time{}, count: map[string]int{}, maxKeys: 10000}
}

// Allow records one request and reports whether it is within the limit.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	s, ok := l.start[key]
	if !ok || now.Sub(s) >= l.window {
		if !ok && len(l.start) >= l.maxKeys {
			if now.Sub(l.lastPurge) < l.window && !l.lastPurge.IsZero() {
				return false
			}
			l.lastPurge = now
			for k, s := range l.start {
				if now.Sub(s) >= l.window {
					delete(l.start, k)
					delete(l.count, k)
				}
			}
			if len(l.start) >= l.maxKeys {
				return false
			}
		}
		l.start[key] = now
		l.count[key] = 0
	}
	l.count[key]++
	return l.count[key] <= l.max
}
