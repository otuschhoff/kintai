package auth

import (
	"bytes"
	"context"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	adkrb "github.com/otuschhoff/adkit/kerberos"
	"golang.org/x/sync/singleflight"
)

const (
	maxNegotiateTokenBytes = 64 * 1024
	spnegoGroupCacheTTL    = 2 * time.Minute
	spnegoGroupCacheMax    = 512
	spnegoAuthTimeout      = 10 * time.Second
	ntlmSignature          = "NTLMSSP\x00"
	asn1ClassApplication   = 1
	spnegoTagMechToken     = 2
	negotiatePrefix        = "Negotiate "
)

// NegotiateResult holds the verified Kerberos client identity and optional mutual-auth token.
type NegotiateResult struct {
	Principal  string
	Realm      string
	ReplyToken []byte
}

// NegotiateVerifier verifies a decoded Kerberos GSSAPI / SPNEGO token.
type NegotiateVerifier interface {
	VerifyNegotiate(ctx context.Context, token []byte) (NegotiateResult, error)
	Close() error
}

// GroupAuthorizer resolves a verified Kerberos principal to a kintai [Role] and profile metadata.
type GroupAuthorizer interface {
	Authorize(ctx context.Context, principal, realm string) (Role, string, string, error)
	Close(ctx context.Context) error
}

type cachedADIdentity struct {
	role        Role
	displayName string
	email       string
	expiresAt   time.Time
}

// IdentityBinder enriches an authenticated [Identity] with HR employee linkage
// (CompanyID, EmployeeNo, WebUserID) when a matching employee record exists.
type IdentityBinder func(ctx context.Context, id Identity) Identity

// SPNEGOHandler implements RFC 4559 HTTP Negotiate (Kerberos/GSSAPI only — NTLM rejected fail-closed)
// with singleflight-coalesced, TTL-cached group authorization.
type SPNEGOHandler struct {
	verifier   NegotiateVerifier
	authorizer GroupAuthorizer
	sessions   *SessionStore
	binder     IdentityBinder
	now        func() time.Time

	sf      singleflight.Group
	cacheMu sync.Mutex
	cache   map[string]cachedADIdentity
}

// SetIdentityBinder configures an optional [IdentityBinder] to attach HR employee keys on login.
func (h *SPNEGOHandler) SetIdentityBinder(binder IdentityBinder) {
	if h != nil {
		h.binder = binder
	}
}

// NewSPNEGOHandler constructs an [SPNEGOHandler].
func NewSPNEGOHandler(
	verifier NegotiateVerifier,
	authorizer GroupAuthorizer,
	sessions *SessionStore,
	now func() time.Time,
) *SPNEGOHandler {
	if now == nil {
		now = time.Now
	}
	return &SPNEGOHandler{
		verifier:   verifier,
		authorizer: authorizer,
		sessions:   sessions,
		now:        now,
		cache:      make(map[string]cachedADIdentity),
	}
}

// HandleNegotiate performs RFC 4559 HTTP Negotiate login and mints a server-side session cookie.
func (h *SPNEGOHandler) HandleNegotiate(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if h == nil || h.verifier == nil || h.authorizer == nil || h.sessions == nil {
		http.Error(w, "spnego handler unavailable", http.StatusInternalServerError)
		return
	}
	rawToken, err := decodeNegotiateHeader(r.Header.Get("Authorization"))
	if err != nil {
		w.Header().Set("WWW-Authenticate", "Negotiate")
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	mechToken, err := ExtractSPNEGOMechToken(rawToken)
	if err != nil {
		w.Header().Set("WWW-Authenticate", "Negotiate")
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	res, err := h.verifier.VerifyNegotiate(r.Context(), mechToken)
	if err != nil {
		w.Header().Set("WWW-Authenticate", "Negotiate")
		http.Error(w, ErrInvalidToken.Error(), http.StatusUnauthorized)
		return
	}

	authRes, err := h.authorizeCached(r.Context(), res.Principal, res.Realm)
	if err != nil {
		http.Error(w, "directory authorization failed", http.StatusBadGateway)
		return
	}
	if authRes.role == RoleNone {
		http.Error(w, ErrForbidden.Error(), http.StatusForbidden)
		return
	}

	id := Identity{
		Principal:   formatPrincipal(res.Principal, res.Realm),
		DisplayName: authRes.displayName,
		Email:       authRes.email,
		Role:        authRes.role,
		Provider:    providerSPNEGO,
	}
	if h.binder != nil {
		id = h.binder(r.Context(), id)
	}
	sess, err := h.sessions.Create(id)
	if err != nil {
		http.Error(w, "session creation failed", http.StatusInternalServerError)
		return
	}
	if len(res.ReplyToken) > 0 {
		w.Header().Set("WWW-Authenticate", negotiatePrefix+base64.StdEncoding.EncodeToString(res.ReplyToken))
	}
	h.sessions.SetCookie(w, sess)
	w.Header().Set(HeaderCSRF, sess.CSRFToken)
	w.WriteHeader(http.StatusNoContent)
}

func (h *SPNEGOHandler) authorizeCached(ctx context.Context, principal, realm string) (cachedADIdentity, error) {
	key := strings.ToLower(formatPrincipal(principal, realm))
	now := h.now().UTC()

	h.cacheMu.Lock()
	if hit, ok := h.cache[key]; ok && now.Before(hit.expiresAt) {
		h.cacheMu.Unlock()
		return hit, nil
	}
	h.cacheMu.Unlock()

	val, err, _ := h.sf.Do(key, func() (any, error) {
		qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), spnegoAuthTimeout)
		defer cancel()
		role, displayName, email, authErr := h.authorizer.Authorize(qCtx, principal, realm)
		if authErr != nil {
			return nil, fmt.Errorf("authorize %q: %w", key, authErr)
		}
		entry := cachedADIdentity{
			role:        role,
			displayName: displayName,
			email:       email,
			expiresAt:   h.now().UTC().Add(spnegoGroupCacheTTL),
		}
		h.cacheMu.Lock()
		if len(h.cache) >= spnegoGroupCacheMax {
			h.evictExpiredCacheLocked(h.now().UTC())
		}
		h.cache[key] = entry
		h.cacheMu.Unlock()
		return entry, nil
	})
	if err != nil {
		return cachedADIdentity{}, fmt.Errorf("spnego group authorization: %w", err)
	}
	res, ok := val.(cachedADIdentity)
	if !ok {
		return cachedADIdentity{}, ErrInvalidToken
	}
	return res, nil
}

func (h *SPNEGOHandler) evictExpiredCacheLocked(now time.Time) {
	for k, v := range h.cache {
		if !now.Before(v.expiresAt) {
			delete(h.cache, k)
		}
	}
	if len(h.cache) >= spnegoGroupCacheMax {
		clear(h.cache)
	}
}

func decodeNegotiateHeader(header string) ([]byte, error) {
	if len(header) <= len(negotiatePrefix) || !strings.EqualFold(header[:len(negotiatePrefix)], negotiatePrefix) {
		return nil, ErrUnauthenticated
	}
	b64Token := strings.TrimSpace(header[len(negotiatePrefix):])
	if b64Token == "" || base64.StdEncoding.DecodedLen(len(b64Token)) > maxNegotiateTokenBytes {
		return nil, ErrInvalidToken
	}
	raw, err := base64.StdEncoding.DecodeString(b64Token)
	if err != nil {
		return nil, fmt.Errorf("%w: base64 decode", ErrInvalidToken)
	}
	return raw, nil
}

// ExtractSPNEGOMechToken validates a raw Negotiate token, rejects NTLM tokens fail-closed
// (whether raw or wrapped inside a SPNEGO NegTokenInit), and returns the Kerberos mechToken.
func ExtractSPNEGOMechToken(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, ErrInvalidToken
	}
	if bytes.HasPrefix(raw, []byte(ntlmSignature)) {
		return nil, ErrNTLMRejected
	}
	// If it is not an ASN.1 APPLICATION [0] GSSAPI wrapper, reject fail-closed.
	var outer asn1.RawValue
	if _, err := asn1.Unmarshal(raw, &outer); err != nil {
		return nil, fmt.Errorf("%w: asn1 unmarshal", ErrInvalidToken)
	}
	if outer.Class != asn1ClassApplication || outer.Tag != 0 {
		return nil, fmt.Errorf("%w: unexpected gssapi tag", ErrInvalidToken)
	}

	var mechOID asn1.ObjectIdentifier
	rest, err := asn1.Unmarshal(outer.Bytes, &mechOID)
	if err != nil {
		return nil, fmt.Errorf("%w: parse gssapi oid", ErrInvalidToken)
	}
	// SPNEGO OID 1.3.6.1.5.5.2 wraps a NegTokenInit containing mechToken [2].
	if mechOID.Equal(asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 2}) {
		return unwrapSPNEGONegTokenInit(rest)
	}
	// Direct Kerberos 5 OID (1.2.840.113554.1.2.2) or MS Kerberos OID (1.2.840.48018.1.2.2).
	if mechOID.Equal(asn1.ObjectIdentifier{1, 2, 840, 113554, 1, 2, 2}) ||
		mechOID.Equal(asn1.ObjectIdentifier{1, 2, 840, 48018, 1, 2, 2}) {
		return raw, nil
	}
	return nil, fmt.Errorf("%w: unsupported gssapi mechanism %s", ErrInvalidToken, mechOID.String())
}

func unwrapSPNEGONegTokenInit(data []byte) ([]byte, error) {
	var choice asn1.RawValue
	if _, err := asn1.Unmarshal(data, &choice); err != nil {
		return nil, fmt.Errorf("%w: parse spnego choice", ErrInvalidToken)
	}
	var seq asn1.RawValue
	if _, err := asn1.Unmarshal(choice.Bytes, &seq); err != nil {
		return nil, fmt.Errorf("%w: parse spnego sequence", ErrInvalidToken)
	}
	cursor := seq.Bytes
	for len(cursor) > 0 {
		var field asn1.RawValue
		var err error
		cursor, err = asn1.Unmarshal(cursor, &field)
		if err != nil {
			return nil, fmt.Errorf("%w: parse spnego field", ErrInvalidToken)
		}
		if field.Class == asn1.ClassContextSpecific && field.Tag == spnegoTagMechToken {
			var mechToken []byte
			if _, err := asn1.Unmarshal(field.Bytes, &mechToken); err != nil {
				return nil, fmt.Errorf("%w: parse spnego mechToken", ErrInvalidToken)
			}
			if bytes.HasPrefix(mechToken, []byte(ntlmSignature)) {
				return nil, ErrNTLMRejected
			}
			return mechToken, nil
		}
	}
	return nil, fmt.Errorf("%w: spnego mechToken missing", ErrInvalidToken)
}

func formatPrincipal(principal, realm string) string {
	p := strings.TrimSpace(principal)
	r := strings.TrimSpace(realm)
	if r == "" || strings.Contains(p, "@") {
		return p
	}
	return p + "@" + strings.ToUpper(r)
}

// AdkitAcceptor wraps [adkrb.Acceptor] to satisfy [NegotiateVerifier] using a server keytab.
type AdkitAcceptor struct {
	inner *adkrb.Acceptor
}

// NewAdkitAcceptor creates a Kerberos ticket verifier backed by github.com/otuschhoff/adkit/kerberos
// with automatic keytab hot-reloading enabled so rotated keytabs take effect without restarting kintai.
func NewAdkitAcceptor(keytabPath, servicePrincipal string) (*AdkitAcceptor, error) {
	if strings.TrimSpace(keytabPath) == "" || strings.TrimSpace(servicePrincipal) == "" {
		return nil, errors.New("spnego: keytab_path and service_principal are required")
	}
	acc, err := adkrb.NewAcceptor(adkrb.AcceptorOptions{
		Keytab:           strings.TrimSpace(keytabPath),
		ServicePrincipal: strings.TrimSpace(servicePrincipal),
		AutoReload:       true,
	})
	if err != nil {
		return nil, fmt.Errorf("create adkit kerberos acceptor: %w", err)
	}
	return &AdkitAcceptor{inner: acc}, nil
}

// Reload immediately refreshes the in-memory SPNEGO service keytab from disk
// (preserving the previous valid keytab if reload fails).
func (a *AdkitAcceptor) Reload() error {
	if a == nil || a.inner == nil {
		return nil
	}
	if err := a.inner.Reload(); err != nil {
		return fmt.Errorf("reload SPNEGO service keytab: %w", err)
	}
	return nil
}

// VerifyNegotiate decrypts and validates a Kerberos AP-REQ token via adkit.
func (a *AdkitAcceptor) VerifyNegotiate(ctx context.Context, token []byte) (NegotiateResult, error) {
	if a == nil || a.inner == nil {
		return NegotiateResult{}, ErrInvalidToken
	}
	sess, err := a.inner.NewSession(ctx, nil)
	if err != nil {
		return NegotiateResult{}, fmt.Errorf("create kerberos acceptor session: %w", err)
	}
	defer func() { _ = sess.Close() }()

	reply, established, err := sess.Accept(token)
	if err != nil || !established {
		return NegotiateResult{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	principal, realm, ok := sess.Principal()
	if !ok || strings.TrimSpace(principal) == "" {
		return NegotiateResult{}, fmt.Errorf("%w: missing kerberos principal", ErrInvalidToken)
	}
	return NegotiateResult{
		Principal:  principal,
		Realm:      realm,
		ReplyToken: reply,
	}, nil
}

// Close releases resources and erases keytab key material held by the underlying adkit acceptor.
func (a *AdkitAcceptor) Close() error {
	if a == nil || a.inner == nil {
		return nil
	}
	if err := a.inner.Close(); err != nil {
		return fmt.Errorf("close adkit kerberos acceptor: %w", err)
	}
	return nil
}
