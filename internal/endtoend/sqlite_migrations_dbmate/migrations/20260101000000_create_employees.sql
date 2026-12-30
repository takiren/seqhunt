-- migrate:up
CREATE TABLE employees (
    id INTEGER PRIMARY KEY,
    age INTEGER NOT NULL
);

-- migrate:down
DROP TABLE employees;
