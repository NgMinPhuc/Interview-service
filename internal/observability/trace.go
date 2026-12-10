// Package observability carries the trace id through contexts and logs.
package observability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"strings"
)

type traceKey struct{}

// WithTraceID stores a trace id in ctx.
func WithTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, traceKey{}, id)
}

// TraceID returns the trace id in ctx, or "".
func TraceID(ctx context.Context) string {
	id, _ := ctx.Value(traceKey{}).(string)
	return id
}

// ParseTraceparent extracts the trace id from a W3C traceparent header
// ("00-<32 hex>-<16 hex>-<2 hex>"). It returns false for anything malformed or all-zero.
func ParseTraceparent(h string) (string, bool) {
	parts := strings.Split(strings.TrimSpace(h), "-")
	if len(parts) < 4 || len(parts[0]) != 2 || len(parts[1]) != 32 || len(parts[2]) != 16 || len(parts[3]) != 2 {
		return "", false
	}
	if !isHex(parts[1]) || !isHex(parts[2]) || strings.Trim(parts[1], "0") == "" || strings.Trim(parts[2], "0") == "" {
		return "", false
	}
	return strings.ToLower(parts[1]), true
}

// NewTraceID returns a random 128-bit trace id (32 hex chars).
func NewTraceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strings.Repeat("0", 31) + "1"
	}
	return hex.EncodeToString(b[:])
}

// Traceparent formats an outgoing traceparent header for traceID with a fresh span id.
func Traceparent(traceID string) string {
	var s [8]byte
	if _, err := rand.Read(s[:]); err != nil {
		s[7] = 1
	}
	return "00-" + traceID + "-" + hex.EncodeToString(s[:]) + "-01"
}

func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// NewLogger builds the JSON logger: every line carries service, env and, when
// the context has one, trace_id (use the *Context logging methods).
func NewLogger(h slog.Handler, service, env string) *slog.Logger {
	return slog.New(&ctxHandler{Handler: h}).With("service", service, "env", env)
}

type ctxHandler struct{ slog.Handler }

func (h *ctxHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := TraceID(ctx); id != "" {
		r.AddAttrs(slog.String("trace_id", id))
	}
	return h.Handler.Handle(ctx, r)
}

func (h *ctxHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return &ctxHandler{Handler: h.Handler.WithAttrs(a)}
}

func (h *ctxHandler) WithGroup(n string) slog.Handler {
	return &ctxHandler{Handler: h.Handler.WithGroup(n)}
}
