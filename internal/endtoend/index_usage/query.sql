-- name: GetUser :one
SELECT * FROM users WHERE id = $1;

-- name: GetUserByEmailOrID :many
SELECT * FROM users WHERE email = sqlc.arg(email) OR id = sqlc.arg(id);

-- name: GetUserByLowerName :many
SELECT * FROM users WHERE lower(name) = lower($1);

-- name: ListUserOrders :many
SELECT sqlc.embed(u), sqlc.embed(o)
FROM users u
JOIN orders o ON o.user_id = u.id
WHERE u.id = $1;

-- name: ListUnshippedOrders :many
SELECT id FROM orders WHERE shipped_at IS NULL;

-- name: ListUsersPage :many
SELECT * FROM users ORDER BY id LIMIT $1;

-- name: ListUsersByNameSorted :many
SELECT * FROM users WHERE name = $1 ORDER BY id;

-- name: ListOrdersByStatus :many
SELECT * FROM orders WHERE status = $1;

-- name: ListOrdersByNote :many
SELECT * FROM orders WHERE note = $1;

-- name: ListUsersWithNote :many
SELECT * FROM users u
WHERE u.id = $1 AND EXISTS (SELECT 1 FROM orders o WHERE o.note = $2);
