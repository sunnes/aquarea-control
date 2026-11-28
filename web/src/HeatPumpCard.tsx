import { useEffect, useId, useRef, useState } from 'react'
import { getState, resetError, setHeater, setMode, setPower, setQuiet, type Mode, type StateResponse } from './api'
import { CommandStatus, inFlight } from './commands'
import { UnreachableNote, useSubmit, type Tracker } from './ControlCards'
import { errorLabel, formatKw, isEspMode, MODE_OPTIONS, modeLabel, powerCircuits } from './labels'

interface Props {
  dev: StateResponse['state']
  unreachable: boolean
  loading: boolean
  /** The values are not current (stale reading or ESP unreachable). */
  lastKnown: boolean
  tracker: Tracker
  now: number
}

// The dashboard's Heat pump card: what the unit is doing (status, compressor,
// defrost, temperatures, power) and its controls in one line. The power toggle
// and the mode dropdown send at once; while a command is in flight its control
// shows the requested value and is locked. A current error is not shown here:
// the Alerts card lists it (see CurrentErrorAlert).
export function HeatPumpCard({ dev, unreachable, loading, lastKnown, tracker, now }: Props) {
  const off = loading || unreachable
  const stale = lastKnown ? ' is-stale' : ''
  const hz = dev?.power && dev.compressorHz != null ? ` · ${dev.compressorHz} Hz` : ''
  const watts = dev ? [dev.heatPowerW, dev.coolPowerW, dev.tankPowerW] : []
  const knownWatts = watts.filter((w): w is number => w != null)
  return (
    <section className="card card-hp" aria-labelledby="hp-title">
      <div className="card-head">
        <h2 id="hp-title" className="card-title">
          Heat pump
        </h2>
        <span className="hp-badges">
          {lastKnown && dev && <span className="badge badge-off">Last known</span>}
          {!lastKnown && dev?.defrost && <span className="badge badge-defrost">Defrost</span>}
          <span data-testid="hp-power">
            {dev && (
              <span className={`pill ${lastKnown ? 'is-stale' : dev.power ? 'pill-on' : 'pill-off'}`}>
                <span className="pill-dot" aria-hidden="true" />
                {dev.power ? `On${hz}` : 'Off'}
              </span>
            )}
          </span>
        </span>
      </div>
      <div className="hp-tiles">
        <Tile id="outdoor" label="Outdoor" value={temp(dev?.outdoorTemp)} tone={tempTone(dev?.outdoorTemp)} stale={stale} />
        <WaterTile flow={dev?.flowTemp} ret={dev?.returnTemp} stale={stale} />
        <Tile
          id="power"
          label="Power"
          value={dev && knownWatts.length === watts.length ? kw(knownWatts.reduce((a, b) => a + b, 0)) : null}
          sub={dev ? powerCircuits(dev) : ''}
          stale={stale}
        />
      </div>
      <div className="hp-controls">
        <PowerRow dev={dev} off={off} tracker={tracker} now={now} />
        <ModeRow dev={dev} off={off} tracker={tracker} now={now} />
        {(dev?.quiet != null || dev?.heater != null) && (
          <div className="hp-switches">
            {dev?.quiet != null && (
              <SwitchRow
                name="quiet"
                label="Quiet"
                hint="Quiet mode: the outdoor fan runs slower (less noise, a little less output)"
                value={dev.quiet}
                send={setQuiet}
                dev={dev}
                off={off}
                tracker={tracker}
                now={now}
              />
            )}
            {dev?.heater != null && (
              <SwitchRow
                name="heater"
                label="Heater"
                hint="Heater switch: the 3 kW backup heater may help with heating"
                value={dev.heater}
                send={setHeater}
                dev={dev}
                off={off}
                tracker={tracker}
                now={now}
              />
            )}
          </div>
        )}
        {dev?.lastErrorCode != null && dev.lastErrorCode !== 0 && (
          <div className="hp-ctl hp-lasterr" data-testid="errors-row">
            <span className="hp-lasterr-text">
              Last error:{' '}
              <span data-testid="error-last" className={lastKnown ? 'is-stale' : undefined}>
                {dev.lastErrorText || errorLabel(dev.lastErrorCode)}
              </span>
            </span>
            <ResetError off={off || !dev} label="Reset" tracker={tracker} now={now} />
          </div>
        )}
      </div>
      {unreachable && <UnreachableNote />}
    </section>
  )
}

type Value = { n: string; unit: string } | null

function temp(v: number | null | undefined): Value {
  return v == null ? null : { n: String(v), unit: '°C' }
}

function kw(w: number): Value {
  const [n, unit] = formatKw(w).split(' ')
  return { n, unit }
}

function tempTone(v: number | null | undefined): string {
  return v != null && v <= 0 ? 'is-cold' : ''
}

function Tile({ id, label, value, sub, tone = '', stale }: { id: string; label: string; value: Value; sub?: string; tone?: string; stale: string }) {
  return (
    <div className={`hp-tile${stale}`} data-testid={`tile-${id}`}>
      <span className="hp-tile-k">{label}</span>
      <span className={`hp-tile-v num ${tone}`}>
        {value ? (
          <>
            {value.n}
            <span className="hp-tile-unit"> {value.unit}</span>
          </>
        ) : (
          '—'
        )}
      </span>
      {sub && <span className="hp-tile-sub">{sub}</span>}
    </div>
  )
}

/** One decimal at most, with a real minus sign: 5 → "5", -4.5 → "−4.5". */
function deltaText(d: number): string {
  const r = Math.round(d * 10) / 10
  return (r < 0 ? '−' : '') + String(Math.abs(r))
}

/**
 * The primary circuit (water today, any heat transfer fluid): flow, return and
 * their difference in one wide tile. Δ = flow − return: what it gives off in the house (positive while heating, negative while cooling).
 */
function WaterTile({ flow, ret, stale }: { flow: number | null | undefined; ret: number | null | undefined; stale: string }) {
  const delta = flow != null && ret != null ? flow - ret : null
  const dir = delta == null || Math.abs(delta) < 0.05 ? '' : delta > 0 ? ' is-warm' : ' is-cool'
  const part = (id: string, label: string, v: number | null | undefined) => (
    <span className="hp-water-part">
      <span className="hp-tile-sub">{label}</span>
      <span className="hp-tile-v num" data-testid={`water-${id}`}>
        {v != null ? (
          <>
            {v}
            <span className="hp-tile-unit"> °C</span>
          </>
        ) : (
          '—'
        )}
      </span>
    </span>
  )
  return (
    <div className={`hp-tile hp-tile-water${stale}`} data-testid="tile-water">
      <span className="hp-water-head">
        <span className="hp-tile-k">Primary circuit</span>
        {delta != null && (
          <span className={`hp-delta num${dir}`} data-testid="water-delta" title="Flow minus return: how much the primary circuit gives off in the house (positive while heating, negative while cooling)">
            Δ {deltaText(delta)} °C
          </span>
        )}
      </span>
      <span className="hp-water-row">
        {part('flow', 'Flow', flow)}
        <span className="hp-water-arrow" aria-hidden="true">
          →
        </span>
        {part('return', 'Return', ret)}
      </span>
    </div>
  )
}

/**
 * What a power or mode row shows, and how it sends. The row shows the value
 * it asked for while the POST runs, while the command is pending, and after
 * it was applied until a reading newer than the server's latest at that point
 * arrives (any such reading was taken after the write). A value whose POST
 * failed is never shown: it belongs to no command.
 */
function useSentValue<T>(sub: ReturnType<typeof useSubmit>, tracker: Tracker, reported: T, readingAt: string | undefined) {
  const [submitting, setSubmitting] = useState<{ value: T } | null>(null)
  const [sent, setSent] = useState<{ id: number; value: T } | null>(null)
  const [hold, setHold] = useState<{ id: number; until?: string } | null>(null)
  const current = sent && sent.id === sub.id ? sent : null
  const entry = current ? tracker.get(current.id) : undefined
  const applied = entry?.cmd?.status === 'applied'

  // First sight of "applied": ask the server for its latest reading; only a
  // reading newer than that one shows the heat pump's own value again.
  useEffect(() => {
    if (!current || !applied || hold?.id === current.id) return
    const id = current.id
    setHold({ id, until: readingAt })
    getState().then(
      (r) => r.state && setHold((h) => (h && h.id === id ? { id, until: r.state!.at } : h)),
      () => {},
    )
  }, [current, applied, hold, readingAt])

  let shown = reported
  if (submitting) shown = submitting.value
  else if (current && inFlight(entry)) shown = current.value
  else if (current && applied) {
    const until = hold?.id === current.id ? hold.until : readingAt
    if (!readingAt || !until || Date.parse(readingAt) <= Date.parse(until)) shown = current.value
  }

  async function send(value: T, post: () => Promise<{ commandId: number }>) {
    setSubmitting({ value })
    await sub.run(async () => {
      const r = await post()
      setSent({ id: r.commandId, value })
      return r
    })
    setSubmitting(null)
  }

  return { shown, sending: !!submitting || sub.busy || inFlight(entry), send }
}

interface RowProps {
  dev: StateResponse['state']
  off: boolean
  tracker: Tracker
  now: number
}

function RowStatus({ sub, tracker, now }: { sub: ReturnType<typeof useSubmit>; tracker: Tracker; now: number }) {
  return (
    <>
      {sub.error && (
        <p className="form-error" role="alert">
          {sub.error}
        </p>
      )}
      {sub.id != null && <CommandStatus entry={tracker.get(sub.id)} now={now} />}
    </>
  )
}

function PowerRow({ dev, off, tracker, now }: RowProps) {
  const sub = useSubmit(tracker)
  const id = useId()
  const v = useSentValue(sub, tracker, !!dev?.power, dev?.at)
  const on = v.shown

  return (
    <div className="hp-ctl" data-testid="power-row">
      <span className="visually-hidden" id={`${id}-l`}>
        Power
      </span>
      <div className="control-field">
        <button
          type="button"
          role="switch"
          aria-checked={on}
          aria-labelledby={`${id}-l`}
          className="ctl-switch"
          disabled={off || v.sending || !dev}
          onClick={() => {
            const want = !on
            void v.send(want, () => setPower(want))
          }}
        >
          <span className="ctl-switch-track" aria-hidden="true">
            <span className="ctl-switch-knob" />
          </span>
          <span className="ctl-switch-text">{on ? 'On' : 'Off'}</span>
        </button>
      </div>
      <div className="control-status">
        <RowStatus sub={sub} tracker={tracker} now={now} />
      </div>
    </div>
  )
}

// Keys that move a closed <select> on Windows and Linux; with them the choice
// is a draft, sent on Enter or when focus leaves (mouse and touch send at once).
const NAV_KEYS = new Set(['ArrowUp', 'ArrowDown', 'Home', 'End', 'PageUp', 'PageDown'])

/** An on/off switch of the heat pump besides power (quiet, heater), with a visible label. */
function SwitchRow({
  name,
  label,
  hint,
  value,
  send,
  dev,
  off,
  tracker,
  now,
}: RowProps & { name: string; label: string; hint: string; value: boolean; send: (on: boolean) => Promise<{ commandId: number }> }) {
  const sub = useSubmit(tracker)
  const id = useId()
  const v = useSentValue(sub, tracker, value, dev?.at)
  const on = v.shown
  return (
    <div className="hp-ctl" data-testid={`${name}-row`}>
      <span className="visually-hidden" id={`${id}-l`}>
        {label}
      </span>
      <div className="control-field">
        <button
          type="button"
          role="switch"
          aria-checked={on}
          aria-labelledby={`${id}-l`}
          title={hint}
          className="ctl-switch"
          disabled={off || v.sending || !dev}
          onClick={() => {
            const want = !on
            void v.send(want, () => send(want))
          }}
        >
          <span className="ctl-switch-track" aria-hidden="true">
            <span className="ctl-switch-knob" />
          </span>
          <span className="ctl-switch-text">
            {label} {on ? 'on' : 'off'}
          </span>
        </button>
      </div>
      <div className="control-status">
        <RowStatus sub={sub} tracker={tracker} now={now} />
      </div>
    </div>
  )
}

function ModeRow({ dev, off, tracker, now }: RowProps) {
  const sub = useSubmit(tracker)
  const id = useId()
  // A mode the ESP reports but this model does not offer (Auto) is shown, not offered.
  const offered = (m: string) => (MODE_OPTIONS as readonly string[]).includes(m)
  const reported: Mode | '' = dev?.mode && isEspMode(dev.mode) ? (dev.mode as Mode) : ''
  const v = useSentValue<Mode | ''>(sub, tracker, reported, dev?.at)
  const [draft, setDraft] = useState<Mode | null>(null)
  const keyboard = useRef(false)
  const value = draft ?? v.shown

  function send(m: Mode) {
    if (m !== v.shown) void v.send(m, () => setMode(m))
  }
  function commit() {
    keyboard.current = false
    if (draft) send(draft)
    setDraft(null)
  }
  function onChange(m: string) {
    if (!offered(m)) return
    if (keyboard.current) setDraft(m as Mode)
    else send(m as Mode)
  }

  return (
    <div className="hp-ctl hp-mode" data-testid="mode-row">
      <label className="visually-hidden" htmlFor={`${id}-s`}>
        Mode
      </label>
      <div className="control-field">
        <select
          id={`${id}-s`}
          className="input select"
          value={value}
          disabled={off || v.sending || !dev}
          onPointerDown={() => (keyboard.current = false)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') commit()
            else if (e.key === 'Escape') {
              keyboard.current = false
              setDraft(null)
            } else if (NAV_KEYS.has(e.key) || e.key.length === 1) keyboard.current = true
          }}
          onBlur={commit}
          onChange={(e) => onChange(e.target.value)}
        >
          {value === '' && (
            <option value="" disabled>
              Unknown
            </option>
          )}
          {value !== '' && !offered(value) && (
            <option value={value} disabled>
              {modeLabel(value)}
            </option>
          )}
          {MODE_OPTIONS.map((m) => (
            <option key={m} value={m}>
              {modeLabel(m)}
            </option>
          ))}
        </select>
      </div>
      <div className="control-status">
        <RowStatus sub={sub} tracker={tracker} now={now} />
      </div>
    </div>
  )
}

/** Reset of the heat pump error with an inline confirm and the command status. */
export function ResetError({ off, label, tracker, now }: { off: boolean; label: string; tracker: Tracker; now: number }) {
  const sub = useSubmit(tracker)
  const [confirming, setConfirming] = useState(false)
  return (
    <span className="hp-reset">
      {confirming ? (
        <span className="ctl-confirm" role="group" aria-label="Confirm error reset">
          <span className="ctl-confirm-text">Reset the heat pump error?</span>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={off || sub.busy}
            onClick={() => {
              setConfirming(false)
              void sub.run(resetError)
            }}
          >
            Reset
          </button>
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => setConfirming(false)}>
            Cancel
          </button>
        </span>
      ) : (
        <button type="button" className="btn btn-secondary btn-sm" disabled={off || sub.busy} onClick={() => setConfirming(true)}>
          {label}
        </button>
      )}
      <span className="control-status">
        <RowStatus sub={sub} tracker={tracker} now={now} />
      </span>
    </span>
  )
}
