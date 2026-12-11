# TODO

## Known gaps after Phase 2

Each of these is deliberately deferred to the phase the spec assigns it to.

- [x] **CSRF tokens** for all state-changing forms. These were added in Phase 2 instead of
      Phase 10. The Phase 10 review should still re-check every new form.
- [ ] **Rate limiting** on `/login` and `/register` (Phase 10).
- [ ] **Trusted proxy handling.** `X-Real-IP` is currently trusted unconditionally. It is only
      used for logging and the session list, never for authorization. Restrict it to requests
      from Nginx when rate limiting is added (Phase 10).
- [ ] **Admin account management:** suspend and reactivate users (Phase 10). The schema,
      `authz.ManageUsers` and the session checks already enforce suspension.
- [ ] **`internal/storage`**: it exists now, but only for organization logos. Phase 3 adds
      source files, per-file size and type rules, and cleanup of orphaned files, such as a file
      left behind if the process crashes between storing a logo and committing the database
      change.
- [ ] **`internal/notify`** notifications package, WebSocket hub and origin checks using
      `WEBSOCKET_ALLOWED_ORIGINS` (Phase 7).
- [x] **Organization permissions** in `internal/authz` (Phase 2).
- [ ] **Project permissions** in `internal/authz` (Phase 3).
- [ ] **Organization management for platform administrators** (Phase 10). Administrators
      currently have no special access to organizations. Like any non-member, they get 404.
- [ ] **Rate limiting for invitations** (Phase 10). Owners and administrators can currently send
      any number of invitations.
- [ ] **Organization projects and project-level permissions** (Phase 3).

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
- [ ] **Phase 3:** projects, repositories, file storage, ZIP download
- [ ] **Phase 4:** file version history and diff viewer
- [ ] **Phase 5:** snapshots, pull requests, reviews, inline comments, merge
- [ ] **Phase 6:** issues, labels, milestones
- [ ] **Phase 7:** notifications, WebSockets, email preferences
- [ ] **Phase 8:** dashboards and activity feeds
- [ ] **Phase 9:** global search and UI polish
- [ ] **Phase 10:** administration and security review
- [ ] **Phase 11:** full test suite and production deployment
