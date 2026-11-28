import { describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { usePolling } from './usePolling'

function setHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

describe('usePolling', () => {
  it('polls every interval and pauses while the tab is hidden', () => {
    vi.useFakeTimers()
    const fn = vi.fn()
    const { unmount } = renderHook(() => usePolling(fn, 15_000))
    expect(fn).toHaveBeenCalledTimes(1)
    act(() => vi.advanceTimersByTime(30_000))
    expect(fn).toHaveBeenCalledTimes(3)
    act(() => setHidden(true))
    act(() => vi.advanceTimersByTime(60_000))
    expect(fn).toHaveBeenCalledTimes(3)
    act(() => setHidden(false))
    expect(fn).toHaveBeenCalledTimes(4)
    act(() => vi.advanceTimersByTime(15_000))
    expect(fn).toHaveBeenCalledTimes(5)
    unmount()
    act(() => vi.advanceTimersByTime(60_000))
    expect(fn).toHaveBeenCalledTimes(5)
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
  })

  it('polling never overlaps and ignores out-of-order responses', async () => {
    vi.useFakeTimers()
    const resolvers: Array<() => void> = []
    const latest: Array<() => boolean> = []
    const fn = vi.fn((isLatest: () => boolean) => {
      latest.push(isLatest)
      return new Promise<void>((r) => resolvers.push(r))
    })
    renderHook(() => usePolling(fn, 15_000))
    expect(fn).toHaveBeenCalledTimes(1)
    act(() => vi.advanceTimersByTime(15_000))
    expect(fn).toHaveBeenCalledTimes(1) // first request still in flight: tick skipped
    act(() => vi.advanceTimersByTime(15_000))
    expect(fn).toHaveBeenCalledTimes(2) // stuck for two intervals: a new request starts
    await act(async () => resolvers[0]())
    expect(latest[0]()).toBe(false) // the late first response is out of date
    expect(latest[1]()).toBe(true)
    await act(async () => resolvers[1]())
    act(() => vi.advanceTimersByTime(15_000))
    expect(fn).toHaveBeenCalledTimes(3)
  })
})
