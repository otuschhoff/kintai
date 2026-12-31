package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/auth"
)

func testCookie(name, value string) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    value,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
}

func TestRolePrecedenceAndGuardMiddleware(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mapper := auth.NewRoleMapper(
		[]string{"grp-emp"},
		[]string{"grp-mgr"},
		[]string{"grp-hr"},
		[]string{"grp-admin"},
	)
	if got := mapper.Resolve([]string{"grp-emp", "grp-hr", "grp-mgr"}); got != auth.RoleHR {
		t.Fatalf("Resolve precedence = %v, want hr", got)
	}
	if got := mapper.Resolve([]string{"grp-emp", "GRP-ADMIN"}); got != auth.RoleAdmin {
		t.Fatalf("Resolve case-insensitive admin = %v, want admin", got)
	}
	if got := mapper.Resolve([]string{"unrelated"}); got != auth.RoleNone {
		t.Fatalf("Resolve unrelated = %v, want none", got)
	}

	now := time.Date(2026, time.December, 31, 10, 0, 0, 0, time.UTC)
	store := auth.NewSessionStore(30*time.Minute, 8*time.Hour, 4, true, func() time.Time { return now })
	sess, err := store.Create(auth.Identity{
		Principal: "alice@corp.example.com",
		Role:      auth.RoleManager,
		Provider:  "oidc",
	})
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}

	handler := auth.Guard(store, auth.RoleManager, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := auth.FromContext(r.Context())
		if !ok || id.Principal != "alice@corp.example.com" {
			t.Fatalf("missing identity in context: %+v", id)
		}
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Unauthenticated -> 401 + WWW-Authenticate: Negotiate + Cache-Control: no-store.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/approvals", http.NoBody))
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Negotiate" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unauthenticated got code=%d www-auth=%q cc=%q", rec.Code, rec.Header().Get("WWW-Authenticate"), rec.Header().Get("Cache-Control"))
	}

	// 2. Authenticated GET -> 200.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/approvals", http.NoBody)
	req.AddCookie(testCookie(store.CookieName(), sess.ID))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated GET got %d, want 200", rec.Code)
	}

	// 3. Mutating POST without CSRF -> 403.
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/approvals", http.NoBody)
	req.AddCookie(testCookie(store.CookieName(), sess.ID))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF got %d, want 403", rec.Code)
	}

	// 4. Mutating POST with Sec-Fetch-Site: cross-site -> 403 even with CSRF header.
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/approvals", http.NoBody)
	req.AddCookie(testCookie(store.CookieName(), sess.ID))
	req.Header.Set(auth.HeaderCSRF, sess.CSRFToken)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST got %d, want 403", rec.Code)
	}

	// 4b. Mutating POST with mismatched Origin -> 403 even with valid CSRF header.
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "https://kintai.corp.example.com/api/v1/approvals", http.NoBody)
	req.AddCookie(testCookie(store.CookieName(), sess.ID))
	req.Header.Set(auth.HeaderCSRF, sess.CSRFToken)
	req.Header.Set("Origin", "https://evil.example.net")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("mismatched Origin POST got %d, want 403", rec.Code)
	}

	// 5. Mutating POST with valid CSRF -> 200.
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/approvals", http.NoBody)
	req.AddCookie(testCookie(store.CookieName(), sess.ID))
	req.Header.Set(auth.HeaderCSRF, sess.CSRFToken)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST with CSRF got %d, want 200", rec.Code)
	}

	// 6. Insufficient role (Manager calling RoleHR endpoint) -> 403.
	hrHandler := auth.Guard(store, auth.RoleHR, false, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req = httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/hr/employees", http.NoBody)
	req.AddCookie(testCookie(store.CookieName(), sess.ID))
	rec = httptest.NewRecorder()
	hrHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("insufficient role got %d, want 403", rec.Code)
	}
}

func TestSessionStoreLRUEvictionAndTTLs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 31, 10, 0, 0, 0, time.UTC)
	store := auth.NewSessionStore(10*time.Minute, 1*time.Hour, 2, false, func() time.Time { return now })

	if store.CookieName() != "__Host-kintai_session" {
		t.Fatalf("secure cookie name = %q", store.CookieName())
	}
	s1, err := store.Create(auth.Identity{Principal: "u1", Role: auth.RoleEmployee})
	if err != nil {
		t.Fatalf("create s1: %v", err)
	}
	s2, err := store.Create(auth.Identity{Principal: "u2", Role: auth.RoleEmployee})
	if err != nil {
		t.Fatalf("create s2: %v", err)
	}
	// Touch s1 so s2 becomes least recently used.
	if _, getErr := store.Get(s1.ID); getErr != nil {
		t.Fatalf("get s1: %v", getErr)
	}
	s3, err := store.Create(auth.Identity{Principal: "u3", Role: auth.RoleEmployee})
	if err != nil {
		t.Fatalf("create s3: %v", err)
	}
	if _, getErr := store.Get(s2.ID); getErr == nil {
		t.Fatalf("expected s2 to be LRU-evicted")
	}
	if _, getErr := store.Get(s3.ID); getErr != nil {
		t.Fatalf("expected s3 to exist: %v", getErr)
	}

	// Advance past idle TTL.
	now = now.Add(11 * time.Minute)
	if _, getErr := store.Get(s1.ID); getErr == nil {
		t.Fatalf("expected s1 to expire after idle TTL")
	}
}
