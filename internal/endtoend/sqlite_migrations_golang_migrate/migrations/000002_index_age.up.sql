-- SQLite cannot change a column, so migrations rebuild the table.
PRAGMA foreign_keys = OFF;
BEGIN;
CREATE TABLE employees_new (
    id INTEGER PRIMARY KEY,
    age INTEGER NOT NULL DEFAULT 0
);
INSERT INTO employees_new SELECT * FROM employees;
DROP TABLE employees;
ALTER TABLE employees_new RENAME TO employees;
CREATE INDEX employees_age_idx ON employees (age);
COMMIT;
PRAGMA foreign_keys = ON;
