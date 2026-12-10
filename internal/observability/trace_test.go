package observability_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/NgMinPhuc/Interview-service/internal/observability"
)

func TestParseTraceparent(t *testing.T) {
	const trace = "4bf92f3577b34da6a3ce929d0e0e4736"
	cases := []struct {
		name, in, want string
		ok             bool
	}{
		{"valid", "00-" + trace + "-00f067aa0ba902b7-01", trace, true},
		{"uppercase_is_lowered", "00-" + strings.ToUpper(trace) + "-00f067aa0ba902b7-01", trace, true},
		{"empty", "", "", false},
		{"too_few_parts", "00-" + trace, "", false},
		{"short_trace", "00-abcd-00f067aa0ba902b7-01", "", false},
		{"non_hex", "00-" + strings.Repeat("g", 32) + "-00f067aa0ba902b7-01", "", false},
		{"zero_trace", "00-" + strings.Repeat("0", 32) + "-00f067aa0ba902b7-01", "", false},
		{"zero_span", "00-" + trace + "-" + strings.Repeat("0", 16) + "-01", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := observability.ParseTraceparent(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestNewTraceIDAndTraceparentRoundTrip(t *testing.T) {
	id := observability.NewTraceID()
	if len(id) != 32 || id == observability.NewTraceID() {
		t.Fatalf("trace id %q must be 32 hex chars and random", id)
	}
	got, ok := observability.ParseTraceparent(observability.Traceparent(id))
	if !ok || got != id {
		t.Fatalf("round trip = (%q, %v), want %q", got, ok, id)
	}
}

func TestLoggerAddsTraceServiceAndEnv(t *testing.T) {
	var buf bytes.Buffer
	log := observability.NewLogger(slog.NewJSONHandler(&buf, nil), "interview-service", "test")
	ctx := observability.WithTraceID(context.Background(), "abc123")
	log.InfoContext(ctx, "hello", "k", "v")
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("log is not JSON: %v: %s", err, buf.String())
	}
	if rec["trace_id"] != "abc123" || rec["service"] != "interview-service" || rec["env"] != "test" || rec["msg"] != "hello" {
		t.Fatalf("record = %v", rec)
	}
	buf.Reset()
	log.Info("no trace")
	if strings.Contains(buf.String(), "trace_id") {
		t.Fatalf("trace_id must be absent without a trace in ctx: %s", buf.String())
	}
}
