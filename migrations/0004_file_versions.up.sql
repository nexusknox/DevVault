-- Phase 4: file version history.

-- ---------------------------------------------------------------------------
-- repository_files.version
-- The number of the file's current version. The file row keeps pointing at
-- the current contents (storage_key, size_bytes, ...), so browsing and
-- downloads need no join; every value it points at is also recorded as a
-- row in file_versions.
-- ---------------------------------------------------------------------------
ALTER TABLE repository_files
    ADD COLUMN version INTEGER NOT NULL DEFAULT 1,
    ADD CONSTRAINT repository_files_version_check CHECK (version >= 1);

-- ---------------------------------------------------------------------------
-- file_versions
-- Append-only history of a file's contents. Every upload that changes a
-- file, and every restore, adds a row with the next version number; old
-- rows are never changed, and their stored contents are kept until the
-- file itself is deleted. A restore reuses the stored contents of the
-- version it restores, so several versions may share a storage key.
-- Version numbers are unique per file; the service assigns them under the
-- repository row lock, and the unique index is the last line of defence
-- against lost updates.
-- ---------------------------------------------------------------------------
CREATE TABLE file_versions (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    file_id       BIGINT      NOT NULL REFERENCES repository_files (id) ON DELETE CASCADE,
    version       INTEGER     NOT NULL,
    storage_key   TEXT        NOT NULL,
    size_bytes    BIGINT      NOT NULL,
    content_type  TEXT        NOT NULL,
    is_text       BOOLEAN     NOT NULL,
    sha256        TEXT        NOT NULL,
    message       TEXT        NOT NULL DEFAULT '',
    restored_from INTEGER,
    author_id     BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT file_versions_version_check  CHECK (version >= 1),
    CONSTRAINT file_versions_size_check     CHECK (size_bytes >= 0),
    CONSTRAINT file_versions_sha256_check   CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT file_versions_message_check  CHECK (length(message) <= 500),
    CONSTRAINT file_versions_restored_check CHECK (restored_from IS NULL OR (restored_from >= 1 AND restored_from < version))
);

CREATE UNIQUE INDEX file_versions_file_version_key ON file_versions (file_id, version);
CREATE INDEX file_versions_storage_key_idx ON file_versions (storage_key);
CREATE INDEX file_versions_author_idx ON file_versions (author_id);

-- Files uploaded before version history existed get their current contents
-- recorded as version 1, attributed to whoever uploaded them last.
INSERT INTO file_versions (file_id, version, storage_key, size_bytes, content_type, is_text, sha256, message, author_id, created_at)
SELECT id, 1, storage_key, size_bytes, content_type, is_text, sha256, 'Initial version', updated_by, updated_at
FROM repository_files;
