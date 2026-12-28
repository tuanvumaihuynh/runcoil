-- +goose Up
-- +goose StatementBegin
ALTER TABLE tasks ADD COLUMN archived_at timestamptz;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE tasks DROP COLUMN archived_at;
-- +goose StatementEnd
