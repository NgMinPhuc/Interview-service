-- +goose Up
ALTER TABLE sessions
    ADD COLUMN evidence_attempts INT NOT NULL DEFAULT 0,
    ADD COLUMN evidence_next_at  TIMESTAMPTZ,
    ADD COLUMN evidence_failed   BOOLEAN NOT NULL DEFAULT FALSE;

DROP INDEX IF EXISTS idx_sessions_evidence_pending;
CREATE INDEX idx_sessions_evidence_pending
    ON sessions (started_at)
    WHERE evidence_pending = TRUE AND evidence_failed = FALSE;

-- +goose Down
-- NOTE: rolling back drops evidence_failed, so sessions abandoned by the retry
-- worker become eligible again and will be retried indefinitely by older binaries.
DROP INDEX IF EXISTS idx_sessions_evidence_pending;
CREATE INDEX idx_sessions_evidence_pending
    ON sessions (started_at)
    WHERE evidence_pending = TRUE;

ALTER TABLE sessions
    DROP COLUMN IF EXISTS evidence_failed,
    DROP COLUMN IF EXISTS evidence_next_at,
    DROP COLUMN IF EXISTS evidence_attempts;
