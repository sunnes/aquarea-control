import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { json, mockFetch, renderApp, settingsBody } from './test-utils'

const COMPONENTS = { vatPercent: 24, network: 9.57, renewable: 1.04, supplySecurity: 0.94, excise: 0.26, margin: 0 }

function day(dayStr: string, startIso: string, values: number[], prevDay: string | null, nextDay: string | null) {
  const t0 = Date.parse(startIso)
  return {
    from: new Date(t0).toISOString(),
    to: new Date(t0 + 86_400_000).toISOString(),
    components: COMPONENTS,
    day: dayStr,
    today: '2026-11-17',
    timezone: 'Europe/Tallinn',
    prevDay,
    nextDay,
    prices: values.map((v, i) => ({ t: new Date(t0 + i * 900_000).toISOString(), eurMwh: v })),
  }
}

function setup(showPrices = true, tasks: unknown[] = []) {
  const days: Record<string, unknown> = {
    '': day('2026-11-17', '2026-11-16T22:00:00Z', [143.03, -12, 98, 214.1], '2026-11-16', null),
    '2026-11-16': day('2026-11-16', '2026-11-15T22:00:00Z', [50, 60], null, '2026-11-17'),
  }
  const asked: string[] = []
  mockFetch({
    'GET /api/tasks': () => json({ timezone: 'Europe/Tallinn', tasks }),
    'GET /api/settings': () => json(settingsBody([])),
    'GET /api/config/display': () => json({ showPrices }),
    'GET /api/prices': (url) => {
      const d = new URL(url, 'http://x').searchParams.get('day') ?? ''
      asked.push(d)
      return json(days[d] ?? day(d, '2026-11-17T22:00:00Z', [], '2026-11-17', null))
    },
  })
  renderApp('/tasks')
  return asked
}

describe('Price chart', () => {
  it('shows one stacked bar per slot and min / avg / max of the total price with VAT', async () => {
    setup()
    const card = await screen.findByRole('region', { name: /electricity price/i })
    await waitFor(() => expect(within(card).getAllByTestId('price-bar')).toHaveLength(4))
    // exchange × 1.24 + 9.57 + 1.04 + 0.94 + 0.26 (margin 0 is not drawn)
    expect(within(within(card).getAllByTestId('price-bar')[0]).getAllByTestId('price-seg')).toHaveLength(5)
    expect(card).toHaveTextContent('min 10.32')
    expect(card).toHaveTextContent('avg 25.55')
    expect(card).toHaveTextContent('max 38.36')
    expect(card).toHaveTextContent(/c\/kWh/)
    expect(card).toHaveTextContent(/with VAT/i)
    for (const part of ['Exchange price', 'Network fee', 'Renewable', 'Supply security', 'Excise']) expect(card).toHaveTextContent(part)
  })

  it('shows a bar price on hover with its 15-minute slot in the time zone', async () => {
    setup()
    const card = await screen.findByRole('region', { name: /electricity price/i })
    const bars = await within(card).findAllByTestId('price-bar')
    fireEvent.mouseEnter(bars[0])
    const readout = within(card).getByTestId('price-readout')
    expect(readout).toHaveTextContent('00:00–00:15 · 29.55 c/kWh')
    expect(readout).toHaveTextContent('exchange 17.74')
    expect(readout).toHaveTextContent('network 9.57')
  })

  it('goes to the previous day and back to today', async () => {
    const asked = setup()
    const card = await screen.findByRole('region', { name: /electricity price/i })
    await within(card).findAllByTestId('price-bar')
    fireEvent.click(within(card).getByRole('button', { name: /previous day/i }))
    await waitFor(() => expect(within(card).getAllByTestId('price-bar')).toHaveLength(2))
    expect(asked).toContain('2026-11-16')
    expect(within(card).getByRole('button', { name: /previous day/i })).toBeDisabled()
    fireEvent.click(within(card).getByRole('button', { name: /^today$/i }))
    await waitFor(() => expect(within(card).getAllByTestId('price-bar')).toHaveLength(4))
  })

  it('says when there are no prices and when tomorrow is not published yet', async () => {
    mockFetch({
      'GET /api/tasks': () => json({ timezone: 'UTC', tasks: [] }),
      'GET /api/settings': () => json(settingsBody([])),
      'GET /api/config/display': () => json({ showPrices: true }),
      'GET /api/prices': () =>
        json({ components: COMPONENTS, from: '2026-11-18T00:00:00Z', to: '2026-11-19T00:00:00Z', day: '2026-11-18', today: '2026-11-17', timezone: 'UTC', prevDay: '2026-11-17', nextDay: null, prices: [] }),
    })
    renderApp('/tasks')
    const card = await screen.findByRole('region', { name: /electricity price/i })
    expect(await within(card).findByText(/tomorrow's prices are published after 14:00/i)).toBeInTheDocument()
  })

  it('is hidden when the display setting is off', async () => {
    setup(false)
    await screen.findByRole('heading', { level: 1, name: /^tasks$/i })
    await screen.findByRole('region', { name: /^tasks$/i })
    expect(screen.queryByRole('region', { name: /electricity price/i })).toBeNull()
  })

  it('next day from today asks for tomorrow even before it has prices, and says when they come', async () => {
    const asked = setup()
    const card = await screen.findByRole('region', { name: /electricity price/i })
    await within(card).findAllByTestId('price-bar')
    const next = within(card).getByRole('button', { name: /next day/i })
    expect(next).toBeEnabled()
    fireEvent.click(next)
    expect(await within(card).findByText(/tomorrow's prices are published after 14:00/i)).toBeInTheDocument()
    expect(asked).toContain('2026-11-18')
  })

  it('places bars by time: a partial tomorrow stays narrow and says the rest comes after 14:00', async () => {
    mockFetch({
      'GET /api/tasks': () => json({ timezone: 'UTC', tasks: [] }),
      'GET /api/settings': () => json(settingsBody([])),
      'GET /api/config/display': () => json({ showPrices: true }),
      'GET /api/prices': () => json(day('2026-11-18', '2026-11-18T00:00:00Z', [10, 20, 30, 40], '2026-11-17', null)),
    })
    renderApp('/tasks')
    const card = await screen.findByRole('region', { name: /electricity price/i })
    const bars = await within(card).findAllByTestId('price-bar')
    // 4 quarter-hours of a 24 h day: together about 1/96 of the width each.
    const total = bars.reduce((a, b) => a + Number(b.getAttribute('width')), 0)
    expect(total).toBeLessThan(40)
    expect(within(card).getByText(/tomorrow's prices are published after 14:00/i)).toBeInTheDocument()
    fireEvent.mouseEnter(bars[3])
    expect(within(card).getByTestId('price-readout')).toHaveTextContent('02:45–03:00')
  })

  it('reloads today every 30 minutes so an open page follows the clock', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const asked = setup()
    const card = await screen.findByRole('region', { name: /electricity price/i })
    await within(card).findAllByTestId('price-bar')
    const before = asked.filter((d) => d === '').length
    await act(() => vi.advanceTimersByTimeAsync(30 * 60_000))
    await waitFor(() => expect(asked.filter((d) => d === '').length).toBeGreaterThan(before))
    vi.useRealTimers()
  })

  it('draws a negative exchange price below zero and the fees from zero up', async () => {
    setup()
    const card = await screen.findByRole('region', { name: /electricity price/i })
    const bars = await within(card).findAllByTestId('price-bar')
    const segs = within(bars[1]).getAllByTestId('price-seg')
    const exchange = segs.find((g) => g.getAttribute('data-part') === 'exchange')!
    const network = segs.find((g) => g.getAttribute('data-part') === 'network')!
    const excise = segs.find((g) => g.getAttribute('data-part') === 'excise')!
    expect(exchange).toHaveClass('is-negative')
    expect(network).toBeTruthy()
    // The negative part hangs from the zero line, where the fees start (excise at the bottom).
    expect(Number(exchange.getAttribute('y'))).toBeCloseTo(Number(excise.getAttribute('y')) + Number(excise.getAttribute('height')), 5)
  })

  it('stacks like börsihind: fees at the bottom, the exchange price on top', async () => {
    setup()
    const card = await screen.findByRole('region', { name: /electricity price/i })
    const bars = await within(card).findAllByTestId('price-bar')
    const seg = (part: string) => within(bars[0]).getAllByTestId('price-seg').find((g) => g.getAttribute('data-part') === part)!
    const top = (g: Element) => Number(g.getAttribute('y'))
    const bottom = (g: Element) => top(g) + Number(g.getAttribute('height'))
    // Bottom to top: excise, supply security, renewable, network, exchange.
    for (const [lower, upper] of [['excise', 'supplySecurity'], ['supplySecurity', 'renewable'], ['renewable', 'network'], ['network', 'exchange']]) {
      expect(bottom(seg(upper))).toBeCloseTo(top(seg(lower)), 5)
    }
  })
})


const st = { activeSince: null, pending: null }
const priceTasks = [
  {
    id: 3, name: 'Heat while price', enabled: true, position: 1,
    when: { op: 'all', children: [{ kind: 'price', op: 'at_most', value: 34 }, { kind: 'time_between', from: '22:00', to: '07:00' }] },
    do: [{ kind: 'power', on: true }], stop: { kind: 'when_ends' }, runMinutes: 540, stopDo: [{ kind: 'power', on: false }], state: st,
  },
  {
    id: 8, name: 'Expensive stop', enabled: true, position: 2,
    when: { kind: 'tank_temp', op: 'below', value: 40 }, do: [{ kind: 'mode', mode: 'tank' }],
    stop: { kind: 'price', op: 'at_least', value: 50, basis: 'exchange' }, runMinutes: 0, stopDo: [], state: st,
  },
  {
    id: 9, name: 'Switched off', enabled: false, position: 3,
    when: { kind: 'price', op: 'at_most', value: 5 }, do: [{ kind: 'power', on: true }], stop: null, runMinutes: 0, stopDo: [], state: st,
  },
  {
    id: 1, name: 'No price', enabled: true, position: 4,
    when: { kind: 'tank_temp', op: 'below', value: 32 }, do: [{ kind: 'power', on: true }], stop: null, runMinutes: 0, stopDo: [], state: st,
  },
]

describe('Price chart: task price thresholds', () => {
  it('draws a colored line per price condition of the enabled tasks, with a legend naming the task', async () => {
    setup(true, priceTasks)
    const card = await screen.findByRole('region', { name: /electricity price/i })
    await waitFor(() => expect(within(card).getAllByTestId('price-threshold')).toHaveLength(2))
    const lines = within(card).getAllByTestId('price-threshold')
    expect(lines.map((l) => l.getAttribute('data-task'))).toEqual(['3', '8'])
    // Colors follow the task (fixed order), not the line count.
    expect(lines[0].getAttribute('class')).toMatch(/threshold-1/)
    expect(lines[1].getAttribute('class')).toMatch(/threshold-2/)
    // Each line carries a direct label in text; hover shows the task.
    expect(lines[0]).toHaveTextContent('≤ 34')
    expect(lines[0].querySelector('title')?.textContent).toMatch(/Heat while price: start when price ≤ 34 c\/kWh/)
    // An exchange-price condition is drawn at the same total (× 1.24 VAT + 11.81 fees).
    expect(lines[1]).toHaveTextContent('≥ 73.81')
    const legend = within(card).getByRole('list', { name: /task price thresholds/i })
    const items = within(legend).getAllByRole('listitem').map((li) => li.textContent)
    expect(items).toEqual([
      'Heat while price — start when price ≤ 34 c/kWh',
      'Expensive stop — stop when exchange price ≥ 50 c/kWh (total 73.81)',
    ])
    // The axis grows to show a line above the highest bar (max 38.36).
    const ticks = within(card).getAllByText(/^\d+$/).map((t) => Number(t.textContent))
    expect(Math.max(...ticks)).toBeGreaterThanOrEqual(73.81)
  })

  it('draws no threshold lines when no enabled task has a price condition', async () => {
    setup(true, priceTasks.slice(2))
    const card = await screen.findByRole('region', { name: /electricity price/i })
    await waitFor(() => expect(within(card).getAllByTestId('price-bar')).toHaveLength(4))
    expect(within(card).queryByTestId('price-threshold')).toBeNull()
    expect(within(card).queryByRole('list', { name: /task price thresholds/i })).toBeNull()
  })
})
