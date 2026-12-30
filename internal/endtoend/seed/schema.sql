CREATE TYPE mood AS ENUM ('happy', 'sad');
CREATE DOMAIN percentage AS numeric(5, 2);

-- A migration that fills a table, which has to keep its rows.
CREATE TABLE roles (code TEXT PRIMARY KEY, label TEXT);
INSERT INTO roles VALUES ('admin', 'tab	and \backslash'), ('guest', NULL);

CREATE TABLE teams (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id BIGINT NOT NULL,
    parent_id BIGINT REFERENCES teams (id)
);

CREATE TABLE users (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    team_id BIGINT NOT NULL REFERENCES teams (id),
    role TEXT NOT NULL REFERENCES roles (code),
    email VARCHAR(100) NOT NULL,
    email_length INT GENERATED ALWAYS AS (length(email)) STORED,
    status VARCHAR(20) NOT NULL,
    age SMALLINT,
    mood mood NOT NULL,
    discount percentage NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_idx ON users (lower(email));
CREATE INDEX users_status_idx ON users (status);
CREATE INDEX users_team_idx ON users (team_id);
CREATE INDEX users_created_at_idx ON users (created_at);
ALTER TABLE teams ADD FOREIGN KEY (owner_id) REFERENCES users (id);

CREATE TABLE profiles (
    user_id BIGINT PRIMARY KEY REFERENCES users (id),
    country CHAR(2) NOT NULL,
    data JSONB NOT NULL,
    tags TEXT[] NOT NULL,
    token UUID NOT NULL UNIQUE,
    secret BYTEA,
    address INET
);

CREATE TABLE memberships (
    user_id BIGINT NOT NULL REFERENCES users (id),
    team_id BIGINT NOT NULL REFERENCES teams (id),
    PRIMARY KEY (user_id, team_id)
);

-- What seqhunt cannot satisfy, but must survive.
CREATE TABLE events (
    id BIGINT PRIMARY KEY,
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,
    shape POLYGON
);
CREATE TABLE bookings (
    room INT4RANGE NOT NULL,
    during TSTZRANGE NOT NULL,
    EXCLUDE USING gist (during WITH &&)
);

-- Only current prices and open accounts have to be unique.
CREATE TABLE prices (
    id BIGINT PRIMARY KEY,
    is_current BOOLEAN NOT NULL
);
CREATE UNIQUE INDEX prices_current_idx ON prices (is_current) WHERE is_current;
CREATE TABLE accounts (
    id BIGINT PRIMARY KEY,
    email TEXT NOT NULL,
    balance BIGINT NOT NULL,
    deleted_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX accounts_email_idx ON accounts (lower(email)) INCLUDE (balance) WHERE deleted_at IS NULL;

CREATE TABLE slugs (
    title TEXT NOT NULL,
    slug TEXT GENERATED ALWAYS AS (lower(title)) STORED UNIQUE
);

-- The rows of a child table look like rows of its parent.
CREATE TABLE animals (name TEXT NOT NULL);
CREATE TABLE cats () INHERITS (animals);
INSERT INTO cats VALUES ('Tama'), ('Mike');

CREATE TABLE logs (at DATE NOT NULL, note TEXT) PARTITION BY RANGE (at);
CREATE TABLE logs_1999 PARTITION OF logs FOR VALUES FROM ('1999-01-01') TO ('2000-01-01');

-- Too small for an index to be worth it.
CREATE TABLE settings (id INT PRIMARY KEY, value TEXT NOT NULL);
