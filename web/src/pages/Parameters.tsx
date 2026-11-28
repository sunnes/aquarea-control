import { useCallback, useEffect, useId, useState, type FormEvent } from 'react'
import { getSettings, getState, setSetting, type Setting, type SettingsResponse, type StateResponse } from '../api'
import { asEntry, CommandStatus, useCommandTracker } from '../commands'
import { errText, useSubmit, type Tracker } from '../ControlCards'
import { formatMinutes, settingLabel } from '../labels'
import { useNow, usePolling } from '../usePolling'

const STATE_POLL_MS = 15_000

export default function Parameters() {
  const [state, setState] = useState<StateResponse | null>(null)
  const [settings, setSettings] = useState<SettingsResponse | null>(null)
  const [settingsError, setSettingsError] = useState<string | null>(null)
  const tracker = useCommandTracker()
  const now = useNow(1000)

  const pollState = useCallback(
    (isLatest: () => boolean) => getState().then((s) => isLatest() && setState(s), () => {}),
    [],
  )
  usePolling(pollState, STATE_POLL_MS)

  const loadSettings = useCallback(
    () =>
      getSettings().then(
        (s) => {
          setSettings(s)
          setSettingsError(null)
        },
        (err) => setSettingsError(errText(err)),
      ),
    [],
  )
  usePolling(loadSettings, 60_000)

  // A command just finished: show its effect without waiting for the next poll.
  useEffect(() => {
    if (tracker.settled === 0) return
    getState().then(setState, () => {})
    void loadSettings()
  }, [tracker.settled, loadSettings])

  const unreachable = !!state?.unreachable

  return (
    <div className="page">
      <h1 className="page-title">Parameters</h1>
      {unreachable && (
        <div className="banner banner-danger" role="status">
          <strong>Heat pump connection (ESP) unreachable.</strong> Settings changes are queued and sent when it
          returns.
        </div>
      )}
      <SettingsCard
        settings={settings}
        error={settingsError}
        tracker={tracker}
        now={now}
        unreachable={unreachable}
        onSubmitted={loadSettings}
      />
    </div>
  )
}

function SettingsCard({
  settings,
  error,
  tracker,
  now,
  unreachable,
  onSubmitted,
}: {
  settings: SettingsResponse | null
  error: string | null
  tracker: Tracker
  now: number
  unreachable: boolean
  onSubmitted: () => void
}) {
  return (
    <section className="card card-settings" aria-labelledby="settings-title">
      <h2 id="settings-title" className="card-title">
        Heat pump settings
      </h2>
      {settings?.stale && (
        <p className="hint">These values may be out of date: the heat pump could not be asked just now.</p>
      )}
      {!settings && error && <p className="muted">Settings unavailable: {error}</p>}
      {!settings && !error && <p className="muted">Loading settings…</p>}
      {settings && settings.settings.length === 0 && <p className="muted">The heat pump reports no settings.</p>}
      {settings && settings.settings.length > 0 && (
        <ul className="settings-list">
          {settings.settings.map((s) => (
            <SettingRow
              key={s.key}
              s={s}
              tracker={tracker}
              now={now}
              unreachable={unreachable}
              onSubmitted={onSubmitted}
            />
          ))}
        </ul>
      )}
    </section>
  )
}

function SettingRow({
  s,
  tracker,
  now,
  unreachable,
  onSubmitted,
}: {
  s: Setting
  tracker: Tracker
  now: number
  unreachable: boolean
  onSubmitted: () => void
}) {
  const id = useId()
  const sub = useSubmit(tracker)
  const [value, setValue] = useState(s.value != null ? String(s.value) : '')
  const [invalid, setInvalid] = useState<string | null>(null)

  // The newest known command for this key: the one just sent here, or the
  // server's latest.
  const entry = sub.id != null ? tracker.get(sub.id) : asEntry(s.command)
  const cmd = entry?.cmd

  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    const v = Number(value)
    if (value.trim() === '' || !Number.isInteger(v) || v < s.min || v > s.max) {
      setInvalid(`Enter a whole number between ${s.min} and ${s.max}.`)
      return
    }
    setInvalid(null)
    await sub.run(() => setSetting(s.key, v))
    onSubmitted()
  }

  return (
    <li className="setting-row" data-testid={`setting-${s.key}`}>
      <form className="setting-form" onSubmit={onSubmit} noValidate>
        <div className="setting-label">
          <label htmlFor={`${id}-v`}>{settingLabel(s.key)}</label>
          <span className="muted small">
            <code>{s.key}</code> · {s.min} to {s.max} · now {s.value ?? 'unknown'}
          </span>
        </div>
        <div className="setting-input">
          <input
            id={`${id}-v`}
            className="input input-num"
            type="number"
            inputMode="numeric"
            step={1}
            min={s.min}
            max={s.max}
            value={value}
            onChange={(e) => {
              setValue(e.target.value)
              setInvalid(null)
            }}
            aria-invalid={invalid ? true : undefined}
            aria-describedby={invalid ? `${id}-err` : undefined}
          />
          <button type="submit" className="btn btn-secondary" disabled={sub.busy}>
            Set
          </button>
        </div>
      </form>
      {invalid && (
        <p id={`${id}-err`} className="form-error">
          {invalid}
        </p>
      )}
      {sub.error && (
        <p className="form-error" role="alert">
          {sub.error}
        </p>
      )}
      {entry && <CommandStatus entry={entry} now={now} />}
      {unreachable && cmd?.status === 'pending' && (
        <p className="field-note">Sent when the heat pump is back (up to {formatMinutes(Math.max(0, (Date.parse(cmd.expiresAt) - now) / 60000))} more).</p>
      )}
    </li>
  )
}
