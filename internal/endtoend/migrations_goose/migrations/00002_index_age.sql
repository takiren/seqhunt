-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY employees_age_idx ON employees (age);

-- +goose Down
DROP INDEX employees_age_idx;
