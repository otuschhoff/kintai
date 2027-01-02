package auth_test

import (
	"testing"
	"time"

	"github.com/otuschhoff/kintai/auth"
)

func TestStandaloneKeytabRotator_ValidationAndLifecycle(t *testing.T) {
	t.Parallel()

	if _, err := auth.NewStandaloneKeytabRotator("", "/tmp/test.keytab", auth.KeytabRotationOptions{}); err == nil {
		t.Fatal("expected error for empty domain")
	}
	if _, err := auth.NewStandaloneKeytabRotator("corp.example.com", "", auth.KeytabRotationOptions{}); err == nil {
		t.Fatal("expected error for empty keytab path")
	}

	rot, err := auth.NewStandaloneKeytabRotator("corp.example.com", "/nonexistent/kintai.keytab", auth.KeytabRotationOptions{
		Enabled:             true,
		Principal:           "svc_kintai",
		Interval:            30 * 24 * time.Hour,
		Background:          true,
		RetainPreviousKVNOs: 1,
		AdditionalSPNs:      []string{"HTTP/kintai.corp.example.com"},
	})
	if err != nil {
		t.Fatalf("NewStandaloneKeytabRotator: %v", err)
	}
	defer func() {
		if cErr := rot.Close(t.Context()); cErr != nil {
			t.Errorf("Close: %v", cErr)
		}
	}()

	st := rot.RotationStatus()
	if !st.Enabled || !st.Background || st.Interval != 30*24*time.Hour {
		t.Fatalf("unexpected initial RotationStatus: %+v", st)
	}

	if _, badErr := auth.NewStandaloneKeytabRotator("corp.example.com", "/nonexistent/kintai.keytab", auth.KeytabRotationOptions{
		Enabled:             true,
		DropPreviousKVNOs:   true,
		RetainPreviousKVNOs: 1,
	}); badErr == nil {
		t.Fatal("expected error when combining DropPreviousKVNOs with RetainPreviousKVNOs > 0")
	}
}
