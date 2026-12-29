CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    email TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    deleted_at TEXT
);
CREATE INDEX users_lower_name_idx ON users (lower(name));

CREATE TABLE orders (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users (id),
    status TEXT NOT NULL,
    note TEXT NOT NULL,
    shipped_at TEXT
);
CREATE INDEX orders_user_id_status_idx ON orders (user_id, status);
CREATE INDEX orders_unshipped_idx ON orders (id) WHERE shipped_at IS NULL;

CREATE TABLE settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
) WITHOUT ROWID;

CREATE VIRTUAL TABLE documents USING fts5(title, body);
