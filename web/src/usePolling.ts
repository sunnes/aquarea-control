import { useEffect, useRef, useState } from 'react'

/** Called with isLatest(): false once a newer poll has started or the component is gone. */
export type PollFn = (isLatest: () => boolean) => Promise<unknown> | void

interface PollOptions {
  /** When false the poller is idle (no requests, no timer). Default true. */
  enabled?: boolean
  /** A request in flight longer than this is abandoned and a new one starts. Default 2 intervals. */
  stuckAfterMs?: number
  /** Changing this restarts the poller at once (e.g. a new range to load). */
  key?: unknown
}

/**
 * Calls fn now and then every intervalMs while the tab is visible. Requests
 * never overlap: a tick is skipped while the previous call is in flight,
 * unless that call has been stuck for stuckAfterMs, in which case a new one
 * starts and the old one's isLatest() turns false so its late answer is
 * ignored. Hiding the tab stops the timer; showing it again polls at once.
 */
export function usePolling(fn: PollFn, intervalMs: number, opts: PollOptions = {}): void {
  const { enabled = true, stuckAfterMs = 2 * intervalMs, key } = opts
  const ref = useRef(fn)
  ref.current = fn

  useEffect(() => {
    if (!enabled) return
    let alive = true
    let run = 0
    let inFlight = false
    let startedAt = 0
    let timer: ReturnType<typeof setInterval> | undefined

    const poll = () => {
      if (inFlight && Date.now() - startedAt < stuckAfterMs) return
      const mine = ++run
      inFlight = true
      startedAt = Date.now()
      const done = () => {
        if (mine === run) inFlight = false
      }
      try {
        const r = ref.current(() => alive && mine === run)
        if (r && typeof (r as Promise<unknown>).then === 'function') (r as Promise<unknown>).then(done, done)
        else done()
      } catch {
        done()
      }
    }
    const start = () => {
      if (timer !== undefined) return
      poll()
      timer = setInterval(poll, intervalMs)
    }
    const stop = () => {
      if (timer !== undefined) clearInterval(timer)
      timer = undefined
    }
    const onVisibility = () => (document.hidden ? stop() : start())
    if (!document.hidden) start()
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      alive = false
      stop()
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [intervalMs, enabled, stuckAfterMs, key])
}

/** Re-renders every intervalMs so relative times stay current. */
export function useNow(intervalMs: number): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), intervalMs)
    return () => clearInterval(t)
  }, [intervalMs])
  return now
}
