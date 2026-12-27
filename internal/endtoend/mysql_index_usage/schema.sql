CREATE TABLE users (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    email VARCHAR(255) NOT NULL UNIQUE,
    name VARCHAR(255) NOT NULL,
    bio TEXT NOT NULL,
    plan ENUM('free', 'pro') NOT NULL,
    age TINYINT UNSIGNED NOT NULL,
    born DATE,
    token BINARY(16) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    KEY users_plan_idx (plan),
    KEY users_age_idx (age),
    KEY users_born_idx (born),
    KEY users_created_at_idx (created_at),
    UNIQUE KEY users_token_key (token),
    FULLTEXT KEY users_bio_idx (bio)
) COMMENT = '利用者 (users)';
CREATE INDEX users_lower_name_idx ON users ((lower(name)));

CREATE TABLE orders (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    user_id BIGINT NOT NULL,
    status VARCHAR(20) NOT NULL,
    note VARCHAR(255) NOT NULL,
    KEY orders_user_id_status_idx (user_id, status),
    CONSTRAINT orders_user_id_fk FOREIGN KEY (user_id) REFERENCES users (id)
);

-- The key is too long to grow, and MyISAM knows how many rows it has.
CREATE TABLE links (
    url VARCHAR(768) NOT NULL,
    title VARCHAR(255) NOT NULL,
    UNIQUE KEY links_url_key (url)
) CHARACTER SET utf8mb4;
CREATE TABLE logs (
    id INT NOT NULL PRIMARY KEY,
    line VARCHAR(255) NOT NULL
) ENGINE = MyISAM;

CREATE VIEW user_orders AS
SELECT o.user_id, COUNT(*) AS total FROM orders o GROUP BY o.user_id;
