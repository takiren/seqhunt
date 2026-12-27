-- name: CreateUser :one
INSERT INTO users (name) VALUES ($1) RETURNING *;

-- name: RenameUser :exec
UPDATE users SET name = $2 WHERE id = $1;

-- name: RenameUsersByName :execrows
UPDATE users SET name = sqlc.arg(new_name) WHERE name = sqlc.arg(old_name);

-- name: DeleteUser :exec
DELETE FROM users WHERE id = $1;

-- name: DeleteUsersByName :exec
DELETE FROM users WHERE name = $1;
