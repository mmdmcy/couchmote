package auth

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newStore(t *testing.T) (*Store, *clock, string) {
	t.Helper()
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	path := filepath.Join(t.TempDir(), "sessions.json")
	s, err := LoadWithClock(path, c.now)
	if err != nil {
		t.Fatal(err)
	}
	return s, c, path
}

var phone = netip.MustParseAddr("100.64.0.10")

func TestPairingIsOneTimeAndPersists(t *testing.T) {
	s, c, path := newStore(t)
	code, err := s.IssuePairingCode()
	if err != nil {
		t.Fatal(err)
	}
	if !ValidCodeFormat(code.Code) {
		t.Fatalf("code %q is not eight digits", code.Code)
	}
	token, err := s.ConsumePairing(phone, code.Code)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Authenticate(token) {
		t.Fatal("token should authenticate")
	}
	if _, err := s.ConsumePairing(phone, code.Code); err != ErrInvalidCode {
		t.Fatalf("second use: %v", err)
	}

	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), token) {
		t.Fatal("the session file holds the raw token")
	}
	if info, _ := os.Stat(path); info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("session file mode %v", info.Mode().Perm())
	}

	reloaded, err := LoadWithClock(path, c.now)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Authenticate(token) {
		t.Fatal("reloaded store should know the token")
	}
}

func TestPairingCodeExpires(t *testing.T) {
	s, c, _ := newStore(t)
	code, _ := s.IssuePairingCode()
	c.t = c.t.Add(PairingTTL + time.Second)
	if _, err := s.ConsumePairing(phone, code.Code); err != ErrInvalidCode {
		t.Fatalf("expired code: %v", err)
	}
}

func TestSessionsExpire(t *testing.T) {
	s, c, path := newStore(t)
	code, _ := s.IssuePairingCode()
	token, err := s.ConsumePairing(phone, code.Code)
	if err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(SessionTTL + time.Second)
	if s.Authenticate(token) {
		t.Fatal("old session should not authenticate")
	}
	reloaded, _ := LoadWithClock(path, c.now)
	if reloaded.SessionCount() != 0 {
		t.Fatal("old session should be dropped on load")
	}
}

func TestRateLimitPerSourceAddress(t *testing.T) {
	s, c, _ := newStore(t)
	code, _ := s.IssuePairingCode()
	wrong := "00000000"
	if code.Code == wrong {
		wrong = "11111111"
	}
	for i := 0; i < MaxFailedAttempts; i++ {
		if _, err := s.ConsumePairing(phone, wrong); err != ErrInvalidCode {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := s.ConsumePairing(phone, code.Code); err != ErrRateLimited {
		t.Fatalf("expected rate limit, got %v", err)
	}
	// Another address is not affected.
	other := netip.MustParseAddr("100.64.0.11")
	if _, err := s.ConsumePairing(other, code.Code); err != nil {
		t.Fatalf("other address: %v", err)
	}
	// The window resets.
	code, _ = s.IssuePairingCode()
	c.t = c.t.Add(FailureWindow)
	if _, err := s.ConsumePairing(phone, code.Code); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestMalformedCodesAreRejected(t *testing.T) {
	s, _, _ := newStore(t)
	s.IssuePairingCode()
	for _, bad := range []string{"", "1234567", "123456789", "abcdefgh", "1234 678", "１２３４５６７８"} {
		if ValidCodeFormat(bad) {
			t.Errorf("%q accepted as a code", bad)
		}
		if _, err := s.ConsumePairing(netip.MustParseAddr("127.0.0.1"), bad); err == nil {
			t.Errorf("%q paired", bad)
		}
	}
}

func TestAuthenticateRejectsGarbage(t *testing.T) {
	s, _, _ := newStore(t)
	for _, bad := range []string{"", "x", strings.Repeat("a", 64), strings.Repeat("a", 65)} {
		if s.Authenticate(bad) {
			t.Errorf("%q authenticated", bad)
		}
	}
}

func TestRevokeAll(t *testing.T) {
	s, c, path := newStore(t)
	code, _ := s.IssuePairingCode()
	token, _ := s.ConsumePairing(phone, code.Code)
	if err := s.RevokeAll(); err != nil {
		t.Fatal(err)
	}
	if s.Authenticate(token) {
		t.Fatal("revoked token still works")
	}
	reloaded, _ := LoadWithClock(path, c.now)
	if reloaded.Authenticate(token) {
		t.Fatal("revoked token works after reload")
	}
}

func TestCookies(t *testing.T) {
	cookie := SessionCookie("abc")
	for _, part := range []string{"couchmote_session=abc", "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(cookie, part) {
			t.Errorf("cookie %q lacks %q", cookie, part)
		}
	}
	if !strings.Contains(ClearSessionCookie(), "Max-Age=0") {
		t.Error("clear cookie does not expire")
	}
}
