import { useState } from 'react'
import { ApiError } from './api'
import { useCommandTracker } from './commands'

// Command-submit helpers shared by the dashboard and the Parameters page.

export function errText(err: unknown): string {
  if (err instanceof ApiError) return err.status === 0 ? 'The server cannot be reached.' : err.message
  return 'Unexpected error.'
}

export type Tracker = ReturnType<typeof useCommandTracker>

export function useSubmit(tracker: Tracker) {
  const [id, setId] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  async function run(fn: () => Promise<{ commandId: number }>) {
    setBusy(true)
    setError(null)
    try {
      const r = await fn()
      tracker.track(r.commandId)
      setId(r.commandId)
    } catch (err) {
      setError(errText(err))
    }
    setBusy(false)
  }
  return { id, busy, error, run }
}

export function UnreachableNote() {
  return <p className="field-note">Unavailable while the heat pump connection (ESP) is unreachable.</p>
}
