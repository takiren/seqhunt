-- name: GetEmployeesByAgeDbmate :many
SELECT * FROM employees WHERE age = ?;
