CREATE TABLE employees (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    age BIGINT NOT NULL
);

CREATE INDEX employees_age_idx ON employees (age);
