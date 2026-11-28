import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { ago, command, commandSteps, json, mockFetch, renderApp, settingsBody, stateBody } from './test-utils'

describe('Parameters', () => {
  it('Parameters page has the settings, no power or mode controls, and is named Parameters in the nav', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/commands': () => json({ commands: [] }),
      'GET /api/settings': () => json(settingsBody([{ key: 'tank_set', reg: 137, min: 40, max: 55, value: 50, command: null }])),
    })
    renderApp('/parameters')
    expect(await screen.findByRole('heading', { level: 1, name: /^parameters$/i })).toBeInTheDocument()
    await screen.findByTestId('setting-tank_set')
    expect(screen.queryByRole('region', { name: /^power$/i })).toBeNull()
    expect(screen.queryByRole('region', { name: /^mode$/i })).toBeNull()
    expect(screen.getByRole('link', { name: /^parameters$/i })).toHaveAttribute('href', '/parameters')
    expect(screen.queryByRole('link', { name: /^control$/i })).toBeNull()
  })

  it('the old /control address opens Parameters', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/commands': () => json({ commands: [] }),
      'GET /api/settings': () => json(settingsBody([])),
    })
    renderApp('/control')
    expect(await screen.findByRole('heading', { level: 1, name: /^parameters$/i })).toBeInTheDocument()
  })

  it('Settings show "pending since ..." with age, and expired or superseded states', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/commands': () => json({ commands: [] }),
      'GET /api/settings': () =>
        json(
          settingsBody([
            { key: 'tank_set', reg: 137, min: 40, max: 55, value: 50,
              command: command({ id: 5, class: 'config', kind: 'setting', key: 'tank_set', value: '52', status: 'pending', createdAt: ago(180) }) },
            { key: 'heat_curve', reg: 30, min: -5, max: 5, value: 0,
              command: command({ id: 4, class: 'config', kind: 'setting', key: 'heat_curve', value: '2', status: 'superseded' }) },
            { key: 'cool_set', reg: 40, min: 5, max: 20, value: 10,
              command: command({ id: 3, class: 'config', kind: 'setting', key: 'cool_set', value: '12', status: 'expired' }) },
          ]),
        ),
    })
    renderApp('/parameters')
    const tank = await screen.findByTestId('setting-tank_set')
    expect(within(tank).getByTestId('command-status')).toHaveTextContent(/pending since 3 min/i)
    expect(within(tank).getByTestId('command-status')).toHaveTextContent('52')
    expect(within(screen.getByTestId('setting-heat_curve')).getByTestId('command-status')).toHaveTextContent(/overridden/i)
    expect(within(screen.getByTestId('setting-cool_set')).getByTestId('command-status')).toHaveTextContent(/expired/i)
  })

  it('Parameters builds settings inputs from /api/settings min and max', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/commands': () => json({ commands: [] }),
      'GET /api/settings': () =>
        json(settingsBody([{ key: 'tank_set', reg: 137, min: 40, max: 55, value: 50, command: null }], true)),
      'POST /api/settings/tank_set': () => json({ commandId: 21 }, 202),
    })
    renderApp('/parameters')
    const row = await screen.findByTestId('setting-tank_set')
    const input = within(row).getByLabelText(/tank set temp/i)
    expect(input).toHaveAttribute('min', '40')
    expect(input).toHaveAttribute('max', '55')
    expect(input).toHaveValue(50)
    expect(screen.getByText(/may be out of date/i)).toBeInTheDocument()

    fireEvent.change(input, { target: { value: '60' } })
    fireEvent.click(within(row).getByRole('button', { name: /set/i }))
    expect(within(row).getByText(/between 40 and 55/i)).toBeInTheDocument()
    expect(fetch.mock.calls.some((c) => String(c[0]).includes('/api/settings/'))).toBe(false)

    fireEvent.change(input, { target: { value: '45' } })
    fireEvent.click(within(row).getByRole('button', { name: /set/i }))
    await waitFor(() => expect(fetch.mock.calls.some((c) => String(c[0]).endsWith('/api/settings/tank_set'))).toBe(true))
    const post = fetch.mock.calls.find((c) => String(c[0]).endsWith('/api/settings/tank_set'))!
    expect((post[1] as RequestInit).body).toBe(JSON.stringify({ value: 45 }))
  })

  it('Parameters shows the unreachable banner and says settings are queued', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ unreachable: true, fresh: false })),
      'GET /api/commands': () => json({ commands: [] }),
      'GET /api/settings': () => json(settingsBody([])),
    })
    renderApp('/parameters')
    const banner = await screen.findByText(/unreachable/i)
    expect(banner.closest('[role=status]')).toHaveTextContent(/queued/i)
    expect(banner.closest('[role=status]')).not.toHaveTextContent(/power and mode/i)
  })

  describe('applied status does not stay', () => {
    afterEach(() => vi.useRealTimers())

    it('does not show an applied command the server remembers', async () => {
      mockFetch({
        'GET /api/state': () => json(stateBody()),
        'GET /api/commands': () => json({ commands: [] }),
        'GET /api/settings': () =>
          json(settingsBody([{ key: 'tank_set', reg: 137, min: 40, max: 55, value: 52,
            command: command({ id: 7, class: 'config', kind: 'setting', key: 'tank_set', value: '52', status: 'applied', createdAt: ago(3600) }) }])),
      })
      renderApp('/parameters')
      const row = await screen.findByTestId('setting-tank_set')
      expect(within(row).queryByTestId('command-status')).toBeNull()
    })

    it('shows "Applied" after Set, then clears it after 10 s; a failure stays', async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true })
      mockFetch({
        'GET /api/state': () => json(stateBody()),
        'GET /api/commands': () => json({ commands: [] }),
        'GET /api/settings': () =>
          json(settingsBody([
            { key: 'tank_set', reg: 137, min: 40, max: 55, value: 50, command: null },
            { key: 'cool_set', reg: 136, min: 5, max: 20, value: 10, command: null },
          ])),
        'POST /api/settings/tank_set': () => json({ commandId: 31 }, 202),
        'POST /api/settings/cool_set': () => json({ commandId: 32 }, 202),
        'GET /api/commands/31': commandSteps(31, [{ class: 'config', kind: 'setting', key: 'tank_set', value: '45', status: 'applied', result: 'ok' }]),
        'GET /api/commands/32': commandSteps(32, [{ class: 'config', kind: 'setting', key: 'cool_set', value: '12', status: 'failed', result: 'mismatch' }]),
      })
      renderApp('/parameters')
      const tank = await screen.findByTestId('setting-tank_set')
      const cool = screen.getByTestId('setting-cool_set')
      fireEvent.change(within(tank).getByRole('spinbutton'), { target: { value: '45' } })
      fireEvent.click(within(tank).getByRole('button', { name: /set/i }))
      fireEvent.change(within(cool).getByRole('spinbutton'), { target: { value: '12' } })
      fireEvent.click(within(cool).getByRole('button', { name: /set/i }))
      await waitFor(() => expect(within(tank).getByTestId('command-status')).toHaveTextContent(/applied/i))
      await waitFor(() => expect(within(cool).getByTestId('command-status')).toHaveTextContent(/failed.*mismatch/i))
      await act(() => vi.advanceTimersByTimeAsync(5_000))
      expect(within(tank).getByTestId('command-status')).toHaveTextContent(/applied/i)
      await act(() => vi.advanceTimersByTimeAsync(6_000))
      await waitFor(() => expect(within(tank).queryByTestId('command-status')).toBeNull())
      expect(within(cool).getByTestId('command-status')).toHaveTextContent(/failed.*mismatch/i)
    })
  })
})
