-- +goose Up
CREATE INDEX employees_age_idx ON employees (age);
-- +goose StatementBegin
CREATE TRIGGER employees_age_check BEFORE INSERT ON employees BEGIN
    SELECT CASE WHEN new.age < 0 THEN RAISE(ABORT, 'negative; age') END;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER employees_age_check;
DROP INDEX employees_age_idx;
