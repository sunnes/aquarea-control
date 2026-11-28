import type { Report, ReportParam, ReportPart, ReportTask } from './api'
import { commandValue, formatDuration, paramText, settingLabel } from './labels'

const KIND: Record<string, string> = {
  tank_temp: 'tank',
  outdoor_temp: 'outdoor',
  price: 'price',
  time_at: 'time',
  time_between: 'time',
  weekday: 'day',
  date: 'date',
  month_day: 'day of month',
  error: '', // its value already says "last error: …"
}
const BLOCK: Record<string, string> = { all: 'all of', any: 'any of', not: 'not' }
const ICON: Record<string, string> = { true: '✓', false: '✗', unknown: '?' }

/** HH:MM in the report's zone, like the server's own texts ("running since 23:08"). */
function hhmm(iso: string, zone?: string): string {
  const opts: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hour12: false }
  try {
    return new Date(iso).toLocaleTimeString('en-GB', { ...opts, timeZone: zone })
  } catch {
    return new Date(iso).toLocaleTimeString('en-GB', opts) // unknown zone name
  }
}
const deg = (v: number) => `${Math.round(v * 10) / 10} °C`

/** One condition line, e.g. "✗ tank 44 °C, needs < 40 °C (4 °C too warm)". */
export function partLine(p: ReportPart): string {
  const icon = ICON[p.met] ?? '?'
  if (BLOCK[p.kind]) return `${icon} ${BLOCK[p.kind]}`
  const label = KIND[p.kind] ?? p.kind
  const head = [icon, label, p.value].filter(Boolean).join(' ')
  return `${head}${p.needs ? `, needs ${p.needs}` : ''}${p.gap ? ` (${p.gap})` : ''}`
}

function Part({ part }: { part: ReportPart }) {
  return (
    <li className="report-part">
      <span className={`report-line report-${part.met}`}>{partLine(part)}</span>
      {part.children && part.children.length > 0 && (
        <ul className="report-parts">
          {part.children.map((c, i) => (
            <Part key={i} part={c} />
          ))}
        </ul>
      )}
    </li>
  )
}

function readingLine(r: Report): string {
  const g = r.reading
  if (!g.fresh || !g.at) return `No current reading${g.price != null ? ` · price ${g.price.toFixed(2)} c/kWh` : ''}`
  const age = formatDuration((Date.parse(r.at) - Date.parse(g.at)) / 1000)
  const parts = [`Reading ${hhmm(g.at, r.timezone)} (${age} old)`]
  if (g.tank != null) parts.push(`tank ${deg(g.tank)}`)
  if (g.outdoor != null) parts.push(`outdoor ${deg(g.outdoor)}`)
  if (g.price != null) parts.push(`price ${g.price.toFixed(2)} c/kWh`)
  parts.push(`error ${g.error}`)
  return parts.join(' · ')
}

/** A parameter's name and a value in words for the table. */
function paramName(p: string): string {
  if (p === 'power' || p === 'mode') return p
  if (p === 'reset_error') return 'reset error'
  return settingLabel(p.replace(/^setting:/, ''))
}
function valueText(p: string, v: string | undefined): string {
  if (v === undefined) return '—'
  if (p === 'power') return commandValue('power', v)
  if (p === 'mode') return commandValue('mode', v)
  if (p === 'reset_error') return 'reset'
  return v
}

function statusText(d: ReportParam, r: Report): string {
  switch (d.status) {
    case 'in_sync':
      return 'in sync'
    case 'will_send':
      return r.waiting ? r.waiting : 'will be sent'
    case 'held':
      if (r.waiting?.startsWith('maintenance')) return 'held: maintenance mode'
      return r.heldUntil ? `held until ${hhmm(r.heldUntil, r.timezone)}` : 'held by protection'
    case 'no_reading':
      return 'no reading'
  }
}

function DesiredTable({ r }: { r: Report }) {
  if (!r.desired || r.desired.length === 0) return <p className="small muted">No task wants anything right now; the heat pump is left as it is.</p>
  return (
    <table className="report-desired small" aria-label="Desired vs actual">
      <thead>
        <tr>
          <th scope="col">Setting</th>
          <th scope="col">Wanted</th>
          <th scope="col">From</th>
          <th scope="col">Heat pump</th>
          <th scope="col">Status</th>
        </tr>
      </thead>
      <tbody>
        {r.desired.map((d) => (
          <tr key={d.param} className={`report-${d.status}`}>
            <td>{paramName(d.param)}</td>
            <td>{valueText(d.param, d.want)}</td>
            <td>
              {d.from}
              {d.stop ? ' (stopped)' : ''}
            </td>
            <td>{valueText(d.param, d.actual)}</td>
            <td>{statusText(d, r)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function TaskBlock({ t, zone }: { t: ReportTask; zone?: string }) {
  const head = [t.name, String(t.position)]
  if (!t.enabled) head.push('off')
  else if (t.activeSince) {
    head.push(`active since ${hhmm(t.activeSince, zone)}`)
    if (t.runEnds) head.push(`run time ends ${hhmm(t.runEnds, zone)}`)
  } else head.push('inactive')
  const pending = Object.entries(t.pending ?? {})
  return (
    <li className="report-task" data-testid={`report-task-${t.id}`}>
      <p className="report-task-head">{head.join(' · ')}</p>
      <ul className="report-parts">
        <Part part={t.start} />
      </ul>
      {t.stop && (
        <div className="report-stops">
          <p>stops when:</p>
          <ul className="report-parts">
            <Part part={t.stop} />
          </ul>
        </div>
      )}
      {pending.length > 0 && (
        <p className="report-pending small">
          pending: {pending.map(([p, v]) => `${paramText(p, v.value)} since ${hhmm(v.at, zone)}`).join(', ')}
        </p>
      )}
    </li>
  )
}

/** A task report from a task_report event, collapsed until opened. */
export default function TaskReport({ report }: { report: Report }) {
  // Reports saved before the reconciler (2026-11-28) have another shape.
  const legacy = !Array.isArray(report.desired) || (report.tasks ?? []).some((t) => !t.start)
  if (legacy) {
    return (
      <details className="report">
        <summary className="small">Show report</summary>
        <p className="small muted">This report was made by the old task engine; its details cannot be shown.</p>
      </details>
    )
  }
  return (
    <details className="report">
      <summary className="small">Show report</summary>
      <p className="report-reading small muted">{readingLine(report)}</p>
      {report.waiting && <p className="small muted">{report.waiting}</p>}
      <DesiredTable r={report} />
      <ul className="report-tasks">
        {(report.tasks ?? []).map((t) => (
          <TaskBlock key={t.id} t={t} zone={report.timezone} />
        ))}
      </ul>
    </details>
  )
}
