package sekibridge_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/sekibridge"
)

func TestDisabledClientReturnsErrDisabled(t *testing.T) {
	t.Parallel()

	cli, err := sekibridge.NewClient(false, "", 0, nil)
	if err != nil {
		t.Fatalf("NewClient disabled: %v", err)
	}
	if cli.Enabled() {
		t.Fatalf("expected Enabled() == false")
	}
	if err := cli.Ping(context.Background()); !errors.Is(err, sekibridge.ErrDisabled) {
		t.Fatalf("Ping err = %v, want ErrDisabled", err)
	}
}

func TestClientPingTerminalsAndTriggerSync(t *testing.T) {
	t.Parallel()

	var gotActor atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/ping":
			w.WriteHeader(http.StatusOK)
		case "/v1/terminals":
			payload := sekibridge.TerminalsPayload{
				Terminals: []sekibridge.TerminalSummary{{ID: "T1", Name: "Lobby", Online: true}},
			}
			if encErr := json.NewEncoder(w).Encode(payload); encErr != nil {
				t.Errorf("encode terminals: %v", encErr)
			}
		case "/v1/db/sync":
			gotActor.Store(r.Header.Get("X-Seki-Actor"))
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli, err := sekibridge.NewClient(true, srv.URL, 5*time.Second, srv.Client())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()
	if pErr := cli.Ping(ctx); pErr != nil {
		t.Fatalf("Ping failed: %v", pErr)
	}
	terms, err := cli.ListTerminals(ctx)
	if err != nil || len(terms) != 1 || terms[0].ID != "T1" || !terms[0].Online {
		t.Fatalf("ListTerminals = (%+v, %v)", terms, err)
	}
	if sErr := cli.TriggerDBSync(ctx, "hr@corp.example.com"); sErr != nil {
		t.Fatalf("TriggerDBSync failed: %v", sErr)
	}
	if gotActor.Load() != "hr@corp.example.com" {
		t.Fatalf("X-Seki-Actor = %v, want hr@corp.example.com", gotActor.Load())
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer errSrv.Close()
	errCli, err := sekibridge.NewClient(true, errSrv.URL, 5*time.Second, errSrv.Client())
	if err != nil {
		t.Fatalf("NewClient errSrv: %v", err)
	}
	if pErr := errCli.Ping(ctx); !errors.Is(pErr, sekibridge.ErrUpstreamStatus) {
		t.Fatalf("expected ErrUpstreamStatus on 503, got %v", pErr)
	}
}
