-- Phase 3: projects, project members, activity history, repositories and
-- their directories and files.

-- ---------------------------------------------------------------------------
-- projects
-- A project belongs to exactly one owner: a user (personal project) or an
-- organization. Names are unique per owner, regardless of case. Owners
-- cannot be deleted while they still own projects (ON DELETE RESTRICT),
-- because deleting a project must also remove its files from storage.
-- ---------------------------------------------------------------------------
CREATE TABLE projects (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_user_id BIGINT      REFERENCES users (id) ON DELETE RESTRICT,
    owner_org_id  BIGINT      REFERENCES organizations (id) ON DELETE RESTRICT,
    name          TEXT        NOT NULL,
    description   TEXT        NOT NULL DEFAULT '',
    visibility    TEXT        NOT NULL DEFAULT 'private',
    archived_at   TIMESTAMPTZ,
    created_by    BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT projects_owner_check       CHECK ((owner_user_id IS NULL) <> (owner_org_id IS NULL)),
    CONSTRAINT projects_name_check        CHECK (name ~ '^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,99}$'),
    CONSTRAINT projects_description_check CHECK (length(description) <= 1000),
    CONSTRAINT projects_visibility_check  CHECK (visibility IN ('private', 'public'))
);

CREATE UNIQUE INDEX projects_user_name_key ON projects (owner_user_id, lower(name)) WHERE owner_user_id IS NOT NULL;
CREATE UNIQUE INDEX projects_org_name_key ON projects (owner_org_id, lower(name)) WHERE owner_org_id IS NOT NULL;
CREATE INDEX projects_created_by_idx ON projects (created_by);

CREATE TRIGGER projects_set_updated_at
    BEFORE UPDATE ON projects
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- ---------------------------------------------------------------------------
-- project_members
-- Explicit project roles. Owners of personal projects and owners and
-- administrators of the owning organization have implicit access and are
-- not stored here.
-- ---------------------------------------------------------------------------
CREATE TABLE project_members (
    project_id BIGINT      NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role       TEXT        NOT NULL,
    added_by   BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    PRIMARY KEY (project_id, user_id),
    CONSTRAINT project_members_role_check CHECK (role IN ('admin', 'write', 'read'))
);

CREATE INDEX project_members_user_id_idx ON project_members (user_id);

CREATE TRIGGER project_members_set_updated_at
    BEFORE UPDATE ON project_members
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- ---------------------------------------------------------------------------
-- project_activity
-- Append-only history of changes to a project and its repositories.
-- ---------------------------------------------------------------------------
CREATE TABLE project_activity (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id BIGINT      NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    actor_id   BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    action     TEXT        NOT NULL,
    target     TEXT        NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT project_activity_action_check CHECK (action ~ '^[a-z_]+\.[a-z_]+$'),
    CONSTRAINT project_activity_target_check CHECK (length(target) <= 1100)
);

CREATE INDEX project_activity_project_idx ON project_activity (project_id, created_at DESC, id DESC);
CREATE INDEX project_activity_actor_idx ON project_activity (actor_id);

-- ---------------------------------------------------------------------------
-- repositories
-- A project contains any number of repositories. A repository is publicly
-- visible only when both it and its project are public.
-- ---------------------------------------------------------------------------
CREATE TABLE repositories (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id  BIGINT      NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name        TEXT        NOT NULL,
    description TEXT        NOT NULL DEFAULT '',
    visibility  TEXT        NOT NULL DEFAULT 'private',
    archived_at TIMESTAMPTZ,
    created_by  BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT repositories_name_check        CHECK (name ~ '^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,99}$'),
    CONSTRAINT repositories_description_check CHECK (length(description) <= 1000),
    CONSTRAINT repositories_visibility_check  CHECK (visibility IN ('private', 'public'))
);

CREATE UNIQUE INDEX repositories_project_name_key ON repositories (project_id, lower(name));

CREATE TRIGGER repositories_set_updated_at
    BEFORE UPDATE ON repositories
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- ---------------------------------------------------------------------------
-- repository_directories
-- path is the full slash-separated path from the repository root, e.g.
-- "src/util". The root directory has no row; top-level entries have a NULL
-- parent. Deleting a directory cascades to everything below it. Paths are
-- unique per repository regardless of case, so a download unpacks cleanly
-- on case-insensitive filesystems. The service also keeps file and
-- directory paths from colliding, under a lock on the repository row.
-- ---------------------------------------------------------------------------
CREATE TABLE repository_directories (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    repository_id BIGINT      NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    parent_id     BIGINT      REFERENCES repository_directories (id) ON DELETE CASCADE,
    name          TEXT        NOT NULL,
    path          TEXT        NOT NULL,
    created_by    BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT repository_directories_name_check CHECK (length(name) BETWEEN 1 AND 255 AND name NOT IN ('.', '..') AND strpos(name, '/') = 0),
    CONSTRAINT repository_directories_path_check CHECK (length(path) BETWEEN 1 AND 1024 AND left(path, 1) <> '/' AND right(path, 1) <> '/')
);

CREATE UNIQUE INDEX repository_directories_path_key ON repository_directories (repository_id, lower(path));
CREATE INDEX repository_directories_parent_idx ON repository_directories (parent_id);

CREATE TRIGGER repository_directories_set_updated_at
    BEFORE UPDATE ON repository_directories
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- ---------------------------------------------------------------------------
-- repository_files
-- File contents live in file storage under storage_key; only metadata is
-- kept here. Files at the repository root have a NULL directory.
-- ---------------------------------------------------------------------------
CREATE TABLE repository_files (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    repository_id BIGINT      NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    directory_id  BIGINT      REFERENCES repository_directories (id) ON DELETE CASCADE,
    name          TEXT        NOT NULL,
    path          TEXT        NOT NULL,
    storage_key   TEXT        NOT NULL,
    size_bytes    BIGINT      NOT NULL,
    content_type  TEXT        NOT NULL,
    is_text       BOOLEAN     NOT NULL,
    sha256        TEXT        NOT NULL,
    created_by    BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    updated_by    BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT repository_files_name_check   CHECK (length(name) BETWEEN 1 AND 255 AND name NOT IN ('.', '..') AND strpos(name, '/') = 0),
    CONSTRAINT repository_files_path_check   CHECK (length(path) BETWEEN 1 AND 1024 AND left(path, 1) <> '/' AND right(path, 1) <> '/'),
    CONSTRAINT repository_files_size_check   CHECK (size_bytes >= 0),
    CONSTRAINT repository_files_sha256_check CHECK (sha256 ~ '^[0-9a-f]{64}$')
);

CREATE UNIQUE INDEX repository_files_path_key ON repository_files (repository_id, lower(path));
CREATE UNIQUE INDEX repository_files_storage_key_key ON repository_files (storage_key);
CREATE INDEX repository_files_directory_idx ON repository_files (directory_id);

CREATE TRIGGER repository_files_set_updated_at
    BEFORE UPDATE ON repository_files
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
