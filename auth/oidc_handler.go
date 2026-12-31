package auth

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	oidcStateBytes       = 24
	oidcLoginStateTTL    = 5 * time.Minute
	oidcMaxPendingLogins = 256
	oidcMetadataTTL      = 15 * time.Minute
	oidcMaxRespBytes     = 1 << 20
	oidcBindCookieSecure = "__Host-kintai_oidc_bind"
	oidcBindCookieDev    = "kintai_oidc_bind"
	oidcSFDiscovery      = "discovery"
)

// OIDCHandlerOptions configures [NewOIDCHandler].
type OIDCHandlerOptions struct {
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Mapper       RoleMapper
	Binder       IdentityBinder
	SecureCookie bool
	HTTPClient   *http.Client
	Now          func() time.Time
}

type oidcDiscoveryDoc struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

type oidcPendingLogin struct {
	nonce        string
	codeVerifier string
	bindToken    string
	expiresAt    time.Time
}

type oidcTokenResp struct {
	IDToken string `json:"id_token"`
}

// OIDCHandler implements Microsoft Entra ID OIDC Authorization Code + PKCE (S256)
// login and callback endpoints backed by [OIDCValidator] and [SessionStore].
type OIDCHandler struct {
	opts       OIDCHandlerOptions
	sessions   *SessionStore
	httpClient *http.Client
	now        func() time.Time
	bindCookie string

	sf singleflight.Group

	metaMu      sync.Mutex
	metaDoc     oidcDiscoveryDoc
	metaExpires time.Time
	validator   *OIDCValidator

	pendingMu sync.Mutex
	pending   map[string]oidcPendingLogin
}

// NewOIDCHandler constructs an [OIDCHandler].
func NewOIDCHandler(opts OIDCHandlerOptions, sessions *SessionStore) *OIDCHandler {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: jwksHTTPTimeout,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			},
		}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	bindName := oidcBindCookieSecure
	if !opts.SecureCookie {
		bindName = oidcBindCookieDev
	}
	return &OIDCHandler{
		opts:       opts,
		sessions:   sessions,
		httpClient: client,
		now:        nowFn,
		bindCookie: bindName,
		pending:    make(map[string]oidcPendingLogin),
	}
}

// HandleLogin starts an OIDC Authorization Code + PKCE (S256) flow.
func (h *OIDCHandler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if h == nil || h.sessions == nil {
		http.Error(w, "oidc handler unavailable", http.StatusInternalServerError)
		return
	}
	doc, err := h.discover(r.Context())
	if err != nil {
		http.Error(w, "oidc discovery failed", http.StatusBadGateway)
		return
	}
	state, err := randomURLToken(oidcStateBytes)
	if err != nil {
		http.Error(w, "failed to generate login state", http.StatusInternalServerError)
		return
	}
	nonce, err := randomURLToken(oidcStateBytes)
	if err != nil {
		http.Error(w, "failed to generate login nonce", http.StatusInternalServerError)
		return
	}
	bindToken, err := randomURLToken(oidcStateBytes)
	if err != nil {
		http.Error(w, "failed to generate login binding", http.StatusInternalServerError)
		return
	}
	verifier, challenge, err := NewPKCEPair()
	if err != nil {
		http.Error(w, "failed to generate pkce pair", http.StatusInternalServerError)
		return
	}

	h.storePending(state, oidcPendingLogin{
		nonce:        nonce,
		codeVerifier: verifier,
		bindToken:    bindToken,
		expiresAt:    h.now().UTC().Add(oidcLoginStateTTL),
	})

	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure=true in production; SecureCookie=false only in loopback dev_mode
		Name:     h.bindCookie,
		Value:    bindToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.opts.SecureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(oidcLoginStateTTL.Seconds()),
	})

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", h.opts.ClientID)
	q.Set("redirect_uri", h.opts.RedirectURL)
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")

	sep := "?"
	if strings.Contains(doc.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	http.Redirect(w, r, doc.AuthorizationEndpoint+sep+q.Encode(), http.StatusFound)
}

// HandleCallback completes the OIDC Authorization Code + PKCE exchange and mints a session cookie.
func (h *OIDCHandler) HandleCallback(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if h == nil || h.sessions == nil {
		http.Error(w, "oidc handler unavailable", http.StatusInternalServerError)
		return
	}
	if errCode := strings.TrimSpace(r.URL.Query().Get("error")); errCode != "" {
		http.Error(w, "oidc login refused", http.StatusUnauthorized)
		return
	}
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if state == "" || code == "" {
		http.Error(w, "missing state or code", http.StatusBadRequest)
		return
	}

	pending, ok := h.consumePending(state)
	if !ok {
		http.Error(w, "invalid or expired login state", http.StatusUnauthorized)
		return
	}
	bindCookie, err := r.Cookie(h.bindCookie)
	if err != nil || subtle.ConstantTimeCompare([]byte(bindCookie.Value), []byte(pending.bindToken)) != 1 {
		http.Error(w, "login binding mismatch", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: clearing ephemeral bind cookie
		Name:     h.bindCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   h.opts.SecureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})

	doc, err := h.discover(r.Context())
	if err != nil {
		http.Error(w, "oidc discovery failed", http.StatusBadGateway)
		return
	}
	idToken, err := h.exchangeCode(r.Context(), doc.TokenEndpoint, code, pending.codeVerifier)
	if err != nil {
		http.Error(w, "oidc token exchange failed", http.StatusBadGateway)
		return
	}
	validator := h.getValidator(doc)
	identity, err := validator.VerifyIDToken(r.Context(), idToken, pending.nonce)
	if err != nil {
		if errors.Is(err, ErrForbidden) {
			http.Error(w, ErrForbidden.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, ErrInvalidToken.Error(), http.StatusUnauthorized)
		return
	}

	if h.opts.Binder != nil {
		identity = h.opts.Binder(r.Context(), identity)
	}
	sess, err := h.sessions.Create(identity)
	if err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	h.sessions.SetCookie(w, sess)
	http.Redirect(w, r, "/", http.StatusFound)
}

func (h *OIDCHandler) getValidator(doc oidcDiscoveryDoc) *OIDCValidator {
	h.metaMu.Lock()
	defer h.metaMu.Unlock()
	if h.validator == nil {
		issuer := strings.TrimRight(strings.TrimSpace(doc.Issuer), "/")
		if issuer == "" {
			issuer = strings.TrimRight(strings.TrimSpace(h.opts.IssuerURL), "/")
		}
		h.validator = NewOIDCValidator(issuer, h.opts.ClientID, doc.JWKSURI, h.opts.Mapper, h.httpClient, h.now)
	}
	return h.validator
}

func (h *OIDCHandler) discover(ctx context.Context) (oidcDiscoveryDoc, error) {
	now := h.now().UTC()
	h.metaMu.Lock()
	if h.metaDoc.AuthorizationEndpoint != "" && now.Before(h.metaExpires) {
		doc := h.metaDoc
		h.metaMu.Unlock()
		return doc, nil
	}
	h.metaMu.Unlock()

	res, err, _ := h.sf.Do(oidcSFDiscovery, func() (any, error) {
		wellKnown := strings.TrimRight(strings.TrimSpace(h.opts.IssuerURL), "/") + "/.well-known/openid-configuration"
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, wellKnown, nil)
		if reqErr != nil {
			return oidcDiscoveryDoc{}, fmt.Errorf("build oidc discovery request: %w", reqErr)
		}
		resp, doErr := h.httpClient.Do(req)
		if doErr != nil {
			return oidcDiscoveryDoc{}, fmt.Errorf("fetch oidc discovery: %w", doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return oidcDiscoveryDoc{}, fmt.Errorf("oidc discovery status %d", resp.StatusCode)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, oidcMaxRespBytes))
		if readErr != nil {
			return oidcDiscoveryDoc{}, fmt.Errorf("read oidc discovery: %w", readErr)
		}
		var doc oidcDiscoveryDoc
		if decErr := json.Unmarshal(body, &doc); decErr != nil {
			return oidcDiscoveryDoc{}, fmt.Errorf("decode oidc discovery: %w", decErr)
		}
		if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
			return oidcDiscoveryDoc{}, errors.New("incomplete oidc discovery document")
		}
		h.metaMu.Lock()
		h.metaDoc = doc
		h.metaExpires = h.now().UTC().Add(oidcMetadataTTL)
		h.validator = nil
		h.metaMu.Unlock()
		return doc, nil
	})
	if err != nil {
		return oidcDiscoveryDoc{}, fmt.Errorf("oidc discovery: %w", err)
	}
	doc, ok := res.(oidcDiscoveryDoc)
	if !ok {
		return oidcDiscoveryDoc{}, errors.New("unexpected oidc discovery result")
	}
	return doc, nil
}

func (h *OIDCHandler) exchangeCode(ctx context.Context, tokenURL, code, codeVerifier string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", h.opts.ClientID)
	if strings.TrimSpace(h.opts.ClientSecret) != "" {
		form.Set("client_secret", h.opts.ClientSecret)
	}
	form.Set("redirect_uri", h.opts.RedirectURL)
	form.Set("code", code)
	form.Set("code_verifier", codeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build oidc token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := h.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("exchange oidc code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("oidc token endpoint status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, oidcMaxRespBytes))
	if err != nil {
		return "", fmt.Errorf("read oidc token response: %w", err)
	}
	var tok oidcTokenResp
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", fmt.Errorf("decode oidc token response: %w", err)
	}
	if strings.TrimSpace(tok.IDToken) == "" {
		return "", errors.New("oidc token response missing id_token")
	}
	return tok.IDToken, nil
}

func (h *OIDCHandler) storePending(state string, p oidcPendingLogin) {
	now := h.now().UTC()
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()
	for k, v := range h.pending {
		if now.After(v.expiresAt) {
			delete(h.pending, k)
		}
	}
	if len(h.pending) >= oidcMaxPendingLogins {
		for k := range h.pending {
			delete(h.pending, k)
			break
		}
	}
	h.pending[state] = p
}

func (h *OIDCHandler) consumePending(state string) (oidcPendingLogin, bool) {
	now := h.now().UTC()
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()
	p, ok := h.pending[state]
	if !ok {
		return oidcPendingLogin{}, false
	}
	delete(h.pending, state)
	if now.After(p.expiresAt) {
		return oidcPendingLogin{}, false
	}
	return p, true
}
