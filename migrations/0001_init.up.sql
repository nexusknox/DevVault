-- Phase 1: users and sessions.

-- Keeps updated_at current on every UPDATE.
CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ---------------------------------------------------------------------------
-- users
-- role is the platform-wide role. Organization and project roles are
-- stored separately from Phase 2 onwards.
-- ---------------------------------------------------------------------------
CREATE TABLE users (
    id                  BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username            TEXT        NOT NULL,
    email               TEXT        NOT NULL,
    full_name           TEXT        NOT NULL DEFAULT '',
    bio                 TEXT        NOT NULL DEFAULT '',
    password_hash       TEXT        NOT NULL,
    role                TEXT        NOT NULL DEFAULT 'user',
    status              TEXT        NOT NULL DEFAULT 'active',
    last_login_at       TIMESTAMPTZ,
    password_changed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT users_role_check     CHECK (role IN ('user', 'admin')),
    CONSTRAINT users_status_check   CHECK (status IN ('active', 'suspended')),
    CONSTRAINT users_username_check CHECK (username ~ '^[A-Za-z0-9]([A-Za-z0-9]|-(?=[A-Za-z0-9])){2,38}$'),
    CONSTRAINT users_email_check    CHECK (email = lower(email) AND length(email) BETWEEN 3 AND 254),
    CONSTRAINT users_name_check     CHECK (length(full_name) <= 100),
    CONSTRAINT users_bio_check      CHECK (length(bio) <= 500)
);

-- Usernames keep the case the user chose for display but are unique
-- case-insensitively. Emails are stored lower-cased (enforced above).
CREATE UNIQUE INDEX users_username_key ON users (lower(username));
CREATE UNIQUE INDEX users_email_key ON users (email);
CREATE INDEX users_role_idx ON users (role);
CREATE INDEX users_created_at_idx ON users (created_at DESC);

CREATE TRIGGER users_set_updated_at
    BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- ---------------------------------------------------------------------------
-- sessions
-- Only a SHA-256 hash of the session token is stored, so a database leak
-- does not expose usable session cookies.
-- ---------------------------------------------------------------------------
CREATE TABLE sessions (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash   BYTEA       NOT NULL,
    user_id      BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    ip_address   TEXT        NOT NULL DEFAULT '',
    user_agent   TEXT        NOT NULL DEFAULT '',
    expires_at   TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT sessions_token_hash_len CHECK (octet_length(token_hash) = 32),
    CONSTRAINT sessions_expiry_check   CHECK (expires_at > created_at)
);

CREATE UNIQUE INDEX sessions_token_hash_key ON sessions (token_hash);
CREATE INDEX sessions_user_id_idx ON sessions (user_id);
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);

CREATE TRIGGER sessions_set_updated_at
    BEFORE UPDATE ON sessions
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
