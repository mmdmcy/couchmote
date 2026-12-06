// Package auth holds phone pairing and remembered sessions.
//
// A pairing code is eight random digits, valid for ten minutes and usable
// once. A paired phone receives a random 256-bit session token in an
// HttpOnly cookie; only the SHA-256 hash of each token is stored on disk.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	PairingTTL        = 10 * time.Minute
	SessionTTL        = 30 * 24 * time.Hour
	FailureWindow     = 5 * time.Minute
	MaxFailedAttempts = 8
	CookieName        = "couchmote_session"
)

var (
	ErrRateLimited = errors.New("too many pairing attempts; try again later")
	ErrInvalidCode = errors.New("invalid or expired pairing code")
)

// PairingCode is a freshly issued code.
type PairingCode struct {
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expires_at"`
}

type session struct {
	TokenHash string `json:"token_hash"`
	CreatedAt int64  `json:"created_at"`
}

type persisted struct {
	Sessions []session `json:"sessions"`
}

type attempts struct {
	started time.Time
	count   int
}

// Store keeps the pending pairing code and the remembered sessions.
type Store struct {
	path string
	now  func() time.Time

	mu             sync.Mutex
	pendingHash    string
	pendingExpires time.Time
	sessions       []session
	failures       map[netip.Addr]*attempts
}

// Load reads remembered sessions from path; a missing file is empty.
func Load(path string) (*Store, error) {
	return LoadWithClock(path, time.Now)
}

// LoadWithClock is Load with an injectable clock, for tests.
func LoadWithClock(path string, now func() time.Time) (*Store, error) {
	s := &Store{path: path, now: now, failures: map[netip.Addr]*attempts{}}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var p persisted
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	cutoff := now().Add(-SessionTTL).Unix()
	for _, sess := range p.Sessions {
		if sess.CreatedAt > cutoff && len(sess.TokenHash) == 64 {
			s.sessions = append(s.sessions, sess)
		}
	}
	return s, nil
}

// IssuePairingCode replaces any pending code with a new one.
func (s *Store) IssuePairingCode() (PairingCode, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return PairingCode{}, err
	}
	code := fmt.Sprintf("%08d", n.Int64())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingHash = hashSecret(code)
	s.pendingExpires = s.now().Add(PairingTTL)
	return PairingCode{Code: code, ExpiresAt: s.pendingExpires.Unix()}, nil
}

// ValidCodeFormat reports whether code is exactly eight ASCII digits.
func ValidCodeFormat(code string) bool {
	if len(code) != 8 {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// ConsumePairing checks a code from the source address ip and, if it
// matches, returns a new session token. A code works once.
func (s *Store) ConsumePairing(ip netip.Addr, code string) (string, error) {
	now := s.now()
	s.mu.Lock()
	window := s.failures[ip]
	if window == nil || now.Sub(window.started) >= FailureWindow {
		window = &attempts{started: now}
		s.failures[ip] = window
	}
	if window.count >= MaxFailedAttempts {
		s.mu.Unlock()
		return "", ErrRateLimited
	}
	code = strings.TrimSpace(code)
	valid := ValidCodeFormat(code) &&
		s.pendingHash != "" &&
		now.Before(s.pendingExpires) &&
		subtle.ConstantTimeCompare([]byte(s.pendingHash), []byte(hashSecret(code))) == 1
	if !valid {
		window.count++
		s.mu.Unlock()
		return "", ErrInvalidCode
	}
	token, err := randomToken()
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	s.sessions = append(s.sessions, session{TokenHash: hashSecret(token), CreatedAt: now.Unix()})
	s.pendingHash = ""
	s.pendingExpires = time.Time{}
	delete(s.failures, ip)
	snapshot := persisted{Sessions: append([]session(nil), s.sessions...)}
	s.mu.Unlock()
	if err := s.persist(snapshot); err != nil {
		return "", err
	}
	return token, nil
}

// Authenticate reports whether token belongs to a remembered session.
func (s *Store) Authenticate(token string) bool {
	if len(token) != 64 {
		return false
	}
	expected := []byte(hashSecret(token))
	cutoff := s.now().Add(-SessionTTL).Unix()
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.sessions[:0]
	found := false
	for _, sess := range s.sessions {
		if sess.CreatedAt <= cutoff {
			continue
		}
		kept = append(kept, sess)
		if subtle.ConstantTimeCompare([]byte(sess.TokenHash), expected) == 1 {
			found = true
		}
	}
	s.sessions = kept
	return found
}

// RevokeAll forgets every session and the pending code.
func (s *Store) RevokeAll() error {
	s.mu.Lock()
	s.sessions = nil
	s.pendingHash = ""
	s.pendingExpires = time.Time{}
	s.failures = map[netip.Addr]*attempts{}
	s.mu.Unlock()
	return s.persist(persisted{Sessions: []session{}})
}

// SessionCount returns the number of remembered sessions.
func (s *Store) SessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func (s *Store) persist(p persisted) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("replace %s: %w", s.path, err)
	}
	return os.Chmod(s.path, 0o600)
}

// SessionCookie is the Set-Cookie value for a new session.
func SessionCookie(token string) string {
	return fmt.Sprintf("%s=%s; Path=/; HttpOnly; SameSite=Strict; Max-Age=%d",
		CookieName, token, int(SessionTTL.Seconds()))
}

// ClearSessionCookie is the Set-Cookie value that removes the session.
func ClearSessionCookie() string {
	return CookieName + "=; Path=/; HttpOnly; SameSite=Strict; Max-Age=0"
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
