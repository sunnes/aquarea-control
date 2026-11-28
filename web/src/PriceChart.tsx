import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { ApiError, getPrices, type PriceComponents, type PricesResponse } from './api'
import { formatClock, type PriceThreshold } from './labels'
import { useNow } from './usePolling'

const HEIGHT = 220
const PAD = { top: 12, right: 12, bottom: 26, left: 40 }
const SLOT_MS = 15 * 60_000
const REFRESH_MS = 30 * 60_000

function useWidth<T extends HTMLElement>(fallback: number) {
  const ref = useRef<T>(null)
  const [w, setW] = useState(fallback)
  useEffect(() => {
    const el = ref.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver((entries) => {
      const cw = Math.round(entries[0].contentRect.width)
      if (cw > 0) setW(cw)
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  return [ref, w] as const
}

/** "Tue 18 Nov" for a YYYY-MM-DD day (calendar day, no zone shift). */
function dayTitle(day: string): string {
  const [y, m, d] = day.split('-').map(Number)
  if (!y || !m || !d) return day
  return new Date(Date.UTC(y, m - 1, d)).toLocaleDateString('en-GB', { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC' })
}

function addDays(day: string, n: number): string {
  const [y, m, d] = day.split('-').map(Number)
  return new Date(Date.UTC(y, m - 1, d + n)).toISOString().slice(0, 10)
}

export const DEFAULT_COMPONENTS: PriceComponents = {
  vatPercent: 24,
  network: 9.57,
  renewable: 1.04,
  supplySecurity: 0.94,
  excise: 0.26,
  margin: 0,
}

type PartKey = 'exchange' | 'network' | 'renewable' | 'supplySecurity' | 'excise' | 'margin'

const PARTS: Array<{ key: PartKey; label: string; short: string }> = [
  { key: 'exchange', label: 'Exchange price', short: 'exchange' },
  { key: 'network', label: 'Network fee', short: 'network' },
  { key: 'renewable', label: 'Renewable energy fee', short: 'renewable' },
  { key: 'supplySecurity', label: 'Supply security fee', short: 'supply security' },
  { key: 'excise', label: 'Excise', short: 'excise' },
  { key: 'margin', label: 'Seller margin', short: 'margin' },
]

function partValue(key: Exclude<PartKey, 'exchange'> | PartKey, c: PriceComponents): number {
  return key === 'exchange' ? 0 : c[key]
}

/** One slot's price parts in c/kWh with VAT; zero fees are left out. */
function priceParts(eurMwh: number, c: PriceComponents) {
  return PARTS.map((pt) => ({
    ...pt,
    v: pt.key === 'exchange' ? (eurMwh * (1 + c.vatPercent / 100)) / 10 : partValue(pt.key, c),
  })).filter((x) => x.key === 'exchange' || x.v !== 0)
}

/** Bottom-to-top drawing order: margin, excise, supply security, renewable, network, exchange. */
function stackOrder<T extends { key: PartKey }>(parts: T[]): T[] {
  return [...parts].reverse()
}

/** A nice upper bound for the y axis in c/kWh. */
function niceCeil(v: number): number {
  if (v <= 0) return 0
  const steps = [1, 2, 5, 10, 15, 20, 25, 30, 40, 50, 75, 100, 150, 200, 300, 500, 1000]
  return steps.find((s) => s >= v) ?? Math.ceil(v / 100) * 100
}

/**
 * Exchange electricity price for one day as bars (one per 15-minute slot;
 * older data hourly), in c/kWh, with day navigation.
 */
/** The total price (with VAT and fees) at which a condition switches: an
 * exchange-price condition is converted exactly, since the total rises with
 * the exchange price. */
function thresholdTotal(th: PriceThreshold, c: PriceComponents): number {
  if (th.basis !== 'exchange') return th.value
  return th.value * (1 + c.vatPercent / 100) + c.network + c.renewable + c.supplySecurity + c.excise + c.margin
}

function thresholdText(th: PriceThreshold, total: number): { label: string; legend: string } {
  const sign = th.op === 'at_most' ? '≤' : '≥'
  const exchange = th.basis === 'exchange'
  const shown = exchange ? total.toFixed(2) : String(th.value)
  const what = `${th.role} ${exchange ? 'exchange price' : 'price'} ${sign} ${th.value} c/kWh`
  return { label: `${sign} ${shown}`, legend: `${what}${exchange ? ` (total ${total.toFixed(2)})` : ''}` }
}

export default function PriceChart({ thresholds = [] }: { thresholds?: PriceThreshold[] }) {
  const id = useId()
  const [day, setDay] = useState<string | null>(null) // null = today
  const [data, setData] = useState<PricesResponse | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [hover, setHover] = useState<number | null>(null)
  const [wrapRef, width] = useWidth<HTMLDivElement>(720)
  const now = useNow(60_000)

  const load = useCallback((d: string | null) => {
    let alive = true
    getPrices(d ?? undefined).then(
      (r) => {
        if (!alive) return
        setData(r)
        setError(null)
        setHover(null)
      },
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setError(err instanceof ApiError ? err.message : 'Unexpected error.')
      },
    )
    return () => {
      alive = false
    }
  }, [])
  useEffect(() => load(day), [day, load])
  // Today follows the clock on a page left open: past midnight, and when
  // tomorrow's prices come out.
  useEffect(() => {
    if (day !== null) return
    const t = setInterval(() => load(null), REFRESH_MS)
    return () => clearInterval(t)
  }, [day, load])

  const tz = data?.timezone || 'UTC'
  const ps = data?.prices ?? []
  const comp = data?.components ?? DEFAULT_COMPONENTS
  const slots = ps.map((p) => priceParts(p.eurMwh, comp))
  const totals = slots.map((sl) => sl.reduce((a, x) => a + x.v, 0))
  const min = totals.length ? Math.min(...totals) : 0
  const max = totals.length ? Math.max(...totals) : 0
  const avg = totals.length ? totals.reduce((a, b) => a + b, 0) / totals.length : 0
  const tops = slots.map((sl) => sl.reduce((a, x) => a + Math.max(x.v, 0), 0))
  const bottoms = slots.map((sl) => Math.min(0, sl[0].v))

  const lines = thresholds.map((th) => ({ th, total: thresholdTotal(th, comp) }))
  const yMax = niceCeil(Math.max(...tops, ...lines.map((l) => l.total), 1))
  const lowest = Math.min(bottoms.length ? Math.min(...bottoms) : 0, ...lines.map((l) => l.total))
  const yMin = lowest < 0 ? -niceCeil(-lowest) : 0
  const plotW = Math.max(100, width - PAD.left - PAD.right)
  const plotH = HEIGHT - PAD.top - PAD.bottom
  const y = (v: number) => PAD.top + (1 - (v - yMin) / (yMax - yMin)) * plotH
  // Bars are placed by time between the day's local midnights, so a partial
  // day stays partial and gaps stay visible.
  const dayFrom = data ? Date.parse(data.from) : 0
  const dayTo = data ? Date.parse(data.to) : 86_400_000
  const span = Math.max(1, dayTo - dayFrom)
  let slotMs = Infinity
  for (let i = 1; i < ps.length; i++) slotMs = Math.min(slotMs, Date.parse(ps[i].t) - Date.parse(ps[i - 1].t))
  if (!Number.isFinite(slotMs) || slotMs <= 0) slotMs = SLOT_MS
  const xAt = (t: number) => PAD.left + ((t - dayFrom) / span) * plotW
  const slotW = (slotMs / span) * plotW
  const gap = slotW > 4 ? 1 : 0
  const slotEnd = (i: number) => Date.parse(ps[i].t) + slotMs
  const current = ps.findIndex((p, i) => Date.parse(p.t) <= now && now < slotEnd(i))
  const partial = ps.length * slotMs < span - slotMs

  const shown = hover ?? (current >= 0 ? current : null)
  const readout =
    shown != null && ps[shown] ? (
      <>
        <span className="price-readout-total">
          {formatClock(ps[shown].t, tz)}–{formatClock(slotEnd(shown), tz)} · {totals[shown].toFixed(2)} c/kWh
        </span>
        <span className="price-readout-parts">{slots[shown].map((x) => `${x.short} ${x.v.toFixed(2)}`).join(' · ')}</span>
      </>
    ) : (
      ' '
    )
  const legend = PARTS.filter((pt) => pt.key === 'exchange' || partValue(pt.key, comp) !== 0)

  const isToday = data ? data.day === data.today : day === null
  const isTomorrow = data ? data.day === addDays(data.today, 1) : false
  const nextTarget = data ? (data.nextDay ?? (isToday ? addDays(data.today, 1) : null)) : null
  const hourLabels: number[] = []
  for (let t = dayFrom; t < dayTo; t += 3600_000) hourLabels.push(t)
  const ticks = [yMin, 0, yMax / 2, yMax].filter((v, i, a) => a.indexOf(v) === i).sort((a, b) => a - b)

  return (
    <section className="card card-prices" aria-labelledby={`${id}-t`}>
      <div className="card-head price-head">
        <div>
          <h2 id={`${id}-t`} className="card-title">
            Electricity price
          </h2>
          <p className="price-day">
            {data ? dayTitle(data.day) : ' '}
            {isToday && <span className="badge badge-on">Today</span>}
            {isTomorrow && <span className="badge badge-off">Tomorrow</span>}
          </p>
        </div>
        <div className="price-nav">
          <button
            type="button"
            className="btn btn-quiet btn-sm"
            aria-label="Previous day"
            disabled={!data?.prevDay}
            onClick={() => data?.prevDay && setDay(data.prevDay)}
          >
            ◀
          </button>
          <button type="button" className="btn btn-quiet btn-sm" disabled={isToday} onClick={() => setDay(null)}>
            Today
          </button>
          <button
            type="button"
            className="btn btn-quiet btn-sm"
            aria-label="Next day"
            disabled={!nextTarget}
            onClick={() => nextTarget && setDay(nextTarget)}
          >
            ▶
          </button>
        </div>
      </div>

      {/* Always rendered so the width is measured before the first data arrives. */}
      <div ref={wrapRef} className="price-measure" aria-hidden="true" />
      {error && !data && <p className="form-error">Prices unavailable: {error}</p>}
      {data && ps.length === 0 && !isTomorrow && <p className="muted price-empty">No prices for this day.</p>}
      {data && isTomorrow && (ps.length === 0 || partial) && (
        <p className="muted price-empty">Tomorrow's prices are published after 14:00.</p>
      )}
      {ps.length > 0 && (
        <>
          <p className="price-stats num" aria-label="Total price with VAT">
            min {min.toFixed(2)} · avg {avg.toFixed(2)} · max {max.toFixed(2)} <span className="muted">c/kWh</span>
          </p>
          <p className="price-readout num" data-testid="price-readout" aria-live="polite">
            {readout}
          </p>
          <div className="chart" onMouseLeave={() => setHover(null)}>
            <svg className="chart-svg" width={width} height={HEIGHT} role="img" aria-label={`Electricity price with VAT for ${data ? dayTitle(data.day) : ''}`}>
              <g className="chart-grid">
                {ticks.map((v) => (
                  <g key={v}>
                    <line x1={PAD.left} x2={PAD.left + plotW} y1={y(v)} y2={y(v)} className={v === 0 ? 'price-zero' : undefined} />
                    <text x={PAD.left - 6} y={y(v) + 4} textAnchor="end" className="chart-axis">
                      {v}
                    </text>
                  </g>
                ))}
              </g>
              {ps.map((p, i) => {
                const x = xAt(Date.parse(p.t)) + gap / 2
                const w = Math.max(1, slotW - gap)
                // As on börsihind.ee: the fees stack from zero (margin at the
                // bottom), the exchange price on top; a negative exchange
                // price hangs below zero.
                let base = 0
                const cls = `price-bar${i === current ? ' is-current' : ''}${i === hover ? ' is-hover' : ''}`
                return (
                  <g key={p.t} data-testid="price-bar" className={cls} onMouseEnter={() => setHover(i)} onClick={() => setHover(i)}>
                    <title>{`${formatClock(p.t, tz)} · ${totals[i].toFixed(2)} c/kWh`}</title>
                    {stackOrder(slots[i]).map((part) => {
                      let lo: number
                      let hi: number
                      if (part.key === 'exchange' && part.v < 0) {
                        lo = part.v
                        hi = 0
                      } else {
                        lo = base
                        hi = base + part.v
                        base = hi
                      }
                      return (
                        <rect
                          key={part.key}
                          data-testid="price-seg"
                          data-part={part.key}
                          className={`price-seg seg-${part.key}${part.v < 0 ? ' is-negative' : ''}`}
                          x={x}
                          y={y(hi)}
                          width={w}
                          height={Math.max(part.key === 'exchange' ? 1 : 0, y(lo) - y(hi))}
                        />
                      )
                    })}
                  </g>
                )
              })}
              {lines.map(({ th, total }, i) => {
                const { label, legend } = thresholdText(th, total)
                return (
                  <g key={`th${i}`} data-testid="price-threshold" data-task={th.taskId} className={`price-threshold threshold-${th.slot}`}>
                    <title>{`${th.task}: ${legend}`}</title>
                    <line x1={PAD.left} x2={PAD.left + plotW} y1={y(total)} y2={y(total)} />
                    <text x={PAD.left + plotW - 4} y={y(total) - 4} textAnchor="end" className="chart-axis threshold-label">
                      {label}
                    </text>
                  </g>
                )
              })}
              {hourLabels.map((t) => {
                const label = formatClock(t, tz)
                const [hh, mm] = label.split(':').map(Number)
                if (mm !== 0 || hh % (plotW < 520 ? 6 : 3) !== 0) return null
                return (
                  <text key={`x${t}`} x={xAt(t)} y={HEIGHT - 8} className="chart-axis">
                    {label}
                  </text>
                )
              })}
            </svg>
          </div>
        </>
      )}
      {ps.length > 0 && (
        <ul className="price-legend">
          {legend.map((pt) => (
            <li key={pt.key}>
              <span className={`price-swatch seg-${pt.key}`} aria-hidden="true" />
              {pt.label}
            </li>
          ))}
        </ul>
      )}
      {ps.length > 0 && lines.length > 0 && (
        <ul className="price-legend price-thresholds" aria-label="Task price thresholds">
          {lines.map(({ th, total }, i) => (
            <li key={`l${i}`}>
              <span className={`threshold-swatch threshold-${th.slot}`} aria-hidden="true" />
              {th.task} — {thresholdText(th, total).legend}
            </li>
          ))}
        </ul>
      )}
      <p className="muted small price-note">
        Prices with VAT: Nord Pool exchange price + network fee + state fees + seller margin. Rates are set under
        Settings. Times in {tz}.
      </p>
    </section>
  )
}
