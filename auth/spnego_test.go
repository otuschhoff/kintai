package auth_test

import (
	"context"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/auth"
)

type fakeVerifier struct {
	res auth.NegotiateResult
	err error
}

func (f fakeVerifier) VerifyNegotiate(_ context.Context, _ []byte) (auth.NegotiateResult, error) {
	return f.res, f.err
}

func (f fakeVerifier) Close() error { return nil }

type fakeAuthorizer struct {
	role        auth.Role
	displayName string
	email       string
	err         error
	calls       atomic.Int32
}

func (f *fakeAuthorizer) Authorize(_ context.Context, _, _ string) (auth.Role, string, string, error) {
	f.calls.Add(1)
	return f.role, f.displayName, f.email, f.err
}

func (f *fakeAuthorizer) Close(_ context.Context) error { return nil }

func TestExtractSPNEGOMechTokenRejectsNTLM(t *testing.T) {
	t.Parallel()

	rawNTLM := append([]byte("NTLMSSP\x00"), 0x01, 0x00, 0x00, 0x00)
	if _, err := auth.ExtractSPNEGOMechToken(rawNTLM); !errors.Is(err, auth.ErrNTLMRejected) {
		t.Fatalf("raw NTLM err = %v, want ErrNTLMRejected", err)
	}

	// SPNEGO-wrapped NTLM inside NegTokenInit mechToken [2] must also be rejected fail-closed.
	ntlmOctet, err := asn1.Marshal(rawNTLM)
	if err != nil {
		t.Fatalf("marshal ntlm octet: %v", err)
	}
	mechField, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 2, IsCompound: true, Bytes: ntlmOctet})
	if err != nil {
		t.Fatalf("marshal mechToken field: %v", err)
	}
	seq, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSequence, IsCompound: true, Bytes: mechField})
	if err != nil {
		t.Fatalf("marshal spnego seq: %v", err)
	}
	choice, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: seq})
	if err != nil {
		t.Fatalf("marshal spnego choice: %v", err)
	}
	spnegoOID, err := asn1.Marshal(asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 2})
	if err != nil {
		t.Fatalf("marshal spnego oid: %v", err)
	}
	wrappedNTLM, err := asn1.Marshal(asn1.RawValue{Class: 1, Tag: 0, IsCompound: true, Bytes: append(spnegoOID, choice...)})
	if err != nil {
		t.Fatalf("marshal wrapped ntlm: %v", err)
	}
	if _, ntlmErr := auth.ExtractSPNEGOMechToken(wrappedNTLM); !errors.Is(ntlmErr, auth.ErrNTLMRejected) {
		t.Fatalf("SPNEGO-wrapped NTLM err = %v, want ErrNTLMRejected", ntlmErr)
	}

	krbOID, err := asn1.Marshal(asn1.ObjectIdentifier{1, 2, 840, 113554, 1, 2, 2})
	if err != nil {
		t.Fatalf("marshal krb oid: %v", err)
	}
	krbToken, err := asn1.Marshal(asn1.RawValue{
		Class:      1, // APPLICATION
		Tag:        0,
		IsCompound: true,
		Bytes:      append(krbOID, 0x01, 0x00, 0x6e, 0x00),
	})
	if err != nil {
		t.Fatalf("marshal gssapi krb5: %v", err)
	}
	got, err := auth.ExtractSPNEGOMechToken(krbToken)
	if err != nil || len(got) == 0 {
		t.Fatalf("direct krb5 token failed: %v", err)
	}
}

func TestSPNEGOHandlerSuccessAndCaching(t *testing.T) {
	t.Parallel()

	krbOID, _ := asn1.Marshal(asn1.ObjectIdentifier{1, 2, 840, 113554, 1, 2, 2})
	krbToken, _ := asn1.Marshal(asn1.RawValue{
		Class:      1,
		Tag:        0,
		IsCompound: true,
		Bytes:      append(krbOID, 0x01, 0x00),
	})
	authHeader := "Negotiate " + base64.StdEncoding.EncodeToString(krbToken)

	now := time.Date(2026, time.December, 31, 10, 0, 0, 0, time.UTC)
	sessions := auth.NewSessionStore(30*time.Minute, 8*time.Hour, 16, true, func() time.Time { return now })
	authorizer := &fakeAuthorizer{
		role:        auth.RoleEmployee,
		displayName: "Bob Example",
		email:       "bob@corp.example.com",
	}
	handler := auth.NewSPNEGOHandler(
		fakeVerifier{res: auth.NegotiateResult{Principal: "bob", Realm: "CORP.EXAMPLE.COM"}},
		authorizer,
		sessions,
		func() time.Time { return now },
	)

	ctx := context.Background()

	// Missing Authorization header -> 401 Negotiate challenge.
	rec := httptest.NewRecorder()
	handler.HandleNegotiate(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/auth/spnego", http.NoBody))
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Negotiate" {
		t.Fatalf("missing header got %d / %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}

	// Valid Kerberos token -> 204 + session cookie + CSRF header.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/auth/spnego", http.NoBody)
	req.Header.Set("Authorization", authHeader)
	rec = httptest.NewRecorder()
	handler.HandleNegotiate(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("valid spnego got %d, want 204 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(auth.HeaderCSRF) == "" || len(rec.Result().Cookies()) == 0 {
		t.Fatalf("expected CSRF header and session cookie")
	}

	// Second login hits cached group authorization.
	rec = httptest.NewRecorder()
	handler.HandleNegotiate(rec, req)
	if rec.Code != http.StatusNoContent || authorizer.calls.Load() != 1 {
		t.Fatalf("second login got code=%d authCalls=%d, want 204 / 1", rec.Code, authorizer.calls.Load())
	}
}
