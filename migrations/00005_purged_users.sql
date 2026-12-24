-- +goose Up
CREATE TABLE purged_users (
    user_id   TEXT PRIMARY KEY,
    purged_at TIMESTAMPTZ NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS purged_users;
