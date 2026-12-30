-- name: GetUser :one
SELECT * FROM users WHERE id = $1;

-- name: ListUsersByStatus :many
SELECT * FROM users WHERE status = $1;

-- name: ListTeamUsers :many
SELECT * FROM users WHERE team_id = $1;

-- name: ListUsersByMood :many
SELECT * FROM users WHERE mood = $1;

-- name: ListRecentUsers :many
SELECT * FROM users WHERE created_at > now() - interval '1 day';

-- name: ListUsersOfTheYear :many
SELECT * FROM users WHERE created_at > now() - interval '360 days';

-- name: GetSetting :one
SELECT * FROM settings WHERE id = $1;
