import { describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { json, mockFetch, renderApp, type Route } from './test-utils'

function setup() {
  const puts: unknown[] = []
  const put: Route = (_u, init) => {
    const body = JSON.parse(String(init.body))
    puts.push(body)
    return json(body)
  }
  const fetch = mockFetch({
    'GET /api/config/timeouts': () => json({ engineMinutes: 5, manualMinutes: 5, configMinutes: 10080 }),
    'PUT /api/config/timeouts': put,
  })
  renderApp('/settings')
  return { puts, fetch }
}

describe('Configuration page', () => {
  it('Configuration page edits the three command timeouts (minutes, with a days/hours helper) and rejects values outside 1 minute to 30 days', async () => {
    const { puts } = setup()
    const config = await screen.findByLabelText(/^settings changes \(minutes\)/i)
    expect(config).toHaveValue(10080)
    expect(screen.getByTestId('helper-configMinutes')).toHaveTextContent('7 d')
    fireEvent.change(screen.getByLabelText(/^manual commands \(minutes\)/i), { target: { value: '90' } })
    expect(screen.getByTestId('helper-manualMinutes')).toHaveTextContent('1 h 30 min')
    // days/hours helper: set 2 days in the helper
    fireEvent.change(screen.getByLabelText(/settings changes in days/i), { target: { value: '2' } })
    expect(config).toHaveValue(2880)
    fireEvent.change(config, { target: { value: '43201' } })
    expect(screen.getByRole('button', { name: /save/i })).toBeDisabled()
    expect(screen.getByText(/between 1 minute and 30 days/i)).toBeInTheDocument()
    fireEvent.change(config, { target: { value: '2880' } })
    fireEvent.click(screen.getByRole('button', { name: /save/i }))
    await waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0]).toEqual({ engineMinutes: 5, manualMinutes: 90, configMinutes: 2880 })
  })

  it('Settings page validates timeout bounds', async () => {
    const { fetch } = setup()
    const engine = await screen.findByLabelText(/^rule writes \(minutes\)/i)
    for (const bad of ['0', '-1', '1.5', '', '43201']) {
      fireEvent.change(engine, { target: { value: bad } })
      expect(screen.getByRole('button', { name: /save/i })).toBeDisabled()
    }
    for (const good of ['1', '43200']) {
      fireEvent.change(engine, { target: { value: good } })
      expect(screen.getByRole('button', { name: /save/i })).toBeEnabled()
    }
    expect(fetch.mock.calls.some((c) => (c[1] as RequestInit | undefined)?.method === 'PUT')).toBe(false)
  })

  it('Settings page says rule writes wait at most 10 minutes', async () => {
    setup()
    await screen.findByLabelText(/^rule writes \(minutes\)/i)
    expect(screen.getByText(/rule writes wait at most 10 minutes even if set longer/i)).toBeInTheDocument()
  })
})

describe('Settings: price chart switch', () => {
  it('switches the price chart off', async () => {
    const puts: unknown[] = []
    mockFetch({
      'GET /api/config/timeouts': () => json({ engineMinutes: 10, manualMinutes: 5, configMinutes: 10080 }),
      'GET /api/config/display': () => json({ showPrices: true }),
      'PUT /api/config/display': (_u, init) => {
        const b = JSON.parse(String(init.body))
        puts.push(b)
        return json(b)
      },
    })
    renderApp('/settings')
    const sw = await screen.findByRole('switch', { name: /show electricity prices/i })
    // The switch belongs to the Electricity price card; there is no separate Display card.
    expect(within(screen.getByRole('region', { name: /^electricity price$/i })).getByRole('switch', { name: /show electricity prices/i })).toBe(sw)
    expect(screen.queryByRole('heading', { name: /^display$/i })).toBeNull()
    await waitFor(() => expect(sw).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(sw)
    await waitFor(() => expect(puts).toEqual([{ showPrices: false }]))
    await waitFor(() => expect(sw).toHaveAttribute('aria-checked', 'false'))
  })
})

describe('Settings: electricity price', () => {
  it('saves the price components and rejects a negative fee', async () => {
    const puts: unknown[] = []
    mockFetch({
      'GET /api/config/timeouts': () => json({ engineMinutes: 10, manualMinutes: 5, configMinutes: 10080 }),
      'GET /api/config/display': () => json({ showPrices: true }),
      'GET /api/config/prices': () =>
        json({ vatPercent: 24, network: 9.57, renewable: 1.04, supplySecurity: 0.94, excise: 0.26, margin: 0 }),
      'PUT /api/config/prices': (_u, init) => {
        const b = JSON.parse(String(init.body))
        puts.push(b)
        return json(b)
      },
    })
    renderApp('/settings')
    const card = await screen.findByRole('region', { name: /^electricity price$/i })
    const margin = await within(card).findByLabelText(/seller margin/i)
    expect(within(card).getByLabelText(/network fee/i)).toHaveValue(9.57)
    fireEvent.change(margin, { target: { value: '-1' } })
    fireEvent.click(within(card).getByRole('button', { name: /^save$/i }))
    expect(within(card).getByText(/between 0 and 100/i)).toBeInTheDocument()
    expect(puts).toHaveLength(0)
    fireEvent.change(margin, { target: { value: '1.2' } })
    fireEvent.click(within(card).getByRole('button', { name: /^save$/i }))
    await waitFor(() =>
      expect(puts).toEqual([{ vatPercent: 24, network: 9.57, renewable: 1.04, supplySecurity: 0.94, excise: 0.26, margin: 1.2 }]),
    )
  })
})

describe('Settings: alerts', () => {
  it('clears the active alerts', async () => {
    let posts = 0
    mockFetch({
      'GET /api/config/timeouts': () => json({ engineMinutes: 5, manualMinutes: 5, configMinutes: 10080 }),
      'GET /api/state': () =>
        json({
          state: null,
          fresh: false,
          unreachable: false,
          tankSet: null,
          alerts: [
            { key: 'task_limit_reached', message: 'x', since: new Date().toISOString() },
            { key: 'task_write_failed', message: 'y', since: new Date().toISOString() },
          ],
        }),
      'POST /api/alerts/clear': () => {
        posts++
        return json({ cleared: 2 })
      },
    })
    renderApp('/settings')
    const card = await screen.findByRole('region', { name: /^alerts$/i })
    const list = await within(card).findByRole('list', { name: /alerts to clear/i })
    expect(within(list).getAllByRole('listitem')).toHaveLength(2)
    const btn = within(card).getByRole('button', { name: /clear alerts/i })
    fireEvent.click(btn)
    expect(await within(card).findByRole('status')).toHaveTextContent(/cleared 2 alerts/i)
    expect(posts).toBe(1)
    expect(btn).toBeDisabled()
  })

  it('has nothing to clear without alerts', async () => {
    mockFetch({
      'GET /api/config/timeouts': () => json({ engineMinutes: 5, manualMinutes: 5, configMinutes: 10080 }),
      'GET /api/state': () => json({ state: null, fresh: false, unreachable: false, tankSet: null, alerts: [] }),
    })
    renderApp('/settings')
    const card = await screen.findByRole('region', { name: /^alerts$/i })
    expect(await within(card).findByText(/no active alerts/i)).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: /clear alerts/i })).toBeDisabled()
  })
})

describe('Maintenance mode', () => {
  function setupM(initial: { active: boolean; until: string | null; indefinite?: boolean }) {
    const calls: Array<{ method: string; body?: unknown }> = []
    const until = new Date(Date.now() + 6 * 3600_000).toISOString()
    mockFetch({
      'GET /api/config/timeouts': () => json({ engineMinutes: 5, manualMinutes: 5, configMinutes: 10080 }),
      'GET /api/config/maintenance': () => json(initial),
      'PUT /api/config/maintenance': (_u, init) => {
        const body = JSON.parse(String(init.body))
        calls.push({ method: 'PUT', body })
        return json(body.indefinite ? { active: true, until: null, indefinite: true } : { active: true, until })
      },
      'DELETE /api/config/maintenance': () => {
        calls.push({ method: 'DELETE' })
        return json({ active: false, until: null })
      },
    })
    renderApp('/settings')
    return { calls }
  }

  it('offers 1, 2, 3, 6, 12 and 24 hours and starts the pause for the chosen period', async () => {
    const { calls } = setupM({ active: false, until: null })
    const group = await screen.findByRole('group', { name: /pause length/i })
    expect(within(group).getAllByRole('button').map((b) => b.textContent)).toEqual(['1 h', '2 h', '3 h', '6 h', '12 h', '24 h', 'No end'])
    expect(screen.queryByRole('button', { name: /end now/i })).not.toBeInTheDocument()
    fireEvent.click(within(group).getByRole('button', { name: '6 h' }))
    fireEvent.click(screen.getByRole('button', { name: /start for 6 h/i }))
    await waitFor(() => expect(calls).toEqual([{ method: 'PUT', body: { hours: 6 } }]))
    expect(await screen.findByText(/^on:/i)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /end now/i })).toBeInTheDocument()
  })

  it('starts with no end and says it lasts until ended', async () => {
    const { calls } = setupM({ active: false, until: null })
    const group = await screen.findByRole('group', { name: /pause length/i })
    fireEvent.click(within(group).getByRole('button', { name: 'No end' }))
    fireEvent.click(screen.getByRole('button', { name: /start with no end/i }))
    await waitFor(() => expect(calls).toEqual([{ method: 'PUT', body: { indefinite: true } }]))
    expect(screen.getAllByText(/until you end it/i).length).toBeGreaterThan(0)
    fireEvent.click(screen.getByRole('button', { name: /end now/i }))
    await waitFor(() => expect(calls).toHaveLength(2))
  })

  it('shows the end time while on and ends it early', async () => {
    const { calls } = setupM({ active: true, until: new Date(Date.now() + 3600_000).toISOString() })
    expect(await screen.findByText(/tasks paused until/i)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /end now/i }))
    await waitFor(() => expect(calls).toEqual([{ method: 'DELETE' }]))
    expect(await screen.findByText(/maintenance ended; tasks run again/i)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /end now/i })).not.toBeInTheDocument()
  })
})

describe('Settings: where prices come from and when they are fetched', () => {
  function setupFetch(over: Record<string, unknown> = {}, status: Record<string, unknown> = {}) {
    const puts: unknown[] = []
    let posts = 0
    const body = {
      enabled: true,
      schedule: { mode: 'auto', times: [] },
      provider: 'elering',
      providers: [
        { id: 'elering', name: 'Elering', note: 'Elering republishes the price.', defaultUrl: 'https://el.example/api' },
        { id: 'nordpool', name: 'Nord Pool', note: 'The exchange itself.', defaultUrl: 'https://np.example/api' },
      ],
      url: '',
      defaultUrl: 'https://el.example/api',
      timezone: 'Europe/Tallinn',
      status: {
        lastAt: new Date(Date.now() - 600_000).toISOString(),
        lastOk: true,
        lastSlots: 192,
        lastKind: 'scheduled',
        lastSource: 'elering',
        nextAt: new Date(Date.now() + 1200_000).toISOString(),
        ...status,
      },
      ...over,
    }
    mockFetch({
      'GET /api/config/timeouts': () => json({ engineMinutes: 10, manualMinutes: 5, configMinutes: 10080 }),
      'GET /api/config/display': () => json({ showPrices: true }),
      'GET /api/config/prices': () =>
        json({ vatPercent: 24, network: 9.57, renewable: 1.04, supplySecurity: 0.94, excise: 0.26, margin: 0 }),
      'GET /api/config/price-fetch': () => json(body),
      'PUT /api/config/price-fetch': (_u, init) => {
        const b = JSON.parse(String(init.body))
        puts.push(b)
        return json({ ...body, ...b })
      },
      'POST /api/prices/refresh': () => {
        posts++
        return posts === 1 ? json({ slots: 192 }) : json({ error: 'prices were just refreshed; try again in a moment' }, 429)
      },
    })
    renderApp('/settings')
    return { puts, posts: () => posts }
  }

  const card = () => screen.findByRole('region', { name: /^electricity price$/i })

  it('names the source in use and says history is kept', async () => {
    setupFetch()
    const where = await within(await card()).findByRole('group', { name: /where prices come from/i })
    expect(within(where).getByLabelText(/elering price api url/i)).toHaveAccessibleDescription(/in use: the default https:\/\/el\.example\/api/i)
    expect(within(where).getByText(/stored prices are kept, so the history grows by a day each day/i)).toBeInTheDocument()
    expect(within(where).queryByLabelText(/nord pool price api url/i)).toBeNull()
  })

  it('switches the source to the Nord Pool plugin', async () => {
    const { puts } = setupFetch({ url: 'https://mirror.example/price' })
    const c = await card()
    const src = await within(c).findByRole('group', { name: /^source$/i })
    expect(within(src).getAllByRole('button').map((b) => b.textContent)).toEqual(['Elering', 'Nord Pool'])
    expect(within(src).getByRole('button', { name: 'Elering' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(within(src).getByRole('button', { name: 'Nord Pool' }))
    // The Elering mirror URL does not carry over; Nord Pool starts on its default.
    const field = within(c).getByLabelText(/nord pool price api url/i)
    expect(field).toHaveValue('')
    expect(field).toHaveAccessibleDescription(/after saving: the default https:\/\/np\.example\/api.*still come from elering/i)
    expect(within(c).getByText(/the exchange itself/i)).toBeInTheDocument()
    fireEvent.click(within(c).getByRole('button', { name: /save source and schedule/i }))
    await waitFor(() => expect(puts).toEqual([{ schedule: { mode: 'auto' }, provider: 'nordpool', url: '' }]))
  })

  it('says when the owner address is in use', async () => {
    setupFetch({ url: 'https://mirror.example/price' })
    expect(await within(await card()).findByLabelText(/elering price api url/i)).toHaveAccessibleDescription(/in use: your address/i)
  })

  it('shows the last fetch and the next check', async () => {
    setupFetch()
    const status = await within(await card()).findByTestId('price-fetch-status')
    expect(status).toHaveTextContent(/fetched 192 prices from elering at .*, by the schedule/i)
    expect(status).toHaveTextContent(/next check/i)
  })

  it('shows a failed fetch with its error', async () => {
    setupFetch({}, { lastOk: false, lastError: 'elering: HTTP 503', lastSlots: 0 })
    const status = await within(await card()).findByTestId('price-fetch-status')
    expect(status).toHaveTextContent(/failed: elering: HTTP 503/i)
  })

  it('fetches now and says how many came', async () => {
    const { posts } = setupFetch()
    const c = await card()
    fireEvent.click(await within(c).findByRole('button', { name: /^fetch now$/i }))
    expect(await within(c).findByText(/fetched 192 prices for today and tomorrow/i)).toBeInTheDocument()
    fireEvent.click(within(c).getByRole('button', { name: /^fetch now$/i }))
    expect(await within(c).findByText(/just refreshed/i)).toBeInTheDocument()
    expect(posts()).toBe(2)
  })

  it('sets a fetch period', async () => {
    const { puts } = setupFetch()
    const c = await card()
    fireEvent.click(await within(c).findByRole('button', { name: /every/i }))
    fireEvent.change(within(c).getByLabelText(/^every$/i), { target: { value: '180' } })
    fireEvent.click(within(c).getByRole('button', { name: /save source and schedule/i }))
    await waitFor(() =>
      expect(puts).toEqual([{ schedule: { mode: 'interval', everyMinutes: 180 }, provider: 'elering', url: '' }]),
    )
  })

  it('sets exact daily times and rejects a duplicate', async () => {
    const { puts } = setupFetch()
    const c = await card()
    fireEvent.click(await within(c).findByRole('button', { name: /at times/i }))
    expect(within(c).getByLabelText('Fetch time 1')).toHaveValue('14:15')
    fireEvent.click(within(c).getByRole('button', { name: /add time/i }))
    fireEvent.change(within(c).getByLabelText('Fetch time 2'), { target: { value: '14:15' } })
    expect(within(c).getByRole('button', { name: /save source and schedule/i })).toBeDisabled()
    fireEvent.change(within(c).getByLabelText('Fetch time 2'), { target: { value: '06:30' } })
    fireEvent.click(within(c).getByRole('button', { name: /save source and schedule/i }))
    await waitFor(() =>
      expect(puts).toEqual([{ schedule: { mode: 'times', times: ['14:15', '06:30'] }, provider: 'elering', url: '' }]),
    )
  })

  it('turns fetching off and edits the source URL', async () => {
    const { puts } = setupFetch()
    const c = await card()
    fireEvent.click(await within(c).findByRole('button', { name: /^off$/i }))
    const elering = within(c).getByLabelText(/elering price api url/i)
    fireEvent.change(elering, { target: { value: 'https://user:pw@mirror.example/x' } })
    expect(within(c).getByRole('button', { name: /save source and schedule/i })).toBeDisabled()
    fireEvent.change(elering, { target: { value: 'https://mirror.example/price' } })
    fireEvent.click(within(c).getByRole('button', { name: /save source and schedule/i }))
    await waitFor(() =>
      expect(puts).toEqual([{ schedule: { mode: 'off' }, provider: 'elering', url: 'https://mirror.example/price' }]),
    )
  })

  it('says when the server has fetching off', async () => {
    setupFetch({ enabled: false })
    expect(await within(await card()).findByText(/price fetching is off on the server/i)).toBeInTheDocument()
  })
})

describe('Settings: fee ledger', () => {
  it('groups VAT apart from the per-kWh fees and sums the fees as you type', async () => {
    mockFetch({
      'GET /api/config/timeouts': () => json({ engineMinutes: 10, manualMinutes: 5, configMinutes: 10080 }),
      'GET /api/config/display': () => json({ showPrices: true }),
      'GET /api/config/prices': () =>
        json({ vatPercent: 24, network: 9.57, renewable: 1.04, supplySecurity: 0.94, excise: 0.26, margin: 0 }),
    })
    renderApp('/settings')
    const card = await screen.findByRole('region', { name: /^electricity price$/i })
    expect(await within(card).findByText('Tax on the exchange price')).toBeInTheDocument()
    expect(within(card).getByText('Fees per kWh, VAT included')).toBeInTheDocument()
    expect(within(card).getByTestId('fees-total')).toHaveTextContent('Fees together11.81c/kWh')
    fireEvent.change(within(card).getByLabelText(/seller margin/i), { target: { value: '1.2' } })
    expect(within(card).getByTestId('fees-total')).toHaveTextContent('13.01')
    fireEvent.change(within(card).getByLabelText(/seller margin/i), { target: { value: '' } })
    expect(within(card).getByTestId('fees-total')).toHaveTextContent('—')
  })
})

describe('Protection period', () => {
  it('edits the protection period in minutes, 0 to 1440', async () => {
    const puts: unknown[] = []
    mockFetch({
      'GET /api/config/tasks': () => json({ protectionMinutes: 3 }),
      'PUT /api/config/tasks': (_u, init) => {
        const body = JSON.parse(String(init.body))
        puts.push(body)
        return json(body)
      },
    })
    renderApp('/settings')
    const input = await screen.findByLabelText(/^protection period \(minutes\)/i)
    expect(input).toHaveValue(3)
    expect(screen.getByText(/changed at most once per this period/i)).toBeInTheDocument()
    fireEvent.change(input, { target: { value: '1441' } })
    const form = input.closest('form')!
    expect(within(form).getByRole('button', { name: /save/i })).toBeDisabled()
    fireEvent.change(input, { target: { value: '5' } })
    fireEvent.click(within(form).getByRole('button', { name: /save/i }))
    await waitFor(() => expect(puts).toEqual([{ protectionMinutes: 5 }]))
  })
})

describe('Refresh interval', () => {
  it('edits how often the heat pump is read, 1 to 300 seconds', async () => {
    const puts: unknown[] = []
    mockFetch({
      'GET /api/config/poll': () => json({ intervalSeconds: 60 }),
      'PUT /api/config/poll': (_u, init) => {
        const body = JSON.parse(String(init.body))
        puts.push(body)
        return json(body)
      },
    })
    renderApp('/settings')
    const input = await screen.findByLabelText(/^refresh every \(seconds\)/i)
    expect(input).toHaveValue(60)
    expect(screen.getByText(/how often the app reads the heat pump/i)).toBeInTheDocument()
    const form = input.closest('form')!
    for (const bad of ['0', '301', '1.5']) {
      fireEvent.change(input, { target: { value: bad } })
      expect(within(form).getByRole('button', { name: /save/i })).toBeDisabled()
    }
    fireEvent.change(input, { target: { value: '1' } })
    fireEvent.click(within(form).getByRole('button', { name: /save/i }))
    await waitFor(() => expect(puts).toEqual([{ intervalSeconds: 1 }]))
    expect(await within(form).findByRole('status')).toHaveTextContent(/saved/i)
  })
})
