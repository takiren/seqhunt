-- name: CreateUser :execlastid
INSERT INTO users (email, name) VALUES (?, ?);

-- name: UpsertUser :exec
INSERT INTO users (email, name) VALUES (?, ?) ON DUPLICATE KEY UPDATE name = ?;

-- name: ReplaceUser :exec
REPLACE INTO users (id, email, name) VALUES (?, ?, ?);

-- name: CopyOrders :exec
INSERT INTO orders (user_id, note) SELECT o.user_id, o.note FROM orders o WHERE o.note = ?;

-- name: CopyOrder :exec
INSERT INTO orders (user_id, note) SELECT o.user_id, o.note FROM orders o WHERE o.id = ?;

-- name: RenameUser :exec
UPDATE users SET name = ? WHERE id = ?;

-- name: RenameUsersByName :execrows
UPDATE users SET name = sqlc.arg(new_name) WHERE name = sqlc.arg(old_name);

-- name: RenameFirstUsers :exec
UPDATE users SET name = ? ORDER BY id LIMIT ?;

-- name: RenameUserOfNote :exec
UPDATE users SET name = ? WHERE id = (SELECT o.user_id FROM orders o WHERE o.note = ? LIMIT 1);

-- name: NameUsersByNote :exec
UPDATE users u JOIN orders o ON o.user_id = u.id SET u.name = o.note WHERE o.id = ?;

-- name: DeleteUser :exec
DELETE FROM users WHERE id = ?;

-- name: DeleteUsersByName :exec
DELETE FROM users WHERE name = ?;

-- name: DeleteAllUsers :exec
DELETE FROM users;

-- name: DeleteUsersWithNote :exec
DELETE u FROM users u JOIN orders o ON o.user_id = u.id WHERE o.note = ?;

-- name: DeleteUsersOfOrders :exec
DELETE FROM users WHERE id IN (SELECT o.user_id FROM orders o WHERE o.note = ?);

-- name: DeleteUserOfOrder :exec
DELETE FROM users WHERE id IN (SELECT o.user_id FROM orders o WHERE o.id = ?);
