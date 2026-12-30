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

-- name: ListTeamMembers :many
SELECT u.email FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.team_id = $1;

-- name: ListClosedAccounts :many
SELECT * FROM accounts WHERE deleted_at IS NOT NULL;

-- name: UpsertAccount :exec
INSERT INTO accounts (id, email, balance) VALUES ($1, $2, $3)
ON CONFLICT (lower(email)) WHERE deleted_at IS NULL DO UPDATE SET balance = excluded.balance;

-- name: ListOpenAccounts :many
SELECT id FROM accounts WHERE deleted_at IS NULL;
