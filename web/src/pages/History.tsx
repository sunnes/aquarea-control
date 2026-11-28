import { useCallback, useId, useRef, useState, type FormEvent } from 'react'
import {
  ApiError,
  getCommandsRange,
  getEventsRange,
  getHistory,
  postTaskReport,
  type Command,
  type Event,
  type HistoryResponse,
  type RangeOpts,
  type Report,
} from '../api'
import { commandTitle, eventText, formatDuration, formatStamp, statusLabel } from '../labels'
import Pager from '../Pager'
import TankChart from '../TankChart'
import TaskReport from '../TaskReport'
import { useNow, usePolling } from '../usePolling'

const RANGES = [1, 6, 24]
/** Periods for the Events and Commands lists; 24 h is the default. */
const PERIODS = [3, 12, 24]
const PAGE_SIZE = 50
const ROW_CAP = 2000
/** A preset's end lies this far ahead so a server clock slightly ahead of the browser loses nothing. */
const AHEAD_MS = 60 * 60_000

type Period = { kind: 'preset'; hours: number } | { kind: 'range'; from: Date; to: Date }

function windowOf(p: Period, now: number): RangeOpts {
  return p.kind === 'range' ? { from: p.from, to: p.to } : { from: new Date(now - p.hours * 3600_000), to: new Date(now + AHEAD_MS) }
}

/** A Date as the value of a datetime-local input (browser time zone, minutes). */
function localInput(d: Date): string {
  const z = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${z(d.getMonth() + 1)}-${z(d.getDate())}T${z(d.getHours())}:${z(d.getMinutes())}`
}

function parseLocal(v: string): Date | null {
  if (!v) return null
  const d = new Date(v)
  return Number.isNaN(d.getTime()) ? null : d
}

function pageOf<T>(rows: T[], page: number): { rows: T[]; page: number; pages: number } {
  const pages = Math.max(1, Math.ceil(rows.length / PAGE_SIZE))
  const p = Math.min(Math.max(1, page), pages)
  return { rows: rows.slice((p - 1) * PAGE_SIZE, p * PAGE_SIZE), page: p, pages }
}

const countText = (rows: unknown[] | null, truncated: boolean) => (rows === null ? '' : ` (${rows.length}${truncated ? '+' : ''})`)

function errText(err: unknown): string | null {
  if (err instanceof ApiError) return err.status === 401 ? null : err.status === 0 ? 'The server cannot be reached.' : err.message
  return 'Unexpected error.'
}

// Always 24-hour, in the browser's time zone.
const when = (iso: string) => formatStamp(iso)

export default function History() {
  const [events, setEvents] = useState<Event[] | null>(null)
  const [commands, setCommands] = useState<Command[] | null>(null)
  const [evCut, setEvCut] = useState(false)
  const [cmdCut, setCmdCut] = useState(false)
  const [history, setHistory] = useState<HistoryResponse | null>(null)
  const [errors, setErrors] = useState<Record<string, string | null>>({})
  const now = useNow(30_000)
  const [hours, setHours] = useState(24)
  const [period, setPeriod] = useState<Period>({ kind: 'preset', hours: 24 })
  const [showRange, setShowRange] = useState(false)
  const [evPage, setEvPage] = useState(1)
  const [cmdPage, setCmdPage] = useState(1)
  const [reload, setReload] = useState(0)
  const [reporting, setReporting] = useState(false)
  const [reportErr, setReportErr] = useState<string | null>(null)
  const evBox = useRef<HTMLDivElement>(null)
  const cmdBox = useRef<HTMLDivElement>(null)
  // A Range is loaded once; presets refresh every minute.
  const loadedKey = useRef<string | null>(null)

  async function onReport() {
    setReporting(true)
    setReportErr(null)
    try {
      await postTaskReport()
      setReload((n) => n + 1)
    } catch (err) {
      setReportErr(`Not reported: ${err instanceof ApiError ? err.message : 'unexpected error'}.`.replace(/\.\.$/, '.'))
    }
    setReporting(false)
  }

  function choose(p: Period) {
    setPeriod(p)
    setEvents(null)
    setCommands(null)
    setEvPage(1)
    setCmdPage(1)
  }

  const periodKey = period.kind === 'preset' ? `p${period.hours}` : `r${period.from.getTime()}-${period.to.getTime()}`
  const loadKey = `${periodKey}:${reload}`
  const load = useCallback(
    (isLatest: () => boolean) => {
      if (period.kind === 'range' && loadedKey.current === loadKey) return
      const w = windowOf(period, Date.now())
      const fail = (k: string) => (err: unknown) => isLatest() && setErrors((e) => ({ ...e, [k]: errText(err) }))
      const ok = (k: string) => setErrors((e) => ({ ...e, [k]: null }))
      let failed = false
      return Promise.all([
        getEventsRange(w).then(
          (r) => {
            if (!isLatest()) return
            // Newest first, whatever order the server used.
            setEvents([...r.events].sort((a, b) => Date.parse(b.at) - Date.parse(a.at) || b.id - a.id))
            setEvCut(!!r.truncated)
            ok('events')
          },
          (err) => {
            failed = true
            fail('events')(err)
          },
        ),
        getCommandsRange(w).then(
          (r) => {
            if (!isLatest()) return
            setCommands([...r.commands].sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt) || b.id - a.id))
            setCmdCut(!!r.truncated)
            ok('commands')
          },
          (err) => {
            failed = true
            fail('commands')(err)
          },
        ),
      ]).then(() => {
        if (isLatest() && !failed) loadedKey.current = loadKey
      })
    },
    [period, loadKey],
  )
  usePolling(load, 60_000, { key: loadKey })

  const ev = events ? pageOf(events, evPage) : null
  const cmd = commands ? pageOf(commands, cmdPage) : null
  const turn = (set: (p: number) => void, box: React.RefObject<HTMLDivElement | null>) => (p: number) => {
    set(p)
    box.current?.scrollTo?.({ top: 0 })
  }

  // The chart has its own poller so a range change loads at once.
  const loadHistory = useCallback(
    (isLatest: () => boolean) =>
      getHistory(hours).then(
        (r) => {
          if (!isLatest()) return
          setHistory(r)
          setErrors((e) => ({ ...e, history: null }))
        },
        (err) => isLatest() && setErrors((e) => ({ ...e, history: errText(err) })),
      ),
    [hours],
  )
  usePolling(loadHistory, 60_000, { key: hours })

  return (
    <div className="page">
      <h1 className="page-title">History</h1>

      <section className="card" aria-labelledby="chart-title">
        <div className="card-head">
          <h2 id="chart-title" className="card-title">
            Tank temperature, last {hours} h
          </h2>
          <div className="range" role="group" aria-label="Time range">
            {RANGES.map((h) => (
              <button
                key={h}
                type="button"
                className="range-btn"
                aria-pressed={hours === h}
                onClick={() => {
                  setHours(h)
                  setHistory(null)
                }}
              >
                {h} h
              </button>
            ))}
          </div>
        </div>
        {errors.history && <p className="form-error">History unavailable: {errors.history}</p>}
        {history ? (
          <TankChart
            states={history.states}
            low={null}
            high={null}
            hours={hours}
            now={now}
          />
        ) : (
          !errors.history && <div className="chart-placeholder skeleton" aria-hidden="true" />
        )}
      </section>

      <PeriodBar
        period={period}
        showRange={showRange}
        onPreset={(h) => {
          setShowRange(false)
          choose({ kind: 'preset', hours: h })
        }}
        onRangeOpen={() => setShowRange(true)}
        onRange={(from, to) => choose({ kind: 'range', from, to })}
        now={now}
      />

      <div className="history-grid">
        <section className="card" aria-labelledby="events-title">
          <div className="card-head">
            <h2 id="events-title" className="card-title">
              Events{countText(events, evCut)}
            </h2>
            <button type="button" className="btn btn-secondary" onClick={() => void onReport()} disabled={reporting}>
              {reporting ? 'Reporting…' : 'Task report'}
            </button>
          </div>
          {reportErr && (
            <p className="form-error" role="alert">
              {reportErr}
            </p>
          )}
          {errors.events && <p className="form-error">Events unavailable: {errors.events}</p>}
          {events === null && !errors.events && <p className="muted">Loading…</p>}
          {events && events.length === 0 && <p className="muted">No events in this period.</p>}
          {evCut && <p className="muted small">Showing the newest {ROW_CAP}: narrow the range to see the rest.</p>}
          {ev && ev.rows.length > 0 && (
            <div className="list-scroll" ref={evBox}>
              <ul className="timeline" aria-label="Events, newest first">
                {ev.rows.map((e) => {
                  const t = eventText(e)
                  return (
                    <li key={e.id} className="timeline-item">
                      <time className="timeline-time muted small" dateTime={e.at} title={formatStamp(e.at, undefined, true)}>
                        {when(e.at)} · {formatDuration((now - Date.parse(e.at)) / 1000)} ago
                      </time>
                      <p className="timeline-title">{t.title}</p>
                      {t.detail && <p className="timeline-detail muted small">{t.detail}</p>}
                      {e.kind === 'task_report' && e.data && <TaskReport report={e.data as unknown as Report} />}
                    </li>
                  )
                })}
              </ul>
            </div>
          )}
          {ev && <Pager page={ev.page} pages={ev.pages} onPage={turn(setEvPage, evBox)} label="Events" />}
        </section>

        <section className="card" aria-labelledby="commands-title">
          <h2 id="commands-title" className="card-title">
            Commands{countText(commands, cmdCut)}
          </h2>
          {errors.commands && <p className="form-error">Commands unavailable: {errors.commands}</p>}
          {commands === null && !errors.commands && <p className="muted">Loading…</p>}
          {commands && commands.length === 0 && <p className="muted">No commands in this period.</p>}
          {cmdCut && <p className="muted small">Showing the newest {ROW_CAP}: narrow the range to see the rest.</p>}
          {cmd && cmd.rows.length > 0 && (
            <div className="list-scroll" ref={cmdBox}>
              <ul className="cmd-list" aria-label="Commands, newest first">
                {cmd.rows.map((c) => (
                  <li key={c.id} className="cmd-item">
                    <div className="cmd-main">
                      <p className="cmd-title">{commandTitle(c)}</p>
                      <time className="muted small" dateTime={c.createdAt} title={formatStamp(c.createdAt, undefined, true)}>
                        {when(c.createdAt)} · {c.source?.startsWith('task:') ? 'task' : c.class === 'config' ? 'setting' : c.class}
                      </time>
                      {c.status === 'failed' && c.result && <p className="cmd-result small">{c.result}</p>}
                    </div>
                    <span className={`status status-${c.status}`} title={c.result || undefined}>
                      {statusLabel(c.status)}
                    </span>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {cmd && <Pager page={cmd.page} pages={cmd.pages} onPage={turn(setCmdPage, cmdBox)} label="Commands" />}
        </section>
      </div>
    </div>
  )
}

/** The period both lists cover: 3/12/24 h back from now, or a From–To range. */
function PeriodBar({
  period,
  showRange,
  onPreset,
  onRangeOpen,
  onRange,
  now,
}: {
  period: Period
  showRange: boolean
  onPreset: (hours: number) => void
  onRangeOpen: () => void
  onRange: (from: Date, to: Date) => void
  now: number
}) {
  const id = useId()
  const [from, setFrom] = useState(() => localInput(new Date(now - 24 * 3600_000)))
  const [to, setTo] = useState(() => localInput(new Date(now)))
  const f = parseLocal(from)
  const t = parseLocal(to)
  const valid = !!f && !!t && f < t

  function onShow(e: FormEvent) {
    e.preventDefault()
    if (valid) onRange(f, t)
  }

  return (
    <section className="card period-bar" aria-labelledby={`${id}-t`}>
      <div className="card-head">
        <h2 id={`${id}-t`} className="card-title">
          Events and commands period
        </h2>
        <div className="range" role="group" aria-label="Period">
          {PERIODS.map((h) => (
            <button
              key={h}
              type="button"
              className="range-btn"
              aria-pressed={!showRange && period.kind === 'preset' && period.hours === h}
              onClick={() => onPreset(h)}
            >
              {h} h
            </button>
          ))}
          <button type="button" className="range-btn" aria-pressed={showRange} onClick={onRangeOpen}>
            Range
          </button>
        </div>
      </div>
      {showRange && (
        <form className="period-range" onSubmit={onShow} noValidate>
          <label className="field-label" htmlFor={`${id}-from`}>
            From
          </label>
          <input id={`${id}-from`} className="input" type="datetime-local" value={from} onChange={(e) => setFrom(e.target.value)} />
          <label className="field-label" htmlFor={`${id}-to`}>
            To
          </label>
          <input id={`${id}-to`} className="input" type="datetime-local" value={to} onChange={(e) => setTo(e.target.value)} />
          <button type="submit" className="btn btn-primary" disabled={!valid}>
            Show
          </button>
          {f && t && !valid && <p className="form-error">From must be before To.</p>}
        </form>
      )}
      {period.kind === 'range' && (
        <p className="muted small">
          Showing {formatStamp(period.from.toISOString())} – {formatStamp(period.to.toISOString())}; a range does not refresh.
        </p>
      )}
    </section>
  )
}
