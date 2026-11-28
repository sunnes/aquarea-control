import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { ago, command, json, mockFetch, renderApp } from './test-utils'

function historyStates() {
  const out = []
  for (let i = 0; i < 30; i++) {
    out.push({ at: ago((30 - i) * 600), power: true, mode: 'heat', tankTemp: 30 + i * 0.5, tankSet: 50, valid: true, tankAgeSeconds: 5 })
  }
  return { hours: 24, states: out }
}

function setup() {
  mockFetch({
    'GET /api/events': () =>
      json({
        events: [
          { id: 3, at: ago(60), kind: 'cycle_end', message: 'cycle_end:high_reached', data: { reason: 'high_reached' } },
          { id: 7, at: ago(10), kind: 'state_change', message: 'mode heat->tank', data: { field: 'mode', from: 'heat', to: 'tank' } },
          { id: 5, at: ago(30), kind: 'cycle_start', message: 'cycle_start' },
          { id: 1, at: ago(90), kind: 'mystery_kind', message: 'something odd' },
        ],
      }),
    'GET /api/commands': () =>
      json({ commands: [
        command({ id: 9, kind: 'mode', value: 'tank', status: 'superseded' }),
        command({ id: 10, class: 'manual', kind: 'reset_error', value: '', status: 'applied', source: 'task:5' }),
      ] }),
    'GET /api/history': () => json(historyStates()),
  })
  renderApp('/history')
}

describe('History', () => {
  it('History lists events newest first', async () => {
    setup()
    const list = await screen.findByRole('list', { name: /events/i })
    const items = within(list).getAllByRole('listitem')
    expect(items).toHaveLength(4)
    expect(items[0]).toHaveTextContent(/mode changed from heat to tank/i)
    expect(items[1]).toHaveTextContent(/tank heating started/i)
    expect(items[2]).toHaveTextContent(/tank heating finished: HIGH reached/i)
    expect(items[3]).toHaveTextContent(/mystery kind/i)
    expect(items[3]).toHaveTextContent('something odd')
    const cmds = screen.getByRole('list', { name: /commands/i })
    expect(cmds).toHaveTextContent(/overridden/i)
    // A task's command says so instead of "manual".
    const reset = within(cmds).getAllByRole('listitem').find((li) => /reset error/i.test(li.textContent ?? ''))!
    expect(reset).toBeDefined()
    expect(reset).toHaveTextContent(/· task/)
    expect(reset).not.toHaveTextContent(/manual/)
  })

  it('History chart renders the tank line without rule reference lines', async () => {
    setup()
    const chart = await screen.findByRole('img', { name: /tank temperature/i })
    await waitFor(() => expect(chart.querySelector('[data-series="tank"]')).not.toBeNull())
    expect(chart.querySelector('[data-ref="low"]')).toBeNull()
    expect(chart.querySelector('title')).toHaveTextContent(/tank temperature/i)
    expect(chart.querySelector('desc')?.textContent).toMatch(/30\.0.*44\.5/)
    const line = chart.querySelector('[data-series="tank"]')!
    expect(line.getAttribute('d')).toMatch(/^M/)
  })
})

describe('History times', () => {
  it('shows event and command times in 24-hour format', async () => {
    setup()
    const list = await screen.findByRole('list', { name: /events/i })
    for (const t of within(list).getAllByRole('listitem')) {
      expect(t).toHaveTextContent(/\b([01]\d|2[0-3]):[0-5]\d\b/)
      expect(t.textContent).not.toMatch(/\b(AM|PM|am|pm)\b/)
    }
    const cmds = await screen.findByRole('list', { name: /commands/i })
    expect(cmds.textContent).toMatch(/\b([01]\d|2[0-3]):[0-5]\d\b/)
    expect(cmds.textContent).not.toMatch(/\b(AM|PM|am|pm)\b/)
  })
})

const REPORT = {
  at: new Date().toISOString(),
  reading: { at: new Date(Date.now() - 12_000).toISOString(), fresh: true, tank: 44, outdoor: 3, price: 25.23, error: 'none' },
  summary: '1 active, 1 inactive, 0 off',
  desired: [{ param: 'power', want: '1', from: 'Heat', stop: false, actual: '1', status: 'in_sync' }],
  tasks: [
    {
      id: 1, name: 'Heat', position: 1, enabled: true, type: 'start_stop',
      activeSince: '2026-11-19T21:08:00Z', runEnds: new Date(Date.now() + 3600_000).toISOString(),
      start: { kind: 'all', met: 'true', children: [
        { kind: 'price', met: 'true', value: '25.23 c/kWh', needs: '≤ 28 c/kWh' },
        { kind: 'outdoor_temp', met: 'true', value: '3 °C', needs: '< 7 °C' },
      ] },
      stop: { kind: 'not', met: 'false', children: [{ kind: 'price', met: 'true', value: '25.23 c/kWh', needs: '≤ 28 c/kWh' }] },
    },
    {
      id: 4, name: 'Morning', position: 2, enabled: true, type: 'trigger',
      start: { kind: 'tank_temp', met: 'false', value: '44 °C', needs: '< 40 °C', gap: '4 °C too warm' },
    },
  ],
}

function reportSetup(post: () => Response) {
  const fetch = mockFetch({
    'GET /api/events': () =>
      json({ events: [{ id: 20, at: ago(5), kind: 'task_report', message: 'Task report · 1 active, 1 inactive, 0 off', data: REPORT }] }),
    'GET /api/commands': () => json({ commands: [] }),
    'GET /api/history': () => json(historyStates()),
    'POST /api/tasks/report': post,
  })
  renderApp('/history')
  return fetch
}

describe('Task report', () => {
  it('the Task report button asks for a report and reloads the events', async () => {
    const fetch = reportSetup(() => json(REPORT))
    await screen.findByRole('list', { name: /events/i })
    const gets = () => fetch.mock.calls.filter((c) => String(c[0]).includes('/api/events')).length
    const before = gets()
    fireEvent.click(screen.getByRole('button', { name: /^task report$/i }))
    await waitFor(() => expect(gets()).toBeGreaterThan(before))
    const posts = fetch.mock.calls.filter((c) => (c[1] as RequestInit | undefined)?.method === 'POST' && String(c[0]).includes('/api/tasks/report'))
    expect(posts).toHaveLength(1)
  })

  it('a task_report event shows its summary and a collapsed report with every task and condition', async () => {
    reportSetup(() => json(REPORT))
    const list = await screen.findByRole('list', { name: /events/i })
    const item = within(list).getAllByRole('listitem')[0]
    expect(item).toHaveTextContent('Task report · 1 active, 1 inactive, 0 off')
    const details = item.querySelector('details')!
    expect(details).not.toBeNull()
    expect(details.open).toBe(false)
    expect(within(item).getByText(/show report/i)).toBeInTheDocument()
    fireEvent.click(within(item).getByText(/show report/i))
    expect(item).toHaveTextContent(/Heat · 1 · active since \d\d:\d\d · run time ends/)
    expect(item).toHaveTextContent('Morning · 2 · inactive')
    expect(item).toHaveTextContent('✓ price 25.23 c/kWh, needs ≤ 28 c/kWh')
    expect(item).toHaveTextContent('✗ tank 44 °C, needs < 40 °C (4 °C too warm)')
    expect(item).toHaveTextContent(/tank 44 °C · outdoor 3 °C · price 25.23 c\/kWh · error none/)
    expect(item).toHaveTextContent(/stops when:/)
    expect(within(item).getByRole('table', { name: /desired vs actual/i })).toHaveTextContent(/power.*on.*Heat.*on.*in sync/)
  })

  it('a failed report says why', async () => {
    reportSetup(() => json({ error: 'could not build the task report' }, 500))
    await screen.findByRole('list', { name: /events/i })
    fireEvent.click(screen.getByRole('button', { name: /^task report$/i }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Not reported: could not build the task report')
  })
})

describe('Task report times', () => {
  it('shows times in the report time zone, not the browser zone', async () => {
    const report = {
      ...REPORT,
      timezone: 'Asia/Tokyo',
      tasks: [{ ...REPORT.tasks[0], activeSince: '2026-11-20T02:30:00Z', runEnds: '2026-11-20T03:30:00Z' }],
    }
    mockFetch({
      'GET /api/events': () => json({ events: [{ id: 21, at: ago(5), kind: 'task_report', message: 'Task report · 1 active, 0 inactive, 0 off', data: report }] }),
      'GET /api/commands': () => json({ commands: [] }),
      'GET /api/history': () => json(historyStates()),
    })
    renderApp('/history')
    const list = await screen.findByRole('list', { name: /events/i })
    const item = within(list).getAllByRole('listitem')[0]
    fireEvent.click(within(item).getByText(/show report/i))
    expect(item).toHaveTextContent('active since 11:30 · run time ends 12:30')
  })
})

function windowOf(url: string): { from: number; to: number } {
  const q = new URL(url, 'http://x').searchParams
  return { from: Date.parse(q.get('from')!), to: Date.parse(q.get('to')!) }
}

function manyEvents(n: number) {
  return Array.from({ length: n }, (_, i) => ({ id: i + 1, at: ago(i + 1), kind: 'mystery_kind', message: `event ${i + 1}` }))
}

function periodSetup(events: unknown[] = manyEvents(3), truncated = false) {
  const fetch = mockFetch({
    'GET /api/events': () => json({ events, truncated }),
    'GET /api/commands': () => json({ commands: [command({ id: 1 })], truncated: false }),
    'GET /api/history': () => json(historyStates()),
  })
  renderApp('/history')
  const calls = (part: string) => fetch.mock.calls.map((c) => String(c[0])).filter((u) => u.includes(part))
  return { fetch, calls }
}

describe('History period', () => {
  afterEach(() => vi.useRealTimers())

  it('loads the last 24 h by default for both lists and refetches for 3 h', async () => {
    const { calls } = periodSetup()
    await screen.findByRole('list', { name: /events/i })
    const bar = screen.getByRole('group', { name: /^period$/i })
    expect(within(bar).getByRole('button', { name: '24 h' })).toHaveAttribute('aria-pressed', 'true')
    for (const part of ['/api/events?', '/api/commands?']) {
      const w = windowOf(calls(part)[0])
      expect(Math.round((Date.now() - w.from) / 3600_000)).toBe(24)
      expect(w.to).toBeGreaterThan(Date.now())
    }
    fireEvent.click(within(bar).getByRole('button', { name: '3 h' }))
    await waitFor(() => expect(calls('/api/events?').length).toBeGreaterThan(1))
    const w = windowOf(calls('/api/events?').at(-1)!)
    expect(Math.round((Date.now() - w.from) / 3600_000)).toBe(3)
    expect(within(bar).getByRole('button', { name: '3 h' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('pages 50 events at a time and goes back to page 1 on a new period', async () => {
    periodSetup(manyEvents(120))
    expect(await screen.findByRole('heading', { name: 'Events (120)' })).toBeInTheDocument()
    let list = await screen.findByRole('list', { name: /events/i })
    expect(within(list).getAllByRole('listitem')).toHaveLength(50)
    const pager = screen.getByRole('navigation', { name: /events pages/i })
    expect(pager).toHaveTextContent('Page 1 of 3')
    expect(within(pager).getByRole('button', { name: /prev/i })).toBeDisabled()
    fireEvent.click(within(pager).getByRole('button', { name: /next/i }))
    expect(pager).toHaveTextContent('Page 2 of 3')
    list = screen.getByRole('list', { name: /events/i })
    expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent('event 51')
    fireEvent.click(within(pager).getByRole('button', { name: /next/i }))
    expect(within(screen.getByRole('list', { name: /events/i })).getAllByRole('listitem')).toHaveLength(20)
    expect(within(pager).getByRole('button', { name: /next/i })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: '12 h' }))
    expect(await screen.findByRole('navigation', { name: /events pages/i })).toHaveTextContent('Page 1 of 3')
    // One page of commands: no pager.
    expect(screen.queryByRole('navigation', { name: /commands pages/i })).toBeNull()
  })

  it('shows a From–To range once and does not refresh it', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { calls } = periodSetup()
    await screen.findByRole('list', { name: /events/i })
    fireEvent.click(screen.getByRole('button', { name: 'Range' }))
    const from = screen.getByLabelText('From')
    const to = screen.getByLabelText('To')
    const show = screen.getByRole('button', { name: 'Show' })
    fireEvent.change(to, { target: { value: '' } })
    expect(show).toBeDisabled()
    fireEvent.change(from, { target: { value: '2026-11-20T18:00' } })
    fireEvent.change(to, { target: { value: '2026-11-20T14:00' } })
    expect(show).toBeDisabled()
    expect(screen.getByText(/from must be before to/i)).toBeInTheDocument()
    fireEvent.change(from, { target: { value: '2026-11-20T14:00' } })
    fireEvent.change(to, { target: { value: '2026-11-20T18:00' } })
    fireEvent.click(show)
    await waitFor(() => {
      const w = windowOf(calls('/api/events?').at(-1)!)
      expect(w.from).toBe(new Date('2026-11-20T14:00').getTime())
      expect(w.to).toBe(new Date('2026-11-20T18:00').getTime())
    })
    await screen.findByRole('list', { name: /events/i })
    const n = calls('/api/events?').length
    await vi.advanceTimersByTimeAsync(3 * 60_000)
    expect(calls('/api/events?').length).toBe(n)
    expect(screen.getByText(/a range does not refresh/i)).toBeInTheDocument()
  })

  it('says when the server cut a list at 2000', async () => {
    periodSetup(manyEvents(60), true)
    expect(await screen.findByRole('heading', { name: 'Events (60+)' })).toBeInTheDocument()
    expect(screen.getByText(/showing the newest 2000: narrow the range/i)).toBeInTheDocument()
  })
})
