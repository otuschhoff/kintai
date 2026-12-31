package db

import (
	"context"
	"fmt"
	"time"
)

// HealthStatus summarizes connectivity and round-trip latency for a [Handle].
type HealthStatus struct {
	Dialect   Dialect       `json:"dialect"`
	Healthy   bool          `json:"healthy"`
	Latency   time.Duration `json:"latency"`
	CheckedAt time.Time     `json:"checked_at"`
	Error     string        `json:"error,omitempty"`
}

// Ping verifies both writer and reader pools on h within ctx's deadline.
func Ping(ctx context.Context, h *Handle) HealthStatus {
	started := time.Now().UTC()
	status := HealthStatus{
		CheckedAt: started,
	}
	if h == nil || h.writer == nil {
		status.Error = ErrNilDB.Error()
		return status
	}
	status.Dialect = h.dialect
	if ctx == nil {
		status.Error = ErrNilContext.Error()
		return status
	}
	if err := h.writer.PingContext(ctx); err != nil {
		status.Latency = time.Since(started)
		status.Error = fmt.Sprintf("ping writer: %v", err)
		return status
	}
	if h.reader != nil && h.reader != h.writer {
		if err := h.reader.PingContext(ctx); err != nil {
			status.Latency = time.Since(started)
			status.Error = fmt.Sprintf("ping reader: %v", err)
			return status
		}
	}
	status.Healthy = true
	status.Latency = time.Since(started)
	return status
}
