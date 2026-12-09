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
| 2 | Organizations and team management | Not started |
| 3 | Projects and repository management | Not started |
| 4 | File version history and changes | Not started |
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
- **Bootstrap 5** and vanilla JavaScript on the frontend. Highlight.js arrives with the
  repository browser in Phase 3.

Only two third-party Go modules are used:

| Module | Why |
|--------|-----|
| `github.com/jackc/pgx/v5` | PostgreSQL driver for `database/sql`. The standard library has no Postgres driver, and pgx is the maintained, widely used choice. Its typed errors let us map unique violations to domain errors. |
| `golang.org/x/crypto` | `bcrypt` password hashing, which the standard library does not provide. |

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
  authz/               authorization policy: role → permissions
  validation/          input validation (email, password, username)
  service/             business logic: auth, account settings, admin
  middleware/          logging, recovery, security headers, authn/authz
  handlers/            thin HTTP handlers and routes
  render/              html/template rendering
  jobs/                background task scheduler
  testutil/            in-memory stores and test DB helper (tests only)
migrations/            versioned SQL migrations (embedded in the binary)
web/
  templates/           layouts/, partials/, pages/
  static/              css/, js/
```

The spec also lists file storage and notifications packages. Those will be added in the phases
that introduce them (Phase 3 and Phase 7), so they don't exist yet as empty placeholders.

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
  - Phase 2's organization roles and Phase 3's project roles will extend this package rather
    than scattering role checks through handlers.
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

### Migrations

`devvault migrate up|down|status` applies the numbered files in `migrations/`
(`NNNN_name.up.sql` / `NNNN_name.down.sql`):

- Each migration runs in its own transaction.
- A PostgreSQL advisory lock stops two processes from migrating at the same time.
- A SHA-256 checksum of every applied migration is recorded. Editing an applied migration is an
  error, so add a new migration instead.
- The server refuses to start while migrations are pending.

### Database schema (Phase 1)

| Table | Purpose | Key constraints |
|-------|---------|-----------------|
| `users` | Accounts | Unique `lower(username)`, which a CHECK constraint mirrors with the validation rules. Unique `email`, stored lower-case and enforced by a CHECK. `role` ∈ user/admin. `status` ∈ active/suspended. Indexes on `role` and `created_at`. |
| `sessions` | Login sessions | Unique `token_hash` (exactly 32 bytes). FK `user_id → users` with `ON DELETE CASCADE`. Indexes on `user_id` and `expires_at`. `last_seen_at` for the active-sessions list. |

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
| `STORAGE_ROOT` / `MAX_UPLOAD_SIZE` | | `./storage` / 10 MiB | Used from Phase 3 |
| `SMTP_*` | | | Used from Phase 2 (invitations) and Phase 7 |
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

## Development

```sh
make fmt vet       # gofmt + go vet
make check         # fmt, vet and the full test suite
make build         # bin/devvault
```

Production deployment (Nginx, systemd, TLS, backups) will be documented in Phase 11.
