package auth_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/auth"
)

type testJWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type testJWKSDoc struct {
	Keys []testJWK `json:"keys"`
}

func TestOIDCPKCEAndVerifyIDToken(t *testing.T) {
	t.Parallel()

	verifier, challenge, err := auth.NewPKCEPair()
	if err != nil || len(verifier) < 40 || len(challenge) < 40 || verifier == challenge {
		t.Fatalf("invalid PKCE pair: verifier=%q challenge=%q err=%v", verifier, challenge, err)
	}

	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	var jwksHits atomic.Int32
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		jwksHits.Add(1)
		nEnc := base64.RawURLEncoding.EncodeToString(privKey.N.Bytes())
		eEnc := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privKey.E)).Bytes())
		doc := testJWKSDoc{
			Keys: []testJWK{{Kty: "RSA", Kid: "key-1", N: nEnc, E: eEnc}},
		}
		if encErr := json.NewEncoder(w).Encode(doc); encErr != nil {
			t.Errorf("encode jwks: %v", encErr)
		}
	}))
	defer jwksSrv.Close()

	now := time.Date(2026, time.December, 31, 12, 0, 0, 0, time.UTC)
	mapper := auth.NewRoleMapper([]string{"grp-emp"}, nil, []string{"grp-hr"}, nil)
	validator := auth.NewOIDCValidator(
		"https://login.example.com/tenant/v2.0",
		"kintai-client",
		jwksSrv.URL,
		mapper,
		jwksSrv.Client(),
		func() time.Time { return now },
	)

	validJWT := signTestJWT(t, privKey, "key-1", map[string]any{
		"iss":                "https://login.example.com/tenant/v2.0",
		"aud":                "kintai-client",
		"sub":                "sub-123",
		"preferred_username": "alice@corp.example.com",
		"email":              "alice@corp.example.com",
		"name":               "Alice Example",
		"nonce":              "nonce-xyz",
		"exp":                now.Add(10 * time.Minute).Unix(),
		"groups":             []string{"grp-emp", "grp-hr"},
	})

	// Concurrent cold-cache verification must coalesce via singleflight into a single JWKS fetch.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			id, verifyErr := validator.VerifyIDToken(context.Background(), validJWT, "nonce-xyz")
			if verifyErr != nil {
				t.Errorf("VerifyIDToken failed: %v", verifyErr)
				return
			}
			if id.Role != auth.RoleHR || id.Principal != "alice@corp.example.com" || id.Provider != "oidc" {
				t.Errorf("unexpected identity: %+v", id)
			}
		})
	}
	wg.Wait()
	if jwksHits.Load() != 1 {
		t.Fatalf("jwks hits = %d, want 1", jwksHits.Load())
	}

	// Wrong nonce rejected.
	if _, err := validator.VerifyIDToken(context.Background(), validJWT, "wrong-nonce"); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong nonce, got %v", err)
	}
	verifyOIDCEdgeCases(t, validator, privKey, now)
}

func verifyOIDCEdgeCases(t *testing.T, validator *auth.OIDCValidator, privKey *rsa.PrivateKey, now time.Time) {
	t.Helper()

	expiredJWT := signTestJWT(t, privKey, "key-1", map[string]any{
		"iss": "https://login.example.com/tenant/v2.0", "aud": "kintai-client",
		"sub": "sub-123", "nonce": "nonce-xyz", "exp": now.Add(-5 * time.Minute).Unix(),
		"groups": []string{"grp-emp"},
	})
	if _, err := validator.VerifyIDToken(context.Background(), expiredJWT, "nonce-xyz"); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for expired token, got %v", err)
	}

	multiAudJWT := signTestJWT(t, privKey, "key-1", map[string]any{
		"iss": "https://login.example.com/tenant/v2.0", "aud": []string{"other-app", "kintai-client"},
		"sub": "sub-123", "preferred_username": "alice@corp.example.com", "nonce": "nonce-xyz",
		"exp": now.Add(10 * time.Minute).Unix(), "groups": []string{"grp-emp"},
	})
	if id, err := validator.VerifyIDToken(context.Background(), multiAudJWT, "nonce-xyz"); err != nil || id.Role != auth.RoleEmployee {
		t.Fatalf("RFC 7519 array aud got (%+v, %v), want RoleEmployee", id, err)
	}

	futureNbfJWT := signTestJWT(t, privKey, "key-1", map[string]any{
		"iss": "https://login.example.com/tenant/v2.0", "aud": "kintai-client",
		"sub": "sub-123", "nbf": now.Add(5 * time.Minute).Unix(), "exp": now.Add(10 * time.Minute).Unix(),
		"groups": []string{"grp-emp"},
	})
	if _, err := validator.VerifyIDToken(context.Background(), futureNbfJWT, ""); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for future nbf, got %v", err)
	}
	noRoleJWT := signTestJWT(t, privKey, "key-1", map[string]any{
		"iss": "https://login.example.com/tenant/v2.0", "aud": "kintai-client",
		"sub": "sub-123", "exp": now.Add(10 * time.Minute).Unix(), "groups": []string{"unmapped-group"},
	})
	if _, err := validator.VerifyIDToken(context.Background(), noRoleJWT, ""); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for unmapped groups, got %v", err)
	}
	unknownKidJWT := signTestJWT(t, privKey, "unknown-kid", map[string]any{
		"iss": "https://login.example.com/tenant/v2.0", "aud": "kintai-client", "exp": now.Add(10 * time.Minute).Unix(),
	})
	if _, err := validator.VerifyIDToken(context.Background(), unknownKidJWT, ""); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for unknown kid, got %v", err)
	}
}

func signTestJWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrBytes, err := json.Marshal(map[string]string{"alg": "RS256", "kid": kid})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}
