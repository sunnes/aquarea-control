import { useCallback, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import { ApiError, getState, getTasksStatus, isTrigger, type Alert, type StateResponse, type TaskStatusLine, type TasksStatus } from '../api'
import { useCommandTracker } from '../commands'
import { HeatPumpCard, ResetError } from '../HeatPumpCard'
import type { Tracker } from '../ControlCards'
import { alertDetail, alertTitle, doText, errorLabel, formatDuration, formatStamp, formatTemp, paramText, readingAgeSeconds, stopLineText, treeText } from '../labels'
import { useNow, usePolling } from '../usePolling'

const POLL_MS = 15_000
/** The server re-reads the heat pump 5 s after an applied change; ask for it 1 s later. */
const RELOAD_AFTER_APPLY_MS = 6_000

interface Loaded<T> {
  data: T | null
  error: string | null
}

function loadError(err: unknown): string | null {
  if (err instanceof ApiError) {
    if (err.status === 401) return null // the app is already routing to login
    if (err.status === 0) return 'The server cannot be reached.'
    return err.message
  }
  return 'Unexpected error.'
}

export default function Dashboard() {
  const [state, setState] = useState<Loaded<StateResponse>>({ data: null, error: null })
  const [tasks, setTasks] = useState<Loaded<TasksStatus>>({ data: null, error: null })
  const now = useNow(1000)

  // Both requests settle before the next poll starts; a late answer from an
  // abandoned poll (isLatest false) is dropped.
  const refresh = useCallback(
    (isLatest: () => boolean) =>
      Promise.all([
        getState().then(
          (data) => isLatest() && setState({ data, error: null }),
          (err) => isLatest() && setState((s) => ({ ...s, error: loadError(err) })),
        ),
        getTasksStatus().then(
          (data) => isLatest() && setTasks({ data, error: null }),
          (err) => isLatest() && setTasks((s) => ({ ...s, error: loadError(err) })),
        ),
      ]),
    [],
  )
  usePolling(refresh, POLL_MS)

  // A command sent from this page finished: show its effect without waiting
  // for the next poll. Ask at once, and again after the server's own extra
  // reading of the heat pump (5 s after an applied change) has landed.
  const tracker = useCommandTracker()
  useEffect(() => {
    if (tracker.settled === 0) return
    const load = () =>
      getState().then(
        (data) => setState({ data, error: null }),
        () => {},
      )
    load()
    const t = setTimeout(load, RELOAD_AFTER_APPLY_MS)
    return () => clearTimeout(t)
  }, [tracker.settled])

  const s = state.data
  const dev = s?.state ?? null
  const tankSet = s?.tankSet ?? dev?.tankSet ?? null
  const loading = s === null
  // The values on screen are current only when the last poll succeeded and
  // the backend calls the reading fresh.
  const current = !!s && s.fresh && !s.unreachable && !state.error
  const lastKnown = !!s && !current

  return (
    <div className="dash">
      <h1 className="visually-hidden">Heat pump overview</h1>

      <div className="banners">
        {state.error && (
          <div className="banner banner-danger" role="alert">
            <strong>Cannot load the current state.</strong> <span>{state.error}</span>
            {s && <span> Showing the last values received.</span>}
          </div>
        )}
        {s?.unreachable && (
          <div className="banner banner-danger" role="alert">
            <strong>Heat pump connection (ESP) unreachable.</strong>{' '}
            <span>The values below are the last ones received; power and mode cannot be changed right now.</span>
          </div>
        )}
        {s?.maintenance?.active && (
          <div className="banner banner-warn" role="status">
            <strong>Maintenance mode: tasks paused</strong>{' '}
            <span>
              {s.maintenance.until ? `until ${formatStamp(s.maintenance.until)}` : 'until you end it'}. End it on{' '}
              <Link to="/settings">Settings</Link>.
            </span>
          </div>
        )}
        {s && !s.unreachable && !s.fresh && (
          <div className="banner banner-warn" role="status" aria-labelledby="stale-title">
            <strong id="stale-title">Reading is stale.</strong>{' '}
            <span>The tank value may be out of date; tasks with temperature conditions wait for a fresh reading.</span>
          </div>
        )}
      </div>

      <div className="dash-grid">
        <TankCard loading={loading} s={s} current={current} tankSet={tankSet} now={now} />

        <HeatPumpCard
          dev={dev}
          unreachable={!!s?.unreachable}
          loading={loading}
          lastKnown={lastKnown}
          tracker={tracker}
          now={now}
        />

        <TasksCard tasks={tasks} />

        <AlertsCard
          s={s}
          now={now}
          espCurrent={!!s && !s.unreachable && !state.error}
          off={loading || !!s?.unreachable}
          tracker={tracker}
        />
      </div>
    </div>
  )
}

function Skeleton({ w, h = '1em' }: { w: string; h?: string }) {
  return <span className="skeleton" style={{ width: w, height: h }} aria-hidden="true" />
}

function TankCard({
  loading,
  s,
  current,
  tankSet,
  now,
}: {
  loading: boolean
  s: StateResponse | null
  current: boolean
  tankSet: number | null
  now: number
}) {
  const dev = s?.state ?? null
  const age = dev ? readingAgeSeconds(dev.at, dev.tankAgeSeconds, now) : null
  const fresh = current
  const temp = dev && dev.valid ? dev.tankTemp : null

  return (
    <section className="card card-tank" aria-labelledby="tank-title">
      <h2 id="tank-title" className="card-title">
        Hot water tank
      </h2>
      <div className="tank-body">
        <div className="tank-main">
          <div className="tank-reading" aria-live="polite" aria-atomic="true">
            <span className={`tank-temp${fresh ? '' : ' is-stale'}`} data-testid="tank-temp">
              {loading ? (
                <Skeleton w="3.2ch" h="0.8em" />
              ) : temp != null ? (
                <>
                  {formatTemp(temp)}
                  <span className="tank-unit">°C</span>
                </>
              ) : (
                <span className="tank-none">No reading</span>
              )}
            </span>
          </div>
          <p className="freshness" data-testid="freshness">
            <span className={`fresh-dot ${loading ? '' : fresh ? 'is-fresh' : 'is-stale'}`} aria-hidden="true" />
            {loading
              ? 'Loading…'
              : age == null || !Number.isFinite(age)
                ? 'No reading received yet'
                : `Measured ${formatDuration(age)} ago${fresh ? '' : ' · stale'}`}
          </p>
        </div>
        <Gauge temp={temp} low={null} high={null} target={tankSet} />
      </div>
    </section>
  )
}

// A horizontal scale with the tank temperature and the rule's LOW / HIGH and
// the heat pump's own Tank set temp marked on it.
function Gauge({
  temp,
  low,
  high,
  target,
}: {
  temp: number | null
  low: number | null
  high: number | null
  target: number | null
}) {
  const marks = [low, high, target, temp].filter((v): v is number => v != null)
  const min = Math.floor(Math.min(10, ...marks.map((v) => v - 5)) / 5) * 5
  const max = Math.ceil(Math.max(65, ...marks.map((v) => v + 5)) / 5) * 5
  const pos = (v: number) => Math.min(1, Math.max(0, (v - min) / (max - min)))
  const zone = temp == null ? '' : low != null && temp < low ? 'is-cold' : high != null && temp >= high ? 'is-hot' : 'is-mid'

  const parts = [
    temp != null ? `tank ${formatTemp(temp)} °C` : 'no tank reading',
    low != null ? `LOW ${low} °C` : null,
    high != null ? `HIGH ${high} °C` : null,
    target != null ? `target ${target} °C` : null,
  ].filter(Boolean)

  return (
    <div className="gauge" role="img" aria-label={`Scale ${min} to ${max} °C: ${parts.join(', ')}`}>
      <div className="gauge-track">
        <div className={`gauge-fill ${zone}`} style={{ transform: `scaleX(${temp == null ? 0 : pos(temp)})` }} />
        {low != null && <Tick at={pos(low)} label="LOW" value={low} />}
        {high != null && <Tick at={pos(high)} label="HIGH" value={high} />}
        {target != null && <Tick at={pos(target)} label="Target" value={target} kind="target" />}
      </div>
      <div className="gauge-scale" aria-hidden="true">
        <span>{min}°</span>
        <span>{max}°</span>
      </div>
    </div>
  )
}

function Tick({ at, label, value, kind }: { at: number; label: string; value: number; kind?: string }) {
  return (
    <div className={`gauge-tick${kind ? ` tick-${kind}` : ''}`} style={{ left: `${at * 100}%` }} aria-hidden="true">
      <span className="gauge-tick-label">
        {label} <span className="num">{value}°</span>
      </span>
    </div>
  )
}

function TasksCard({ tasks }: { tasks: Loaded<TasksStatus> }) {
  const [openId, setOpenId] = useState<number | null>(null)
  const t = tasks.data
  const tz = t?.timezone || 'UTC'
  const empty = t && t.tasks.length === 0
  return (
    <section className="card card-tasks" aria-labelledby="tasks-title">
      <div className="card-head">
        <h2 id="tasks-title" className="card-title">
          Tasks
        </h2>
        <Link to="/tasks" className="small">
          All tasks
        </Link>
      </div>
      {!t && tasks.error && <p className="muted">Tasks unavailable: {tasks.error}</p>}
      {!t && !tasks.error && <Skeleton w="12rem" />}
      {empty && <p className="muted">No task is enabled. Add or switch one on on the Tasks page.</p>}
      {t && !empty && (
        <ul className="dash-tasks">
          {t.tasks.map((x) => (
            <DashTask key={x.id} x={x} tz={tz} open={openId === x.id} onToggle={() => setOpenId(openId === x.id ? null : x.id)} onClose={() => setOpenId(null)} />
          ))}
        </ul>
      )}
    </section>
  )
}

/** One task line; clicking it shows the task's details below it. */
function DashTask({ x, tz, open, onToggle, onClose }: { x: TaskStatusLine; tz: string; open: boolean; onToggle: () => void; onClose: () => void }) {
  const ref = useRef<HTMLLIElement>(null)
  // While open: a click outside the line, or Escape, closes it.
  useEffect(() => {
    if (!open) return
    const down = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    document.addEventListener('mousedown', down)
    document.addEventListener('keydown', key)
    return () => {
      document.removeEventListener('mousedown', down)
      document.removeEventListener('keydown', key)
    }
  }, [open, onClose])
  const pending = Object.entries(x.pending ?? {})
  const trigger = isTrigger(x)
  const runEnds = x.active && x.since && x.runMinutes ? new Date(Date.parse(x.since) + x.runMinutes * 60_000).toISOString() : null
  const detailsId = `dash-task-details-${x.id}`
  return (
    <li ref={ref} className={`dash-task${x.active ? ' is-running' : ''}${open ? ' is-open' : ''}`}>
      <button type="button" className="dash-task-toggle" aria-expanded={open} aria-controls={detailsId} onClick={onToggle}>
        <span className="dash-task-name">{x.name}</span>
        {x.active ? <span className="badge badge-on">Active</span> : <span className="badge badge-off">Inactive</span>}
        {x.active && x.since && <span className="muted small">since {clock(x.since, tz)}</span>}
        {pending.length > 0 && <span className="muted small">pending: {pending.map(([k, v]) => paramText(k, v)).join(', ')}</span>}
      </button>
      {open && (
        <div id={detailsId} className="dash-task-details small" data-testid={detailsId}>
          <p className="muted">{trigger ? 'Trigger' : 'Start/stop'}</p>
          <p>
            <span className="task-kw">{trigger ? 'When' : 'Start'}</span> {treeText(x.when)}
          </p>
          <p>
            <span className="task-kw">Do</span> {doText(x.do)}
          </p>
          {!trigger && (
            <p>
              <span className="task-kw">Stop</span> {stopLineText(x)}
            </p>
          )}
          <p>
            {x.active && x.since
              ? `Active since ${clock(x.since, tz)}${runEnds ? ` · run time ends ${clock(runEnds, tz)}` : ''}`
              : 'Inactive'}
          </p>
          {pending.length > 0 && <p>Pending stop values: {pending.map(([k, v]) => paramText(k, v)).join(', ')}</p>}
          <Link to="/tasks" className="small">
            Edit on the Tasks page
          </Link>
        </div>
      )}
    </li>
  )
}

/** HH:MM in zone tz. */
function clock(iso: string, tz: string): string {
  const opts: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hour12: false }
  try {
    return new Date(iso).toLocaleTimeString('en-GB', { ...opts, timeZone: tz })
  } catch {
    return new Date(iso).toLocaleTimeString('en-GB', opts)
  }
}

function AlertsCard({
  s,
  now,
  espCurrent,
  off,
  tracker,
}: {
  s: StateResponse | null
  now: number
  /** The ESP answered the last poll. Not "fresh": H72 itself makes the tank reading stale. */
  espCurrent: boolean
  off: boolean
  tracker: Tracker
}) {
  const alerts: Alert[] = s?.alerts ?? []
  // A current heat pump error stops the unit: it is the first alert, with a
  // reset. Only while the ESP answers (an H72 marks the tank reading stale,
  // so freshness cannot be the test).
  const code = s?.state?.errorCode
  const hpError = espCurrent && code != null && code !== 0 ? code : null
  const count = alerts.length + (hpError != null ? 1 : 0)
  return (
    <section className="card card-alerts" aria-labelledby="alerts-title">
      <div className="card-head">
        <h2 id="alerts-title" className="card-title">
          Alerts
        </h2>
        {count > 0 && <span className="badge badge-alert">{count}</span>}
      </div>
      {s === null ? (
        <Skeleton w="12rem" />
      ) : count === 0 ? (
        <p className="muted all-clear">
          <span className="ok-mark" aria-hidden="true" />
          {s.alertsUnavailable ? 'Alerts cannot be read right now.' : 'No active alerts.'}
        </p>
      ) : (
        <ul className="alerts" aria-label="Active alerts">
          {hpError != null && (
            <li className="alert-item alert-hp" data-testid="alert-hp-error">
              <p className="alert-title">Heat pump error {(s?.state?.errorText || errorLabel(hpError)).replace(/^([HF]\d+) (.*)$/, '$1 ($2)')}</p>
              <p className="alert-msg muted">The heat pump stops while an error is active.</p>
              {s?.state?.errorCheck && <p className="alert-msg muted">Check: {s.state.errorCheck}</p>}
              <ResetError off={off} label="Reset error" tracker={tracker} now={now} />
            </li>
          )}
          {alerts.map((a) => (
            <li key={a.key} className="alert-item">
              <p className="alert-title">{alertTitle(a.key)}</p>
              {alertDetail(a.key, a.message) && <p className="alert-msg muted">{a.message}</p>}
              <p className="alert-since muted small">
                since {formatDuration((now - Date.parse(a.since)) / 1000)} ago
              </p>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
