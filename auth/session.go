package auth

import (
	"container/list"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sessionTokenBytes  = 32
	csrfTokenBytes     = 32
	cookieNameSecure   = "__Host-kintai_session"
	cookieNameInsecure = "kintai_session"
)

// Session represents an active server-side authenticated session with its per-session CSRF token.
type Session struct {
	ID               string
	CSRFToken        string
	Identity         Identity
	OriginalIdentity *Identity
	CreatedAt        time.Time
	LastSeenAt       time.Time
	ExpiresAt        time.Time
}

// RealIdentity returns the underlying authenticated admin identity when impersonating,
// or the active Identity otherwise.
func (s Session) RealIdentity() Identity {
	if s.OriginalIdentity != nil {
		return *s.OriginalIdentity
	}
	return s.Identity
}

// IsImpersonating reports whether this session is currently acting on behalf of another user.
func (s Session) IsImpersonating() bool {
	return s.OriginalIdentity != nil
}

// SessionStore is a bounded, LRU-evicted, concurrency-safe in-memory session store
// enforcing both sliding idle TTL and hard absolute TTL.
type SessionStore struct {
	idleTTL           time.Duration
	absTTL            time.Duration
	maxSessions       int
	allowInsecureHTTP bool
	now               func() time.Time

	mu      sync.Mutex
	entries map[string]*list.Element
	lru     *list.List
}

// NewSessionStore constructs a bounded [SessionStore].
func NewSessionStore(
	idleTTL, absTTL time.Duration,
	maxSessions int,
	allowInsecureHTTP bool,
	now func() time.Time,
) *SessionStore {
	if now == nil {
		now = time.Now
	}
	if maxSessions <= 0 {
		maxSessions = 1
	}
	return &SessionStore{
		idleTTL:           idleTTL,
		absTTL:            absTTL,
		maxSessions:       maxSessions,
		allowInsecureHTTP: allowInsecureHTTP,
		now:               now,
		entries:           make(map[string]*list.Element, maxSessions),
		lru:               list.New(),
	}
}

// CookieName returns "__Host-kintai_session" for HTTPS or "kintai_session" when insecure HTTP is allowed.
func (s *SessionStore) CookieName() string {
	if s.allowInsecureHTTP {
		return cookieNameInsecure
	}
	return cookieNameSecure
}

// Create mints a new session for id, evicting expired or least-recently-used entries if at capacity.
func (s *SessionStore) Create(id Identity) (Session, error) {
	if id.Role == RoleNone {
		return Session{}, ErrForbidden
	}
	sid, err := randomURLToken(sessionTokenBytes)
	if err != nil {
		return Session{}, fmt.Errorf("generate session id: %w", err)
	}
	csrf, err := randomURLToken(csrfTokenBytes)
	if err != nil {
		return Session{}, fmt.Errorf("generate csrf token: %w", err)
	}

	now := s.now().UTC()
	sess := Session{
		ID:         sid,
		CSRFToken:  csrf,
		Identity:   id,
		CreatedAt:  now,
		LastSeenAt: now,
		ExpiresAt:  now.Add(s.absTTL),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.evictExpiredLocked(now)
	for len(s.entries) >= s.maxSessions {
		oldest := s.lru.Back()
		if oldest == nil {
			break
		}
		if oldSess, ok := oldest.Value.(Session); ok {
			delete(s.entries, oldSess.ID)
		}
		s.lru.Remove(oldest)
	}
	elem := s.lru.PushFront(sess)
	s.entries[sid] = elem
	return sess, nil
}

// Get looks up sid, enforces idle and absolute expiration, and refreshes LRU recency.
func (s *SessionStore) Get(sid string) (Session, error) {
	if strings.TrimSpace(sid) == "" {
		return Session{}, ErrSessionNotFound
	}
	now := s.now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()

	elem, ok := s.entries[sid]
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	sess, ok := elem.Value.(Session)
	if !ok || s.isExpired(sess, now) {
		delete(s.entries, sid)
		s.lru.Remove(elem)
		return Session{}, ErrSessionNotFound
	}
	sess.LastSeenAt = now
	elem.Value = sess
	s.lru.MoveToFront(elem)
	return sess, nil
}

// FromRequest extracts and validates the session cookie from r.
func (s *SessionStore) FromRequest(r *http.Request) (Session, error) {
	if r == nil {
		return Session{}, ErrSessionNotFound
	}
	cookie, err := r.Cookie(s.CookieName())
	if err != nil {
		return Session{}, ErrSessionNotFound
	}
	return s.Get(cookie.Value)
}

// Delete removes sid from the store.
func (s *SessionStore) Delete(sid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if elem, ok := s.entries[sid]; ok {
		delete(s.entries, sid)
		s.lru.Remove(elem)
	}
}

// StartImpersonation switches an active RoleAdmin session to act as target while
// retaining the original admin identity for audit logging and StopImpersonation.
func (s *SessionStore) StartImpersonation(sid string, target Identity) (Session, error) {
	if strings.TrimSpace(sid) == "" {
		return Session{}, ErrSessionNotFound
	}
	if target.Role == RoleNone {
		target.Role = RoleEmployee
	}
	now := s.now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()

	elem, ok := s.entries[sid]
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	sess, ok := elem.Value.(Session)
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	if now.After(sess.ExpiresAt) || now.Sub(sess.LastSeenAt) > s.idleTTL {
		delete(s.entries, sid)
		s.lru.Remove(elem)
		return Session{}, ErrSessionNotFound
	}
	realAdmin := sess.RealIdentity()
	if realAdmin.Role != RoleAdmin {
		return Session{}, ErrForbidden
	}
	if sess.OriginalIdentity == nil {
		origCopy := sess.Identity
		sess.OriginalIdentity = &origCopy
	}
	target.ImpersonatedBy = realAdmin.Principal
	sess.Identity = target
	sess.LastSeenAt = now
	elem.Value = sess
	s.lru.MoveToFront(elem)
	return sess, nil
}

// StopImpersonation restores the original admin identity on an impersonating session.
func (s *SessionStore) StopImpersonation(sid string) (Session, error) {
	if strings.TrimSpace(sid) == "" {
		return Session{}, ErrSessionNotFound
	}
	now := s.now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()

	elem, ok := s.entries[sid]
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	sess, ok := elem.Value.(Session)
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	if sess.OriginalIdentity == nil {
		return sess, nil
	}
	sess.Identity = *sess.OriginalIdentity
	sess.OriginalIdentity = nil
	sess.LastSeenAt = now
	elem.Value = sess
	s.lru.MoveToFront(elem)
	return sess, nil
}

// ValidateCSRF performs a constant-time comparison between sess.CSRFToken and provided.
func (s *SessionStore) ValidateCSRF(sess Session, provided string) bool {
	if sess.CSRFToken == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(sess.CSRFToken), []byte(provided)) == 1
}

// SetCookie writes the HttpOnly session cookie to w.
func (s *SessionStore) SetCookie(w http.ResponseWriter, sess Session) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure is true in production; allowInsecureHTTP is loopback/dev_mode only
		Name:     s.CookieName(),
		Value:    sess.ID,
		Path:     "/",
		HttpOnly: true,
		Secure:   !s.allowInsecureHTTP,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.absTTL.Seconds()),
	})
}

// ClearCookie expires the session cookie on w.
func (s *SessionStore) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure is true in production; allowInsecureHTTP is loopback/dev_mode only
		Name:     s.CookieName(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   !s.allowInsecureHTTP,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func (s *SessionStore) isExpired(sess Session, now time.Time) bool {
	if !now.Before(sess.ExpiresAt) {
		return true
	}
	if s.idleTTL > 0 && now.Sub(sess.LastSeenAt) >= s.idleTTL {
		return true
	}
	return false
}

func (s *SessionStore) evictExpiredLocked(now time.Time) {
	for e := s.lru.Back(); e != nil; {
		prev := e.Prev()
		if sess, ok := e.Value.(Session); ok && s.isExpired(sess, now) {
			delete(s.entries, sess.ID)
			s.lru.Remove(e)
		}
		e = prev
	}
}

func randomURLToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
