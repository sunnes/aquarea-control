import { describe, expect, it, vi } from 'vitest'
import { act, render, renderHook, screen } from '@testing-library/react'
import { CommandStatus, useCommandTracker } from './commands'
import { commandSteps, mockFetch } from './test-utils'

const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const callsFor = (fetch: ReturnType<typeof mockFetch>, id: number) =>
  fetch.mock.calls.filter((c) => String(c[0]).endsWith(`/api/commands/${id}`)).length

function setup(id: number, steps: Array<Record<string, unknown> | number>) {
  vi.useFakeTimers()
  const fetch = mockFetch({ [`GET /api/commands/${id}`]: commandSteps(id, steps) })
  const hook = renderHook(() => useCommandTracker())
  act(() => hook.result.current.track(id))
  return { fetch, hook }
}

describe('command tracker', () => {
  it('Tracker stops polling when a command settles', async () => {
    const { fetch, hook } = setup(5, [{ status: 'pending' }, { status: 'pending' }, { status: 'applied', result: 'ok' }])
    await advance(0)
    expect(callsFor(fetch, 5)).toBe(1)
    await advance(2000)
    await advance(2000)
    expect(callsFor(fetch, 5)).toBe(3)
    expect(hook.result.current.get(5)?.cmd?.status).toBe('applied')
    expect(hook.result.current.settled).toBe(1)
    await advance(120_000)
    expect(callsFor(fetch, 5)).toBe(3)
  })

  it('Tracker shows unknown on 404', async () => {
    const { fetch, hook } = setup(6, [404])
    await advance(0)
    expect(hook.result.current.get(6)?.unknown).toBe(true)
    await advance(60_000)
    expect(callsFor(fetch, 6)).toBe(1)
    render(<CommandStatus entry={hook.result.current.get(6)} now={Date.now()} />)
    expect(screen.getByTestId('command-status')).toHaveTextContent(/status unknown/i)
  })

  it('Tracker backs off after the first minute', async () => {
    const { fetch } = setup(7, [{ status: 'pending' }])
    await advance(0)
    for (let i = 0; i < 29; i++) await advance(2000)
    expect(callsFor(fetch, 7)).toBe(30) // every 2 s for the first minute
    const atMinute = callsFor(fetch, 7)
    for (let i = 0; i < 60; i++) await advance(1000)
    const later = callsFor(fetch, 7) - atMinute
    expect(later).toBeGreaterThanOrEqual(3)
    expect(later).toBeLessThanOrEqual(5) // then every 15 s
  })

  it('Tracker shows paused after repeated failures', async () => {
    const { fetch, hook } = setup(8, [500, 500, 500, 500, { status: 'applied' }])
    await advance(0)
    await advance(2000)
    await advance(2000)
    expect(callsFor(fetch, 8)).toBe(3)
    expect(hook.result.current.get(8)?.paused).toBe(true)
    render(<CommandStatus entry={hook.result.current.get(8)} now={Date.now()} />)
    expect(screen.getByTestId('command-status')).toHaveTextContent(/status updates paused/i)
    await advance(20_000)
    expect(callsFor(fetch, 8)).toBe(3) // retries every 30 s now
    await advance(10_000)
    expect(callsFor(fetch, 8)).toBe(4)
    await advance(30_000)
    expect(callsFor(fetch, 8)).toBe(5)
    expect(hook.result.current.get(8)?.paused).toBe(false)
    expect(hook.result.current.get(8)?.cmd?.status).toBe('applied')
  })
})
