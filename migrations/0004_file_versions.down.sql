-- Rolling back drops the version history. Stored contents of old versions
-- are no longer referenced afterwards and are removed by the orphaned file
-- cleanup job.
DROP TABLE IF EXISTS file_versions;
ALTER TABLE repository_files DROP CONSTRAINT IF EXISTS repository_files_version_check;
ALTER TABLE repository_files DROP COLUMN IF EXISTS version;
