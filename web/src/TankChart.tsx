import { useEffect, useId, useMemo, useRef, useState, type PointerEvent } from 'react'
import type { DeviceState } from './api'
import { formatTemp } from './labels'

const HEIGHT = 240
const PAD = { top: 16, right: 64, bottom: 28, left: 36 }
const GAP_MS = 10 * 60_000 // a hole in the data longer than this breaks the line
const SPARSE = 20 // fewer readings than this: every reading gets a dot

interface Point {
  t: number
  v: number
}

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

const clock = (t: number) => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })

/**
 * Tank temperature over the last `hours`, a hand-written SVG line chart with
 * LOW and HIGH reference lines and a hover/touch crosshair.
 */
export default function TankChart({
  states,
  low,
  high,
  hours,
  now,
}: {
  states: DeviceState[]
  low: number | null
  high: number | null
  hours: number
  now: number
}) {
  const id = useId()
  const [wrapRef, width] = useWidth<HTMLDivElement>(720)
  const [hover, setHover] = useState<Point | null>(null)

  const points = useMemo<Point[]>(
    () =>
      states
        .filter((s) => s.valid && Number.isFinite(s.tankTemp))
        .map((s) => ({ t: Date.parse(s.at), v: s.tankTemp }))
        .filter((p) => Number.isFinite(p.t))
        .sort((a, b) => a.t - b.t),
    [states],
  )

  // The x axis always spans the selected window, ending now; stretches
  // without readings are shown as gaps, never squeezed out.
  const t1 = now
  const t0 = now - hours * 3600_000
  const shown = points.filter((p) => p.t >= t0 && p.t <= t1)
  const values = shown.map((p) => p.v)
  const refs = [low, high].filter((v): v is number => v != null)
  const lo = Math.floor((Math.min(...values, ...refs, Infinity) - 2) / 5) * 5
  const hi = Math.ceil((Math.max(...values, ...refs, -Infinity) + 2) / 5) * 5
  const yMin = Number.isFinite(lo) ? lo : 10
  const yMax = Number.isFinite(hi) && hi > yMin ? hi : yMin + 50

  const plotW = Math.max(100, width - PAD.left - PAD.right)
  const plotH = HEIGHT - PAD.top - PAD.bottom
  const x = (t: number) => PAD.left + ((t - t0) / (t1 - t0)) * plotW
  const y = (v: number) => PAD.top + (1 - (v - yMin) / (yMax - yMin)) * plotH

  // Runs of readings with no hole longer than GAP_MS; a run of one reading
  // has no line, so it is drawn as a dot.
  const runs: Point[][] = []
  for (const p of shown) {
    const run = runs[runs.length - 1]
    if (run && p.t - run[run.length - 1].t <= GAP_MS) run.push(p)
    else runs.push([p])
  }
  let d = ''
  for (const run of runs) {
    if (run.length < 2) continue
    run.forEach((p, i) => (d += `${i === 0 ? 'M' : 'L'}${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`))
  }
  const dots = shown.length < SPARSE ? shown : runs.filter((r) => r.length === 1).map((r) => r[0])

  // Stretches without readings (before the first, between runs, after the last).
  const gaps: Array<[number, number]> = []
  if (shown.length) {
    let from = t0
    for (const run of runs) {
      if (run[0].t - from > GAP_MS) gaps.push([from, run[0].t])
      from = run[run.length - 1].t
    }
    if (t1 - from > GAP_MS) gaps.push([from, t1])
  }

  const step = yMax - yMin > 40 ? 10 : 5
  const yTicks: number[] = []
  for (let v = yMin; v <= yMax; v += step) yTicks.push(v)
  // Time ticks on round local times, about one per 110 px.
  const STEPS = [5, 10, 15, 30, 60, 120, 180, 360, 720].map((m) => m * 60_000)
  const wanted = Math.max(2, Math.floor(plotW / 110))
  const tickStep = STEPS.find((st) => (t1 - t0) / st <= wanted) ?? STEPS[STEPS.length - 1]
  const xTicks: number[] = []
  const tzOff = new Date(t0).getTimezoneOffset() * 60_000
  for (let t = Math.ceil((t0 - tzOff) / tickStep) * tickStep + tzOff; t <= t1; t += tickStep) {
    if (t > t0) xTicks.push(t)
  }

  const minP = shown.length ? Math.min(...shown.map((p) => p.v)) : null
  const maxP = shown.length ? Math.max(...shown.map((p) => p.v)) : null
  const last = shown.length ? shown[shown.length - 1] : null
  const desc = shown.length
    ? `${shown.length} readings from ${clock(shown[0].t)} to ${clock(last!.t)}; lowest ${formatTemp(minP!)} °C, highest ${formatTemp(maxP!)} °C, latest ${formatTemp(last!.v)} °C.` +
      (low != null && high != null ? ` LOW is ${low} °C, HIGH is ${high} °C.` : '') +
      (gaps.length
        ? ` No readings ${gaps
            .slice(0, 3)
            .map(([a, b]) => `${clock(a)}–${clock(b)}`)
            .join(', ')}${gaps.length > 3 ? ` and ${gaps.length - 3} more stretches` : ''}.`
        : '')
    : 'No readings in this period.'

  function onMove(e: PointerEvent<SVGSVGElement>) {
    if (!shown.length) return
    const r = e.currentTarget.getBoundingClientRect()
    const px = ((e.clientX - r.left) / r.width) * width
    const t = t0 + ((px - PAD.left) / plotW) * (t1 - t0)
    let best = shown[0]
    for (const p of shown) if (Math.abs(p.t - t) < Math.abs(best.t - t)) best = p
    setHover(best)
  }

  return (
    <div className="chart" ref={wrapRef}>
      <svg
        className="chart-svg"
        width={width}
        height={HEIGHT}
        viewBox={`0 0 ${width} ${HEIGHT}`}
        role="img"
        aria-labelledby={`${id}-title ${id}-desc`}
        onPointerMove={onMove}
        onPointerDown={onMove}
        onPointerLeave={() => setHover(null)}
      >
        <title id={`${id}-title`}>{`Tank temperature, last ${hours} ${hours === 1 ? 'hour' : 'hours'}`}</title>
        <desc id={`${id}-desc`}>{desc}</desc>

        <g className="chart-gaps" aria-hidden="true">
          {gaps.map(([a, b]) => (
            <rect key={a} data-gap="" className="chart-gap" x={x(a)} y={PAD.top} width={Math.max(1, x(b) - x(a))} height={plotH} />
          ))}
        </g>

        <g className="chart-grid" aria-hidden="true">
          {yTicks.map((v) => (
            <g key={v}>
              <line x1={PAD.left} x2={PAD.left + plotW} y1={y(v)} y2={y(v)} />
              <text className="chart-axis" x={PAD.left - 8} y={y(v)} textAnchor="end" dominantBaseline="middle">
                {v}°
              </text>
            </g>
          ))}
          {xTicks.map((t) => (
            <text key={t} className="chart-axis" x={x(t)} y={HEIGHT - 8} textAnchor="middle">
              {clock(t)}
            </text>
          ))}
        </g>

        {low != null && (
          <g data-ref="low" className="chart-ref">
            <line x1={PAD.left} x2={PAD.left + plotW} y1={y(low)} y2={y(low)} />
            <text x={PAD.left + plotW + 6} y={y(low)} dominantBaseline="middle">
              LOW {low}°
            </text>
          </g>
        )}
        {high != null && (
          <g data-ref="high" className="chart-ref">
            <line x1={PAD.left} x2={PAD.left + plotW} y1={y(high)} y2={y(high)} />
            <text x={PAD.left + plotW + 6} y={y(high)} dominantBaseline="middle">
              HIGH {high}°
            </text>
          </g>
        )}

        <path data-series="tank" className="chart-line" d={d || 'M0,0'} visibility={d ? undefined : 'hidden'} />
        {dots.map((p) => (
          <circle key={p.t} data-point="" className="chart-point" cx={x(p.t)} cy={y(p.v)} r={3} />
        ))}
        {last && !hover && <circle className="chart-dot" cx={x(last.t)} cy={y(last.v)} r={4} />}

        {hover && (
          <g className="chart-hover" aria-hidden="true">
            <line x1={x(hover.t)} x2={x(hover.t)} y1={PAD.top} y2={PAD.top + plotH} />
            <circle className="chart-dot" cx={x(hover.t)} cy={y(hover.v)} r={5} />
          </g>
        )}
      </svg>
      {hover && (
        <div
          className="chart-tip"
          style={{ left: `${Math.min(Math.max(x(hover.t), 70), width - 70)}px`, top: `${Math.max(y(hover.v) - 52, 0)}px` }}
          aria-hidden="true"
        >
          <strong>{formatTemp(hover.v)} °C</strong>
          <span>{clock(hover.t)}</span>
        </div>
      )}
      {!shown.length && <p className="chart-empty muted">No tank readings in the last {hours} hours yet.</p>}
    </div>
  )
}
