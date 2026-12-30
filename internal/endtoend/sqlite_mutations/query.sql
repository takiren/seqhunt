-- name: CreateUser :one
INSERT INTO users (name) VALUES (?) RETURNING *;

-- name: CountName :exec
INSERT INTO names (name) VALUES (?)
ON CONFLICT (name) DO UPDATE SET uses = uses + 1;

-- name: CopyNames :exec
INSERT INTO names (name) SELECT name FROM users WHERE id > ?;

-- name: RenameUser :exec
UPDATE users SET name = ? WHERE id = ?;

-- name: RenameUsersByName :execrows
UPDATE users SET name = sqlc.arg(new_name) WHERE name = sqlc.arg(old_name);

-- name: DeleteUser :exec
DELETE FROM users WHERE id = ?;

-- name: DeleteUsersByName :exec
DELETE FROM users WHERE name = ?;

-- name: DeleteUsers :exec
DELETE FROM users;
