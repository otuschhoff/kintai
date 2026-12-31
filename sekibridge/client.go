// Package sekibridge provides an optional, bounded-timeout HTTP/Unix-IPC client
// to seki's control surface for reading terminal/badge status and triggering
// on-demand hardware badge synchronization without duplicating terminal protocols.
package sekibridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultTimeout      = 10 * time.Second
	maxResponseBytes    = 2 << 20 // 2 MiB
	unixSocketScheme    = "unix"
	unixSyntheticOrigin = "http://seki.local"
)

// Error is a constant sentinel error type compatible with gochecknoglobals.
type Error string

// Error implements the error interface.
func (e Error) Error() string { return string(e) }

const (
	// ErrDisabled indicates the seki bridge is not enabled or configured.
	ErrDisabled Error = "seki bridge is disabled"
	// ErrUpstreamStatus indicates seki returned a non-2xx HTTP status code.
	ErrUpstreamStatus Error = "seki bridge upstream returned error status"
)

// TerminalSummary mirrors the subset of seki's TerminalInfo DTO needed by kintai.
type TerminalSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Online  bool   `json:"online"`
	Address string `json:"address,omitempty"`
}

// TerminalsPayload mirrors seki's GET /v1/terminals response envelope.
type TerminalsPayload struct {
	Terminals []TerminalSummary `json:"terminals"`
}

// Client calls seki's control HTTP or Unix-domain-socket endpoints.
type Client struct {
	enabled bool
	baseURL string
	httpCli *http.Client
}

// NewClient constructs a [Client]. When enabled is false, all calls return [ErrDisabled]
// cleanly without performing network I/O.
func NewClient(enabled bool, rawURL string, timeout time.Duration, httpCli *http.Client) (*Client, error) {
	if !enabled {
		return &Client{enabled: false}, nil
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" {
		return nil, fmt.Errorf("invalid seki_bridge url %q: %w", rawURL, err)
	}

	baseURL := strings.TrimRight(rawURL, "/")
	cli := httpCli
	if u.Scheme == unixSocketScheme {
		sockPath := u.Path
		if sockPath == "" {
			sockPath = u.Opaque
		}
		baseURL = unixSyntheticOrigin
		if cli == nil {
			dialer := &net.Dialer{Timeout: timeout}
			cli = &http.Client{
				Timeout: timeout,
				Transport: &http.Transport{
					DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
						return dialer.DialContext(ctx, "unix", sockPath)
					},
				},
			}
		}
	} else if cli == nil {
		cli = &http.Client{Timeout: timeout}
	}

	return &Client{
		enabled: true,
		baseURL: baseURL,
		httpCli: cli,
	}, nil
}

// Enabled reports whether the seki bridge is active.
func (c *Client) Enabled() bool {
	return c != nil && c.enabled
}

// Ping checks whether seki's control surface responds 200 OK on GET /v1/ping.
func (c *Client) Ping(ctx context.Context) error {
	if !c.Enabled() {
		return ErrDisabled
	}
	return c.doJSON(ctx, http.MethodGet, "/v1/ping", nil)
}

// ListTerminals fetches terminal health summaries from seki's GET /v1/terminals.
func (c *Client) ListTerminals(ctx context.Context) ([]TerminalSummary, error) {
	if !c.Enabled() {
		return nil, ErrDisabled
	}
	var payload TerminalsPayload
	if err := c.doJSON(ctx, http.MethodGet, "/v1/terminals", &payload); err != nil {
		return nil, err
	}
	return payload.Terminals, nil
}

// TriggerDBSync requests an on-demand badge/access sync via POST /v1/db/sync.
func (c *Client) TriggerDBSync(ctx context.Context, actor string) error {
	if !c.Enabled() {
		return ErrDisabled
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/db/sync", http.NoBody)
	if err != nil {
		return fmt.Errorf("build seki sync request: %w", err)
	}
	if a := strings.TrimSpace(actor); a != "" {
		req.Header.Set("X-Seki-Actor", a)
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return fmt.Errorf("seki POST /v1/db/sync: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%w: HTTP %d", ErrUpstreamStatus, resp.StatusCode)
	}
	return nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, http.NoBody)
	if err != nil {
		return fmt.Errorf("build seki request %s %s: %w", method, path, err)
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return fmt.Errorf("seki %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read seki response %s: %w", path, err)
	}
	if int64(len(body)) > maxResponseBytes {
		return fmt.Errorf("seki response %s exceeded %d bytes", path, maxResponseBytes)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%w: %s HTTP %d", ErrUpstreamStatus, path, resp.StatusCode)
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode seki response %s: %w", path, err)
		}
	}
	return nil
}
