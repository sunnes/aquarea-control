import { render } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { vi } from 'vitest'
import App from './App'

export type Route = (url: string, init: RequestInit) => Response | Promise<Response>

export function json(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...headers },
  })
}

// mockFetch stubs global fetch; routes maps "METHOD path-suffix" to a handler.
export function mockFetch(routes: Record<string, Route>) {
  const fn = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = String(input)
    const method = (init.method ?? 'GET').toUpperCase()
    const path = url.split('?')[0]
    for (const [key, h] of Object.entries(routes)) {
      const [m, suffix] = key.split(' ')
      if (m === method && path.endsWith(suffix)) return h(url, init)
    }
    return json({ error: 'not found' }, 404)
  })
  vi.stubGlobal('fetch', fn)
  return fn
}

export function renderApp(path = '/') {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )
}


export function stateBody(over: Record<string, unknown> = {}, stateOver: Record<string, unknown> = {}) {
  return {
    state: {
      at: new Date(Date.now() - 30_000).toISOString(),
      power: true,
      mode: 'heat+tank',
      tankTemp: 47.5,
      tankSet: 50,
      valid: true,
      tankAgeSeconds: 10,
      errorCode: 0,
      lastErrorCode: 0,
      ...stateOver,
    },
    fresh: true,
    unreachable: false,
    tankSet: 50,
    alerts: [],
    ...over,
  }
}

export function ago(seconds: number): string {
  return new Date(Date.now() - seconds * 1000).toISOString()
}

export function command(over: Record<string, unknown> = {}) {
  return {
    id: 1,
    class: 'manual',
    kind: 'power',
    value: '1',
    status: 'pending',
    result: '',
    createdAt: ago(3),
    expiresAt: new Date(Date.now() + 300_000).toISOString(),
    ...over,
  }
}

export function settingsBody(settings: Array<Record<string, unknown>>, stale = false) {
  return { settings, stale, fetchedAt: new Date().toISOString(), commandsAvailable: true }
}

/** A GET /api/commands/{id} handler walking through statuses, one per call (the last repeats). */
export function commandSteps(id: number, steps: Array<Record<string, unknown> | number>): Route {
  let n = 0
  return () => {
    const step = steps[Math.min(n++, steps.length - 1)]
    if (typeof step === 'number') return json({ error: 'x' }, step)
    return json(command({ id, ...step }))
  }
}

export function tasksStatus(over: Record<string, unknown> = {}) {
  return { timezone: 'Europe/Tallinn', tasks: [], ...over }
}
