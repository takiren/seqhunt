-- migrate:up
CREATE TABLE employees (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    age BIGINT NOT NULL
);

-- migrate:down
DROP TABLE employees;
