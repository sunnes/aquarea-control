import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, getCommand, type Command } from './api'
import { commandValue, formatDuration, statusLabel } from './labels'

export const FAST_POLL_MS = 2000 // first minute after sending
export const SLOW_POLL_MS = 15_000 // afterwards (settings may wait for days)
export const PAUSED_POLL_MS = 30_000 // after repeated failures
const FAST_FOR_MS = 60_000
/** How long "Applied" stays visible after this page saw the command apply. */
export const APPLIED_SHOWN_MS = 10_000
const FAILURES_BEFORE_PAUSE = 3

export interface TrackedCommand {
  cmd?: Command
  /** The server does not know the id (404): following it stopped. */
  unknown: boolean
  /** Several polls failed in a row: still retrying, slowly. */
  paused: boolean
  /** When this page first saw the command leave `pending` (ms); unset for commands loaded from the server. */
  settledAt?: number
}

interface Entry extends TrackedCommand {
  startedAt: number
  failures: number
  timer?: ReturnType<typeof setTimeout>
}

/**
 * Follows commands this page submitted through GET /api/commands/{id} until
 * each leaves `pending`: every 2 s for the first minute, then every 15 s. A
 * 404 marks the command unknown and stops; three failed polls in a row show
 * "paused" and retry every 30 s.
 */
export function useCommandTracker() {
  const entries = useRef(new Map<number, Entry>())
  const [, setVersion] = useState(0)
  const rerender = useCallback(() => setVersion((v) => v + 1), [])

  useEffect(() => {
    const map = entries.current
    return () => {
      for (const e of map.values()) if (e.timer) clearTimeout(e.timer)
      map.clear()
    }
  }, [])

  const poll = useCallback(
    (id: number) => {
      const e = entries.current.get(id)
      if (!e) return
      const schedule = (ms: number) => {
        if (entries.current.get(id) === e) e.timer = setTimeout(() => poll(id), ms)
      }
      getCommand(id).then(
        (c) => {
          e.cmd = c
          if (c.status !== 'pending' && e.settledAt == null) e.settledAt = Date.now()
          e.failures = 0
          e.paused = false
          rerender()
          if (c.status === 'pending') schedule(Date.now() - e.startedAt < FAST_FOR_MS ? FAST_POLL_MS : SLOW_POLL_MS)
        },
        (err) => {
          if (err instanceof ApiError && err.status === 404) {
            e.unknown = true
            rerender()
            return
          }
          if (err instanceof ApiError && err.status === 401) return // the app is routing to login
          e.failures++
          if (e.failures >= FAILURES_BEFORE_PAUSE) {
            e.paused = true
            rerender()
            schedule(PAUSED_POLL_MS)
          } else {
            schedule(Date.now() - e.startedAt < FAST_FOR_MS ? FAST_POLL_MS : SLOW_POLL_MS)
          }
        },
      )
    },
    [rerender],
  )

  const track = useCallback(
    (id: number) => {
      if (entries.current.has(id)) return
      entries.current.set(id, { startedAt: Date.now(), failures: 0, unknown: false, paused: false })
      rerender()
      setTimeout(() => poll(id), 0)
    },
    [poll, rerender],
  )

  const get = (id: number | null | undefined): TrackedCommand | undefined =>
    id == null ? undefined : entries.current.get(id)

  // Grows each time a tracked command leaves `pending`, so a page can re-read
  // the heat pump state then.
  let settled = 0
  for (const e of entries.current.values()) if (e.cmd && e.cmd.status !== 'pending') settled++

  return { track, get, settled }
}

/** One line saying where a command stands: pending (with age), applied, failed (with the reason)… */
export function CommandStatus({ entry, now }: { entry: TrackedCommand | undefined; now: number }) {
  const cmd = entry?.cmd
  // "Applied" needs no attention: shown briefly when it happens here, never for an old command.
  if (cmd?.status === 'applied' && (entry?.settledAt == null || now - entry.settledAt >= APPLIED_SHOWN_MS)) return null
  let text: string
  let cls: string
  if (entry?.unknown) {
    text = 'Status unknown: the server has no record of this command.'
    cls = 'is-expired'
  } else if (!cmd) {
    text = 'Queued, waiting for status…'
    cls = 'is-pending'
  } else {
    const age = formatDuration((now - Date.parse(cmd.createdAt)) / 1000)
    // A command without a value (reset_error) gets no empty "()".
    const shown = commandValue(cmd.kind, cmd.value)
    const value = shown ? ` (${shown})` : ''
    cls = `is-${cmd.status}`
    switch (cmd.status) {
      case 'pending':
        text = `Pending since ${age}${value}`
        break
      case 'applied':
        text = `Applied${value}`
        break
      case 'failed':
        text = `Failed${value}${cmd.result ? `: ${cmd.result}` : ''}`
        break
      case 'expired':
        text = `Expired${value}: the heat pump was not reachable in time`
        break
      case 'superseded':
        text = `Overridden${value} by a newer command`
        break
      default:
        text = `${statusLabel(cmd.status)}${value}`
    }
  }
  return (
    <div className="cmd-status-wrap" data-testid="command-status" aria-live="polite">
      <p className={`cmd-status ${cls}`}>
        <span className="cmd-dot" aria-hidden="true" />
        {text}
      </p>
      {entry?.paused && <p className="field-note">Status updates paused — retrying.</p>}
    </div>
  )
}

/** The server's latest command for a settings row, shown like a tracked one. */
export function asEntry(cmd: Command | null | undefined): TrackedCommand | undefined {
  return cmd ? { cmd, unknown: false, paused: false } : undefined
}

/** The command was sent and has not settled yet (pending, or no status received so far). */
export function inFlight(entry: TrackedCommand | undefined): boolean {
  return !!entry && !entry.unknown && (!entry.cmd || entry.cmd.status === 'pending')
}
