-- name: GetUser :one
SELECT * FROM users WHERE id = ?;

-- name: GetUserByEmailOrID :many
SELECT * FROM users WHERE email = sqlc.arg(email) OR id = sqlc.arg(id);

-- name: GetUserByLowerName :many
SELECT * FROM users WHERE lower(name) = lower(?);

-- name: ListUsersByIDs :many
SELECT * FROM users WHERE id IN (sqlc.slice(ids));

-- name: ListUserOrders :many
SELECT sqlc.embed(u), sqlc.embed(o)
FROM users u
JOIN orders o ON o.user_id = u.id
WHERE u.id = ?;

-- name: ListUnshippedOrders :many
SELECT id FROM orders WHERE shipped_at IS NULL;

-- name: ListUsersPage :many
SELECT * FROM users ORDER BY id LIMIT ? OFFSET ?;

-- name: ListUsers :many
SELECT * FROM users ORDER BY id;

-- name: ListUsersByNamePage :many
SELECT * FROM users WHERE name = ? ORDER BY id LIMIT ?;

-- name: ListOrderUserIDsByStatus :many
SELECT user_id FROM orders WHERE status = ?;

-- name: ListOrdersByNote :many
SELECT * FROM orders WHERE note = ?;

-- name: ListUsersWithNote :many
SELECT * FROM users x
WHERE x.id = ? AND EXISTS (SELECT 1 FROM orders x WHERE x.note = ?);

-- name: ListOrdersNamedAfterUsers :many
SELECT o.id FROM orders o JOIN users u ON u.name = o.note WHERE o.id = ?;

-- name: GetSetting :one
SELECT value FROM settings WHERE key = ?;

-- name: SearchDocuments :many
SELECT title FROM documents WHERE title MATCH ?;

-- name: ListOrderTree :many
WITH RECURSIVE tree (id) AS (
    SELECT users.id FROM users WHERE users.id = ?
    UNION ALL
    SELECT orders.id FROM orders JOIN tree ON orders.user_id = tree.id
)
SELECT id FROM tree;
