# Interview-service

Go (`grpc-go`, `:8102`) interview orchestration microservice owning `sessions`, `turns`, opaque `SessionState`, and `reports`, coordinating `ai.SessionService` and `cv.CvService`.

Docs: [interview-service](../docs/01-docs/2-services/interview.md) · [ADR-0002](../docs/01-docs/4-adr/ADR-0002-four-microservices.md)

## Run & Test

```bash
make gen && make build && make lint
make test          # set INTERVIEW_TEST_DATABASE_URL for Postgres tests
make migrate       # DATABASE_URL required; ARGS=up|down|status
AI_FAKE=1 CV_FAKE=1 AUTH_FAKE=1 go run ./cmd/interview   # local fake dev
```

## RPCs (`interview.InterviewService`)

`StartSession`, `SubmitAnswer`, `EndSession`, `GetSession`, `GetReport`, `ListSessions`, `PurgeUser`, `AdminListSessions`, `AdminGetReport`.

## Key Environment Variables

Defaults work for local dev; see `internal/config/config.go` for the full list.

| Variable | Notes |
|---|---|
| `APP_ENV` | `dev` (default), `staging`, or `prod`; `*_FAKE` refused outside `dev` |
| `DATABASE_URL` / `AUTO_MIGRATE` | Postgres DSN (empty = in-memory in dev; required in `prod`) |
| `IDENTITY_GRPC_ADDR` / `AI_GRPC_ADDR` / `CV_GRPC_ADDR` | Upstream gRPC targets (`localhost:8101`/`8103`/`8104`) |
| `SERVICE_CLIENT_ID` / `SERVICE_CLIENT_SECRET` | Credentials for `IssueServiceToken` (required in `prod`) |
| `INTERVIEW_ENCRYPTION_KEY` | Base64 32-byte key; encrypts `sessions.state` (AES-256-GCM). Empty = stored as plaintext |
| `AI_FAKE` / `CV_FAKE` / `AUTH_FAKE` | Deterministic dev fakes (`false` by default) |
