DROP TABLE IF EXISTS organization_invitations;
DROP TABLE IF EXISTS organization_members;
DROP TRIGGER IF EXISTS users_namespace ON users;
DROP TABLE IF EXISTS organizations;
DROP FUNCTION IF EXISTS check_namespace_available();
