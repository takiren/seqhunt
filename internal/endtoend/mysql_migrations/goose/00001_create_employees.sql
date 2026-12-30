-- +goose Up
CREATE TABLE employees (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    age BIGINT NOT NULL
);

-- +goose Down
DROP TABLE employees;
