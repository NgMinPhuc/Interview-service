# Interview-service

Adaptive technical interview orchestration microservice (Go, `grpc-go`, gRPC `:8102`). Owns `sessions`, `turns`, opaque `SessionState` (optimistic locking on `state_version`), and `reports`, coordinating `ai.SessionService` and `cv.CvService`.

See `../docs/interview-service/README.md` and `../docs/adr/ADR-0002-four-microservices.md` for architecture context.

## Requirements

- Go (see `go.mod`)
- `buf` (for regenerating `gen/proto/` from `proto/shared/`)
- PostgreSQL 17 / ParadeDB (optional in local fake dev; required in production)

## Commands

```bash
make gen          # sync protos from Interview-proto (proto/shared/SOURCE) + buf generate
make build        # compile ./cmd/interview -> bin/interview
make test         # go test -race ./... (set INTERVIEW_TEST_DATABASE_URL for Postgres tests)
make lint         # go vet ./... + gofmt check
make migrate      # run goose migrations (DATABASE_URL required; ARGS=up|down|status)
```

## Local Development (Fake AI/CV/Auth, In-Memory Repo)

```bash
AI_FAKE=1 CV_FAKE=1 AUTH_FAKE=1 go run ./cmd/interview
```

Smoke-test with `grpcurl`:

```bash
# Start a session
grpcurl -plaintext -H "authorization: Bearer dev:user-1" \
  -d '{"cv_id":"cv-1","jd_id":"jd-1"}' \
  localhost:8102 interview.InterviewService/StartSession

# Submit an answer (re-sending with the same request_id is idempotent)
grpcurl -plaintext -H "authorization: Bearer dev:user-1" \
  -d '{"session_id":"<SID>","request_id":"req-1","answer_text":"Go multiplexes goroutines onto OS threads using G, M, P."}' \
  localhost:8102 interview.InterviewService/SubmitAnswer

# End session and inspect report
grpcurl -plaintext -H "authorization: Bearer dev:user-1" \
  -d '{"session_id":"<SID>","reason":"done"}' \
  localhost:8102 interview.InterviewService/EndSession

grpcurl -plaintext -H "authorization: Bearer dev:user-1" \
  -d '{"session_id":"<SID>"}' \
  localhost:8102 interview.InterviewService/GetReport
```

## Environment Variables (`Interview-proto/deploy/compose.yaml`)

| Variable | Default | Notes |
|---|---|---|
| `GRPC_PORT` | `8102` | Listen port (`GRPC_ADDR` overrides) |
| `DATABASE_URL` | `""` | Postgres DSN; empty uses in-memory repo in dev (required in `APP_ENV=prod`) |
| `AUTO_MIGRATE` | `false` | Run embedded goose `up` migrations on startup (or pass `--migrate`) |
| `IDENTITY_GRPC_ADDR` | `localhost:8101` | Identity service (`GetJwks`, `IssueServiceToken`) |
| `AI_GRPC_ADDR` | `localhost:8103` | AI `SessionService` |
| `CV_GRPC_ADDR` | `localhost:8104` | CV `CvService` |
| `AI_FAKE` / `CV_FAKE` / `AUTH_FAKE` | `false` | Deterministic dev stand-ins (refused in `APP_ENV=prod`) |
| `AI_TURN_TIMEOUT` | `15s` | Deadline for `ai.SessionService/ConductTurn` |
| `OTEL_SERVICE_NAME` | `interview-service` | Service label in structured JSON logs |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `""` | OTLP collector endpoint |

## Evidence push to CV (operations)

Every `PushSessionEvidence` uses an Identity service token (role SERVICE). Failures retry with exponential backoff and jitter, up to 8 attempts; CV `NOT_FOUND` / `INVALID_ARGUMENT` abandon immediately (`evidence_failed = TRUE`). `UNAUTHENTICATED` refreshes the token and retries once, then backs off. To requeue an abandoned session after fixing the cause:

```sql
UPDATE sessions SET evidence_failed = FALSE, evidence_attempts = 0, evidence_next_at = NULL WHERE id = '<session_id>';
```

## Layout

```text
cmd/interview/           composition root (serve, migrate, healthcheck)
internal/domain/         pure entities, value types, errors (stdlib only)
internal/application/    7 use cases, ports, auth, background evidence retry worker
internal/api/grpc/       gRPC handlers, mappers, JWKS auth/logging/recovery interceptors
internal/infrastructure/ postgres (pgx), memory, auth (JWKS/service token), ai, cv, codec, grpcutil, system
migrations/              embedded goose SQL migrations
proto/shared/            synced shared protos + SOURCE SHA
gen/proto/               buf-generated Go stubs (do not edit)
```
