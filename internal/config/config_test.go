package config_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/config"
)

func mapEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := config.Load(mapEnv(map[string]string{}))
	if err != nil {
		t.Fatalf("Load defaults failed: %v", err)
	}
	if cfg.GRPCAddr != ":8102" {
		t.Fatalf("want :8102, got %s", cfg.GRPCAddr)
	}
	if cfg.AITurnTimeout != 30*time.Second {
		t.Fatalf("want 30s turn timeout, got %v", cfg.AITurnTimeout)
	}
	if cfg.IdentityGRPCAddr != "localhost:8101" || cfg.AIGRPCAddr != "localhost:8103" || cfg.CVGRPCAddr != "localhost:8104" {
		t.Fatalf("unexpected default addrs: %+v", cfg)
	}
}

func TestLoadComposeEnvVars(t *testing.T) {
	cfg, err := config.Load(mapEnv(map[string]string{
		"GRPC_PORT":                   "9102",
		"DATABASE_URL":                "postgres://interview_app:pw@paradedb:5432/interview?sslmode=disable",
		"IDENTITY_GRPC_ADDR":          "identity:8101",
		"AI_GRPC_ADDR":                "ai:8103",
		"CV_GRPC_ADDR":                "cv:8104",
		"AI_FAKE":                     "1",
		"CV_FAKE":                     "true",
		"AI_TURN_TIMEOUT":             "20s",
		"OTEL_SERVICE_NAME":           "interview-service",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://jaeger:4317",
	}))
	if err != nil {
		t.Fatalf("Load compose env failed: %v", err)
	}
	if cfg.GRPCAddr != ":9102" || !cfg.AIFake || !cfg.CVFake || cfg.AITurnTimeout != 20*time.Second {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadProdRejectsFakesAndMissingSecrets(t *testing.T) {
	_, err := config.Load(mapEnv(map[string]string{
		"APP_ENV":   "prod",
		"AI_FAKE":   "1",
		"CV_FAKE":   "1",
		"AUTH_FAKE": "1",
	}))
	if err == nil {
		t.Fatalf("expected error in prod with fakes and empty DB")
	}
	for _, key := range []string{"AI_FAKE", "CV_FAKE", "AUTH_FAKE", "DATABASE_URL"} {
		if !strings.Contains(err.Error(), key) {
			t.Fatalf("expected error to mention %s, got %v", key, err)
		}
	}
}

func TestLoadStagingRejectsFakesAndUnknownEnvRejected(t *testing.T) {
	_, err := config.Load(mapEnv(map[string]string{
		"APP_ENV":   "staging",
		"AUTH_FAKE": "true",
		"AI_FAKE":   "1",
		"CV_FAKE":   "1",
	}))
	if err == nil {
		t.Fatalf("expected error in staging with fakes")
	}
	for _, key := range []string{"AUTH_FAKE", "AI_FAKE", "CV_FAKE"} {
		if !strings.Contains(err.Error(), key) {
			t.Fatalf("expected error to mention %s, got %v", key, err)
		}
	}

	_, err = config.Load(mapEnv(map[string]string{
		"APP_ENV": "production",
	}))
	if err == nil || !strings.Contains(err.Error(), "APP_ENV") {
		t.Fatalf("expected APP_ENV validation error for 'production', got %v", err)
	}
}

func TestLoadProdRealCVRequiresServiceCredentials(t *testing.T) {
	base := map[string]string{"APP_ENV": "prod", "DATABASE_URL": "postgres://x"}
	_, err := config.Load(mapEnv(base))
	if err == nil {
		t.Fatalf("expected error without service credentials")
	}
	for _, key := range []string{"SERVICE_CLIENT_ID", "SERVICE_CLIENT_SECRET"} {
		if !strings.Contains(err.Error(), key) {
			t.Fatalf("expected error to mention %s, got %v", key, err)
		}
	}

	withID := map[string]string{"APP_ENV": "prod", "DATABASE_URL": "postgres://x", "SERVICE_CLIENT_ID": "interview-service"}
	if _, err := config.Load(mapEnv(withID)); err == nil || !strings.Contains(err.Error(), "SERVICE_CLIENT_SECRET") || strings.Contains(err.Error(), "SERVICE_CLIENT_ID") {
		t.Fatalf("expected only SERVICE_CLIENT_SECRET error, got %v", err)
	}

	ok := map[string]string{"APP_ENV": "prod", "DATABASE_URL": "postgres://x", "SERVICE_CLIENT_ID": "interview-service", "SERVICE_CLIENT_SECRET": "s3cret"}
	cfg, err := config.Load(mapEnv(ok))
	if err != nil {
		t.Fatalf("prod with credentials should load: %v", err)
	}
	if cfg.ServiceClientID != "interview-service" {
		t.Fatalf("unexpected client id %q", cfg.ServiceClientID)
	}
}

func TestLoadDevDefaultsServiceClientID(t *testing.T) {
	cfg, err := config.Load(mapEnv(map[string]string{}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ServiceClientID != "interview-service" {
		t.Fatalf("want default client id in dev, got %q", cfg.ServiceClientID)
	}
}

func TestLoadEncryptionKey(t *testing.T) {
	// Unset: allowed, key is empty.
	cfg, err := config.Load(mapEnv(map[string]string{}))
	if err != nil {
		t.Fatalf("unset key should succeed: %v", err)
	}
	if len(cfg.EncryptionKey) != 0 {
		t.Fatalf("expected empty EncryptionKey, got %d bytes", len(cfg.EncryptionKey))
	}

	// Valid 32-byte base64 key.
	raw := bytes.Repeat([]byte{0x42}, 32)
	b64 := base64.StdEncoding.EncodeToString(raw)
	cfg, err = config.Load(mapEnv(map[string]string{"INTERVIEW_ENCRYPTION_KEY": b64}))
	if err != nil {
		t.Fatalf("valid key should succeed: %v", err)
	}
	if !bytes.Equal(cfg.EncryptionKey, raw) {
		t.Fatalf("decoded key mismatch")
	}

	// Invalid base64: fails without printing the value.
	badVal := "not-valid-base64-secret-value!!!"
	_, err = config.Load(mapEnv(map[string]string{"INTERVIEW_ENCRYPTION_KEY": badVal}))
	if err == nil {
		t.Fatalf("expected error for invalid base64 key")
	}
	if !strings.Contains(err.Error(), "INTERVIEW_ENCRYPTION_KEY") {
		t.Fatalf("expected error to mention INTERVIEW_ENCRYPTION_KEY, got %v", err)
	}
	if strings.Contains(err.Error(), badVal) {
		t.Fatalf("error must not print key value: %v", err)
	}

	// Wrong length (16 bytes): fails without printing the value.
	shortVal := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x01}, 16))
	_, err = config.Load(mapEnv(map[string]string{"INTERVIEW_ENCRYPTION_KEY": shortVal}))
	if err == nil {
		t.Fatalf("expected error for 16-byte key")
	}
	if !strings.Contains(err.Error(), "INTERVIEW_ENCRYPTION_KEY") {
		t.Fatalf("expected error to mention INTERVIEW_ENCRYPTION_KEY, got %v", err)
	}
	if strings.Contains(err.Error(), shortVal) {
		t.Fatalf("error must not print key value: %v", err)
	}
}
