# DevVault

DevVault is a developer collaboration and code review platform: a simplified, self-contained
take on GitHub/GitLab that focuses on collaboration rather than Git hosting. Teams organize
projects and repositories, upload and version source files, open pull requests between
repository snapshots, review changes line by line, and track issues.

It is a server-rendered Go web application backed by PostgreSQL. It does not implement Git
hosting, push/pull, or a Git server.

## Status

| Phase | Scope | Status |
|-------|-------|--------|
| 1 | Project foundation and authentication | **Complete** |
| 2 | Organizations and team management | **Complete** |
| 3 | Projects and repository management | **Complete** |
| 4 | File version history and changes | **Complete** |
| 5 | Pull requests and code reviews | Not started |
| 6 | Issue tracking and project management | Not started |
| 7 | Notifications and real-time collaboration | Not started |
| 8 | Dashboards and activity feeds | Not started |
| 9 | Search and user experience | Not started |
| 10 | Administration and security | Not started |
| 11 | Testing and deployment | Not started |

See [TODO.md](TODO.md) for planned work and known gaps.

## Tech stack and dependencies

- **Go 1.25+**: the standard library (`net/http`, `database/sql`, `html/template`, `log/slog`,
  `embed`)
- **PostgreSQL 14+**
- **Bootstrap 5**, **Highlight.js 11** (file views only) and vanilla JavaScript on the
  frontend, loaded from jsDelivr with Subresource Integrity hashes.

Only three third-party Go modules are used:

| Module | Why |
|--------|-----|
| `github.com/jackc/pgx/v5` | PostgreSQL driver for `database/sql`. The standard library has no Postgres driver, and pgx is the maintained, widely used choice. Its typed errors let us map unique violations to domain errors. |
| `golang.org/x/crypto` | `bcrypt` password hashing, which the standard library does not provide. |
| `golang.org/x/text` | Unicode NFC normalization of repository paths (`unicode/norm`), so visually identical names cannot coexist. It was already an indirect dependency of pgx. |

## Project layout

```
cmd/devvault/          entry point: serve, migrate, create-admin
internal/
  config/              environment configuration (+ optional .env loader)
  logging/             slog logger setup
  database/            connection pool and migration runner
  models/              domain types and shared errors
  repository/          all SQL (parameterized queries only)
  auth/                password hashing and session tokens
  authz/               authorization policy: platform, organization and project roles
  validation/          input validation (email, password, names, URLs, repository paths)
  diff/                line diff (Myers' algorithm) and hunks for version comparisons
  service/             business logic: auth, account settings, admin, organizations,
                       projects and repositories, stored-file cleanup
  middleware/          logging, recovery, security headers, CSRF, authn/authz
  storage/             local file storage (logos, repository files) behind os.Root
  mail/                SMTP sender (net/smtp) with a logging fallback
  handlers/            thin HTTP handlers and routes
  render/              html/template rendering
  jobs/                background task scheduler
  testutil/            in-memory stores and test DB helper (tests only)
migrations/            versioned SQL migrations (embedded in the binary)
web/
  templates/           layouts/, partials/, pages/
  static/              css/, js/
```

The spec also lists a notifications package. It will be added in Phase 7, so it doesn't exist
yet as an empty placeholder.

## Architecture

The request path is **handler → service → repository → PostgreSQL**.

- **Handlers** parse forms, call one service method, then render a template or redirect. They
  contain no business rules.
- **Services** contain the business rules. Each one depends on small interfaces such as
  `UserStore` and `SessionStore` that it defines itself. This lets unit tests use in-memory
  fakes and a controllable clock.
- **Repositories** are the only code that writes SQL. They accept a `DBTX` interface, so the
  same code runs with `*sql.DB` or inside a `*sql.Tx`.
- **Authorization** lives in `internal/authz`:
  - Routes declare the permission they need, e.g. `RequirePermission(authz.AdminAccess)`.
  - `authz.Can(user, permission)` decides. Anonymous, suspended and unknown-role users hold no
    permissions.
  - Organization roles use `authz.CanOrg(role, permission)` plus two relative rules,
    `CanManageMember` and `CanGrantRole` (see below).
  - Project roles use `authz.ProjectRoleFor` (who has which role) and
    `authz.CanProject`, `CanViewProject` and `CanViewRepo` (see Phase 3 below).
  - Templates can call `can` to decide whether to show a link. That is display only: the server
    always enforces the permission.
- **Dependency injection is explicit.** `cmd/devvault/main.go` builds every component and
  passes it down. There is no global mutable state.
- **Embedded assets.** Templates, static files and migrations are embedded, so deployment is a
  single binary.

### Authentication and sessions

- **Accounts:**
  - Users register with a **username** and an **email**.
  - Usernames follow GitHub-style rules: 3–39 characters, letters, digits and single hyphens.
    They are stored with the capitalization the user chose but are unique regardless of case.
    Names that collide with routes (`settings`, `admin`, `login`, …) are reserved.
  - Emails are stored lower-cased.
  - Users log in with either their username or their email.
- **Passwords:**
  - Hashed with bcrypt (cost 12).
  - Passwords over 72 bytes are rejected rather than silently truncated.
  - A login attempt for an unknown account still runs a dummy bcrypt comparison, so timing
    doesn't reveal which accounts exist.
- **Session tokens:**
  - 32 random bytes, sent in a cookie that is `HttpOnly`, `SameSite=Lax`, `Secure` in production,
    with `Path=/`.
  - Only the SHA-256 hash of the token is stored, so a database leak does not expose usable
    sessions.
- **Expiry:**
  - Each session has an absolute lifetime (`SESSION_DURATION`).
  - An expired session is deleted when it is next used, and a background job purges the rest
    every `SESSION_CLEANUP_INTERVAL`.
  - The login page tells users when their session has expired.
- **Session fixation:**
  - Every login creates a new token on the server and discards any session cookie the browser
    sent.
  - A planted cookie value is never upgraded into a logged-in session.
- **Active sessions:**
  - The settings page lists each device: user agent, IP, sign-in time and last activity.
  - Last activity is written at most once every 5 minutes, so browsing doesn't cause a database
    write on every request.
  - Users can sign out one session or all others.
  - Revocation is restricted to the user's own sessions: another user's session ID returns 404.
- **Password change:** requires the current password and signs out every other session.
- **Suspended accounts:**
  - Suspended users cannot log in, and their existing sessions are rejected and deleted.
  - The "suspended" message only appears after a correct password, so it can't be used to probe
    which accounts exist.
- **Admins** can only be created with the `create-admin` CLI command, never through the sign-up
  form.

### Organizations (Phase 2)

- **Names.** Users and organizations share one namespace, because both will be the first
  segment of project URLs. Organization names follow the username rules and reserved list, and
  a name used by a user cannot be taken by an organization (or the reverse), regardless of case.
  This is enforced by the service, the in-memory fakes and a database trigger that takes an
  advisory lock on the lower-cased name, so concurrent sign-ups and organization creations
  cannot race. Names cannot be changed after creation; the display name can.
- **Roles and permissions:**

  | Action | Owner | Administrator | Member |
  |--------|:-----:|:-------------:|:------:|
  | View the organization, members and logo | ✓ | ✓ | ✓ |
  | Edit profile, upload/remove logo | ✓ | ✓ | |
  | Invite members, cancel invitations | ✓ | ✓ (not owner invitations) | |
  | Change roles, remove members | ✓ (anyone) | ✓ (members only; can grant up to admin) | |
  | Delete the organization | ✓ | | |
  | Leave | ✓ (unless last owner) | ✓ | ✓ |

- **Enforcement.** Every `OrgService` method resolves the user's membership first:
  - Non-members, including platform administrators, get **404**, so private organizations are
    not revealed.
  - Members whose role lacks the permission get **403**.
  - Templates only hide buttons for convenience; the service checks every action.
- **Last owner.** An organization always keeps at least one owner. Demoting, removing or leaving
  as the last owner is refused. Membership changes run in a transaction that first takes a row
  lock on the organization, so two owners demoting each other at the same moment cannot leave
  it ownerless (tested against PostgreSQL).
- **Invitations:**
  - Addressed to a **registered** user, found by username or email.
  - Each invitation has a 256-bit random token. Only its SHA-256 hash is stored.
  - The link `/invitations/{token}` is emailed to the invitee and shown once to the inviter.
  - It only works when signed in as the invitee. Anyone else gets 404.
  - Invitees also see pending invitations on their dashboard and at `/invitations`.
  - Statuses: `pending`, `accepted`, `declined`, `cancelled`, `expired`. At most one pending
    invitation per user and organization (partial unique index).
  - Invitations expire after `INVITATION_TTL` (default 7 days). Accepting or declining an
    expired one marks it expired. A background job also expires stale ones, and an expired
    invitation never blocks a new one.
  - Accepting locks the invitation row, so a link can be used only once even under concurrent
    requests. Accepting when already a member closes the invitation without changing the role.
- **Email.** With `SMTP_HOST` set, invitations are sent with `net/smtp`:
  - STARTTLS is used when offered, and credentials are only sent over TLS.
  - Without SMTP, the message is written to the log. In development the log includes the link;
    in production it does not.
  - A delivery failure never fails the invitation.
- **Logos:**
  - PNG, JPEG or GIF, at most 1 MB and 4096×4096 pixels. The type is detected from the content
    and the image header is decoded. SVG is refused because it can carry scripts.
  - Files are stored under `STORAGE_ROOT/org-logos/` with random names through an `os.Root`, so
    keys cannot escape the storage directory.
  - Logos are served only to members, with the detected content type, `nosniff` and a sandboxing
    CSP.
  - Replaced or deleted logos are removed from disk.

### Projects and repositories (Phase 3)

- **Ownership and URLs.** A project belongs to a user (personal project) or an organization.
  Its address is `/projects/{owner}/{project}`; repositories live below it at
  `/projects/{owner}/{project}/repos/{repo}`. A `/projects` prefix is used instead of
  `/{owner}/{project}` because Go's `ServeMux` rejects patterns that overlap ambiguously with
  existing routes such as `/static/` and `/orgs/{org}/...`. Project and repository names are
  1–100 letters, digits, `.`, `_` and `-` (not starting with a dot), unique per owner or project
  regardless of case, and cannot be renamed.
- **Roles.** A user's effective role is the most privileged of what grants it:

  | Granted by | Role |
  |------------|------|
  | Owning a personal project; being an owner or administrator of the owning organization | Owner |
  | Explicit project membership | Admin, Write or Read |
  | Being an ordinary member of the owning organization | Read |

  | Action | Owner | Admin | Write | Read | Visitor (public only) |
  |--------|:-----:|:-----:|:-----:|:----:|:----:|
  | View project, public repositories, files; download files and ZIPs | ✓ | ✓ | ✓ | ✓ | ✓ |
  | View private repositories, members and activity history | ✓ | ✓ | ✓ | ✓ | |
  | Upload files, create directories, delete files and directories | ✓ | ✓ | ✓ | | |
  | Create, edit, archive and delete repositories | ✓ | ✓ | | | |
  | Edit project settings and visibility, archive, manage members | ✓ | ✓ | | | |
  | Delete the project | ✓ | | | | |

  Organization projects are created by organization owners and administrators. Only
  organization members can be added to an organization project, and leaving or being removed
  from the organization also removes their project roles (in the same transaction).
- **Visibility.** Projects and repositories are `private` (default) or `public`. A repository
  is publicly visible only when both it and its project are public; making a project private
  hides all its repositories again. Public pages work for anonymous visitors. Members and
  activity history are shown to people with a project role only, because they name private
  repositories and files.
- **Enforcement.** Every `ProjectService` method resolves the user's effective role first.
  Projects and repositories the user cannot see return **404** (no IDOR or existence leaks,
  including for platform administrators); visible ones the user cannot change return **403**;
  changes to archived ones return **409**. Changes run in transactions that lock the project or
  repository row, so permission checks and path-collision checks cannot race.
- **Archiving.** An archived project or repository is read-only: no uploads, directory
  changes, new repositories or settings edits until it is unarchived. Repositories of an
  archived project cannot be deleted either.
- **Activity history.** Project and repository changes, member changes, uploads, replacements,
  restores and deletions are recorded in `project_activity` and shown 30 per page, newest first.
- **File storage.** File contents are stored under `STORAGE_ROOT/repos/{repository id}/` with
  random names (never the user's file name); PostgreSQL holds only metadata (path, size,
  detected type, SHA-256, uploader). Uploading a file whose name already exists adds a new
  version (see Phase 4). Contents are written before the database transaction and removed
  again if it fails; deleted contents are removed after it commits. A background job
  (`storage-cleanup`, every `SESSION_CLEANUP_INTERVAL`) deletes stored files older than one
  hour that no row refers to, plus abandoned temporary files, which covers crashes between the
  two steps.
- **Paths.** Every path is checked by `validation.CleanRepoPath`: it is NFC-normalized and
  must be relative, use forward slashes, have no empty, `.` or `..` segments, no control
  characters or `\ : * ? " < > |`, no Windows device names, at most 255 bytes per name, 1024
  bytes and 32 levels in total. Paths are unique per repository regardless of case, and a file
  and directory cannot share a path, so ZIP downloads unpack on every platform. Directory parts
  of uploaded file names are discarded; files go into the directory being browsed.
- **Upload limits and types.** At most `REPO_MAX_FILES_PER_UPLOAD` files of
  `REPO_MAX_FILE_SIZE` each, within the `MAX_UPLOAD_SIZE` request limit. The type is detected
  from the content: valid UTF-8 without NUL bytes is stored as text (always served as
  `text/plain`, whatever the extension); otherwise only PNG, JPEG, GIF, WebP, PDF, ZIP, gzip
  and web fonts are accepted. Executables and other binaries are refused. A whole upload is
  validated before anything is stored, and either all of its files are saved or none.
- **Safe display and download.** File views put the text in `<pre><code>` through
  `html/template`, so it is always escaped; Highlight.js only adds colour markup on the client,
  and only for files up to 256 KiB. Files over 1 MiB are not displayed. Downloads
  (`/raw/...`) are sent as attachments (images inline) with `nosniff` and a
  `default-src 'none'; sandbox` CSP, so uploaded content can never run on the site's origin.
  ZIP downloads stream every file and directory under a folder named after the repository.

### File version history (Phase 4)

DevVault keeps its own version history per file. It does not use Git.

- **Versions.** Every upload that changes a file adds a row to `file_versions` with the next
  version number, the author, the time, the size, the detected type, the SHA-256 and a change
  description. The description is optional on the upload form; without one, "Add a.txt" or
  "Update a.txt" is recorded. `repository_files` still points at the current contents, so
  browsing and downloads work as before, and its `version` column holds the current number.
  Uploading identical contents records nothing ("nothing changed").
- **Old contents are kept.** Replacing a file no longer deletes the previous contents. Each
  version keeps its own stored file until the file itself (or its directory, repository or
  project) is deleted, which removes the whole history. The orphaned-file cleanup job treats
  keys referenced by any version as in use.
- **History page** (`.../history/{path}`): version number, author, date, change description,
  size, and links to view, download or compare each version. Earlier versions open at
  `.../versions/{n}/blob/{path}` and download from `.../versions/{n}/raw/{path}`, with the same
  escaping and sandboxing as current files.
- **Comparison** (`.../compare/{path}?from=N&to=M`, by default the previous version against
  the current one; `from=0` compares with an empty file): a unified line diff with added,
  removed and unchanged lines, line numbers and 3 lines of context per hunk. The diff is
  computed by `internal/diff`, a small implementation of Myers' O(ND) algorithm (linear-space
  variant) with a cost limit, so very different inputs still finish quickly with a correct,
  if not minimal, diff. No library was added for this: the standard library has no diff
  package, and the algorithm is around 200 lines with property tests. Lines compare
  byte-for-byte; CRLF endings and a missing final newline are marked, and a change that only
  touches line endings is called out. Binary versions show "Binary file changed", and versions
  over 1 MiB or 20,000 lines show "too large to diff" without being read. All text goes through
  `html/template` and is escaped.
- **Restore** (`POST .../versions/{n}/restore/{path}`, CSRF-protected): writers, admins and
  owners can make an earlier version current again. The restore is recorded as a new version
  ("Restore version 2", or the given reason) that reuses the old stored contents. Nothing in
  the history is changed or removed. Restoring the current version, or a version whose
  contents equal the current ones, is refused. Readers and public visitors get 403, users who
  cannot see the repository get 404, and archived repositories get 409. Restores appear in the
  project activity.
- **Concurrency.** Uploads and restores run in one transaction that locks the repository row,
  so two simultaneous uploads to the same path become two consecutive versions; no update is
  lost. A unique index on `(file_id, version)` backs this up.
- **Existing data.** Migration `0004` backfills version 1 for every file uploaded before
  Phase 4, attributed to its last uploader. Rolling the migration back drops the history; the
  cleanup job then removes contents that only old versions referenced.

### CSRF protection

All state-changing forms (including login, registration and logout) carry a signed
double-submit token:

- The browser gets a random `devvault_csrf` cookie (HttpOnly, SameSite=Lax).
- Forms embed `HMAC-SHA256(APP_SECRET_KEY, cookie)` in a hidden `csrf_token` field.
- Every POST must send the token back, either in that field or in an `X-CSRF-Token` header.
- Missing or wrong tokens get a 403 "Form expired" page.

The spec schedules the security review for Phase 10. CSRF protection was added now because
Phase 2 introduces many new state-changing forms, such as invitations, role changes and
deletion.

### Migrations

`devvault migrate up|down|status` applies the numbered files in `migrations/`
(`NNNN_name.up.sql` / `NNNN_name.down.sql`):

- Each migration runs in its own transaction.
- A PostgreSQL advisory lock stops two processes from migrating at the same time.
- A SHA-256 checksum of every applied migration is recorded. Editing an applied migration is an
  error, so add a new migration instead.
- The server refuses to start while migrations are pending.

### Database schema

| Table | Purpose | Key constraints |
|-------|---------|-----------------|
| `users` | Accounts | Unique `lower(username)`, which a CHECK constraint mirrors with the validation rules. Unique `email`, stored lower-case and enforced by a CHECK. `role` ∈ user/admin. `status` ∈ active/suspended. Indexes on `role` and `created_at`. |
| `sessions` | Login sessions | Unique `token_hash` (exactly 32 bytes). FK `user_id → users` with `ON DELETE CASCADE`. Indexes on `user_id` and `expires_at`. `last_seen_at` for the active-sessions list. |

| `organizations` | Organizations | Unique `lower(slug)`, same CHECK as usernames, shared-namespace trigger. Display name 1–100, description ≤ 500, website must be http(s). Logo key and type set together, type ∈ png/jpeg/gif. `created_by → users` `ON DELETE SET NULL`. |
| `organization_members` | Memberships | PK `(organization_id, user_id)`, both FKs `ON DELETE CASCADE`. `role` ∈ owner/admin/member. Index on `user_id` and a partial index on owners. |
| `organization_invitations` | Invitations | Unique `token_hash` (32 bytes). Partial unique `(organization_id, invitee_id) WHERE status = 'pending'`. `status` CHECK, `closed_at` set exactly when not pending, `expires_at > created_at`. Invitee and org FKs cascade, inviter `SET NULL`. Indexes for invitee lookups and pending expiry. |

| `projects` | Projects | Exactly one of `owner_user_id` / `owner_org_id` (both `ON DELETE RESTRICT`, so an organization with projects cannot be deleted). Name CHECK mirrors validation; partial unique indexes on `(owner, lower(name))`. `visibility` ∈ private/public, `archived_at`, description ≤ 1000. |
| `project_members` | Explicit project roles | PK `(project_id, user_id)`, both cascade. `role` ∈ admin/write/read (owner is never stored). |
| `project_activity` | Project history | FK project cascade, actor `SET NULL`. `action` CHECK (`noun.verb`), index on `(project_id, created_at DESC, id DESC)` for paging. |
| `repositories` | Repositories | FK project cascade. Unique `(project_id, lower(name))`. `visibility`, `archived_at`. |
| `repository_directories` | Directories | FK repository cascade, `parent_id` self-FK cascade (deleting a directory removes its subtree). Unique `(repository_id, lower(path))`. CHECKs reject empty, absolute, `.`/`..` and slash-containing names. |
| `repository_files` | File metadata | FK repository and directory cascade. Unique `(repository_id, lower(path))` and unique `storage_key`. Size, detected content type, `is_text`, SHA-256 (hex CHECK), creator and last uploader. | `version` is the current version number.
| `file_versions` | File history | FK file cascade, author `SET NULL`. Unique `(file_id, version)`, version ≥ 1, SHA-256 hex CHECK, message ≤ 500, `restored_from` < `version`. Index on `storage_key` for the cleanup job. Rows are never updated. |

Every table has `created_at` and `updated_at` (`TIMESTAMPTZ`), and a trigger keeps `updated_at`
current. `users.password_changed_at` records when the password last changed.

## Getting started

### 1. Start PostgreSQL

```sh
make db-up        # docker compose: creates databases "devvault" and "devvault_test"
```

To use your own server instead:

```sql
CREATE ROLE devvault LOGIN PASSWORD 'change-me';
CREATE DATABASE devvault OWNER devvault;
CREATE DATABASE devvault_test OWNER devvault;   -- for integration tests
```

### 2. Configure

```sh
cp .env.example .env
# set APP_SECRET_KEY (openssl rand -hex 32) and the DB_* values
```

Configuration comes from environment variables:

- A `.env` file in the working directory is loaded for convenience.
- Real environment variables always take precedence over `.env`.
- If anything required is missing or invalid, the app exits and lists every problem.

| Variable | Required | Default | Notes |
|----------|----------|---------|-------|
| `APP_ENV` | | `development` | `production` enables Secure cookies, HSTS and JSON logs |
| `APP_PORT` | | `8080` | |
| `APP_BASE_URL` | | `http://localhost:8080` | Absolute URL |
| `APP_SECRET_KEY` | **yes** | | At least 32 characters |
| `LOG_LEVEL` | | `info` | debug, info, warn, error |
| `DB_HOST` / `DB_USER` / `DB_NAME` | **yes** | | |
| `DB_PORT` / `DB_PASSWORD` / `DB_SSLMODE` | | `5432` / empty / `disable` | Use `require` or `verify-full` for remote databases |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` | | `25` / `5` | |
| `SESSION_COOKIE_NAME` | | `devvault_session` | |
| `SESSION_DURATION` | | `24h` | Go duration, minimum `1m` |
| `SESSION_CLEANUP_INTERVAL` | | `1h` | |
| `INVITATION_TTL` | | `168h` | Organization invitation lifetime, 1h–720h |
| `STORAGE_ROOT` / `MAX_UPLOAD_SIZE` | | `./storage` / 10 MiB | Logos and repository files; `MAX_UPLOAD_SIZE` bounds a whole upload request |
| `REPO_MAX_FILE_SIZE` | | 5 MiB | Largest repository file; at most `MAX_UPLOAD_SIZE` |
| `REPO_MAX_FILES_PER_UPLOAD` | | `20` | Files per upload, 1–100 |
| `SMTP_HOST` / `SMTP_PORT` / `SMTP_USERNAME` / `SMTP_PASSWORD` / `SMTP_FROM` | | empty / `587` | Invitation emails. Empty host: emails are logged. `SMTP_FROM` is required when a host is set. |
| `WEBSOCKET_ALLOWED_ORIGINS` | | origin of `APP_BASE_URL` | Comma-separated origins. Used from Phase 7. |

### 3. Migrate, create an admin, run

```sh
make migrate
go run ./cmd/devvault create-admin -username admin -email admin@example.com
#   prompts for the password, or set DEVVAULT_ADMIN_PASSWORD
make run
```

Open http://localhost:8080.

| Route | Access |
|-------|--------|
| `GET /` | Public landing page |
| `GET/POST /register`, `GET/POST /login` | Guests only (signed-in users are redirected) |
| `POST /logout` | Signed in |
| `GET /dashboard` | Signed in: user dashboard |
| `GET /settings` | Signed in: profile, password and active sessions |
| `POST /settings/profile`, `POST /settings/password` | Signed in |
| `POST /settings/sessions/{id}/revoke`, `POST /settings/sessions/revoke-others` | Signed in, own sessions only |
| `GET /admin/users` | Administrators (`authz.AdminAccess`) |
| `GET /orgs`, `GET /orgs/new`, `POST /orgs` | Signed in: your organizations, create one |
| `GET /orgs/{org}`, `GET /orgs/{org}/members`, `GET /orgs/{org}/logo` | Members |
| `POST /orgs/{org}/leave` | Members (not the last owner) |
| `GET/POST /orgs/{org}/settings`, `POST /orgs/{org}/logo`, `POST /orgs/{org}/logo/delete` | Owners and administrators |
| `POST /orgs/{org}/invitations`, `POST /orgs/{org}/invitations/{id}/cancel` | Owners and administrators |
| `POST /orgs/{org}/members/{user}/role`, `POST /orgs/{org}/members/{user}/remove` | Owners; administrators for ordinary members |
| `POST /orgs/{org}/delete` | Owners (must type the name) |
| `GET /invitations`, `GET /invitations/{token}` | Signed in: your pending invitations, an emailed link (invitee only) |
| `POST /invitations/{id}/accept`, `POST /invitations/{id}/decline` | The invitee |
| `GET /projects`, `GET /projects/new`, `POST /projects` | Signed in: your projects, create one (`?owner=org` preselects an organization) |
| `GET /projects/{owner}/{project}` | Anyone for public projects; people with a project role otherwise |
| `GET /projects/{owner}/{project}/members`, `.../activity` | Project role (read or higher) |
| `GET/POST .../settings`, `POST .../archive`, `.../unarchive` | Project admins and owners |
| `POST .../members`, `.../members/{user}/role`, `.../members/{user}/remove` | Project admins and owners; members may remove themselves |
| `POST /projects/{owner}/{project}/delete` | Project owners (must type the name) |
| `GET .../repos/new`, `POST .../repos` | Project admins and owners |
| `GET .../repos/{repo}`, `.../tree/{path}`, `.../blob/{path}`, `.../raw/{path}`, `.../archive` | Anyone for public repositories of public projects; project roles otherwise |
| `POST .../repos/{repo}/upload`, `.../dirs`, `.../delete-path` | Write, admin and owner roles |
| `GET/POST .../repos/{repo}/settings`, `POST .../archive`, `.../unarchive`, `.../delete` | Project admins and owners |
| `GET /healthz` | Health check: returns 200 when the database is reachable |

## Testing

```sh
make test               # unit and HTTP tests (no database needed)
make test-integration   # also runs PostgreSQL tests against devvault_test
```

- Integration tests read `DEVVAULT_TEST_DATABASE_URL` and are skipped when it is unset.
- **They wipe that database's `public` schema.** As a safeguard, they refuse to run unless the
  database name contains `test`.

| Phase 1 requirement | Tests |
|---------------------|-------|
| Registration | `service/auth_test.go`, `handlers/handlers_test.go`, `service/auth_integration_test.go` |
| Duplicate email / username prevention (case-insensitive) | the files above plus `repository/repository_test.go` |
| Password hashing (salted, verified, 72-byte limit) | `auth/auth_test.go`, `service/auth_test.go` |
| Login (username or email, wrong credentials, suspended) | `service/auth_test.go`, `handlers/handlers_test.go` |
| Logout | `service/auth_test.go`, `handlers/handlers_test.go` |
| Session expiration and cleanup | `service/auth_test.go`, `handlers/handlers_test.go`, `jobs/jobs_test.go` |
| Unauthorized access (every protected GET and POST) | `handlers/handlers_test.go`, `middleware/middleware_test.go` |
| Role-based authorization | `authz/authz_test.go`, `middleware/middleware_test.go`, `handlers/handlers_test.go` |
| Account settings, password change, session revocation | `service/account_test.go`, `handlers/handlers_test.go` |
| Session fixation and open-redirect protection, output escaping | `handlers/handlers_test.go`, `render/render_test.go` |
| Schema constraints, cascades, triggers, migrations | `repository/repository_test.go`, `database/*_test.go` |
| CSRF tokens (forms, headers, multipart, size limits) | `middleware/csrf_test.go`, `handlers/handlers_test.go`, `render/render_test.go` |

| Phase 2 requirement | Tests |
|---------------------|-------|
| Organization ownership, creation, names and shared namespace | `service/org_test.go`, `handlers/orgs_test.go`, `repository/organizations_test.go` |
| Member permissions per role, role changes, removal, last owner | `authz/org_test.go`, `service/org_test.go`, `handlers/orgs_test.go`, `service/org_integration_test.go` (concurrent demotion) |
| Invitation creation, acceptance, rejection, cancellation | `service/invitations_test.go`, `handlers/orgs_test.go`, `service/org_integration_test.go` (concurrent accept) |
| Invitation expiry, reuse, wrong user, already a member | `service/invitations_test.go`, `handlers/orgs_test.go`, `jobs/jobs_test.go` |
| Unauthorized organization access (anonymous, outsiders, lower roles) | `service/org_test.go`, `handlers/orgs_test.go` |
| Logo upload validation, storage and serving | `service/org_test.go`, `handlers/orgs_test.go`, `storage/storage_test.go` |
| Email delivery and header-injection protection | `mail/mail_test.go`, `service/invitations_test.go` |
| Organization migration rollback | `database/migrate_integration_test.go` |

| Phase 3 requirement | Tests |
|---------------------|-------|
| Project creation, editing, archiving, deletion; owner checks | `service/project_test.go`, `handlers/projects_test.go`, `repository/projects_test.go` |
| Project roles, member management, organization membership rules | `authz/project_test.go`, `service/project_test.go`, `handlers/projects_test.go`, `repository/projects_test.go` |
| Visibility: public/private projects and repositories, anonymous visitors | `authz/project_test.go`, `service/project_test.go`, `handlers/projects_test.go` |
| Unauthorized and cross-owner access (404 for hidden, 403 for visible) | `service/project_test.go`, `handlers/projects_test.go` |
| Uploads (multiple files, new versions, size, count and type limits, all-or-nothing) | `service/project_test.go`, `handlers/projects_test.go`, `service/project_integration_test.go` (concurrent uploads) |
| Path validation, normalization and traversal protection | `validation/repopath_test.go`, `service/project_test.go`, `handlers/projects_test.go`, `storage/storage_test.go` |
| Directories, browsing, file view escaping, downloads, ZIP | `service/project_test.go`, `handlers/projects_test.go`, `render/render_test.go` |
| Storage cleanup on delete and for orphaned files | `service/project_test.go`, `service/project_integration_test.go`, `service/cleanup_test.go`, `jobs/jobs_test.go` |
| Activity history and paging | `service/project_test.go`, `repository/projects_test.go`, `handlers/projects_test.go` |
| Projects migration rollback | `database/migrate_integration_test.go` |

| Phase 4 requirement | Tests |
|---------------------|-------|
| New version on every changing upload; previous contents kept; author, date, description, size | `service/versions_test.go`, `service/project_test.go`, `repository/versions_test.go`, `handlers/versions_test.go` |
| View, download and compare earlier versions; escaping | `service/versions_test.go`, `handlers/versions_test.go`, `render/render_test.go` |
| Line diff: empty, identical, all changed, trailing newline, CRLF, unicode, minimality, large inputs | `diff/diff_test.go` |
| Binary and too-large comparisons | `service/versions_test.go` |
| Restore as a new version; permissions (403/404/409), CSRF, anonymous visitors | `service/versions_test.go`, `handlers/versions_test.go`, `render/render_test.go` |
| Concurrent uploads become consecutive versions (PostgreSQL) | `service/project_integration_test.go` |
| Orphan cleanup keeps contents of earlier versions; deletes remove all versions | `service/versions_integration_test.go`, `service/versions_test.go`, `repository/versions_test.go` |
| Backfill of version 1 for existing files; migration rollback | `database/migrate_integration_test.go` |


## Development

```sh
make fmt vet       # gofmt + go vet
make check         # fmt, vet and the full test suite
make build         # bin/devvault
```

Production deployment (Nginx, systemd, TLS, backups) will be documented in Phase 11.
