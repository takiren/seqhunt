CREATE TABLE users (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    deleted_at TIMESTAMPTZ
);
CREATE INDEX users_lower_name_idx ON users (lower(name));

CREATE TABLE orders (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users (id),
    status TEXT NOT NULL,
    note TEXT NOT NULL,
    shipped_at TIMESTAMPTZ
);
CREATE INDEX orders_user_id_status_idx ON orders (user_id, status);
CREATE INDEX orders_unshipped_idx ON orders (id) WHERE shipped_at IS NULL;
