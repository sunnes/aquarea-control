# Development

## Run locally

Needs Docker with Compose. The `dev` profile adds a fake ESP (`fake`) next to the app and Postgres.

```bash
cp .env.example .env && chmod 600 .env
# Generate OWNER_PASSWORD_HASH and SESSION_SECRET as in docs/secrets.md,
# put them in .env (hash in single quotes), set BASE_PATH=/aquarea, ESP_PASSWORD to anything.
# DATABASE_URL must use db:5432 (the compose network); ESP_URL=http://fake:8080.
docker compose --profile dev up -d --build
scripts/smoke.sh http://127.0.0.1:8080/aquarea     # asks for the owner password (or set SMOKE_PASSWORD)
```

Open <http://127.0.0.1:8080/aquarea/> (with `BASE_PATH=/aquarea`; the UI is built for that path, so
changing `BASE_PATH` needs `--build`). Ports: app `APP_PORT` (8080), Postgres `POSTGRES_PORT` (5432), fake
ESP `8081`; all on `127.0.0.1` only. Postgres data lives in `./data/postgres` (untracked) and survives
`docker compose down` and restarts.

Demo with the fake ESP:

```bash
curl -X POST 'http://127.0.0.1:8081/fake/tank?t=30'                  # set the tank temperature
curl -X POST 'http://127.0.0.1:8081/fake/fault?kind=timeout&count=2' # kind: timeout|no_slot|mismatch|unreachable
curl -X POST 'http://127.0.0.1:8081/fake/error?code=38'              # heat pump error H72 (0 clears the current error)
curl -X POST 'http://127.0.0.1:8081/fake/defrost?on=1'              # defrost on (on=0 ends it)
```

Stop with `docker compose --profile dev down`.

UI development with hot reload: run the Go server (in compose as above, or `go run ./cmd/server`), then
`cd web && npm ci && VITE_BASE_PATH=/aquarea npm run dev`; the Vite dev server forwards `${BASE}api` to
`VITE_API_TARGET` (default `http://127.0.0.1:8080`).

Notes on settings:

- `POLL_INTERVAL` is the refresh interval until one is set on the **Settings** page (*Heat pump refresh*, 1–300 s,
  default 60 s); the Settings value wins and applies at once, without a restart. Below `1m` the app logs a
  warning at startup. The proxy is called at most once every 2 s, and every reading is stored.
- `TIMEZONE` (IANA name such as `Europe/Tallinn`, default `UTC`) is the zone task times are read in.
  An unknown name stops the app at startup.
- `PRICES_URL` is the Elering price API's default URL; empty uses the built-in one, `off` turns price
  fetching off. The source (Elering or Nord Pool) and its URL are chosen on Settings. (`NORDPOOL_URL` is no
  longer read.)
- Rule writes (the **Settings** page lifetime for commands of a running task) wait at most 10 minutes even if
  set longer.

## Run the tests

Go (the race detector needs cgo):

```bash
# Postgres for the store and runner tests. Compose insists on the app's required variables,
# so give it dummy values; only the db service starts.
DATABASE_URL=x ESP_URL=x OWNER_PASSWORD_HASH=x SESSION_SECRET=x \
  POSTGRES_USER=aquarea POSTGRES_PASSWORD=aquarea POSTGRES_DB=aquarea \
  docker compose up -d db
# Use POSTGRES_PORT if you changed it (default 5432). Without TEST_DATABASE_URL the DB tests are skipped.
TEST_DATABASE_URL='postgres://aquarea:aquarea@localhost:5432/aquarea?sslmode=disable' \
  go test ./... -race -count=1
docker compose down
```

Web:

```bash
cd web && npm ci && npm test
```

Vulnerability audit (govulncheck for Go, `npm audit` for the UI): `scripts/audit.sh`.

[← README](../README.md)
