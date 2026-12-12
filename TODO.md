# TODO

## Known gaps after Phase 3

Each of these is deliberately deferred to the phase the spec assigns it to.

- [x] **CSRF tokens** for all state-changing forms. These were added in Phase 2 instead of
      Phase 10. The Phase 10 review should still re-check every new form.
- [ ] **Rate limiting** on `/login` and `/register` (Phase 10).
- [ ] **Trusted proxy handling.** `X-Real-IP` is currently trusted unconditionally. It is only
      used for logging and the session list, never for authorization. Restrict it to requests
      from Nginx when rate limiting is added (Phase 10).
- [ ] **Admin account management:** suspend and reactivate users (Phase 10). The schema,
      `authz.ManageUsers` and the session checks already enforce suspension.
- [x] **`internal/storage`** for repository files, with per-file size and type rules and a
      background job that removes orphaned files (Phase 3).
- [ ] **`internal/notify`** notifications package, WebSocket hub and origin checks using
      `WEBSOCKET_ALLOWED_ORIGINS` (Phase 7).
- [x] **Organization permissions** in `internal/authz` (Phase 2).
- [x] **Project permissions** in `internal/authz` (Phase 3).
- [ ] **Organization management for platform administrators** (Phase 10). Administrators
      currently have no special access to organizations. Like any non-member, they get 404.
- [ ] **Rate limiting for invitations** (Phase 10). Owners and administrators can currently send
      any number of invitations.
- [x] **Organization projects and project-level permissions** (Phase 3).
- [ ] **Project and repository access for platform administrators** (Phase 10). Like
      organizations, administrators currently get 404 for private projects.
- [ ] **Upload rate limits and per-user storage quotas** (Phase 10).

## Known limitations of Phase 3

- [ ] Uploading a file with an existing name overwrites it. Version history and diffs arrive
      in Phase 4, which will keep old contents instead of deleting them.
- [ ] Folder uploads keep only file names: browsers strip directory parts from multipart file
      names, so nested folders must be created first (`a/b/c` in one step) and filled one at a
      time.
- [ ] No in-browser editing, renaming or moving of files and directories, and project and
      repository names cannot be changed (that needs redirects).
- [ ] ZIP downloads must finish within the server's fixed 30-second write timeout; very large repositories
      on slow connections may be cut off. Repository size is bounded only indirectly by the
      per-upload limits.
- [ ] No public project directory or explore page: public projects are reachable by link only
      (search and discovery are Phase 9).
- [ ] Activity history records one entry per uploaded file; bulk uploads produce many entries.
- [ ] Text detection is content-based: any valid UTF-8 file is accepted as text, and only an
      allowlist of binary formats is accepted. SVG and other active formats are only ever
      served as `text/plain` attachments.
- [ ] Transferring projects between owners is not supported.

## Possible improvements (not yet in the spec)

- [ ] Invite people who don't have an account yet. The spec only asks for registered users.
- [ ] Rename organizations, with redirects from the old name.
- [ ] Transfer ownership in one step. Today, an owner promotes someone else to owner and then
      leaves.
- [ ] Public organization profiles. Organizations are currently visible to members only.
- [ ] Organization activity history (Phase 8 dashboards).
- [ ] Implicit TLS (port 465) for SMTP. Only STARTTLS is supported.

- [ ] Email verification and password reset by email (needs SMTP from Phase 2)
- [ ] Changing username and email (needs redirects for old usernames once URLs include them)
- [ ] Avatars
- [ ] Self-host Bootstrap and Highlight.js instead of using jsDelivr
- [ ] Sliding session renewal (sessions currently have a fixed absolute lifetime)

## Upcoming phases

- [x] **Phase 2:** organizations, members, roles, invitations
- [x] **Phase 3:** projects, repositories, file storage, ZIP download
- [ ] **Phase 4:** file version history and diff viewer (waiting for approval)
- [ ] **Phase 5:** snapshots, pull requests, reviews, inline comments, merge
- [ ] **Phase 6:** issues, labels, milestones
- [ ] **Phase 7:** notifications, WebSockets, email preferences
- [ ] **Phase 8:** dashboards and activity feeds
- [ ] **Phase 9:** global search and UI polish
- [ ] **Phase 10:** administration and security review
- [ ] **Phase 11:** full test suite and production deployment
