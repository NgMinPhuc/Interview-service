// Package config loads and validates the Interview service configuration from
// environment variables aligned with Interview-proto/deploy/compose.yaml.
// Errors name the offending key, never its value.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Config is the validated service configuration.
type Config struct {
	Env         string // dev | staging | prod (fake modes refused in prod)
	ServiceName string
	LogLevel    slog.Level

	GRPCAddr        string
	ShutdownTimeout time.Duration

	DatabaseURL   string // secret: never log; empty falls back to in-memory repo in dev
	DBMaxConns    int32
	AutoMigrate   bool
	EncryptionKey []byte // secret: never log; optional 32-byte AES-256 key for sessions.state

	IdentityGRPCAddr    string
	IdentityTimeout     time.Duration
	AuthFake            bool
	JWTIssuer           string
	JWTAudience         string
	ServiceClientID     string
	ServiceClientSecret string // secret: never log

	AIGRPCAddr    string
	AIFake        bool
	AIFakeDelay   time.Duration
	AIInitTimeout time.Duration
	AITurnTimeout time.Duration
	AIRepTimeout  time.Duration

	CVGRPCAddr string
	CVFake     bool
	CVTimeout  time.Duration

	EvidenceRetryInterval time.Duration
	UpstreamTLS           bool
}

// Load reads configuration through getenv (os.Getenv in production) and
// returns all validation errors at once.
func Load(getenv func(string) string) (Config, error) {
	l := &loader{get: getenv}

	rawEnv := strings.ToLower(l.str("APP_ENV", l.str("INTERVIEW_ENV", "dev")))
	switch rawEnv {
	case "dev", "staging", "prod":
	default:
		l.fail("APP_ENV", "must be one of dev|staging|prod")
	}
	env := rawEnv
	port := l.str("GRPC_PORT", "8102")
	grpcAddr := l.str("GRPC_ADDR", ":"+port)

	c := Config{
		Env:         env,
		ServiceName: l.str("OTEL_SERVICE_NAME", "interview-service"),
		GRPCAddr:    grpcAddr,

		ShutdownTimeout: l.dur("SHUTDOWN_TIMEOUT", 20*time.Second),

		DatabaseURL: l.str("DATABASE_URL", ""),
		DBMaxConns:  int32(l.integer("DB_MAX_CONNS", 10, 1, 200)),
		AutoMigrate: l.boolean("AUTO_MIGRATE", false),

		IdentityGRPCAddr:    l.str("IDENTITY_GRPC_ADDR", "localhost:8101"),
		IdentityTimeout:     l.dur("IDENTITY_TIMEOUT", 3*time.Second),
		AuthFake:            l.boolean("AUTH_FAKE", false),
		JWTIssuer:           l.str("JWT_ISSUER", ""),
		JWTAudience:         l.str("JWT_AUDIENCE", ""),
		ServiceClientID:     l.str("SERVICE_CLIENT_ID", ""),
		ServiceClientSecret: l.str("SERVICE_CLIENT_SECRET", ""),

		AIGRPCAddr:    l.str("AI_GRPC_ADDR", "localhost:8103"),
		AIFake:        l.boolean("AI_FAKE", false),
		AIFakeDelay:   l.dur("AI_FAKE_DELAY", 0),
		AIInitTimeout: l.dur("AI_INIT_TIMEOUT", 15*time.Second),
		AITurnTimeout: l.dur("AI_TURN_TIMEOUT", 30*time.Second),
		AIRepTimeout:  l.dur("AI_REPORT_TIMEOUT", 30*time.Second),

		CVGRPCAddr: l.str("CV_GRPC_ADDR", "localhost:8104"),
		CVFake:     l.boolean("CV_FAKE", false),
		CVTimeout:  l.dur("CV_TIMEOUT", 10*time.Second),

		EvidenceRetryInterval: l.dur("EVIDENCE_RETRY_INTERVAL", 30*time.Second),
		UpstreamTLS:           l.boolean("UPSTREAM_TLS", false),
	}

	if rawKey := strings.TrimSpace(l.get("INTERVIEW_ENCRYPTION_KEY")); rawKey != "" {
		decoded, err := base64.StdEncoding.DecodeString(rawKey)
		if err != nil || len(decoded) != 32 {
			l.fail("INTERVIEW_ENCRYPTION_KEY", "must be a base64-encoded 32-byte key")
		} else {
			c.EncryptionKey = decoded
		}
	}

	if err := c.LogLevel.UnmarshalText([]byte(l.str("LOG_LEVEL", "info"))); err != nil {
		l.fail("LOG_LEVEL", "must be debug, info, warn or error")
	}

	for _, k := range []struct {
		key string
		d   time.Duration
	}{
		{"SHUTDOWN_TIMEOUT", c.ShutdownTimeout},
		{"IDENTITY_TIMEOUT", c.IdentityTimeout},
		{"AI_INIT_TIMEOUT", c.AIInitTimeout},
		{"AI_TURN_TIMEOUT", c.AITurnTimeout},
		{"AI_REPORT_TIMEOUT", c.AIRepTimeout},
		{"CV_TIMEOUT", c.CVTimeout},
		{"EVIDENCE_RETRY_INTERVAL", c.EvidenceRetryInterval},
	} {
		if k.d <= 0 {
			l.fail(k.key, "must be a positive duration")
		}
	}
	if c.AIFakeDelay < 0 {
		l.fail("AI_FAKE_DELAY", "must be >= 0")
	}
	if c.Env != "dev" {
		if c.AuthFake {
			l.fail("AUTH_FAKE", "not allowed outside APP_ENV=dev")
		}
		if c.AIFake {
			l.fail("AI_FAKE", "not allowed outside APP_ENV=dev")
		}
		if c.CVFake {
			l.fail("CV_FAKE", "not allowed outside APP_ENV=dev")
		}
	}
	if c.ServiceClientID == "" && c.Env != "prod" {
		c.ServiceClientID = "interview-service"
	}
	if c.Env == "prod" {
		if c.DatabaseURL == "" {
			l.fail("DATABASE_URL", "required when APP_ENV=prod")
		}
		if !c.CVFake {
			// CV PushSessionEvidence accepts SERVICE tokens only.
			if c.ServiceClientID == "" {
				l.fail("SERVICE_CLIENT_ID", "required when APP_ENV=prod and CV is not fake")
			}
			if c.ServiceClientSecret == "" {
				l.fail("SERVICE_CLIENT_SECRET", "required when APP_ENV=prod and CV is not fake")
			}
		}
	}

	if len(l.errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(l.errs...))
	}
	return c, nil
}

type loader struct {
	get  func(string) string
	errs []error
}

func (l *loader) fail(key, why string) { l.errs = append(l.errs, fmt.Errorf("%s: %s", key, why)) }

func (l *loader) str(key, def string) string {
	if v := strings.TrimSpace(l.get(key)); v != "" {
		return v
	}
	return def
}

func (l *loader) dur(key string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(l.get(key))
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		l.fail(key, "must be a duration such as 15s or 500ms")
		return def
	}
	return d
}

func (l *loader) integer(key string, def, lo, hi int) int {
	raw := strings.TrimSpace(l.get(key))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		l.fail(key, fmt.Sprintf("must be an integer between %d and %d", lo, hi))
		return def
	}
	return n
}

func (l *loader) boolean(key string, def bool) bool {
	raw := strings.TrimSpace(l.get(key))
	if raw == "" {
		return def
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		l.fail(key, "must be true or false (or 1/0)")
		return def
	}
	return b
}
