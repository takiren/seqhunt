CREATE TABLE users (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL
);

CREATE TABLE names (
    name TEXT PRIMARY KEY,
    uses INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;

-- What a trigger does is not part of a query.
CREATE TRIGGER users_rename AFTER UPDATE OF name ON users BEGIN
    UPDATE names SET uses = uses + 1 WHERE uses > 0;
END;
