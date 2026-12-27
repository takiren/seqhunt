-- +goose Up
CREATE INDEX employees_age_idx ON employees (age);

-- +goose StatementBegin
CREATE PROCEDURE rename_age()
BEGIN
    UPDATE employees SET age = age + 1;
    DELETE FROM employees WHERE age > 100;
END;
-- +goose StatementEnd

-- +goose Down
DROP PROCEDURE rename_age;
DROP INDEX employees_age_idx ON employees;
