# Architecture

The diagrams are [Mermaid](https://mermaid.js.org/); GitHub and most IDE previews render them.

## System context and deployment

One Go binary serves the API and the embedded React UI. It is the only thing that talks to the heat
pump's proxy ESP, and it keeps all state in Postgres. nginx on the same host terminates TLS and is the
only way in.

```mermaid
flowchart LR
    owner(["Owner<br/>browser / phone"])

    subgraph host["Host (Docker)"]
        nginx["nginx<br/>TLS, HSTS, rate limits,<br/>sets X-Real-IP"]
        app["aquarea-control<br/>Go service + embedded UI<br/>127.0.0.1:APP_PORT → :8080"]
    end

    subgraph lan["LAN"]
        pg[("PostgreSQL<br/>external server")]
        esp["aquarea proxy ESP<br/>HTTP + Basic auth"]
        hp["Panasonic Aquarea<br/>heat pump"]
    end

    subgraph internet["Internet (HTTPS, outbound only)"]
        el["Elering API<br/>day-ahead prices (default source)"]
    end

    owner -- "HTTPS /aquarea/" --> nginx
    nginx -- "HTTP, loopback" --> app
    app -- "SQL (pgx)" --> pg
    app -- "GET state/settings<br/>POST power/mode/set/…" --> esp
    esp -- "serial bus" --> hp
    app -- "GET prices" --> el
```

| Environment | App | Postgres | ESP | Started by |
|---|---|---|---|---|
| Local / dev | `compose.yaml` `app` | `db` container (`./data/postgres`) | `fake` container (`--profile dev`) | `docker compose --profile dev up` |
| Production (bundled Postgres) | `compose.yaml` `app` | `db` container | real device (`ESP_URL`) | `docker compose up -d` |
| Production (existing Postgres) | `compose.app.yaml` `app` | existing LAN server (`DATABASE_URL`) | real device (`ESP_URL`) | `docker compose -f compose.app.yaml up -d` |

The container image is built in three stages: Node builds `web/dist`, Go embeds it into a static
binary, and the binary runs on distroless `static:nonroot`.

## Components inside the Go service

`cmd/server` wires the packages together. Every heat pump call goes through one queue, so the ESP
sees at most one request at a time, with a gap between them.

```mermaid
flowchart TB
    subgraph cmd["cmd/server"]
        main["main.go<br/>config, wiring, graceful shutdown"]
    end

    subgraph api["internal/api"]
        http["Server<br/>routes, auth, CSRF guard,<br/>security headers"]
        sc["settings cache<br/>(ESP limits, 60 s)"]
        static["static handler<br/>(embedded SPA)"]
    end

    subgraph device["internal/device"]
        queue["Queue<br/>single worker, priorities,<br/>TTL, retries, supersede"]
        poller["Poller<br/>every refresh interval (Settings)<br/>+ PollSoon after writes"]
        client["Client<br/>ESP HTTP API"]
    end

    subgraph automation["internal/automation"]
        runner["Runner<br/>tasks → desired state → batch<br/>each reading + every 15 s"]
        pcache["PriceCache<br/>prices + fees"]
    end

    subgraph prices["internal/prices"]
        fetcher["Fetcher<br/>today / tomorrow,<br/>on the owner's schedule"]
        client2["Provider plugins<br/>elering (default), nordpool"]
    end

    store[("internal/store<br/>PG (pgx) + goose migrations")]
    web["web/ (React, Vite)<br/>embedded as web/dist"]
    esp["ESP"]

    main --> http & queue & poller & runner & fetcher
    web -. "go:embed" .-> static
    http -- "Submit / Settings" --> queue
    http -- "Latest()" --> poller
    http -- "Reload / TaskReport" --> runner
    http -- "Refresh" --> fetcher
    http --> sc --> queue
    http --> store
    poller -- "read state (ClassRead)" --> queue
    poller -- "SaveState, events" --> store
    poller -- "OnTick(obs)" --> runner
    runner -- "writes (ClassEngine)" --> queue
    runner -- "tasks, run, events, alerts" --> store
    runner --> pcache --> store
    queue -- "Limits() at send time" --> http
    queue -- "commands" --> store
    queue --> client --> esp
    fetcher --> client2
    fetcher -- "prices" --> store
```

| Package | Responsibility |
|---|---|
| `internal/config` | Reads and validates the environment (`BASE_PATH`, secrets, URLs, `TIMEZONE`). |
| `internal/api` | HTTP API and static UI under `BASE_PATH`; owner login and sessions; input validation. |
| `internal/device` | ESP client, the command queue (the only path to the ESP), the poller, error codes. |
| `internal/automation` | Task model (condition trees, actions), decisions, runner, explanations and reports. |
| `internal/prices` | Price source plugins (`elering`, the default, and `nordpool`), the fetch schedule. |
| `internal/store` | Postgres persistence, migrations, conversion of the old tank rule into tasks. |
| `internal/fake`, `cmd/fakeaquarea` | Simulated ESP for development and tests. |
| `web/` | React UI: Dashboard, Parameters, Tasks, History, Settings, Login. |

## HTTP request pipeline

Every request passes the same middleware chain before it reaches a handler.

```mermaid
flowchart LR
    req["request"] --> sec["securityHeaders<br/>CSP, nosniff, DENY frames,<br/>no-store on /api"]
    sec --> csrf{"write method?"}
    csrf -- "POST / PUT / DELETE" --> ct{"Content-Type<br/>application/json?"}
    ct -- no --> e415["415"]
    ct -- yes --> mux
    csrf -- "GET / HEAD" --> mux{"ServeMux<br/>BASE_PATH/…"}
    mux -- "/api/login, /api/logout" --> pub["login (rate limit,<br/>bcrypt) / logout"]
    mux -- "other /api/…" --> auth{"valid session<br/>cookie?"}
    auth -- no --> e401["401"]
    auth -- yes --> h["handler<br/>JSON ≤ 4 KiB,<br/>no unknown fields"]
    mux -- "unknown /api/…" --> e404["404 JSON"]
    mux -- "anything else" --> spa["static file<br/>or index.html"]
```

The session cookie is `v1.<issued ns>.<expiry s>.<HMAC-SHA256>`, `HttpOnly`, `Secure`,
`SameSite=Strict`, 12 h. Logout invalidates every session issued before it.

## Data flows

**Polling and automation.** The poller reads the ESP through the queue, stores the state and hands
the observation to the runner, which decides and queues its own writes.

```mermaid
sequenceDiagram
    autonumber
    participant P as Poller
    participant Q as Queue
    participant E as ESP
    participant S as Postgres
    participant R as Runner

    loop every refresh interval (Settings, default 60 s)
        P->>Q: read state (ClassRead)
        Q->>E: GET /api/state
        E-->>Q: registers, power, mode
        Q-->>P: State
        P->>S: INSERT states, events (state_change, errors)
        P-)R: OnTick(observation)
    end
    R->>S: load tasks, protection period, last batch, prices
    R->>R: Activate tasks · Merge · Diff vs the reading · Gate
    R->>S: save task states and the batch time (before any write)
    R->>Q: the batch (ClassEngine), one write after another
    Q->>E: POST /api/power, /api/mode, /api/set …
    E-->>Q: {"ok": true|false}
    R->>S: events (task_active, task_inactive, state_batch, task_write), alerts
```

**Manual change from the UI.** The API answers `202` with a command id at once; the UI follows the
command until it is final, and the poller re-reads the heat pump 5 s after it was applied.

```mermaid
sequenceDiagram
    autonumber
    actor O as Owner (UI)
    participant A as API
    participant Q as Queue
    participant S as Postgres
    participant E as ESP
    participant P as Poller

    O->>A: POST /api/settings/tank_set {"value": 48}
    A->>A: session, JSON, key known, value in ESP min..max
    A->>Q: Submit (ClassConfig)
    Q->>S: INSERT commands (pending), supersede older for the key
    A-->>O: 202 {"commandId": 42}
    Q->>A: Limits(key, value) at send time
    Q->>E: POST /api/set?k=tank_set&v=48
    E-->>Q: {"ok": true}
    Q->>S: UPDATE commands SET status = applied
    Q-)P: OnApplied → PollSoon(5 s)
    O->>A: GET /api/commands/42
    A-->>O: applied
```

**Electricity prices.** The fetcher only ever fetches today and tomorrow, on the schedule set on Settings
(by default: every 30 min, only when today is missing or, after 14:00 Tallinn time, tomorrow is missing).
They come from one source at a time, a provider plugin chosen on Settings (`elering` by default; `nordpool` is
kept to switch back); a failed fetch is retried at the next scheduled one.
Every fetched price stays in the database, so the history grows daily; past days are not fetched.

## Command lifecycle

```mermaid
stateDiagram-v2
    [*] --> pending: Submit
    pending --> pending: timeout / no_slot<br/>retry after 5, 15, 45 s
    pending --> applied: ESP ok
    pending --> failed: ESP refused, limit check failed,<br/>or Manual TTL passed
    pending --> expired: Config TTL passed
    pending --> superseded: newer command<br/>for the same key
    applied --> [*]
    failed --> [*]
    expired --> [*]
    superseded --> [*]
```

| Class | Source | Persisted | Priority | Lifetime |
|---|---|---|---|---|
| `read` | poller, settings list | no | lowest | one attempt |
| `engine` | task runner | no (in memory) | high | "Rule writes" timeout, at most 10 min |
| `manual` | dashboard power / mode / switches / reset | yes | high | "Manual" timeout, then `failed` |
| `config` | Parameters page | yes | normal | "Config" timeout, then `expired`; newest per key wins |

The timeouts are edited on the **Settings** page (`kv.timeouts`).

## Task engine

```mermaid
stateDiagram-v2
    [*] --> Inactive: saved
    Inactive --> Active: trigger — conditions hold<br/>start/stop — start conditions hold
    Active --> Inactive: trigger — conditions no longer hold
    Active --> Stopped: start/stop — stop conditions,<br/>run time over, or switched off
    Stopped --> Inactive: its stop values took effect<br/>(or another task overrode them)
    Stopped --> Active: start conditions hold again
```

Each round the active tasks and the stopped tasks' stop values are merged into one **desired state**
(stop values first, oldest first; then active tasks from the bottom of the list to the top; later wins per
parameter). The differences from the heat pump's reading are sent as one batch, at most once per
**protection period** and only on a fresh reading taken after the last batch. Details and diagrams:
[task-engine.md](task-engine.md).

## Database

Postgres, migrated by goose on startup (`internal/store/migrations`). Times are `timestamptz`.

```mermaid
erDiagram
    states {
        bigserial id PK
        timestamptz at "indexed"
        bool power
        text mode
        float8 tank_temp
        int tank_set "nullable"
        bool valid "false: stale or H72"
        int tank_age_s
    }
    events {
        bigserial id PK
        timestamptz at "indexed"
        text kind "state_change, task_start, task_write, ..."
        text message
        jsonb data
    }
    alerts {
        text key PK
        text message
        timestamptz since
    }
    commands {
        bigserial id PK
        int class "0 read, 1 engine, 2 manual, 3 config"
        text kind "power, mode, setting, quiet, heater, reset_error"
        text key "setting key"
        text supersede_key "indexed with status"
        text value
        text status "pending, applied, failed, expired, superseded"
        text result
        text source "empty for the owner, else the task"
        timestamptz created_at "indexed"
        timestamptz expires_at
    }
    auto_tasks {
        bigserial id PK
        text name
        bool enabled
        int position "1 = top = wins"
        jsonb when_tree "start conditions"
        jsonb actions
        jsonb stop_tree "nullable; when_ends allowed"
        int run_minutes "0 = none"
        jsonb stop_actions "stop values"
        timestamptz active_since "nullable"
        jsonb pending_stop "stop values not yet cleared"
        timestamptz created_at
        timestamptz updated_at
    }
    prices {
        text area PK "EE"
        timestamptz ts PK "15-min slot"
        float8 eur_mwh
    }
    kv {
        text key PK
        jsonb value
    }
    tasks {
        bigserial id PK
        text name "legacy, read once"
    }
    cycle {
        int id PK "legacy, read once"
    }

    auto_tasks ||..o{ commands : "source"
    auto_tasks ||..o{ events : "logged in"
    tasks ||..o{ auto_tasks : "ConvertLegacy"
    cycle ||..o| auto_tasks : "ConvertLegacy"
```

Dotted lines are logical links kept in JSON or text, not foreign keys.

| Table | Written by | Read by | Notes |
|---|---|---|---|
| `states` | poller | API (`/history`, `/state`) | Tank reading per poll. |
| `events` | poller, runner, API | History page (by period) | Append-only log. |
| `alerts` | runner, poller; API (Clear alerts) | dashboard | One row per active alert key. |
| `commands` | queue | queue (on restart), API, History page (by period) | `manual` and `config` commands only. |
| `auto_tasks` | API (Tasks page, order), runner (`active_since`, `pending_stop`) | runner, API | The automations and their engine state. |
| `prices` | price fetcher | price chart, price conditions | EUR/MWh without VAT; fees are in `kv`. |
| `kv` | API, store | everyone | `timeouts`, `task_settings` (protection period), `last_batch`, `display`, `price_components`, `automation_converted`, `tank_config` (legacy). |
| `tasks`, `cycle` | (old versions) | `ConvertLegacy`, once | Kept for the one-time conversion. |

[← README](../README.md)
