-- +goose Up
CREATE TABLE sessions (
    id                TEXT PRIMARY KEY,
    user_id           TEXT NOT NULL,
    cv_id             TEXT NOT NULL,
    jd_id             TEXT NOT NULL,
    target_level      SMALLINT NOT NULL DEFAULT 0,
    status            SMALLINT NOT NULL DEFAULT 1,
    state             BYTEA NOT NULL,
    state_version     BIGINT NOT NULL DEFAULT 1,
    schema_version    INTEGER NOT NULL DEFAULT 1,
    turn_count        INTEGER NOT NULL DEFAULT 0,
    overall_score     DOUBLE PRECISION NOT NULL DEFAULT 0,
    evidence_pending  BOOLEAN NOT NULL DEFAULT FALSE,
    current_question  JSONB,
    skill_scores      JSONB NOT NULL DEFAULT '[]'::jsonb,
    out_of_kb_skills  JSONB NOT NULL DEFAULT '[]'::jsonb,
    asked_card_ids    TEXT[] NOT NULL DEFAULT '{}',
    started_at        TIMESTAMPTZ NOT NULL,
    completed_at      TIMESTAMPTZ
);

CREATE INDEX idx_sessions_user_started
    ON sessions (user_id, started_at DESC, id DESC);

CREATE INDEX idx_sessions_evidence_pending
    ON sessions (started_at)
    WHERE evidence_pending = TRUE;

CREATE TABLE turns (
    session_id      TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    turn_no         INTEGER NOT NULL,
    request_id      TEXT,
    question        JSONB,
    answer_text     TEXT NOT NULL DEFAULT '',
    guard_verdict   SMALLINT NOT NULL DEFAULT 0,
    guard_message   TEXT NOT NULL DEFAULT '',
    grading         JSONB,
    next_question   JSONB,
    skill_scores    JSONB NOT NULL DEFAULT '[]'::jsonb,
    session_status  SMALLINT NOT NULL DEFAULT 1,
    is_completed    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (session_id, turn_no)
);

CREATE UNIQUE INDEX idx_turns_request_id
    ON turns (session_id, request_id)
    WHERE request_id IS NOT NULL AND request_id <> '';

CREATE TABLE reports (
    session_id  TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    payload     BYTEA NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS reports;
DROP TABLE IF EXISTS turns;
DROP TABLE IF EXISTS sessions;
