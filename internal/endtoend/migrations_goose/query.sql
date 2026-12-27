-- name: GetEmployeesByAge :many
SELECT * FROM employees WHERE age = $1;
