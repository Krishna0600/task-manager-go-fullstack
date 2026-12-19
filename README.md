# TaskManager

A full-stack task manager served by Go, backed by PostgreSQL, and presented as a responsive browser app. It includes account sessions, private and shared projects, task workflows, activity history, live updates, and project backup/import.

## Features

- Email/password accounts with bcrypt password hashes, HTTP-only SameSite cookies, CSRF protection, session expiry, and authentication throttling.
- Private-by-default personal workspaces and shared projects with owner, editor, and viewer roles. Invite links are single-use, expire after seven days, and are bound to the invited email.
- Task descriptions, workflow status, priority, due date, and tags; pagination, full-text search, status filters, and sorting.
- Assign tasks to existing project members or leave them unassigned; discuss work with timestamped comments and project-scoped chat.
- Persistent in-app notifications for assignments and comments, with unread counts and read controls.
- Soft deletion with undo, project activity history, and real-time updates over Server-Sent Events.
- JSON project export and validated, transactional JSON import.
- Responsive vanilla HTML/CSS/JavaScript UI with project switching, invitation management and copyable invite links, activity, chat, search, pagination, and task editing.
- Versioned, checksum-verified database migrations; JSON API errors; readiness/health endpoints; structured request logs; basic Prometheus metrics; optional OpenTelemetry OTLP/HTTP tracing; graceful shutdown.

## Run with Docker Compose

Requires Docker Desktop with Compose. Copy `.env.example` to `.env`, set `POSTGRES_PASSWORD` to a strong, URL-safe value, then start the app and database. The example value is a placeholder, not a usable credential:

```powershell
Copy-Item .env.example .env
# Edit .env and replace the POSTGRES_PASSWORD placeholder with a strong, URL-safe value.
docker compose up --build -d
```

Open `http://localhost:8080` and create an account. Compose publishes PostgreSQL on port `5433` by default, so it can coexist with a local PostgreSQL service. The Go service runs migrations on startup; existing task records are retained, but records without a project owner remain inaccessible until explicitly assigned.

To follow application logs or stop the stack:

```powershell
docker compose logs -f app
docker compose down
```

`docker compose down` preserves the database volume. To permanently remove database data, remove the named volume only after making a backup.

## Run the Go server locally

Start PostgreSQL, set its connection URL, then run. `DATABASE_URL` is required; the server does not supply a development database credential when it is missing:

```powershell
$env:DATABASE_URL = "postgres://taskmanager:your-password@localhost:5433/taskmanager?sslmode=disable"
go run .
```

Set `PORT` to change the server port. Set `OTEL_EXPORTER_OTLP_ENDPOINT` to an OTLP/HTTP collector URL to enable trace export. For HTTPS deployments, set `APP_ENV=production`; session cookies are forced secure in production even if `COOKIE_SECURE=false` is also present. In local development, Compose explicitly uses `APP_ENV=development` and `COOKIE_SECURE=false` for its HTTP endpoint. Do not expose database credentials or disable TLS for a remote production database.

## API

All `/api/*` routes require a valid session cookie except account registration and sign-in. Mutating authenticated requests also require the `X-CSRF-Token` returned by registration, sign-in, and `GET /api/auth/me`.

| Method | Route | Purpose |
|---|---|---|
| `GET` | `/health` | Liveness |
| `GET` | `/readyz` | Database readiness |
| `GET` | `/metrics` | Basic Prometheus counters |
| `POST` | `/api/auth/register` | Create account and personal project |
| `POST` | `/api/auth/login` | Sign in |
| `GET` | `/api/auth/me` | Current account and CSRF token |
| `POST` | `/api/auth/logout` | Revoke current session |
| `GET`, `POST` | `/api/projects` | List or create personal projects |
| `GET` | `/api/projects/:id/members` | List project members |
| `POST` | `/api/projects/:id/invitations` | Create an email-bound invite link |
| `POST` | `/api/invitations/:token/accept` | Accept an invite |
| `GET`, `POST` | `/api/projects/:id/tasks` | List or create tasks |
| `PUT`, `DELETE` | `/api/projects/:id/tasks/:taskID` | Update or soft-delete a task |
| `POST` | `/api/projects/:id/tasks/:taskID/reopen` | Reopen a completed task (project owner only) |
| `GET`, `POST` | `/api/projects/:id/tasks/:taskID/comments` | List or add task comments |
| `GET`, `POST` | `/api/projects/:id/chat` | Read paginated project chat history or send a message |
| `POST` | `/api/projects/:id/tasks/:taskID/restore` | Restore a recently deleted task |
| `GET` | `/api/notifications` | List recent notifications and return the unread count |
| `POST` | `/api/notifications/:notificationID/read` | Mark one of your notifications as read |
| `GET` | `/api/projects/:id/activity` | Read project audit history |
| `GET` | `/api/projects/:id/events` | Subscribe to real-time updates |
| `GET`, `POST` | `/api/projects/:id/export`, `/import` | Export or import project JSON |

Task listing supports `search`, `status=todo|in_progress|done`, `sort=manual|oldest|newest|title|priority|due`, `page`, and `page_size` (maximum 100). The board provides keyboard-accessible buttons for adjusting manual task order. Invitations are returned as links because no email-delivery provider is configured.

Tasks may be created with `assigned_to` or updated with `assigned_to` set to a project member's user ID; send `null` to unassign. The server rejects assignments to non-members, and assignment notifications are sent only to the assignee (not when users assign a task to themselves). Comments use a JSON body such as `{"body":"Looks good"}`; each comment includes its author and creation timestamp. New-comment notifications go to other project members, never to the comment author. Notification list and read APIs expose only notifications belonging to the signed-in user and projects they can still access. Project viewers can read and comment, while task assignment remains an editor/owner action.

Project chat is available only to current project members, including viewers, and retains message history per project. Messages are limited to 2,000 characters; history supports `page` and `page_size` (maximum 100), ordered newest first by the API. New chat messages use the project's live event stream. Invite links remain visible and selectable after creation, with a Copy link action and a manual-copy fallback if browser clipboard access is unavailable.

Priority and due date are optional task details. Task records attribute their creator, assignee, active worker, and completer when those identities are available; moving a task into In Progress records the acting member, and marking it Done records the actor and completion time. Completed tasks reject field and status updates. Only the project owner can reopen one, which clears its current completion attribution and records a `reopened` activity event. Board cards stay compact; selecting a card opens its full details and comments.

## Test and validate

```powershell
go test -count=1 ./...
go vet ./...
go build -o NUL .
node --check frontend/app.js
```

Database-backed tests create and drop a uniquely named temporary PostgreSQL schema per test; they do not truncate or alter the configured database's tables. Tests skip database cases only when PostgreSQL cannot be reached. CI runs these checks against a disposable PostgreSQL service.

## Production notes

- Use a managed PostgreSQL instance with TLS, automated backups, and monitoring. Migration files are immutable after application; add a new numbered migration for schema changes.
- Terminate HTTPS at a trusted proxy and enable secure cookies. Keep passwords, database URLs, and signing/session data out of source control.
- Invitation links must be delivered to the intended user through a trusted channel. The app does not send email.
- Request counters and login throttling are process-local. For multi-replica deployments, use a shared rate-limit store and an external metrics backend. PostgreSQL notifications are used to propagate project events between app instances.
- Password recovery, email verification, OAuth, and external email notification delivery are not included. In-app notifications are stored in PostgreSQL.

## Deploy to Render

The root `render.yaml` is a Render Blueprint for the Docker web service. To deploy:

1. In Render, connect the private `Krishna0600/task-manager-go-fullstack` GitHub repository and create a Blueprint from its `main` branch.
2. When prompted, set the `DATABASE_URL` secret to a PostgreSQL connection string from an external Neon database. Use Neon's **direct, non-pooled** connection string: the app uses PostgreSQL `LISTEN`/`NOTIFY` for live project updates, which is not supported by PgBouncer transaction pooling. Keep this secret in Render, not in Git or this file. Do not provision Render's free PostgreSQL database for persistent project data; its free database expires after 30 days.
3. Wait for the service to deploy and pass the `/readyz` health check, then open its Render URL and create an account. Invite links use the browser's current site origin, so links generated behind Render's HTTPS endpoint use the HTTPS Render URL; the server does not trust forwarded host headers.
4. For troubleshooting, open the service's **Logs** in the Render dashboard. To deploy the latest `main` commit again, use **Manual Deploy** → **Deploy latest commit** (or push a new commit to trigger an automatic deploy).

Render's free web service spins down after a period without inbound traffic and has a cold start when it wakes; it is not suitable for production-grade uptime. Neon may also scale an idle database compute to zero. Test the first request and live-update listener reconnect after both services wake. The app retries its PostgreSQL notification listener, but a database cold start can delay readiness or the first database-backed request.
