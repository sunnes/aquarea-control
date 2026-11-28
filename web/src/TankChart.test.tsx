import { describe, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import TankChart from './TankChart'
import type { DeviceState } from './api'
import { json, mockFetch, renderApp } from './test-utils'

const NOW = Date.parse('2026-11-17T12:00:00Z')

function reading(minutesAgo: number, t: number): DeviceState {
  return {
    at: new Date(NOW - minutesAgo * 60_000).toISOString(),
    power: true,
    mode: 'heat',
    tankTemp: t,
    tankSet: 50,
    valid: true,
    tankAgeSeconds: 5,
  }
}

function chart(states: DeviceState[], hours = 24) {
  render(<TankChart states={states} low={20} high={40} hours={hours} now={NOW} />)
  return screen.getByRole('img', { name: /tank temperature/i })
}

describe('TankChart', () => {
  it('Chart draws a dot for a single reading', () => {
    const svg = chart([reading(120, 42)])
    expect(svg.querySelectorAll('[data-point]')).toHaveLength(1)
  })

  it('Chart shows gaps between bursts', () => {
    const burstA = [0, 1, 2, 3, 4].map((i) => reading(20 * 60 - i, 30 + i))
    const burstB = Array.from({ length: 30 }, (_, i) => reading(30 - i, 40 + i / 10))
    const svg = chart([...burstA, ...burstB])
    // the leading empty stretch and the hole between the bursts
    expect(svg.querySelectorAll('[data-gap]').length).toBe(2)
    expect(svg.querySelector('desc')?.textContent).toMatch(/No readings \d\d:\d\d–\d\d:\d\d/)
    // the x axis spans the whole window: burst A sits a sixth of the way in, not at the left edge
    const gaps = [...svg.querySelectorAll('[data-gap]')].map((g) => Number(g.getAttribute('x')))
    expect(Math.min(...gaps)).toBeLessThan(60)
    // 35 readings: the line carries them, no dot on every point; the 5-point burst is still a line
    expect(svg.querySelectorAll('[data-point]').length).toBe(0)
    expect((svg.querySelector('[data-series="tank"]')?.getAttribute('d') ?? '').match(/M/g)).toHaveLength(2)
  })

  it('Chart title follows the selected window', async () => {
    expect(chart([reading(10, 40)], 6).querySelector('title')).toHaveTextContent('Tank temperature, last 6 hours')
    mockFetch({
      'GET /api/events': () => json({ events: [] }),
      'GET /api/commands': () => json({ commands: [] }),
      'GET /api/history': (url) => json({ hours: Number(new URL(url, 'http://x').searchParams.get('hours')), states: [] }),
    })
    renderApp('/history')
    expect(await screen.findByRole('img', { name: /last 24 hours/i })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '1 h' }))
    await waitFor(() => expect(screen.getByRole('img', { name: /last 1 hour\b/i })).toBeInTheDocument())
  })
})
