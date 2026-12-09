# TODO

## Known gaps after Phase 1

Each of these is deliberately deferred to the phase the spec assigns it to.

- [ ] **CSRF tokens** for all state-changing forms (Phase 10). Until then, `SameSite=Lax` session
      cookies stop cross-site POSTs in modern browsers, but explicit tokens are still required.
- [ ] **Rate limiting** on `/login` and `/register` (Phase 10).
- [ ] **Trusted proxy handling.** `X-Real-IP` is currently trusted unconditionally. It is only
      used for logging and the session list, never for authorization. Restrict it to requests
      from Nginx when rate limiting is added (Phase 10).
- [ ] **Admin account management:** suspend and reactivate users (Phase 10). The schema,
      `authz.ManageUsers` and the session checks already enforce suspension.
- [ ] **`internal/storage`** file storage package (Phase 3).
- [ ] **`internal/notify`** notifications package, WebSocket hub and origin checks using
      `WEBSOCKET_ALLOWED_ORIGINS` (Phase 7).
- [ ] **Organization and project permissions** in `internal/authz` (Phases 2–3).

## Possible improvements (not yet in the spec)

- [ ] Email verification and password reset by email (needs SMTP from Phase 2)
- [ ] Changing username and email (needs redirects for old usernames once URLs include them)
- [ ] Avatars
- [ ] Self-host Bootstrap and Highlight.js instead of using jsDelivr
- [ ] Sliding session renewal (sessions currently have a fixed absolute lifetime)

## Upcoming phases

- [ ] **Phase 2:** organizations, members, roles, invitations
- [ ] **Phase 3:** projects, repositories, file storage, ZIP download
- [ ] **Phase 4:** file version history and diff viewer
- [ ] **Phase 5:** snapshots, pull requests, reviews, inline comments, merge
- [ ] **Phase 6:** issues, labels, milestones
- [ ] **Phase 7:** notifications, WebSockets, email preferences
- [ ] **Phase 8:** dashboards and activity feeds
- [ ] **Phase 9:** global search and UI polish
- [ ] **Phase 10:** administration and security review
- [ ] **Phase 11:** full test suite and production deployment
