-- name: GetEmployee :one
SELECT * FROM employees WHERE id = $1;
