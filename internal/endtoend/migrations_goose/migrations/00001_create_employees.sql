-- +goose Up
CREATE TABLE employees (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    age BIGINT NOT NULL
);

-- +goose Down
DROP TABLE employees;
