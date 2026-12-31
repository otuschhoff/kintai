package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	pkceVerifierBytes = 32
	jwksCacheTTL      = 15 * time.Minute
	jwksHTTPTimeout   = 10 * time.Second
	jwksMaxBodyBytes  = 512 << 10 // 512 KiB
	jwtPartsCount     = 3
	jwtClockSkew      = 30 * time.Second
	algRS256          = "RS256"
	ktyRSA            = "RSA"
	singleflightJWKS  = "jwks"
	bitsPerByte       = 8
)

// NewPKCEPair generates an RFC 7636 S256 PKCE verifier and challenge pair.
func NewPKCEPair() (string, string, error) {
	verifier, err := randomURLToken(pkceVerifierBytes)
	if err != nil {
		return "", "", fmt.Errorf("generate pkce verifier: %w", err)
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// OIDCValidator validates RS256 Microsoft Entra ID OIDC ID tokens against a
// singleflight-coalesced, TTL-cached JWKS endpoint.
type OIDCValidator struct {
	issuer   string
	audience string
	jwksURL  string
	mapper   RoleMapper
	client   *http.Client
	cacheTTL time.Duration
	now      func() time.Time

	sf        singleflight.Group
	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	expiresAt time.Time
}

// NewOIDCValidator constructs an [OIDCValidator] with explicit HTTP timeout and role mapper.
func NewOIDCValidator(
	issuer, audience, jwksURL string,
	mapper RoleMapper,
	client *http.Client,
	now func() time.Time,
) *OIDCValidator {
	if client == nil {
		client = &http.Client{Timeout: jwksHTTPTimeout}
	}
	if now == nil {
		now = time.Now
	}
	return &OIDCValidator{
		issuer:   strings.TrimRight(strings.TrimSpace(issuer), "/"),
		audience: strings.TrimSpace(audience),
		jwksURL:  strings.TrimSpace(jwksURL),
		mapper:   mapper,
		client:   client,
		cacheTTL: jwksCacheTTL,
		now:      now,
		keys:     make(map[string]*rsa.PublicKey),
	}
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// audienceList decodes an RFC 7519 §4.1.3 "aud" claim whether encoded as a single string or string array.
type audienceList []string

func (a *audienceList) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*a = audienceList{single}
		return nil
	}
	var multi []string
	if err := json.Unmarshal(data, &multi); err != nil {
		return fmt.Errorf("%w: invalid aud claim", ErrInvalidToken)
	}
	*a = audienceList(multi)
	return nil
}

func (a audienceList) Contains(target string) bool {
	return slices.Contains(a, target)
}

type oidcClaims struct {
	Issuer            string       `json:"iss"`
	Subject           string       `json:"sub"`
	Audience          audienceList `json:"aud"`
	ExpiresAt         int64        `json:"exp"`
	NotBefore         int64        `json:"nbf"`
	Nonce             string       `json:"nonce"`
	PreferredUsername string       `json:"preferred_username"`
	Email             string       `json:"email"`
	Name              string       `json:"name"`
	Groups            []string     `json:"groups"`
	Roles             []string     `json:"roles"`
}

type jwksDocument struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// VerifyIDToken validates rawJWT's RS256 signature, iss, aud, exp, nbf, and expectedNonce,
// returning a mapped [Identity].
func (v *OIDCValidator) VerifyIDToken(ctx context.Context, rawJWT, expectedNonce string) (Identity, error) {
	parts := strings.Split(strings.TrimSpace(rawJWT), ".")
	if len(parts) != jwtPartsCount {
		return Identity{}, fmt.Errorf("%w: malformed jwt", ErrInvalidToken)
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Identity{}, fmt.Errorf("%w: decode jwt header", ErrInvalidToken)
	}
	var hdr jwtHeader
	if unmErr := json.Unmarshal(hdrBytes, &hdr); unmErr != nil {
		return Identity{}, fmt.Errorf("%w: parse jwt header", ErrInvalidToken)
	}
	if hdr.Alg != algRS256 || strings.TrimSpace(hdr.Kid) == "" {
		return Identity{}, fmt.Errorf("%w: unsupported jwt alg %q or missing kid", ErrInvalidToken, hdr.Alg)
	}

	pubKey, err := v.keyForID(ctx, hdr.Kid)
	if err != nil {
		return Identity{}, err
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Identity{}, fmt.Errorf("%w: decode jwt signature", ErrInvalidToken)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if sigErr := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sigBytes); sigErr != nil {
		return Identity{}, fmt.Errorf("%w: signature verification failed", ErrInvalidToken)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Identity{}, fmt.Errorf("%w: decode jwt payload", ErrInvalidToken)
	}
	var claims oidcClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return Identity{}, fmt.Errorf("%w: parse jwt claims", ErrInvalidToken)
	}
	return v.validateClaims(claims, expectedNonce)
}

func (v *OIDCValidator) validateClaims(c oidcClaims, expectedNonce string) (Identity, error) {
	now := v.now().UTC()
	if strings.TrimRight(c.Issuer, "/") != v.issuer {
		return Identity{}, fmt.Errorf("%w: issuer mismatch", ErrInvalidToken)
	}
	if !c.Audience.Contains(v.audience) {
		return Identity{}, fmt.Errorf("%w: audience mismatch", ErrInvalidToken)
	}
	if c.ExpiresAt == 0 || now.After(time.Unix(c.ExpiresAt, 0).Add(jwtClockSkew)) {
		return Identity{}, fmt.Errorf("%w: token expired", ErrInvalidToken)
	}
	if c.NotBefore > 0 && now.Add(jwtClockSkew).Before(time.Unix(c.NotBefore, 0)) {
		return Identity{}, fmt.Errorf("%w: token not yet valid", ErrInvalidToken)
	}
	if expectedNonce != "" && c.Nonce != expectedNonce {
		return Identity{}, fmt.Errorf("%w: nonce mismatch", ErrInvalidToken)
	}

	allClaims := make([]string, 0, len(c.Groups)+len(c.Roles))
	allClaims = append(allClaims, c.Groups...)
	allClaims = append(allClaims, c.Roles...)
	role := v.mapper.Resolve(allClaims)
	if role == RoleNone {
		return Identity{}, ErrForbidden
	}

	principal := strings.TrimSpace(c.PreferredUsername)
	if principal == "" {
		principal = strings.TrimSpace(c.Email)
	}
	if principal == "" {
		principal = strings.TrimSpace(c.Subject)
	}
	return Identity{
		Principal:   principal,
		DisplayName: strings.TrimSpace(c.Name),
		Email:       strings.TrimSpace(c.Email),
		Role:        role,
		Provider:    providerOIDC,
	}, nil
}

func (v *OIDCValidator) keyForID(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	now := v.now().UTC()
	v.mu.RLock()
	if now.Before(v.expiresAt) {
		if k, ok := v.keys[kid]; ok {
			v.mu.RUnlock()
			return k, nil
		}
	}
	v.mu.RUnlock()

	if err := v.refreshJWKS(ctx); err != nil {
		return nil, err
	}
	v.mu.RLock()
	k, ok := v.keys[kid]
	v.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown signing key %q", ErrInvalidToken, kid)
	}
	return k, nil
}

func (v *OIDCValidator) refreshJWKS(ctx context.Context) error {
	_, err, _ := v.sf.Do(singleflightJWKS, func() (any, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, http.NoBody)
		if err != nil {
			return nil, fmt.Errorf("build jwks request: %w", err)
		}
		resp, err := v.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("fetch jwks: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%w: jwks HTTP %d", ErrInvalidToken, resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, jwksMaxBodyBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read jwks body: %w", err)
		}
		if int64(len(body)) > jwksMaxBodyBytes {
			return nil, fmt.Errorf("%w: jwks response too large", ErrInvalidToken)
		}
		parsed, err := parseJWKS(body)
		if err != nil {
			return nil, err
		}
		v.mu.Lock()
		v.keys = parsed
		v.expiresAt = v.now().UTC().Add(v.cacheTTL)
		v.mu.Unlock()
		return nil, nil //nolint:nilnil // singleflight callback returns nil value on success
	})
	if err != nil {
		return fmt.Errorf("refresh jwks: %w", err)
	}
	return nil
}

func parseJWKS(body []byte) (map[string]*rsa.PublicKey, error) {
	var doc jwksDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("%w: parse jwks json: %w", ErrInvalidToken, err)
	}
	out := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != ktyRSA || k.Kid == "" || k.N == "" || k.E == "" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		var e int
		for _, b := range eBytes {
			e = (e << bitsPerByte) | int(b)
		}
		if e <= 1 {
			continue
		}
		out[k.Kid] = &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: e,
		}
	}
	return out, nil
}
