-- +goose Up
CREATE TABLE report_access_log (
    id          BIGSERIAL PRIMARY KEY,
    admin_id    TEXT NOT NULL,
    session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    view        TEXT NOT NULL,
    at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_report_access_log_session_at
    ON report_access_log (session_id, at DESC);

CREATE INDEX idx_report_access_log_admin_at
    ON report_access_log (admin_id, at DESC);

-- +goose Down
DROP TABLE IF EXISTS report_access_log;
