import { useEffect, useId, useState, type FormEvent } from 'react'
import {
  getPollSettings,
  putPollSettings,
  ApiError,
  clearAlerts,
  endMaintenance,
  getMaintenance,
  MAINTENANCE_HOURS,
  startMaintenance,
  getDisplay,
  getState,
  getPriceComponents,
  getPriceFetch,
  MAX_PRICE_TIMES,
  PRICE_INTERVALS,
  putPriceFetch,
  getTaskSettings,
  getTimeouts,
  putDisplay,
  putPriceComponents,
  putTaskSettings,
  putTimeouts,
  refreshPrices,
  type Alert,
  type Maintenance,
  type PriceComponents,
  type PriceFetch,
  type PriceFetchMode,
  type Timeouts,
} from '../api'
import { alertTitle, formatMinutes, formatStamp } from '../labels'

const MIN_MINUTES = 1
const MAX_MINUTES = 30 * 24 * 60

type Key = keyof Timeouts

const FIELDS: Array<{ key: Key; label: string; help: string }> = [
  {
    key: 'engineMinutes',
    label: 'Rule writes',
    help: 'Commands from a running task are dropped after this long if the heat pump cannot be reached; the task checks again on the next reading. Rule writes wait at most 10 minutes even if set longer.',
  },
  {
    key: 'manualMinutes',
    label: 'Manual commands',
    help: 'Power and mode changes from the dashboard and scheduled tasks wait up to this long for the heat pump, then are marked failed.',
  },
  {
    key: 'configMinutes',
    label: 'Settings changes',
    help: 'Settings changes wait up to this long for the heat pump to come back, then expire.',
  },
]

function valid(v: string): boolean {
  if (v.trim() === '') return false
  const n = Number(v)
  return Number.isInteger(n) && n >= MIN_MINUTES && n <= MAX_MINUTES
}

export default function Settings() {
  const [form, setForm] = useState<Record<Key, string> | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)

  useEffect(() => {
    let alive = true
    getTimeouts().then(
      (t) => alive && setForm(toForm(t)),
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setLoadError(err instanceof ApiError ? err.message : 'Unexpected error.')
      },
    )
    return () => {
      alive = false
    }
  }, [])

  const allValid = !!form && FIELDS.every((f) => valid(form[f.key]))

  async function onSave(e: FormEvent) {
    e.preventDefault()
    if (!form || !allValid || saving) return
    setSaving(true)
    setMsg(null)
    try {
      const saved = await putTimeouts({
        engineMinutes: Number(form.engineMinutes),
        manualMinutes: Number(form.manualMinutes),
        configMinutes: Number(form.configMinutes),
      })
      setForm(toForm(saved))
      setMsg({ ok: true, text: 'Saved. New lifetimes apply to commands queued from now on.' })
    } catch (err) {
      setMsg({ ok: false, text: `Not saved: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
    }
    setSaving(false)
  }

  return (
    <div className="page">
      <h1 className="page-title">Settings</h1>
      <p className="page-intro muted">
        How long a command waits in the queue while the heat pump connection (ESP) is unreachable. Each can be set from 1
        minute to 30 days; commands already waiting keep their deadline.
      </p>
      <MaintenanceCard />
      {loadError && (
        <div className="banner banner-danger" role="alert">
          Cannot load the command lifetimes: {loadError}
        </div>
      )}
      <section className="card" aria-labelledby="lifetimes-title">
        <h2 id="lifetimes-title" className="card-title">
          Command lifetimes
        </h2>
        {!form ? (
          !loadError && <p className="muted">Loading…</p>
        ) : (
          <form onSubmit={onSave} noValidate>
            {FIELDS.map((f) => (
              <DurationField
                key={f.key}
                name={f.key}
                label={f.label}
                help={f.help}
                value={form[f.key]}
                onChange={(v) => {
                  setForm({ ...form, [f.key]: v })
                  setMsg(null)
                }}
              />
            ))}
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={!allValid || saving}>
                {saving ? 'Saving…' : 'Save'}
              </button>
              {msg && (
                <span className={msg.ok ? 'save-ok' : 'form-error'} role={msg.ok ? 'status' : 'alert'}>
                  {msg.text}
                </span>
              )}
            </div>
          </form>
        )}
      </section>
      <AlertsCard />
      <PollSettingsCard />
      <TaskSettingsCard />
      <PriceComponentsCard />
    </div>
  )
}

/** Maintenance mode: pause every task for 1–24 hours or with no end, and end it. */
function MaintenanceCard() {
  const id = useId()
  const [m, setM] = useState<Maintenance | null>(null)
  // null: no end (on until ended here).
  const [hours, setHours] = useState<number | null>(2)
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)

  useEffect(() => {
    let alive = true
    getMaintenance().then(
      (v) => alive && setM(v),
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setMsg({ ok: false, text: `Cannot load: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
      },
    )
    return () => {
      alive = false
    }
  }, [])

  // The pause ends by itself: switch the card back when its time is up.
  useEffect(() => {
    if (!m?.active || !m.until) return
    const left = new Date(m.until).getTime() - Date.now()
    const t = setTimeout(() => setM({ active: false, until: null }), Math.max(0, Math.min(left, 2 ** 31 - 1)))
    return () => clearTimeout(t)
  }, [m])

  async function run(f: () => Promise<Maintenance>, ok: (v: Maintenance) => string, verb: string) {
    if (busy) return
    setBusy(true)
    setMsg(null)
    try {
      const v = await f()
      setM(v)
      setMsg({ ok: true, text: ok(v) })
    } catch (err) {
      setMsg({ ok: false, text: `Not ${verb}: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
    }
    setBusy(false)
  }

  const active = !!m?.active
  const choices: Array<number | null> = [...MAINTENANCE_HOURS, null]
  return (
    <section className={`card${active ? ' card-maintenance' : ''}`} aria-labelledby={`${id}-t`}>
      <h2 id={`${id}-t`} className="card-title">
        Maintenance mode
      </h2>
      <p className="muted small">
        Pauses every task, for servicing or work on the heat pump: tasks send no commands while it is on. A task that
        is running is left as it is and carries on afterwards. Readings, History and the Dashboard controls keep
        working. Tasks run again when the time is up, or when you end it.
      </p>
      {active && m && (
        <p className="maintenance-status" role="status">
          <strong>On:</strong> tasks paused {m.until ? `until ${formatStamp(m.until)}` : 'until you end it'}.
        </p>
      )}
      {m && (
        <div className="maintenance-row">
          <div className="range" role="group" aria-label={active ? 'New pause length from now' : 'Pause length'}>
            {choices.map((h) => (
              <button
                key={h ?? 'none'}
                type="button"
                className="range-btn"
                aria-pressed={hours === h}
                onClick={() => {
                  setHours(h)
                  setMsg(null)
                }}
              >
                {h === null ? 'No end' : `${h} h`}
              </button>
            ))}
          </div>
          <div className="form-actions">
            <button
              type="button"
              className="btn btn-primary"
              disabled={busy}
              onClick={() =>
                void run(
                  () => startMaintenance(hours),
                  (v) => `Tasks paused ${v.until ? `until ${formatStamp(v.until)}` : 'until you end it'}.`,
                  active ? 'changed' : 'started',
                )
              }
            >
              {hours === null
                ? active
                  ? 'Pause with no end'
                  : 'Start with no end'
                : active
                  ? `Pause ${hours} h from now`
                  : `Start for ${hours} h`}
            </button>
            {active && (
              <button
                type="button"
                className="btn btn-secondary"
                disabled={busy}
                onClick={() => void run(endMaintenance, () => 'Maintenance ended; tasks run again.', 'ended')}
              >
                End now
              </button>
            )}
          </div>
        </div>
      )}
      {!m && !msg && <p className="muted">Loading…</p>}
      {msg && (
        <p className={msg.ok ? 'save-ok' : 'form-error'} role={msg.ok ? 'status' : 'alert'}>
          {msg.text}
        </p>
      )}
    </section>
  )
}

/** Acknowledge the active alerts: they leave the Dashboard until raised again. */
function AlertsCard() {
  const id = useId()
  const [alerts, setAlerts] = useState<Alert[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)

  useEffect(() => {
    let alive = true
    getState().then(
      (s) => alive && setAlerts(s.alerts ?? []),
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setMsg({ ok: false, text: `Cannot load: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
      },
    )
    return () => {
      alive = false
    }
  }, [])

  async function onClear() {
    if (busy) return
    setBusy(true)
    setMsg(null)
    try {
      const r = await clearAlerts()
      setAlerts([])
      setMsg({ ok: true, text: r.cleared === 1 ? 'Cleared 1 alert.' : `Cleared ${r.cleared} alerts.` })
    } catch (err) {
      setMsg({ ok: false, text: `Not cleared: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
    }
    setBusy(false)
  }

  return (
    <section className="card" aria-labelledby={`${id}-t`}>
      <h2 id={`${id}-t`} className="card-title">
        Alerts
      </h2>
      <p className="muted small">
        Alerts stay on the Dashboard until their cause is gone. Clearing acknowledges them; one whose cause is still
        there comes back on the next check. A heat pump error is cleared with Reset error on the Dashboard instead.
      </p>
      {alerts && alerts.length > 0 && (
        <ul className="muted small" aria-label="Alerts to clear">
          {alerts.map((a) => (
            <li key={a.key}>{alertTitle(a.key)}</li>
          ))}
        </ul>
      )}
      <div className="form-actions">
        <button
          type="button"
          className="btn btn-secondary"
          onClick={() => void onClear()}
          disabled={busy || alerts === null || alerts.length === 0}
        >
          {busy ? 'Clearing…' : 'Clear alerts'}
        </button>
        {alerts && alerts.length === 0 && !msg && <span className="muted small">No active alerts.</span>}
        {msg && (
          <span className={msg.ok ? 'save-ok' : 'form-error'} role={msg.ok ? 'status' : 'alert'}>
            {msg.text}
          </span>
        )}
      </div>
    </section>
  )
}

const MIN_POLL_SECONDS = 1
const MAX_POLL_SECONDS = 300

/** How often the app reads the heat pump through the proxy. */
function PollSettingsCard() {
  const id = useId()
  const [value, setValue] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)

  useEffect(() => {
    let alive = true
    getPollSettings().then(
      (p) => alive && setValue(String(p.intervalSeconds)),
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setMsg({ ok: false, text: `Cannot load: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
      },
    )
    return () => {
      alive = false
    }
  }, [])

  const n = value === null || value.trim() === '' ? NaN : Number(value)
  const ok = Number.isInteger(n) && n >= MIN_POLL_SECONDS && n <= MAX_POLL_SECONDS

  async function onSave(e: FormEvent) {
    e.preventDefault()
    if (!ok || saving) return
    setSaving(true)
    setMsg(null)
    try {
      const saved = await putPollSettings({ intervalSeconds: n })
      setValue(String(saved.intervalSeconds))
      setMsg({ ok: true, text: 'Saved.' })
    } catch (err) {
      setMsg({ ok: false, text: `Not saved: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
    }
    setSaving(false)
  }

  return (
    <section className="card" aria-labelledby={`${id}-t`}>
      <h2 id={`${id}-t`} className="card-title">
        Heat pump refresh
      </h2>
      {value === null ? (
        !msg && <p className="muted">Loading…</p>
      ) : (
        <form onSubmit={onSave} noValidate>
          <div className="field">
            <label className="field-label" htmlFor={`${id}-poll`}>
              Refresh every (seconds)
            </label>
            <p id={`${id}-help`} className="field-note">
              How often the app reads the heat pump through the proxy. Default 60 s; 1 to 300 s. The proxy is called at
              most once every 2 s, and every read is stored, so short intervals mean a busier ESP and more history.
            </p>
            <input
              id={`${id}-poll`}
              className="input input-num"
              type="number"
              inputMode="numeric"
              min={MIN_POLL_SECONDS}
              max={MAX_POLL_SECONDS}
              step={1}
              value={value}
              onChange={(e) => {
                setValue(e.target.value)
                setMsg(null)
              }}
              aria-invalid={ok ? undefined : true}
              aria-describedby={`${id}-help${ok ? '' : ` ${id}-err`}`}
            />
            {!ok && (
              <p id={`${id}-err`} className="form-error">
                Enter whole seconds from {MIN_POLL_SECONDS} to {MAX_POLL_SECONDS}.
              </p>
            )}
          </div>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={!ok || saving}>
              {saving ? 'Saving…' : 'Save'}
            </button>
            {msg && (
              <span className={msg.ok ? 'save-ok' : 'form-error'} role={msg.ok ? 'status' : 'alert'}>
                {msg.text}
              </span>
            )}
          </div>
        </form>
      )}
      {value === null && msg && (
        <p className="form-error" role="alert">
          {msg.text}
        </p>
      )}
    </section>
  )
}

const MAX_PAUSE_MINUTES = 1440

function TaskSettingsCard() {
  const id = useId()
  const [value, setValue] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)

  useEffect(() => {
    let alive = true
    getTaskSettings().then(
      (t) => alive && setValue(String(t.protectionMinutes)),
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setMsg({ ok: false, text: `Cannot load: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
      },
    )
    return () => {
      alive = false
    }
  }, [])

  const n = value === null || value.trim() === '' ? NaN : Number(value)
  const ok = Number.isInteger(n) && n >= 0 && n <= MAX_PAUSE_MINUTES

  async function onSave(e: FormEvent) {
    e.preventDefault()
    if (!ok || saving) return
    setSaving(true)
    setMsg(null)
    try {
      const saved = await putTaskSettings({ protectionMinutes: n })
      setValue(String(saved.protectionMinutes))
      setMsg({ ok: true, text: 'Saved.' })
    } catch (err) {
      setMsg({ ok: false, text: `Not saved: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
    }
    setSaving(false)
  }

  return (
    <section className="card" aria-labelledby={`${id}-t`}>
      <h2 id={`${id}-t`} className="card-title">
        Tasks
      </h2>
      {value === null ? (
        !msg && <p className="muted">Loading…</p>
      ) : (
        <form onSubmit={onSave} noValidate>
          <div className="field">
            <label className="field-label" htmlFor={`${id}-pause`}>
              Protection period (minutes)
            </label>
            <p id={`${id}-help`} className="field-note">
              The heat pump state is changed at most once per this period. Changes the tasks want wait until it has passed.
              0 to 1440 minutes.
            </p>
            <input
              id={`${id}-pause`}
              className="input input-num"
              type="number"
              inputMode="numeric"
              min={0}
              max={MAX_PAUSE_MINUTES}
              step={1}
              value={value}
              onChange={(e) => {
                setValue(e.target.value)
                setMsg(null)
              }}
              aria-invalid={ok ? undefined : true}
              aria-describedby={`${id}-help${ok ? '' : ` ${id}-err`}`}
            />
            {!ok && (
              <p id={`${id}-err`} className="form-error">
                Enter whole minutes from 0 to 1440.
              </p>
            )}
          </div>
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={!ok || saving}>
              {saving ? 'Saving…' : 'Save'}
            </button>
            {msg && (
              <span className={msg.ok ? 'save-ok' : 'form-error'} role={msg.ok ? 'status' : 'alert'}>
                {msg.text}
              </span>
            )}
          </div>
        </form>
      )}
      {value === null && msg && (
        <p className="form-error" role="alert">
          {msg.text}
        </p>
      )}
    </section>
  )
}

const PRICE_FIELDS: Array<{ key: keyof PriceComponents; label: string; unit: string; max: number }> = [
  { key: 'vatPercent', label: 'VAT', unit: '%', max: 50 },
  { key: 'network', label: 'Network fee', unit: 'c/kWh', max: 100 },
  { key: 'renewable', label: 'Renewable energy fee', unit: 'c/kWh', max: 100 },
  { key: 'supplySecurity', label: 'Supply security fee', unit: 'c/kWh', max: 100 },
  { key: 'excise', label: 'Excise', unit: 'c/kWh', max: 100 },
  { key: 'margin', label: 'Seller margin', unit: 'c/kWh', max: 100 },
]

/** The per-kWh fees summed, or "—" while one is not a number. */
function feesTotal(form: Record<keyof PriceComponents, string>): string {
  let sum = 0
  for (const fd of PRICE_FIELDS) {
    if (fd.unit === '%') continue
    const v = form[fd.key].trim() === '' ? NaN : Number(form[fd.key])
    if (!Number.isFinite(v)) return '—'
    sum += v
  }
  // In the browser's number format, like the inputs above it (9,57 or 9.57).
  return sum.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
}

/** One line of the fee ledger: label, a right-aligned number, its unit. */
function FeeRow({
  id,
  fd,
  value,
  error,
  onChange,
}: {
  id: string
  fd: (typeof PRICE_FIELDS)[number]
  value: string
  error?: string
  onChange: (v: string) => void
}) {
  return (
    <>
      <div className="fee-row">
        <label className="fee-label" htmlFor={id}>
          {fd.label}
        </label>
        <input
          id={id}
          className="input fee-input"
          type="number"
          inputMode="decimal"
          step="0.01"
          min={0}
          max={fd.max}
          value={value}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? `${id}-err` : undefined}
          onChange={(e) => onChange(e.target.value)}
        />
        <span className="fee-unit">{fd.unit}</span>
      </div>
      {error && (
        <p id={`${id}-err`} className="form-error fee-error">
          {error}
        </p>
      )}
    </>
  )
}

function PriceComponentsCard() {
  const id = useId()
  const [form, setForm] = useState<Record<keyof PriceComponents, string> | null>(null)
  const [submitted, setSubmitted] = useState(false)
  const [saving, setSaving] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)

  useEffect(() => {
    let alive = true
    getPriceComponents().then(
      (c) => {
        if (!alive) return
        const f = {} as Record<keyof PriceComponents, string>
        // Fees with two decimals so the column reads evenly (0 → 0.00); VAT as is.
        for (const fd of PRICE_FIELDS) f[fd.key] = fd.unit === '%' ? String(c[fd.key]) : c[fd.key].toFixed(2)
        setForm(f)
      },
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setMsg({ ok: false, text: `Cannot load: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
      },
    )
    return () => {
      alive = false
    }
  }, [])

  const errors: Partial<Record<keyof PriceComponents, string>> = {}
  if (form) {
    for (const fd of PRICE_FIELDS) {
      const v = form[fd.key].trim() === '' ? NaN : Number(form[fd.key])
      if (!Number.isFinite(v) || v < 0 || v > fd.max) errors[fd.key] = `Must be between 0 and ${fd.max}.`
    }
  }

  async function onSave(e: FormEvent) {
    e.preventDefault()
    setSubmitted(true)
    if (!form || Object.keys(errors).length > 0 || saving) return
    setSaving(true)
    setMsg(null)
    const body = {} as PriceComponents
    for (const fd of PRICE_FIELDS) body[fd.key] = Number(form[fd.key])
    try {
      await putPriceComponents(body)
      setMsg({ ok: true, text: 'Saved. The price chart uses the new rates.' })
    } catch (err) {
      setMsg({ ok: false, text: `Not saved: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
    }
    setSaving(false)
  }

  return (
    <section className="card" aria-labelledby={`${id}-t`}>
      <h2 id={`${id}-t`} className="card-title">
        Electricity price
      </h2>
      <PriceChartSwitch />
      <PriceFetchSection />
      <div className="price-part" role="group" aria-labelledby={`${id}-parts`}>
        <h3 id={`${id}-parts`} className="card-subtitle">
          What is added to the exchange price
        </h3>
        <p className="field-note">
          The Tasks chart adds these to the exchange price, as börsihind.ee does. Fees include VAT; VAT is added to the
          exchange price. Change them when a fee changes.
        </p>
        {!form ? (
          <p className="muted">Loading…</p>
        ) : (
          <form onSubmit={onSave} noValidate>
            <div className="fee-ledger">
              <p className="fee-group">Tax on the exchange price</p>
              {PRICE_FIELDS.filter((fd) => fd.unit === '%').map((fd) => (
                <FeeRow key={fd.key} id={`${id}-${fd.key}`} fd={fd} value={form[fd.key]} error={submitted ? errors[fd.key] : undefined}
                  onChange={(v) => {
                    setForm({ ...form, [fd.key]: v })
                    setMsg(null)
                  }}
                />
              ))}
              <p className="fee-group">Fees per kWh, VAT included</p>
              {PRICE_FIELDS.filter((fd) => fd.unit !== '%').map((fd) => (
                <FeeRow key={fd.key} id={`${id}-${fd.key}`} fd={fd} value={form[fd.key]} error={submitted ? errors[fd.key] : undefined}
                  onChange={(v) => {
                    setForm({ ...form, [fd.key]: v })
                    setMsg(null)
                  }}
                />
              ))}
              <hr className="fee-rule" />
              <div className="fee-row fee-total" data-testid="fees-total">
                <span className="fee-label">Fees together</span>
                <span className="fee-sum num">{feesTotal(form)}</span>
                <span className="fee-unit">c/kWh</span>
              </div>
            </div>
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={saving}>
                {saving ? 'Saving…' : 'Save'}
              </button>
              {msg && (
                <span className={msg.ok ? 'save-ok' : 'form-error'} role={msg.ok ? 'status' : 'alert'}>
                  {msg.text}
                </span>
              )}
            </div>
          </form>
        )}
      </div>
    </section>
  )
}

const FETCH_MODES: Array<{ mode: PriceFetchMode; label: string; help: string }> = [
  {
    mode: 'auto',
    label: 'Automatic',
    help: 'Checks every 30 minutes and fetches only what is missing: today, and tomorrow once it is published (after 14:00 Tallinn time).',
  },
  { mode: 'interval', label: 'Every…', help: "Fetches today's and tomorrow's prices every chosen period, even when they are already stored." },
  { mode: 'times', label: 'At times', help: "Fetches today's and tomorrow's prices every day at the times listed." },
  { mode: 'off', label: 'Off', help: 'Nothing is fetched automatically. Fetch now still works.' },
]

function intervalLabel(m: number): string {
  return m < 60 ? `${m} min` : `${m / 60} h`
}

function kindLabel(k?: string): string {
  return k === 'manual' ? 'Fetch now' : 'the schedule'
}

const URL_RE = /^https?:\/\/[^\s/@#?]+([/?][^\s#]*)?$/i
const urlOk = (u: string) => u.trim() === '' || URL_RE.test(u.trim())

/** The last fetch in one sentence. */
function LastFetch({ s, providers }: { s: PriceFetch['status']; providers: PriceFetch['providers'] }) {
  if (!s.lastAt) return <p className="muted small">Nothing fetched since the app started.</p>
  const when = formatStamp(s.lastAt)
  const from = providers.find((p) => p.id === s.lastSource)?.name
  if (!s.lastOk) {
    return (
      <p className="form-error small">
        The fetch {from ? `from ${from} ` : ''}at {when} (by {kindLabel(s.lastKind)}) failed: {s.lastError}
      </p>
    )
  }
  return (
    <p className="small">
      Fetched {s.lastSlots} prices {from ? `from ${from} ` : ''}at {when}, by {kindLabel(s.lastKind)}.
    </p>
  )
}

/** Where prices come from and when they are fetched (part of the Electricity price card). */
function PriceFetchSection() {
  const id = useId()
  const [pf, setPf] = useState<PriceFetch | null>(null)
  const [mode, setMode] = useState<PriceFetchMode>('auto')
  const [every, setEvery] = useState<number>(60)
  const [times, setTimes] = useState<string[]>(['14:15'])
  const [provider, setProvider] = useState('elering')
  const [url, setUrl] = useState('')
  const [saving, setSaving] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [fetching, setFetching] = useState(false)
  const [fetchMsg, setFetchMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)

  function load(v: PriceFetch) {
    setPf(v)
    setMode(v.schedule.mode)
    if (v.schedule.everyMinutes) setEvery(v.schedule.everyMinutes)
    if (v.schedule.times && v.schedule.times.length > 0) setTimes(v.schedule.times)
    setProvider(v.provider)
    setUrl(v.url)
  }

  useEffect(() => {
    let alive = true
    getPriceFetch().then(
      (v) => alive && load(v),
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setLoadError(`Cannot load where and when prices are fetched: ${err instanceof ApiError ? err.message : 'unexpected error'}.`)
      },
    )
    return () => {
      alive = false
    }
  }, [])

  async function onFetchNow() {
    setFetching(true)
    setFetchMsg(null)
    try {
      const r = await refreshPrices()
      setFetchMsg({ ok: true, text: `Fetched ${r.slots} prices for today and tomorrow.` })
      // The status now shows this fetch.
      getPriceFetch().then(
        (v) => setPf(v),
        () => {},
      )
    } catch (err) {
      setFetchMsg({ ok: false, text: `Not fetched: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
    }
    setFetching(false)
  }

  const timesOk =
    times.length > 0 && times.every((t) => /^([01]\d|2[0-3]):[0-5]\d$/.test(t)) && new Set(times).size === times.length
  const ok = (mode !== 'times' || timesOk) && urlOk(url)

  async function onSave(e: FormEvent) {
    e.preventDefault()
    if (!ok || saving) return
    setSaving(true)
    setMsg(null)
    try {
      const v = await putPriceFetch({
        schedule: { mode, ...(mode === 'interval' ? { everyMinutes: every } : {}), ...(mode === 'times' ? { times } : {}) },
        provider,
        url: url.trim(),
      })
      load(v)
      setMsg({ ok: true, text: 'Saved. The source and schedule apply from now.' })
    } catch (err) {
      setMsg({ ok: false, text: `Not saved: ${err instanceof ApiError ? err.message : 'unexpected error'}.` })
    }
    setSaving(false)
  }

  if (!pf) {
    return loadError ? (
      <p className="form-error" role="alert">
        {loadError}
      </p>
    ) : null
  }
  const help = FETCH_MODES.find((m) => m.mode === mode)?.help
  const prov = pf.providers.find((p) => p.id === provider) ?? pf.providers[0]
  // The saved URL belongs to the saved provider; another provider starts on its default.
  const savedHere = provider === pf.provider && !!pf.url

  return (
    <form className="price-fetch" onSubmit={onSave} noValidate>
      {!pf.enabled && (
        <p className="banner banner-warn">
          Price fetching is off on the server (PRICES_URL=off). These settings take effect once it is on.
        </p>
      )}

      <div className="price-part" role="group" aria-labelledby={`${id}-where`}>
        <h3 id={`${id}-where`} className="card-subtitle">
          Where prices come from
        </h3>
        <p className="field-label" id={`${id}-src`}>
          Source
        </p>
        <div className="range" role="group" aria-labelledby={`${id}-src`}>
          {pf.providers.map((p) => (
            <button
              key={p.id}
              type="button"
              className="range-btn"
              aria-pressed={provider === p.id}
              onClick={() => {
                if (p.id === provider) return
                setProvider(p.id)
                setUrl(p.id === pf.provider ? pf.url : '')
                setMsg(null)
              }}
            >
              {p.name}
            </button>
          ))}
        </div>
        <p className="field-note">
          {prov?.note} Each fetch asks it for today and tomorrow and stores every 15-minute price; stored prices are
          kept, so the history grows by a day each day. Past days are not fetched.
        </p>
        <div className="field">
          <label className="field-label" htmlFor={`${id}-url`}>
            {prov?.name} price API URL
          </label>
          <input
            id={`${id}-url`}
            className="input input-url"
            type="url"
            inputMode="url"
            spellCheck={false}
            autoComplete="off"
            maxLength={500}
            placeholder="Empty: use the default"
            value={url}
            onChange={(e) => {
              setUrl(e.target.value)
              setMsg(null)
            }}
            aria-invalid={urlOk(url) ? undefined : true}
            aria-describedby={`${id}-url-use`}
          />
          <p id={`${id}-url-use`} className="field-note url-note">
            {provider !== pf.provider ? (
              <>
                After saving: {url.trim() ? 'your address' : <>the default <code>{prov?.defaultUrl}</code></>}. Until
                then prices still come from {pf.providers.find((p) => p.id === pf.provider)?.name}.
              </>
            ) : savedHere ? (
              <>
                In use: your address. Empty the field to go back to the default <code>{prov?.defaultUrl}</code>.
              </>
            ) : (
              <>
                In use: the default <code>{prov?.defaultUrl}</code>
              </>
            )}
          </p>
          {!urlOk(url) && <p className="form-error">Enter an http(s) URL without a user name or password.</p>}
        </div>
      </div>

      <div className="price-part" role="group" aria-labelledby={`${id}-when`}>
        <h3 id={`${id}-when`} className="card-subtitle">
          When prices are fetched
        </h3>
        {pf.enabled && (
          <div className="fetch-status" data-testid="price-fetch-status">
            <LastFetch s={pf.status} providers={pf.providers} />
            <p className="small">
              {pf.status.nextAt
                ? `Next ${pf.schedule.mode === 'auto' ? 'check' : 'fetch'}: ${formatStamp(pf.status.nextAt)}.`
                : pf.schedule.mode === 'off'
                  ? 'Automatic fetching is off.'
                  : ''}
            </p>
            <div className="form-actions fetch-now">
              <button type="button" className="btn btn-secondary" onClick={() => void onFetchNow()} disabled={fetching}>
                {fetching ? 'Fetching…' : 'Fetch now'}
              </button>
              <span className="muted small">Today and tomorrow, from the source above.</span>
              {fetchMsg && (
                <span className={fetchMsg.ok ? 'save-ok' : 'form-error'} role={fetchMsg.ok ? 'status' : 'alert'}>
                  {fetchMsg.text}
                </span>
              )}
            </div>
          </div>
        )}
        <p className="field-label" id={`${id}-sched`}>
          Schedule
        </p>
        <div className="range" role="group" aria-labelledby={`${id}-sched`}>
          {FETCH_MODES.map((m) => (
            <button
              key={m.mode}
              type="button"
              className="range-btn"
              aria-pressed={mode === m.mode}
              onClick={() => {
                setMode(m.mode)
                setMsg(null)
              }}
            >
              {m.label}
            </button>
          ))}
        </div>
        {help && <p className="field-note">{help}</p>}
        {mode === 'interval' && (
          <div className="field">
            <label className="field-label" htmlFor={`${id}-every`}>
              Every
            </label>
            <select
              id={`${id}-every`}
              className="input input-every"
              value={every}
              onChange={(e) => {
                setEvery(Number(e.target.value))
                setMsg(null)
              }}
            >
              {PRICE_INTERVALS.map((m) => (
                <option key={m} value={m}>
                  {intervalLabel(m)}
                </option>
              ))}
            </select>
          </div>
        )}
        {mode === 'times' && (
          <div className="field" role="group" aria-label="Daily fetch times">
            <p className="field-label">Times ({pf.timezone})</p>
            <ul className="price-times">
              {times.map((t, i) => (
                <li key={i}>
                  <input
                    className="input"
                    type="time"
                    aria-label={`Fetch time ${i + 1}`}
                    value={t}
                    onChange={(e) => {
                      setTimes(times.map((x, j) => (j === i ? e.target.value : x)))
                      setMsg(null)
                    }}
                  />
                  <button
                    type="button"
                    className="btn btn-secondary"
                    aria-label={`Remove time ${t || i + 1}`}
                    disabled={times.length === 1}
                    onClick={() => setTimes(times.filter((_, j) => j !== i))}
                  >
                    Remove
                  </button>
                </li>
              ))}
            </ul>
            <button
              type="button"
              className="btn btn-secondary"
              disabled={times.length >= MAX_PRICE_TIMES}
              onClick={() => setTimes([...times, ''])}
            >
              Add time
            </button>
            {!timesOk && <p className="form-error">Enter each time once, as HH:MM.</p>}
          </div>
        )}
        <div className="form-actions">
          <button type="submit" className="btn btn-primary" disabled={!ok || saving}>
            {saving ? 'Saving…' : 'Save source and schedule'}
          </button>
          {msg && (
            <span className={msg.ok ? 'save-ok' : 'form-error'} role={msg.ok ? 'status' : 'alert'}>
              {msg.text}
            </span>
          )}
        </div>
      </div>
    </form>
  )
}

/** The show/hide switch for the Tasks price chart (part of the Electricity price card). */
function PriceChartSwitch() {
  const id = useId()
  const [show, setShow] = useState<boolean | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let alive = true
    getDisplay().then(
      (d) => alive && setShow(d.showPrices),
      (err) => {
        if (alive && !(err instanceof ApiError && err.status === 401))
          setError(err instanceof ApiError ? err.message : 'Unexpected error.')
      },
    )
    return () => {
      alive = false
    }
  }, [])

  async function toggle() {
    if (show === null || busy) return
    setBusy(true)
    setError(null)
    try {
      const d = await putDisplay({ showPrices: !show })
      setShow(d.showPrices)
    } catch (err) {
      setError(`Not saved: ${err instanceof ApiError ? err.message : 'unexpected error'}.`)
    }
    setBusy(false)
  }

  return (
    <>
      <div className="switch-row">
        <div>
          <p className="switch-label" id={`${id}-sw`}>
            Show electricity prices on Tasks
          </p>
          <p className="muted small">Prices are still collected while the chart is hidden.</p>
        </div>
        <button
          type="button"
          role="switch"
          aria-checked={show ?? false}
          aria-labelledby={`${id}-sw`}
          className="switch"
          disabled={show === null || busy}
          onClick={() => void toggle()}
        >
          <span className="switch-thumb" aria-hidden="true" />
        </button>
      </div>
      {error && (
        <p className="form-error" role="alert">
          {error}
        </p>
      )}
    </>
  )
}

function toForm(t: Timeouts): Record<Key, string> {
  return {
    engineMinutes: String(t.engineMinutes),
    manualMinutes: String(t.manualMinutes),
    configMinutes: String(t.configMinutes),
  }
}

function DurationField({
  name,
  label,
  help,
  value,
  onChange,
}: {
  name: Key
  label: string
  help: string
  value: string
  onChange: (v: string) => void
}) {
  const id = useId()
  const ok = valid(value)
  const total = Number(value)
  const known = value.trim() !== '' && Number.isFinite(total) && total >= 0
  const d = known ? Math.floor(total / 1440) : 0
  const h = known ? Math.floor((total % 1440) / 60) : 0
  const m = known ? total % 60 : 0

  // Editing a part recomputes the total in minutes.
  function setPart(part: 'd' | 'h' | 'm', raw: string) {
    const p = raw.trim() === '' ? 0 : Number(raw)
    if (!Number.isFinite(p) || p < 0) return
    const parts = { d, h, m, [part]: Math.floor(p) }
    onChange(String(parts.d * 1440 + parts.h * 60 + parts.m))
  }

  return (
    <div className="field duration-field">
      <label className="field-label" htmlFor={`${id}-min`}>
        {label} (minutes)
      </label>
      <p id={`${id}-help`} className="field-note">
        {help}
      </p>
      <div className="duration-row">
        <input
          id={`${id}-min`}
          className="input input-num"
          type="number"
          inputMode="numeric"
          min={MIN_MINUTES}
          max={MAX_MINUTES}
          step={1}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          aria-invalid={ok ? undefined : true}
          aria-describedby={`${id}-help ${id}-helper${ok ? '' : ` ${id}-err`}`}
        />
        <span id={`${id}-helper`} className="duration-helper" data-testid={`helper-${name}`}>
          {known ? `= ${formatMinutes(total)}` : ''}
        </span>
      </div>
      <div className="duration-parts" role="group" aria-label={`${label} as days, hours and minutes`}>
        <PartInput label={`${label} in days`} short="d" value={d} onChange={(v) => setPart('d', v)} />
        <PartInput label={`${label} in hours`} short="h" value={h} onChange={(v) => setPart('h', v)} />
        <PartInput label={`${label} in minutes past the hour`} short="min" value={m} onChange={(v) => setPart('m', v)} />
      </div>
      {!ok && (
        <p id={`${id}-err`} className="form-error">
          Enter whole minutes between 1 minute and 30 days (43200).
        </p>
      )}
    </div>
  )
}

function PartInput({
  label,
  short,
  value,
  onChange,
}: {
  label: string
  short: string
  value: number
  onChange: (v: string) => void
}) {
  return (
    <label className="part">
      <input
        className="input input-part"
        type="number"
        inputMode="numeric"
        min={0}
        step={1}
        value={value}
        aria-label={label}
        onChange={(e) => onChange(e.target.value)}
      />
      <span aria-hidden="true">{short}</span>
    </label>
  )
}
