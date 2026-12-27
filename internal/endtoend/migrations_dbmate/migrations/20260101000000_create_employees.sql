-- migrate:up
CREATE TABLE employees (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    age BIGINT NOT NULL
);

-- migrate:down
DROP TABLE employees;
