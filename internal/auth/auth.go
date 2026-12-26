// Package auth holds sessions, password hashing and login rate limiting.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), 12)
	return string(b), err
}

func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// dummyHash keeps login timing the same whether or not the user exists.
var dummyHash, _ = HashPassword("timing-equaliser")

func CheckPasswordOrDummy(hash, pw string) bool {
	if hash == "" {
		CheckPassword(dummyHash, pw)
		return false
	}
	return CheckPassword(hash, pw)
}

func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

type Session struct {
	User    string
	Expires time.Time
}

// Sessions are kept in memory only: a restart signs everyone out, which is fine for
// an admin tool and means no session secret ever touches disk.
type Sessions struct {
	mu  sync.Mutex
	m   map[string]Session
	ttl time.Duration
}

func NewSessions(ttl time.Duration) *Sessions {
	return &Sessions{m: map[string]Session{}, ttl: ttl}
}

func key(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (s *Sessions) Create(user string) string {
	t := RandomToken(32)
	s.mu.Lock()
	s.m[key(t)] = Session{User: user, Expires: time.Now().Add(s.ttl)}
	s.mu.Unlock()
	return t
}

func (s *Sessions) Get(token string) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(token)
	ss, ok := s.m[k]
	if !ok {
		return Session{}, false
	}
	if time.Now().After(ss.Expires) {
		delete(s.m, k)
		return Session{}, false
	}
	return ss, true
}

func (s *Sessions) Delete(token string) {
	s.mu.Lock()
	delete(s.m, key(token))
	s.mu.Unlock()
}

// DeleteUser signs a user out everywhere except the session holding keep.
func (s *Sessions) DeleteUser(user, keep string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kk := key(keep)
	for k, ss := range s.m {
		if ss.User == user && k != kk {
			delete(s.m, k)
		}
	}
}

func (s *Sessions) Sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, ss := range s.m {
		if now.After(ss.Expires) {
			delete(s.m, k)
		}
	}
}

// Limiter blocks an IP after max failed logins inside window.
type Limiter struct {
	mu     sync.Mutex
	m      map[string]*limitEntry
	max    int
	window time.Duration
}

type limitEntry struct {
	n     int
	first time.Time
}

func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{m: map[string]*limitEntry{}, max: max, window: window}
}

func (l *Limiter) Allowed(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.m[ip]
	if !ok {
		return true
	}
	if time.Since(e.first) > l.window {
		delete(l.m, ip)
		return true
	}
	return e.n < l.max
}

// Take counts one attempt and reports whether it may go ahead. Counting before the
// attempt runs means requests sent in parallel cannot all slip past the limit while
// the first ones are still checking their password. Reset forgets a success.
func (l *Limiter) Take(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.m[ip]
	if !ok || time.Since(e.first) > l.window {
		l.m[ip] = &limitEntry{n: 1, first: time.Now()}
		return true
	}
	if e.n >= l.max {
		return false
	}
	e.n++
	return true
}

func (l *Limiter) Fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.m[ip]
	if !ok || time.Since(e.first) > l.window {
		l.m[ip] = &limitEntry{n: 1, first: time.Now()}
		return
	}
	e.n++
}

func (l *Limiter) Reset(ip string) {
	l.mu.Lock()
	delete(l.m, ip)
	l.mu.Unlock()
}

func (l *Limiter) Sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, e := range l.m {
		if time.Since(e.first) > l.window {
			delete(l.m, k)
		}
	}
}
