import { describe, expect, it, vi } from 'vitest'
import { getState, login, setMode, setUnauthorizedHandler, ApiError } from './api'
import { json, mockFetch } from './test-utils'

describe('api', () => {
  it('API calls are prefixed with the base path', async () => {
    vi.stubEnv('BASE_URL', '/aquarea/')
    const fetch = mockFetch({
      'GET /api/state': () => json({ state: null, fresh: false, unreachable: false, tankSet: null, alerts: [] }),
      'POST /api/mode': () => json({ commandId: 7 }, 202),
      'POST /api/login': () => json({ expiresAt: '2026-11-18T00:00:00Z' }),
    })
    await getState()
    await setMode('tank')
    await login('pw')
    const urls = fetch.mock.calls.map((c) => String(c[0]))
    expect(urls).toEqual(['/aquarea/api/state', '/aquarea/api/mode', '/aquarea/api/login'])
    const modeInit = fetch.mock.calls[1][1] as RequestInit
    expect(modeInit.method).toBe('POST')
    expect(new Headers(modeInit.headers).get('Content-Type')).toBe('application/json')
    expect(modeInit.body).toBe(JSON.stringify({ mode: 'tank' }))
    expect(modeInit.credentials).toBe('same-origin')
  })

  it('a 401 calls the unauthorized handler, except for login itself', async () => {
    const onUnauth = vi.fn()
    setUnauthorizedHandler(onUnauth)
    mockFetch({
      'GET /api/state': () => json({ error: 'login required' }, 401),
      'POST /api/login': () => json({ error: 'invalid password' }, 401),
    })
    await expect(getState()).rejects.toBeInstanceOf(ApiError)
    expect(onUnauth).toHaveBeenCalledTimes(1)
    await expect(login('bad')).rejects.toMatchObject({ status: 401 })
    expect(onUnauth).toHaveBeenCalledTimes(1)
    setUnauthorizedHandler(() => {})
  })
})
