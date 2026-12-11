-- Phase 2: organizations, memberships and invitations.

-- ---------------------------------------------------------------------------
-- Shared namespace
-- Users and organizations share one URL namespace (/{name}), so a name used
-- by one cannot be taken by the other, regardless of case. Each insert or
-- rename takes a transaction-scoped advisory lock on the lower-cased name
-- before checking the other table, so two concurrent transactions cannot
-- both claim the same name.
-- ---------------------------------------------------------------------------
CREATE FUNCTION check_namespace_available() RETURNS trigger AS $$
DECLARE
    name TEXT;
    taken BOOLEAN;
BEGIN
    IF TG_TABLE_NAME = 'users' THEN
        name := NEW.username;
    ELSE
        name := NEW.slug;
    END IF;

    PERFORM pg_advisory_xact_lock(727270003, hashtext(lower(name)));

    IF TG_TABLE_NAME = 'users' THEN
        SELECT EXISTS (SELECT 1 FROM organizations WHERE lower(slug) = lower(name)) INTO taken;
    ELSE
        SELECT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower(name)) INTO taken;
    END IF;

    IF taken THEN
        RAISE EXCEPTION 'name "%" is already taken', name
            USING ERRCODE = 'unique_violation', CONSTRAINT = 'namespace_taken';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ---------------------------------------------------------------------------
-- organizations
-- slug is the organization's URL name and follows the username rules.
-- The logo file lives in file storage; only its storage key is kept here.
-- ---------------------------------------------------------------------------
CREATE TABLE organizations (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    slug              TEXT        NOT NULL,
    display_name      TEXT        NOT NULL,
    description       TEXT        NOT NULL DEFAULT '',
    website           TEXT        NOT NULL DEFAULT '',
    logo_key          TEXT,
    logo_content_type TEXT,
    created_by        BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT organizations_slug_check        CHECK (slug ~ '^[A-Za-z0-9]([A-Za-z0-9]|-(?=[A-Za-z0-9])){2,38}$'),
    CONSTRAINT organizations_display_name_check CHECK (length(btrim(display_name)) BETWEEN 1 AND 100),
    CONSTRAINT organizations_description_check CHECK (length(description) <= 500),
    CONSTRAINT organizations_website_check     CHECK (website = '' OR (website ~ '^https?://' AND length(website) <= 255)),
    CONSTRAINT organizations_logo_check        CHECK ((logo_key IS NULL) = (logo_content_type IS NULL)),
    CONSTRAINT organizations_logo_type_check   CHECK (logo_content_type IN ('image/png', 'image/jpeg', 'image/gif'))
);

CREATE UNIQUE INDEX organizations_slug_key ON organizations (lower(slug));
CREATE INDEX organizations_created_by_idx ON organizations (created_by);

CREATE TRIGGER organizations_set_updated_at
    BEFORE UPDATE ON organizations
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER organizations_namespace
    BEFORE INSERT OR UPDATE OF slug ON organizations
    FOR EACH ROW EXECUTE FUNCTION check_namespace_available();

CREATE TRIGGER users_namespace
    BEFORE INSERT OR UPDATE OF username ON users
    FOR EACH ROW EXECUTE FUNCTION check_namespace_available();

-- ---------------------------------------------------------------------------
-- organization_members
-- One row per (organization, user). The "at least one owner" rule is
-- enforced by the service layer while holding a row lock on the
-- organization.
-- ---------------------------------------------------------------------------
CREATE TABLE organization_members (
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id         BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role            TEXT        NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),

    PRIMARY KEY (organization_id, user_id),
    CONSTRAINT organization_members_role_check CHECK (role IN ('owner', 'admin', 'member'))
);

CREATE INDEX organization_members_user_id_idx ON organization_members (user_id);
CREATE INDEX organization_members_owners_idx ON organization_members (organization_id) WHERE role = 'owner';

CREATE TRIGGER organization_members_set_updated_at
    BEFORE UPDATE ON organization_members
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- ---------------------------------------------------------------------------
-- organization_invitations
-- Invitations are addressed to a registered user. Only the SHA-256 hash of
-- the invitation token is stored. A user can have at most one pending
-- invitation per organization; closed invitations are kept as history.
-- ---------------------------------------------------------------------------
CREATE TABLE organization_invitations (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    invitee_id      BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    inviter_id      BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    email           TEXT        NOT NULL,
    role            TEXT        NOT NULL,
    token_hash      BYTEA       NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'pending',
    expires_at      TIMESTAMPTZ NOT NULL,
    closed_at       TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT organization_invitations_role_check   CHECK (role IN ('owner', 'admin', 'member')),
    CONSTRAINT organization_invitations_status_check CHECK (status IN ('pending', 'accepted', 'declined', 'cancelled', 'expired')),
    CONSTRAINT organization_invitations_closed_check CHECK ((status = 'pending') = (closed_at IS NULL)),
    CONSTRAINT organization_invitations_token_len    CHECK (octet_length(token_hash) = 32),
    CONSTRAINT organization_invitations_expiry_check CHECK (expires_at > created_at)
);

CREATE UNIQUE INDEX organization_invitations_token_hash_key ON organization_invitations (token_hash);
CREATE UNIQUE INDEX organization_invitations_pending_key
    ON organization_invitations (organization_id, invitee_id) WHERE status = 'pending';
CREATE INDEX organization_invitations_invitee_idx ON organization_invitations (invitee_id, status);
CREATE INDEX organization_invitations_inviter_idx ON organization_invitations (inviter_id);
CREATE INDEX organization_invitations_pending_expiry_idx
    ON organization_invitations (expires_at) WHERE status = 'pending';

CREATE TRIGGER organization_invitations_set_updated_at
    BEFORE UPDATE ON organization_invitations
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
