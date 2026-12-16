package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPasswordRules(t *testing.T) {
	for _, ok := range []string{"12345678", strings.Repeat("密", 24), strings.Repeat("a", 64)} {
		if err := ValidatePassword(ok); err != nil {
			t.Errorf("ValidatePassword(%q) = %v", ok, err)
		}
	}
	// 25 × 3-byte runes = 75 bytes > bcrypt's 72.
	for _, bad := range []string{"", "1234567", strings.Repeat("a", 65), strings.Repeat("密", 25)} {
		if err := ValidatePassword(bad); err == nil {
			t.Errorf("ValidatePassword(%q) accepted", bad)
		}
	}
}

func TestHashAndVerify(t *testing.T) {
	Cost = 4
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(h, "correct horse") || VerifyPassword(h, "wrong") || VerifyPassword("garbage", "x") {
		t.Fatal("verify mismatch")
	}
}

func TestTokens(t *testing.T) {
	tok := NewAPIToken()
	if !strings.HasPrefix(tok, "ph_") || len(tok) < 40 {
		t.Fatalf("token %q", tok)
	}
	for _, r := range tok[3:] {
		if !strings.ContainsRune(base62, r) {
			t.Fatalf("non-base62 %q", r)
		}
	}
	if NewAPIToken() == tok || Hash(tok) == Hash(NewAPIToken()) || len(Hash(tok)) != 64 {
		t.Fatal("tokens not unique / hash shape")
	}
	if s := NewSecret(); len(s) < 43 {
		t.Fatalf("secret too short %q", s)
	}
	p := NewInitialPassword()
	if ValidatePassword(p) != nil {
		t.Fatalf("initial password %q invalid", p)
	}
}

func TestThrottle(t *testing.T) {
	now := time.Unix(0, 0)
	th := NewThrottle(5, 5*time.Minute, func() time.Time { return now })
	for i := 0; i < 5; i++ {
		if th.Locked("wang") {
			t.Fatalf("locked after %d", i)
		}
		th.Fail("wang")
	}
	if !th.Locked("wang") || th.Locked("lee") {
		t.Fatal("lock state wrong")
	}
	now = now.Add(5*time.Minute + time.Second)
	if th.Locked("wang") {
		t.Fatal("still locked after window")
	}
	th.Fail("lee")
	th.Success("lee")
	for i := 0; i < 4; i++ {
		th.Fail("lee")
	}
	if th.Locked("lee") {
		t.Fatal("success did not reset")
	}
}

func TestEqual(t *testing.T) {
	if !Equal("abc", "abc") || Equal("abc", "abd") || Equal("", "x") || Equal("", "") {
		t.Fatal("Equal")
	}
}

// Codex M2 P2: the limiter's table has a hard size; new keys beyond it are
// refused until windows expire.
func TestLimiterHardCap(t *testing.T) {
	now := time.Now()
	l := NewLimiter(5, time.Minute, func() time.Time { return now })
	l.maxKeys = 100
	for i := 0; i < 100; i++ {
		if !l.Allow(fmt.Sprint(i)) {
			t.Fatal("refused under cap", i)
		}
	}
	if l.Allow("new") {
		t.Fatal("accepted a key beyond the cap")
	}
	if !l.Allow("5") {
		t.Fatal("existing key refused")
	}
	now = now.Add(time.Minute)
	if !l.Allow("new") {
		t.Fatal("stale windows not reclaimed")
	}
	if len(l.start) > 100 {
		t.Fatalf("table grew to %d", len(l.start))
	}
}
