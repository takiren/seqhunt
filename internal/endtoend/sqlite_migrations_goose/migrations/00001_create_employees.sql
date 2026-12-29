-- +goose Up
CREATE TABLE employees (
    id INTEGER PRIMARY KEY,
    age INTEGER NOT NULL
);

-- +goose Down
DROP TABLE employees;
