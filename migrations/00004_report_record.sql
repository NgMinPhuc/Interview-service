-- +goose Up
ALTER TABLE reports
    ADD COLUMN record_payload BYTEA;

-- +goose Down
ALTER TABLE reports
    DROP COLUMN IF EXISTS record_payload;
