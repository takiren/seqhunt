-- migrate:up
CREATE INDEX employees_age_idx ON employees (age);

-- migrate:down
DROP INDEX employees_age_idx ON employees;
