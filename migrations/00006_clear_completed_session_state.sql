-- +goose Up
UPDATE sessions
SET state = ''::bytea
WHERE status = 2 AND octet_length(state) > 0;

-- +goose Down
-- Irreversible data cleanup: cleared state for completed sessions cannot be restored.
SELECT 1;
