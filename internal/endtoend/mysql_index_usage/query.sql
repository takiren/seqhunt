-- name: GetUser :one
SELECT * FROM users WHERE id = ?;

-- name: GetUserByEmailOrID :many
SELECT * FROM users WHERE email = sqlc.arg(email) OR id = sqlc.arg(id);

-- name: GetUserByLowerName :many
SELECT * FROM users WHERE lower(name) = lower(?);

-- name: ListUserOrders :many
SELECT sqlc.embed(u), sqlc.embed(o)
FROM users u
JOIN orders o ON o.user_id = u.id
WHERE u.id = ?;

-- name: ListUsersPage :many
SELECT * FROM users ORDER BY id LIMIT ? OFFSET ?;

-- name: ListUsersByNameSorted :many
SELECT * FROM users WHERE name = ? ORDER BY id;

-- name: ListOrdersByStatus :many
SELECT id FROM orders WHERE status = ?;

-- name: ListOrdersByNote :many
SELECT * FROM orders WHERE note = ?;

-- name: ListUsersWithNote :many
SELECT * FROM users u
WHERE u.id = ? AND EXISTS (SELECT 1 FROM orders o WHERE o.note = ?);

-- name: JoinWithNote :many
SELECT u.id, o.id FROM users u JOIN orders o WHERE u.id = ? AND o.note = ?;

-- name: JoinAll :many
SELECT u.name, o.note FROM users u JOIN orders o ON o.user_id = u.id;

-- name: ListUsersByIDs :many
SELECT * FROM users WHERE id IN (sqlc.slice(ids));

-- name: ListUsersByPlan :many
SELECT * FROM users WHERE plan = ?;

-- name: ListUsersByAge :many
SELECT * FROM users WHERE age >= ? AND age < ?;

-- name: ListUsersBornBetween :many
SELECT * FROM users WHERE born BETWEEN ? AND ?;

-- name: ListNewUsers :many
SELECT * FROM users WHERE created_at > DATE_SUB(?, INTERVAL ? DAY) ORDER BY created_at DESC LIMIT ?;

-- name: GetUserByToken :one
SELECT * FROM users WHERE token = UUID_TO_BIN(?);

-- name: SearchUsers :many
SELECT * FROM users WHERE MATCH (bio) AGAINST (?);

-- name: ListUsersContaining :many
SELECT * FROM users WHERE email LIKE CONCAT('%', ?, '%');

-- name: ListUsersByOptionalEmail :many
SELECT * FROM users WHERE (sqlc.narg(email) IS NULL OR email = sqlc.narg(email));

-- name: ListUsersWithQuestion :many
SELECT * FROM users WHERE name <> 'who? it''s me' /* why? */ AND id = ?;

-- name: MaxUserID :one
SELECT MAX(id) FROM users;

-- name: CountOrders :one
SELECT COUNT(*) FROM orders WHERE user_id = ?;

-- name: GetUserOfNote :one
SELECT * FROM users WHERE id = (SELECT o.user_id FROM orders o WHERE o.note = ? LIMIT 1);

-- name: GetUserOfOrder :one
SELECT * FROM users WHERE id = (SELECT o.user_id FROM orders o WHERE o.id = ?);

-- name: ListUsersNamedLikeNote :many
SELECT * FROM users WHERE email = ? OR name = (SELECT o.note FROM orders o WHERE o.id = ?);

-- name: GetLastOrder :one
SELECT o.* FROM orders o
JOIN (SELECT MAX(m.id) AS id FROM orders m WHERE m.user_id = ?) last ON last.id = o.id;

-- name: ListIDs :many
SELECT u.id FROM users u WHERE u.id = ? UNION SELECT o.id FROM orders o WHERE o.note = ?;

-- name: ListBusyUsers :many
WITH busy AS (SELECT user_id, COUNT(*) AS total FROM orders WHERE user_id > ? GROUP BY user_id)
SELECT u.id, busy.total FROM busy JOIN users u ON u.id = busy.user_id;

-- name: CountUserOrders :many
SELECT u.id, COUNT(o.id) FROM users u LEFT JOIN orders o ON o.user_id = u.id WHERE u.id = ? GROUP BY u.id;

-- name: GetUserTotal :one
SELECT total FROM user_orders WHERE user_id = ?;

-- name: GetLink :one
SELECT * FROM links WHERE url = ?;

-- name: GetLog :one
SELECT * FROM logs WHERE id = ?;

-- name: ListLogs :many
SELECT * FROM logs WHERE line = ?;
