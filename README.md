# aquarea-control

Web application (Go backend + React UI) that controls a Panasonic Aquarea heat pump (WH-SDC03/05)
through the `aquarea` proxy ESP on the LAN, and runs owner-defined tasks on its state, the time and the
electricity price.

## What it does

- **Dashboard:** live tank, outdoor and flow readings, power and mode, Quiet and Heater switches, errors,
  alerts, and every enabled task with its state and details.
- **Tasks:** triggers and start/stop tasks built from conditions (time, weekdays, days of month, dates,
  temperatures, electricity price, heat pump errors). A desired-state engine merges them in the list order
  and changes the heat pump at most once per protection period, with no hidden rules.
- **Electricity prices:** Elering (default) or Nord Pool day-ahead prices with fees and VAT, and a price
  chart that shows each task's price thresholds.
- **History:** readings, commands, task activity, batches sent and the task report.
- **Settings:** command timeouts, protection period, refresh interval, maintenance mode, price sources and
  fees.

## Screenshots

**Dashboard:** live readings, controls, and every enabled task (click one for its details).

![Dashboard with the hot water tank, heat pump readings and controls, and the task list with one task's details open](docs/images/dashboard.png)

**Tasks:** the price chart with each task's price threshold, and the task list in its merge order.

![Tasks page: electricity price chart with a task's price threshold line, and four tasks with their start, do and stop rules](docs/images/tasks.png)

**Task editor:** start conditions, actions, stop conditions or run time, and explicit stop values.

![Task editor for a start/stop task: start conditions, actions, stop conditions, run time and stop values](docs/images/task-editor.png)

**History and task report:** the desired state against the heat pump, and why each task is active or not.

![History page: tank temperature chart, a task report with the desired-versus-actual table and each task's conditions, and recent commands](docs/images/history-report.png)

Stack: Go, Postgres (goose migrations), React + TypeScript (Vite), Docker Compose. One container serves the
API and the UI under a base path behind nginx.

## Quick start (local, with a fake heat pump)

```bash
cp .env.example .env && chmod 600 .env   # fill in the secrets: docs/secrets.md
docker compose --profile dev up -d --build
scripts/smoke.sh http://127.0.0.1:8080/aquarea
```

Details, tests and the fake ESP: [docs/development.md](docs/development.md).

## Documentation

| Topic | Page |
|---|---|
| Architecture: components, data flows, command lifecycle, database | [docs/architecture.md](docs/architecture.md) |
| Task engine: how tasks are merged and sent (diagrams) | [docs/task-engine.md](docs/task-engine.md) |
| Tasks: conditions, actions, stop values, maintenance mode, errors, price conditions | [docs/tasks.md](docs/tasks.md) |
| Dashboard switches (Quiet, Heater) | [docs/dashboard.md](docs/dashboard.md) |
| Electricity prices: sources, fees, fetch schedule | [docs/prices.md](docs/prices.md) |
| Secrets: owner password hash and session secret | [docs/secrets.md](docs/secrets.md) |
| Development: run locally, run the tests | [docs/development.md](docs/development.md) |
| Deployment: requirements, Compose and other ways to deploy, upgrades, first run on a real heat pump | [docs/deploy.md](docs/deploy.md) |
| Security model, step-by-step nginx setup and checklist | [docs/security.md](docs/security.md) |

License: [GPL-2.0](LICENSE).

## Configuration at a glance

`.env` (see [.env.example](.env.example)): `DATABASE_URL`, `ESP_URL`, `ESP_USER`, `ESP_PASSWORD`,
`OWNER_PASSWORD_HASH`, `SESSION_SECRET`, `BASE_PATH`, `APP_PORT`, `LISTEN_ADDR`, `POLL_INTERVAL` (the
refresh interval until one is set on Settings), `TIMEZONE`, `PRICES_URL`; `POSTGRES_*` for the bundled
database and `TEST_DATABASE_URL` for the tests. Everything else is edited on the **Settings** page and
stored in Postgres.
