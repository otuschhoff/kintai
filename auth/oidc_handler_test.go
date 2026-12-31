package auth_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/auth"
)

func TestOIDCHandlerLoginAndCallbackPKCE(t *testing.T) {
	t.Parallel()

	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}

	var capturedNonce string
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			writeTestJSON(t, w, map[string]string{
				"issuer":                 idp.URL,
				"authorization_endpoint": idp.URL + "/authorize",
				"token_endpoint":         idp.URL + "/token",
				"jwks_uri":               idp.URL + "/jwks",
			})
		case "/jwks":
			eBytes := big.NewInt(int64(privKey.E)).Bytes()
			type jwkResp struct {
				Keys []map[string]string `json:"keys"`
			}
			writeTestJSON(t, w, jwkResp{
				Keys: []map[string]string{{
					"kty": "RSA",
					"kid": "k1",
					"n":   base64.RawURLEncoding.EncodeToString(privKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				}},
			})
		case "/token":
			hdr := mustMarshalJSON(t, map[string]string{"alg": "RS256", "kid": "k1"})
			type testClaims struct {
				Iss               string   `json:"iss"`
				Sub               string   `json:"sub"`
				Aud               string   `json:"aud"`
				Exp               int64    `json:"exp"`
				Nbf               int64    `json:"nbf"`
				Nonce             string   `json:"nonce"`
				PreferredUsername string   `json:"preferred_username"`
				Name              string   `json:"name"`
				Email             string   `json:"email"`
				Groups            []string `json:"groups"`
			}
			claims := mustMarshalJSON(t, testClaims{
				Iss:               idp.URL,
				Sub:               "sub-1",
				Aud:               "client-1",
				Exp:               time.Now().Add(5 * time.Minute).Unix(),
				Nbf:               time.Now().Add(-1 * time.Minute).Unix(),
				Nonce:             capturedNonce,
				PreferredUsername: "alice@corp.example.com",
				Name:              "Alice Example",
				Email:             "alice@corp.example.com",
				Groups:            []string{"kintai-admins"},
			})
			signingInput := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(claims)
			sum := sha256.Sum256([]byte(signingInput))
			sig, sErr := rsa.SignPKCS1v15(rand.Reader, privKey, crypto.SHA256, sum[:])
			if sErr != nil {
				t.Errorf("sign jwt: %v", sErr)
				return
			}
			token := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
			writeTestJSON(t, w, map[string]string{"id_token": token})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()

	sessions := auth.NewSessionStore(30*time.Minute, 8*time.Hour, 32, true, nil)
	h := auth.NewOIDCHandler(auth.OIDCHandlerOptions{
		IssuerURL:    idp.URL,
		ClientID:     "client-1",
		ClientSecret: "sec-1",
		RedirectURL:  "http://127.0.0.1/auth/oidc/callback",
		Mapper:       auth.NewRoleMapper(nil, nil, nil, []string{"kintai-admins"}),
		SecureCookie: false,
		HTTPClient:   idp.Client(),
	}, sessions)

	// 1. Login redirects to IdP authorize endpoint with PKCE S256 & sets bind cookie.
	reqLogin := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1/auth/oidc/login", nil)
	recLogin := httptest.NewRecorder()
	h.HandleLogin(recLogin, reqLogin)
	if recLogin.Code != http.StatusFound {
		t.Fatalf("HandleLogin status = %d, want 302", recLogin.Code)
	}
	loc, err := url.Parse(recLogin.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	state := loc.Query().Get("state")
	capturedNonce = loc.Query().Get("nonce")
	if state == "" || capturedNonce == "" || loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing PKCE/state/nonce params in %s", loc.String())
	}

	// 2. Callback with matching bind cookie mints session cookie and redirects to "/".
	reqCB := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"http://127.0.0.1/auth/oidc/callback?code=abc&state="+url.QueryEscape(state), nil)
	for _, c := range recLogin.Result().Cookies() {
		reqCB.AddCookie(c)
	}
	recCB := httptest.NewRecorder()
	h.HandleCallback(recCB, reqCB)
	if recCB.Code != http.StatusFound || recCB.Header().Get("Location") != "/" {
		t.Fatalf("HandleCallback status=%d loc=%q body=%s", recCB.Code, recCB.Header().Get("Location"), recCB.Body.String())
	}
	foundSession := false
	for _, c := range recCB.Result().Cookies() {
		if c.Name == sessions.CookieName() && c.Value != "" {
			foundSession = true
		}
	}
	if !foundSession {
		t.Fatal("expected session cookie to be set after OIDC callback")
	}
}

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return b
}

func writeTestJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	b := mustMarshalJSON(t, v)
	if _, err := w.Write(b); err != nil {
		t.Errorf("write json: %v", err)
	}
}
