# Deployment

aquarea-control is one container (Go service with the UI embedded) plus a Postgres database. It talks to
the heat pump's proxy ESP over HTTP and is published through a reverse proxy that terminates TLS.

## Requirements

| What | Needed for | Notes |
|---|---|---|
| A Linux host with Docker and Docker Compose | running the app | Always on, on the same LAN as the ESP (or with a route to it). |
| PostgreSQL (tested with 17, the version of the bundled container) | all state: tasks, readings, events, settings | Either the bundled `db` container or an existing server. The app creates and migrates its own tables at startup; it only needs an empty database and a role that owns it. |
| The `aquarea` proxy ESP | reading and controlling the heat pump | Its URL and Basic-auth credentials (`ESP_URL`, `ESP_USER`, `ESP_PASSWORD`). Keep it off the internet. |
| A reverse proxy with TLS (nginx) | the only way in from the network | The app port is published on `127.0.0.1` only. Step-by-step setup: [security.md](security.md). |
| Outbound HTTPS | electricity prices | To Elering (default) or Nord Pool. Without it the app works, but price conditions stay unknown. |
| Secrets | login and sessions | `OWNER_PASSWORD_HASH` and `SESSION_SECRET`: [secrets.md](secrets.md). |

Resources are small: the image is a static binary on distroless (about 16 MB), and the running service uses
about 12 MB of memory.

## Configuration

Everything comes from the environment at run time; the image contains no secrets. Start from
[.env.example](../.env.example):

```bash
cp .env.example .env && chmod 600 .env
```

| Variable | Example | Meaning |
|---|---|---|
| `DATABASE_URL` | `postgres://aquarea:secret@db:5432/aquarea?sslmode=disable` | Postgres connection. |
| `ESP_URL`, `ESP_USER`, `ESP_PASSWORD` | `http://192.168.1.50`, `aquarea`, … | The proxy ESP. |
| `OWNER_PASSWORD_HASH`, `SESSION_SECRET` | see [secrets.md](secrets.md) | Login. |
| `BASE_PATH` | `/aquarea` | The URL prefix; must equal the reverse proxy's location. The UI is built for it. |
| `APP_PORT` | `8080` | Host port on `127.0.0.1` that the reverse proxy forwards to. |
| `TIMEZONE` | `Europe/Tallinn` | The zone task times are read in. |
| `POLL_INTERVAL` | `1m` | How often the heat pump is read, until a value is set on **Settings**. |
| `PRICES_URL` | (empty) | Overrides the default price source URL. |
| `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB` | | Only for the bundled `db` container. |

Everything else (timeouts, protection period, refresh interval, price sources and fees, maintenance mode)
is set on the **Settings** page and stored in Postgres.

## Option 1: Docker Compose with the bundled Postgres

The simplest setup: one host runs the app and its database. `compose.yaml` defines `app` and `db`
(data in `./data/postgres`); the `fake` ESP only starts with `--profile dev`, so leave the profile out.

```bash
git clone <repository> aquarea-control && cd aquarea-control
cp .env.example .env && chmod 600 .env
# Set the secrets, ESP_URL/ESP_USER/ESP_PASSWORD, BASE_PATH, TIMEZONE, POSTGRES_* and
# DATABASE_URL=postgres://<POSTGRES_USER>:<POSTGRES_PASSWORD>@db:5432/<POSTGRES_DB>?sslmode=disable
docker compose up -d --build
scripts/smoke.sh http://127.0.0.1:8080/aquarea   # asks for the owner password
```

Then put the reverse proxy in front ([security.md](security.md)).

## Option 2: the app container with an existing Postgres

When a Postgres server already runs on the LAN, run only the app. `compose.app.yaml` is a standalone compose
file with just the `app` service (no `db`, no `fake`); do not combine it with `compose.yaml`.

1. On the Postgres server, create an empty database and a role that owns it:

   ```sql
   CREATE ROLE aquarea LOGIN PASSWORD 'change-me';
   CREATE DATABASE aquarea OWNER aquarea;
   ```

2. Point `DATABASE_URL` at it, for example
   `postgres://aquarea:change-me@192.168.1.20:5432/aquarea?sslmode=disable`.
3. Start the app:

   ```bash
   docker compose -f compose.app.yaml -p aquarea-control up -d --build
   ```

## Option 3: deploy from your own pipeline

Any CI or script that can run the checks and the compose command on the host works. A minimal sequence:

```bash
go vet ./... && go test ./... && (cd web && npm ci && npm test && npm run build)
rsync -a --delete --exclude .env ./ myserver:aquarea-control/   # or git pull on the host
ssh myserver 'cd aquarea-control && docker compose -f compose.app.yaml -p aquarea-control up -d --build'
```

Keep the `.env` on the host (mode 600) or pass the variables from the pipeline's secret store; the image
contains no secrets.

## Without Docker

The service is a single static binary. Build the UI with the base path, then the binary (it embeds the
UI), and run it with the same environment:

```bash
(cd web && npm ci && VITE_BASE_PATH=/aquarea npm run build)   # must equal BASE_PATH
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o aquarea-server ./cmd/server
set -a && . ./.env && set +a && LISTEN_ADDR=127.0.0.1:8080 ./aquarea-server
```

Run it under a service manager (for example a systemd unit with `EnvironmentFile=` and `Restart=always`).

## Upgrades

Deploy the new version the same way. Migrations run automatically at startup and most are additive.

- **Back up first** when an upgrade contains a migration (`pg_dump`). Some cannot be rolled back.
- **Migration 007** (the desired-state task engine) converts the old task tables and cannot be rolled
  back. A task that is running at that moment stays active, so no deploy window is needed. Tasks that had
  THEN restore get no stop values: set them in the task editor afterwards.

## First run on a real heat pump

Before trusting the automation on a new installation:

1. Create tasks **disabled**, or turn on **maintenance mode** (Settings) so nothing is sent.
2. Let the app read the heat pump for a while and compare the tank temperature, the Tank set temp,
   power and mode on the **Dashboard** with the heat pump panel. They must match.
3. Send a few commands from the Dashboard (power, mode, Reset error) and check on **History** that each
   ends `applied` and that the panel follows.
4. Then enable the tasks one by one and watch the **Task report** on History: it shows the desired state
   against the heat pump and why each task is active or not.

[← README](../README.md)
