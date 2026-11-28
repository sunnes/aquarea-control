import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { commandSteps, json, mockFetch, renderApp, stateBody, tasksStatus } from './test-utils'

describe('Dashboard', () => {
  it('Dashboard shows tank temperature, mode, power and stale warning when state is old', async () => {
    const old = new Date(Date.now() - 2 * 3600_000).toISOString()
    mockFetch({
      'GET /api/state': () => json(stateBody({ fresh: false }, { at: old, mode: 'tank', power: true })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    await waitFor(() => expect(screen.getByTestId('tank-temp')).toHaveTextContent('47.5'))
    expect(screen.getByTestId('hp-power')).toHaveTextContent(/on/i)
    expect((screen.getByRole('combobox', { name: /mode/i }) as HTMLSelectElement).value).toBe('tank')
    expect(screen.getByRole('img', { name: /target 50/i })).toBeInTheDocument()
    expect(screen.getByTestId('freshness')).toHaveTextContent(/2 h/)
    expect(screen.getByRole('status', { name: /stale/i })).toHaveTextContent(/stale/i)
  })

  it('Dashboard shows a fresh reading without a stale warning', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({}, { power: false })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    await waitFor(() => expect(screen.getByTestId('tank-temp')).toHaveTextContent('47.5'))
    expect(screen.getByTestId('hp-power')).toHaveTextContent(/off/i)
    expect(screen.queryByRole('status', { name: /stale/i })).toBeNull()
    expect(screen.queryByText(/unreachable/i)).toBeNull()
  })

  it('Dashboard shows a maintenance banner while tasks are paused', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ maintenance: { active: true, until: new Date(Date.now() + 3600_000).toISOString() } })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const title = await screen.findByText(/maintenance mode: tasks paused/i)
    expect(within(title.closest('.banner') as HTMLElement).getByRole('link', { name: /settings/i })).toHaveAttribute('href', '/settings')
  })

  it('Dashboard says a maintenance pause with no end lasts until ended', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ maintenance: { active: true, until: null, indefinite: true } })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const title = await screen.findByText(/maintenance mode: tasks paused/i)
    expect(title.closest('.banner')).toHaveTextContent(/until you end it/i)
  })

  it('Dashboard lists active alerts', async () => {
    const since = new Date(Date.now() - 600_000).toISOString()
    mockFetch({
      'GET /api/state': () =>
        json(
          stateBody({
            alerts: [
              { key: 'stale_reading', message: 'no fresh plausible tank reading', since },
              { key: 'tank_cold_rule_disabled', message: 'tank 18.0 below LOW 20.0 while rule 1 is disabled', since },
              { key: 'db_unavailable', message: 'database unavailable (save); rule 1 is paused', since },
              { key: 'something_new', message: 'a brand new thing', since },
            ],
          }),
        ),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const list = await screen.findByRole('list', { name: /alerts/i })
    const items = within(list).getAllByRole('listitem')
    expect(items).toHaveLength(4)
    expect(items[0]).toHaveTextContent(/no fresh tank reading/i)
    expect(items[1]).toHaveTextContent(/tank is cold and the tank rule is off/i)
    expect(items[2]).toHaveTextContent(/database/i)
    expect(items[3]).toHaveTextContent(/something new/i)
    expect(items[3]).toHaveTextContent('a brand new thing')
  })

  it('Dashboard shows ESP unreachable banner', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ fresh: false, unreachable: true })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    expect(await screen.findByRole('alert')).toHaveTextContent(/heat pump connection \(ESP\) unreachable/i)
  })

  it('Dashboard lists every enabled task in list order: active with its start time, inactive, pending stop values', async () => {
    const since = new Date(Date.now() - 12 * 60_000).toISOString()
    const at = new Date(since).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: 'Europe/Tallinn' })
    mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/tasks/status': () =>
        json(
          tasksStatus({
            tasks: [
              { id: 6, name: 'Cleaning H76', active: true, since },
              { id: 1, name: 'Tank heating', active: false },
              { id: 3, name: 'Cheap heat', active: false, pending: { power: '0' } },
            ],
          }),
        ),
    })
    renderApp('/')
    const card = await screen.findByRole('region', { name: /^tasks$/i })
    const items = await within(card).findAllByRole('listitem')
    expect(items.map((li) => li.textContent)).toEqual([
      expect.stringMatching(new RegExp(`Cleaning H76.*Active.*since ${at}`)),
      expect.stringMatching(/Tank heating.*Inactive/),
      expect.stringMatching(/Cheap heat.*Inactive.*pending: power off/),
    ])
    expect(within(card).getByRole('link', { name: /all tasks/i })).toHaveAttribute('href', '/tasks')
  })

  it('a task row opens its details on click and closes on a click outside or Escape', async () => {
    const since = new Date(Date.now() - 12 * 60_000).toISOString()
    const tz = 'Europe/Tallinn'
    const hm = (iso: string) => new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: tz })
    const runEnds = new Date(Date.parse(since) + 60 * 60_000).toISOString()
    mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/tasks/status': () =>
        json(
          tasksStatus({
            tasks: [
              {
                id: 1, name: 'Tank heating', active: true, since,
                when: { op: 'all', children: [{ kind: 'tank_temp', op: 'below', value: 32 }] },
                do: [{ kind: 'mode', mode: 'tank' }, { kind: 'power', on: true }],
                stop: { kind: 'tank_temp', op: 'above', value: 44 }, runMinutes: 60,
                stopDo: [{ kind: 'mode', mode: 'heat' }, { kind: 'power', on: false }],
              },
              {
                id: 6, name: 'Cleaning H76', active: false,
                when: { kind: 'error', code: 'H76', which: 'last' }, do: [{ kind: 'reset_error' }], stop: null, runMinutes: 0, stopDo: [],
              },
            ],
          }),
        ),
    })
    renderApp('/')
    const card = await screen.findByRole('region', { name: /^tasks$/i })
    const tank = await within(card).findByRole('button', { name: /tank heating/i })
    expect(tank).toHaveAttribute('aria-expanded', 'false')
    expect(within(card).queryByTestId('dash-task-details-1')).toBeNull()
    fireEvent.click(tank)
    expect(tank).toHaveAttribute('aria-expanded', 'true')
    const d = within(card).getByTestId('dash-task-details-1')
    expect(d).toHaveTextContent('Start/stop')
    expect(d).toHaveTextContent('Start tank < 32 °C')
    expect(d).toHaveTextContent('Do Tank · power on')
    expect(d).toHaveTextContent('Stop tank ≥ 44 °C or after 1 h · then Heat · power off')
    expect(d).toHaveTextContent(`Active since ${hm(since)} · run time ends ${hm(runEnds)}`)
    expect(within(d).getByRole('link', { name: /edit on the tasks page/i })).toHaveAttribute('href', '/tasks')
    // Another row: only one open at a time.
    fireEvent.click(within(card).getByRole('button', { name: /cleaning h76/i }))
    expect(within(card).queryByTestId('dash-task-details-1')).toBeNull()
    const h = within(card).getByTestId('dash-task-details-6')
    expect(h).toHaveTextContent('Trigger')
    expect(h).toHaveTextContent('When last error H76')
    expect(h).toHaveTextContent('Do reset error')
    expect(h).toHaveTextContent('Inactive')
    expect(h).not.toHaveTextContent(/stop/i)
    // Inside clicks keep it open; a click outside closes it.
    fireEvent.mouseDown(h)
    expect(within(card).getByTestId('dash-task-details-6')).toBeInTheDocument()
    fireEvent.mouseDown(document.body)
    expect(within(card).queryByTestId('dash-task-details-6')).toBeNull()
    // Escape closes too; clicking the open row again closes it.
    fireEvent.click(tank)
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(within(card).queryByTestId('dash-task-details-1')).toBeNull()
    fireEvent.click(tank)
    fireEvent.click(tank)
    expect(within(card).queryByTestId('dash-task-details-1')).toBeNull()
  })

  it('Dashboard says when no task is enabled', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const card = await screen.findByRole('region', { name: /^tasks$/i })
    expect(await within(card).findByText(/no task is enabled/i)).toBeInTheDocument()
  })

  it('logout returns to the login page', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/logout': () => new Response(null, { status: 204 }),
    })
    renderApp('/')
    fireEvent.click(await screen.findByRole('button', { name: /log out/i }))
    expect(await screen.findByLabelText(/password/i)).toBeInTheDocument()
    expect(fetch.mock.calls.some((c) => String(c[0]).endsWith('/api/logout'))).toBe(true)
  })

  it('Dashboard shows power, mode and target as last known when the reading is not current', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ fresh: false, unreachable: true }, { power: true })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const hp = await screen.findByRole('region', { name: /heat pump/i })
    await waitFor(() => expect(within(hp).getByText(/last known/i)).toBeInTheDocument())
    const pill = within(hp).getByTestId('hp-power').querySelector('.pill')!
    expect(pill).not.toHaveClass('pill-on')
    expect(pill).toHaveClass('is-stale')
    expect(within(hp).getByTestId('tile-outdoor')).toHaveClass('is-stale')
  })

  it('Dashboard drops an alert detail that only repeats the title', async () => {
    const since = new Date().toISOString()
    mockFetch({
      'GET /api/state': () =>
        json(stateBody({ alerts: [{ key: 'stale_reading', message: 'no fresh plausible tank reading', since }] })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const list = await screen.findByRole('list', { name: /alerts/i })
    expect(within(list).getByText(/no fresh tank reading/i)).toBeInTheDocument()
    expect(within(list).queryByText('no fresh plausible tank reading')).toBeNull()
  })

  it('Dashboard marks data as not current when a poll fails', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let fail = false
    mockFetch({
      'GET /api/state': () => (fail ? json({ error: 'boom' }, 500) : json(stateBody())),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    await waitFor(() => expect(screen.getByTestId('tank-temp')).toHaveTextContent('47.5'))
    expect(screen.getByTestId('freshness').querySelector('.fresh-dot')).toHaveClass('is-fresh')
    fail = true
    await act(() => vi.advanceTimersByTimeAsync(15_500))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(/cannot load/i))
    expect(screen.getByTestId('freshness').querySelector('.fresh-dot')).not.toHaveClass('is-fresh')
    expect(screen.getByTestId('tank-temp')).toHaveClass('is-stale')
  })

  it('Logout failure is shown instead of leaving the page', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody()),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/logout': () => {
        throw new TypeError('network down')
      },
    })
    renderApp('/')
    fireEvent.click(await screen.findByRole('button', { name: /log out/i }))
    expect(await screen.findByText(/could not log out/i)).toBeInTheDocument()
    expect(screen.queryByLabelText(/password/i)).toBeNull()
  })

  it('Dashboard shows last-known styling when the reading is stale but the ESP is reachable', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ fresh: false, unreachable: false }, { power: true })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const hp = await screen.findByRole('region', { name: /heat pump/i })
    await waitFor(() => expect(within(hp).getByText(/last known/i)).toBeInTheDocument())
    expect(within(hp).getByTestId('hp-power').querySelector('.pill')).toHaveClass('is-stale')
    expect(screen.getByRole('status', { name: /stale/i })).toBeInTheDocument()
    expect(screen.queryByText(/unreachable/i)).toBeNull()
  })

  it('Dashboard power toggle sends at once and shows the requested state while pending', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody({}, { power: true, mode: 'heat' })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/power': () => json({ commandId: 21 }, 202),
      'GET /api/commands/21': commandSteps(21, [{ kind: 'power', value: '0', status: 'pending' }]),
    })
    renderApp('/')
    await screen.findByRole('region', { name: /^heat pump$/i })
    const toggle = screen.getByRole('switch', { name: /power/i })
    await waitFor(() => expect(toggle).toBeEnabled())
    expect(toggle).toHaveAttribute('aria-checked', 'true')
    fireEvent.click(toggle)
    const row = screen.getByTestId('power-row')
    await waitFor(() => expect(within(row).getByTestId('command-status')).toHaveTextContent(/pending/i))
    expect(toggle).toHaveAttribute('aria-checked', 'false')
    expect(toggle).toBeDisabled()
    fireEvent.click(toggle)
    const posts = fetch.mock.calls.filter((c) => String(c[0]).endsWith('/api/power'))
    expect(posts).toHaveLength(1)
    expect((posts[0][1] as RequestInit).body).toBe(JSON.stringify({ on: false }))
  })

  it('Dashboard power toggle returns to the reported state when the command fails', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({}, { power: true })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/power': () => json({ commandId: 23 }, 202),
      'GET /api/commands/23': commandSteps(23, [{ kind: 'power', value: '0', status: 'failed', result: 'timeout' }]),
    })
    renderApp('/')
    const toggle = await screen.findByRole('switch', { name: /power/i })
    await waitFor(() => expect(toggle).toBeEnabled())
    fireEvent.click(toggle)
    const row = screen.getByTestId('power-row')
    await waitFor(() => expect(within(row).getByTestId('command-status')).toHaveTextContent('Failed (off): timeout'))
    expect(toggle).toHaveAttribute('aria-checked', 'true')
    expect(toggle).toBeEnabled()
  })

  it('Dashboard mode dropdown sends the chosen mode at once', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody({}, { mode: 'heat' })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/mode': () => json({ commandId: 22 }, 202),
      'GET /api/commands/22': commandSteps(22, [{ kind: 'mode', value: 'tank', status: 'pending' }]),
    })
    renderApp('/')
    const select = (await screen.findByRole('combobox', { name: /mode/i })) as HTMLSelectElement
    await waitFor(() => expect(select).toBeEnabled())
    expect(select.value).toBe('heat')
    expect(select.selectedOptions[0]).toHaveTextContent(/^heat$/i)
    fireEvent.change(select, { target: { value: 'tank' } })
    const row = screen.getByTestId('mode-row')
    await waitFor(() => expect(within(row).getByTestId('command-status')).toHaveTextContent(/pending/i))
    expect(select.value).toBe('tank')
    expect(select).toBeDisabled()
    const posts = fetch.mock.calls.filter((c) => String(c[0]).endsWith('/api/mode'))
    expect(posts).toHaveLength(1)
    expect((posts[0][1] as RequestInit).body).toBe(JSON.stringify({ mode: 'tank' }))
  })

  it('Dashboard Quiet and Heater switches send at once and show the reported state', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody({}, { mode: 'heat', quiet: true, heater: false })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/quiet': () => json({ commandId: 61 }, 202),
      'POST /api/heater': () => json({ commandId: 62 }, 202),
      'GET /api/commands/61': commandSteps(61, [{ kind: 'quiet', value: '0', status: 'pending' }]),
      'GET /api/commands/62': commandSteps(62, [{ kind: 'heater', value: '1', status: 'pending' }]),
    })
    renderApp('/')
    const quiet = await screen.findByRole('switch', { name: /quiet/i })
    const heater = screen.getByRole('switch', { name: /heater/i })
    // Both switches sit together in the right-aligned group, apart from power and mode.
    const group = screen.getByTestId('quiet-row').parentElement!
    expect(group).toHaveClass('hp-switches')
    expect(screen.getByTestId('heater-row').parentElement).toBe(group)
    expect(screen.getByTestId('mode-row').parentElement).not.toBe(group)
    await waitFor(() => expect(quiet).toBeEnabled())
    expect(quiet).toHaveAttribute('aria-checked', 'true')
    expect(heater).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(quiet)
    fireEvent.click(heater)
    await waitFor(() => expect(within(screen.getByTestId('quiet-row')).getByTestId('command-status')).toHaveTextContent(/pending/i))
    expect(quiet).toHaveAttribute('aria-checked', 'false')
    expect(heater).toHaveAttribute('aria-checked', 'true')
    const body = (path: string) => fetch.mock.calls.filter((c) => String(c[0]).endsWith(path)).map((c) => (c[1] as RequestInit).body)
    expect(body('/api/quiet')).toEqual([JSON.stringify({ on: false })])
    expect(body('/api/heater')).toEqual([JSON.stringify({ on: true })])
  })

  it('Dashboard hides Quiet and Heater when the firmware does not report them', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({}, { mode: 'heat' })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    await screen.findByRole('switch', { name: /power/i })
    expect(screen.queryByRole('switch', { name: /quiet/i })).toBeNull()
    expect(screen.queryByRole('switch', { name: /heater/i })).toBeNull()
  })

  it('Dashboard mode dropdown shows a reported Auto mode without offering Auto', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({}, { mode: 'auto' })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const select = (await screen.findByRole('combobox', { name: /mode/i })) as HTMLSelectElement
    await waitFor(() => expect(select).toBeEnabled())
    expect(select.value).toBe('auto')
    expect(select.selectedOptions[0]).toHaveTextContent('Auto')
    expect(select.selectedOptions[0]).toBeDisabled()
    expect(within(select).queryByRole('option', { name: 'Auto + Tank' })).toBeNull()
  })

  it('Dashboard mode dropdown shows Unknown for a mode it does not know', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody({}, { mode: 'unknown' })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const select = (await screen.findByRole('combobox', { name: /mode/i })) as HTMLSelectElement
    await waitFor(() => expect(select).toBeEnabled())
    expect(select.value).toBe('')
    expect(select.selectedOptions[0]).toHaveTextContent('Unknown')
    expect(fetch.mock.calls.filter((c) => String(c[0]).endsWith('/api/mode'))).toHaveLength(0)
  })

  it('Dashboard shows the last error with a confirmed reset, and no current error in the card', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody({}, { errorCode: 0, lastErrorCode: 156 })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/reset_error': () => json({ commandId: 31 }, 202),
      'GET /api/commands/31': commandSteps(31, [{ kind: 'reset_error', value: '', status: 'pending' }]),
    })
    renderApp('/')
    const row = await screen.findByTestId('errors-row')
    expect(within(row).getByTestId('error-last')).toHaveTextContent('H76 Indoor - control panel communication abnormality')
    expect(screen.queryByTestId('error-current')).toBeNull()
    const posts = () => fetch.mock.calls.filter((c) => String(c[0]).endsWith('/api/reset_error')).length
    await waitFor(() => expect(within(row).getByRole('button', { name: /reset/i })).toBeEnabled())
    fireEvent.click(within(row).getByRole('button', { name: /reset/i }))
    expect(within(row).getByText(/reset the heat pump error\?/i)).toBeInTheDocument()
    fireEvent.click(within(row).getByRole('button', { name: /cancel/i }))
    expect(posts()).toBe(0)
    fireEvent.click(within(row).getByRole('button', { name: /reset/i }))
    fireEvent.click(within(row).getByRole('button', { name: /^reset$/i }))
    await waitFor(() => expect(within(row).getByTestId('command-status')).toHaveTextContent(/pending/i))
    expect(within(row).getByTestId('command-status')).not.toHaveTextContent('()')
    expect(posts()).toBe(1)
  })

  it('Dashboard names a current error from the manual and says where to check', async () => {
    mockFetch({
      'GET /api/state': () =>
        json(stateBody({}, { errorCode: 156, lastErrorCode: 156, errorText: 'H76 Indoor - control panel communication abnormality',
          lastErrorText: 'H76 Indoor - control panel communication abnormality', errorCheck: 'Indoor - control panel (defective or disconnected)' })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const item = await screen.findByTestId('alert-hp-error')
    expect(item).toHaveTextContent('Heat pump error H76 (Indoor - control panel communication abnormality)')
    expect(item).toHaveTextContent('Check: Indoor - control panel (defective or disconnected)')
  })

  it('Dashboard hides the error line when there is no last error', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({}, { errorCode: 0, lastErrorCode: 0 })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    await screen.findByRole('switch', { name: /power/i })
    expect(screen.queryByTestId('errors-row')).toBeNull()
  })

  it('Dashboard shows a current error as the first alert with a reset', async () => {
    const fetch = mockFetch({
      'GET /api/state': () =>
        json(stateBody({ alerts: [{ key: 'stale_reading', message: 'x', since: new Date().toISOString() }] }, { errorCode: 38, lastErrorCode: 38 })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/reset_error': () => json({ commandId: 32 }, 202),
      'GET /api/commands/32': commandSteps(32, [{ kind: 'reset_error', value: '', status: 'failed', result: 'mismatch' }]),
    })
    renderApp('/')
    const list = await screen.findByRole('list', { name: /alerts/i })
    await waitFor(() => expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent(/heat pump error h72 \(tank sensor abnormal\)/i))
    const item = within(list).getAllByRole('listitem')[0]
    expect(item).toHaveTextContent(/stops while an error is active/i)
    expect(within(screen.getByRole('region', { name: /alerts/i })).getByText('2')).toBeInTheDocument()
    fireEvent.click(within(item).getByRole('button', { name: /reset error/i }))
    fireEvent.click(within(item).getByRole('button', { name: /^reset$/i }))
    await waitFor(() => expect(within(item).getByTestId('command-status')).toHaveTextContent(/^Failed: mismatch$/))
    expect(fetch.mock.calls.filter((c) => String(c[0]).endsWith('/api/reset_error'))).toHaveLength(1)
  })

  it('Dashboard raises an H72 alert although H72 makes the tank reading not fresh', async () => {
    // H72 invalidates the tank value, so the server sends fresh: false while the ESP is reachable.
    mockFetch({
      'GET /api/state': () => json(stateBody({ fresh: false, unreachable: false }, { valid: false, errorCode: 38, lastErrorCode: 38 })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const list = await screen.findByRole('list', { name: /alerts/i })
    await waitFor(() => expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent(/heat pump error h72 \(tank sensor abnormal\)/i))
    expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent(/reset error/i)
  })

  it('Dashboard does not raise a current-error alert while the ESP is unreachable', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ fresh: false, unreachable: true }, { errorCode: 38, lastErrorCode: 38 })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const row = await screen.findByTestId('errors-row')
    expect(within(row).getByTestId('error-last')).toHaveClass('is-stale')
    expect(screen.queryByText(/heat pump error h72/i)).toBeNull()
  })

  it('Dashboard disables every control while unreachable', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ unreachable: true, fresh: false }, { errorCode: null, lastErrorCode: 24 })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    await waitFor(() => expect(screen.getByTestId('error-last')).toHaveTextContent('code 24'))
    expect(screen.getByRole('button', { name: /reset/i })).toBeDisabled()
    expect(screen.getByRole('switch', { name: /power/i })).toBeDisabled()
    expect(screen.getByRole('combobox', { name: /mode/i })).toBeDisabled()
  })

  it('Dashboard heat pump card shows readings, compressor and power', async () => {
    mockFetch({
      'GET /api/state': () =>
        json(stateBody({}, { power: true, outdoorTemp: -4, flowTemp: 38, returnTemp: 33, compressorHz: 42, defrost: false,
          heatPowerW: 1236, coolPowerW: 0, tankPowerW: 410 })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const hp = await screen.findByRole('region', { name: /heat pump/i })
    await waitFor(() => expect(within(hp).getByTestId('tile-outdoor')).toHaveTextContent('-4 °C'))
    const water = within(hp).getByTestId('tile-water')
    expect(water).toHaveTextContent(/primary circuit/i)
    expect(within(water).getByTestId('water-flow')).toHaveTextContent('38 °C')
    expect(within(water).getByTestId('water-return')).toHaveTextContent('33 °C')
    expect(within(water).getByTestId('water-delta')).toHaveTextContent('Δ 5 °C')
    expect(within(hp).queryByTestId('tile-flow')).toBeNull()
    expect(within(hp).queryByTestId('tile-return')).toBeNull()
    expect(within(hp).getByTestId('tile-power')).toHaveTextContent('1.65 kW')
    expect(within(hp).getByTestId('tile-power')).toHaveTextContent('heating + tank')
    expect(within(hp).getByTestId('hp-power')).toHaveTextContent('On · 42 Hz')
    expect(within(hp).queryByText(/defrost/i)).toBeNull()
  })

  it('Dashboard heat pump card: off without Hz, defrost badge, unknown readings', async () => {
    const body = stateBody({}, { power: false, compressorHz: 30, defrost: true, outdoorTemp: null, flowTemp: null, returnTemp: null,
      heatPowerW: null, coolPowerW: null, tankPowerW: null })
    mockFetch({ 'GET /api/state': () => json(body), 'GET /api/tasks/status': () => json(tasksStatus()) })
    renderApp('/')
    const hp = await screen.findByRole('region', { name: /heat pump/i })
    await waitFor(() => expect(within(hp).getByTestId('hp-power')).toHaveTextContent(/^Off$/))
    expect(within(hp).getByText(/defrost/i)).toBeInTheDocument()
    for (const t of ['tile-outdoor', 'water-flow', 'water-return', 'tile-power']) expect(within(hp).getByTestId(t)).toHaveTextContent('—')
    expect(within(hp).queryByTestId('water-delta')).toBeNull()
  })

  it('Dashboard water tile: a fractional delta has one decimal, a negative one (cooling) keeps its sign', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({}, { power: true, flowTemp: 18, returnTemp: 22.5 })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const hp = await screen.findByRole('region', { name: /heat pump/i })
    await waitFor(() => expect(within(hp).getByTestId('water-delta')).toHaveTextContent('Δ −4.5 °C'))
  })

  it('Dashboard hides the defrost badge when the reading is not current', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({ fresh: false }, { defrost: true })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const hp = await screen.findByRole('region', { name: /heat pump/i })
    await waitFor(() => expect(within(hp).getByText(/last known/i)).toBeInTheDocument())
    expect(within(hp).queryByText(/defrost/i)).toBeNull()
  })

  it('Dashboard keeps an applied power and mode until a reading taken after the command arrives', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const created = new Date(Date.now() - 3_000).toISOString()
    let reading = stateBody({}, { power: true, mode: 'heat', at: new Date(Date.now() - 30_000).toISOString() })
    mockFetch({
      'GET /api/state': () => json(reading),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/power': () => json({ commandId: 41 }, 202),
      'POST /api/mode': () => json({ commandId: 42 }, 202),
      'GET /api/commands/41': commandSteps(41, [{ kind: 'power', value: '0', status: 'applied', result: 'ok', createdAt: created }]),
      'GET /api/commands/42': commandSteps(42, [{ kind: 'mode', value: 'tank', status: 'applied', result: 'ok', createdAt: created }]),
    })
    renderApp('/')
    const toggle = await screen.findByRole('switch', { name: /power/i })
    const select = screen.getByRole('combobox', { name: /mode/i }) as HTMLSelectElement
    await waitFor(() => expect(toggle).toBeEnabled())
    fireEvent.click(toggle)
    fireEvent.change(select, { target: { value: 'tank' } })
    await waitFor(() => expect(within(screen.getByTestId('power-row')).getByTestId('command-status')).toHaveTextContent(/applied/i))
    await waitFor(() => expect(within(screen.getByTestId('mode-row')).getByTestId('command-status')).toHaveTextContent(/applied/i))
    // The reading is still from before the command: the requested values stay.
    expect(toggle).toHaveAttribute('aria-checked', 'false')
    expect(select.value).toBe('tank')
    expect(toggle).toBeEnabled()

    // A newer reading wins at the next poll, even if it differs (changed at the panel).
    reading = stateBody({}, { power: true, mode: 'cool', at: new Date(Date.now() + 10_000).toISOString() })
    await act(() => vi.advanceTimersByTimeAsync(16_000))
    await waitFor(() => expect(toggle).toHaveAttribute('aria-checked', 'true'))
    expect(select.value).toBe('cool')
  })

  it('Dashboard reloads the state about 6 s after a change is applied, before the next poll', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const created = new Date(Date.now() - 3_000).toISOString()
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody({}, { power: true, mode: 'heat', at: new Date(Date.now() - 30_000).toISOString() })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/power': () => json({ commandId: 51 }, 202),
      'GET /api/commands/51': commandSteps(51, [{ kind: 'power', value: '0', status: 'applied', result: 'ok', createdAt: created }]),
    })
    const stateCalls = () => fetch.mock.calls.filter((c) => String(c[0]).endsWith('/api/state')).length
    renderApp('/')
    const toggle = await screen.findByRole('switch', { name: /power/i })
    await waitFor(() => expect(toggle).toBeEnabled())
    fireEvent.click(toggle)
    await waitFor(() => expect(within(screen.getByTestId('power-row')).getByTestId('command-status')).toHaveTextContent(/applied/i))
    await act(() => vi.advanceTimersByTimeAsync(500)) // the immediate reload on "applied" settles
    const afterApplied = stateCalls()
    // The server reads the heat pump 5 s after applying; the dashboard asks for that reading after it.
    await act(() => vi.advanceTimersByTimeAsync(4_500))
    expect(stateCalls()).toBe(afterApplied)
    await act(() => vi.advanceTimersByTimeAsync(2_000))
    expect(stateCalls()).toBe(afterApplied + 1)
  })

  it('Dashboard keeps an applied power while the reading still predates a retried write', async () => {
    // The write was retried: applied long after it was created, and the
    // server's latest reading was taken after createdAt but before the write.
    const created = new Date(Date.now() - 60_000).toISOString()
    const reading = stateBody({}, { power: true, at: new Date(Date.now() - 30_000).toISOString() })
    mockFetch({
      'GET /api/state': () => json(reading),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/power': () => json({ commandId: 51 }, 202),
      'GET /api/commands/51': commandSteps(51, [{ kind: 'power', value: '0', status: 'applied', result: 'ok', createdAt: created }]),
    })
    renderApp('/')
    const toggle = await screen.findByRole('switch', { name: /power/i })
    await waitFor(() => expect(toggle).toBeEnabled())
    fireEvent.click(toggle)
    await waitFor(() => expect(within(screen.getByTestId('power-row')).getByTestId('command-status')).toHaveTextContent(/applied/i))
    await act(async () => {}) // let the settled refresh land
    expect(toggle).toHaveAttribute('aria-checked', 'false')
  })

  it('Dashboard power toggle does not show a value whose send failed', async () => {
    let posts = 0
    // One reading: the server's \`at\` only changes when the heat pump is polled again.
    const at = new Date(Date.now() - 30_000).toISOString()
    mockFetch({
      'GET /api/state': () => json(stateBody({}, { power: true, at })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/power': () => (++posts === 1 ? json({ commandId: 61 }, 202) : json({ error: 'boom' }, 500)),
      'GET /api/commands/61': commandSteps(61, [{ kind: 'power', value: '0', status: 'applied', result: 'ok', createdAt: new Date().toISOString() }]),
    })
    renderApp('/')
    const toggle = await screen.findByRole('switch', { name: /power/i })
    await waitFor(() => expect(toggle).toBeEnabled())
    fireEvent.click(toggle) // Off: applied, held while the reading predates it
    await waitFor(() => expect(within(screen.getByTestId('power-row')).getByTestId('command-status')).toHaveTextContent(/applied/i))
    await waitFor(() => expect(toggle).toBeEnabled())
    expect(toggle).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(toggle) // On: the POST fails
    await waitFor(() => expect(within(screen.getByTestId('power-row')).getByRole('alert')).toBeInTheDocument())
    expect(posts).toBe(2)
    expect(toggle).toHaveAttribute('aria-checked', 'false')
  })

  it('Dashboard mode dropdown waits for Enter when the keyboard changes it', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody({}, { mode: 'heat' })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/mode': () => json({ commandId: 71 }, 202),
      'GET /api/commands/71': commandSteps(71, [{ kind: 'mode', value: 'tank', status: 'pending' }]),
    })
    renderApp('/')
    const select = (await screen.findByRole('combobox', { name: /mode/i })) as HTMLSelectElement
    await waitFor(() => expect(select).toBeEnabled())
    const modePosts = () => fetch.mock.calls.filter((c) => String(c[0]).endsWith('/api/mode'))
    fireEvent.keyDown(select, { key: 'ArrowDown' })
    fireEvent.change(select, { target: { value: 'cool' } })
    fireEvent.keyDown(select, { key: 'ArrowDown' })
    fireEvent.change(select, { target: { value: 'tank' } })
    expect(modePosts()).toHaveLength(0)
    expect(select.value).toBe('tank')
    fireEvent.keyDown(select, { key: 'Enter' })
    await waitFor(() => expect(modePosts()).toHaveLength(1))
    expect((modePosts()[0][1] as RequestInit).body).toBe(JSON.stringify({ mode: 'tank' }))
  })

  it('Dashboard mode dropdown sends a keyboard choice when focus leaves it', async () => {
    const fetch = mockFetch({
      'GET /api/state': () => json(stateBody({}, { mode: 'heat' })),
      'GET /api/tasks/status': () => json(tasksStatus()),
      'POST /api/mode': () => json({ commandId: 72 }, 202),
      'GET /api/commands/72': commandSteps(72, [{ kind: 'mode', value: 'cool', status: 'pending' }]),
    })
    renderApp('/')
    const select = (await screen.findByRole('combobox', { name: /mode/i })) as HTMLSelectElement
    await waitFor(() => expect(select).toBeEnabled())
    fireEvent.keyDown(select, { key: 'ArrowDown' })
    fireEvent.change(select, { target: { value: 'cool' } })
    fireEvent.blur(select)
    await waitFor(() => expect(fetch.mock.calls.filter((c) => String(c[0]).endsWith('/api/mode'))).toHaveLength(1))
  })

  it('Dashboard power tile shows no total while a circuit is unknown', async () => {
    mockFetch({
      'GET /api/state': () => json(stateBody({}, { heatPowerW: 1236, coolPowerW: 0, tankPowerW: null })),
      'GET /api/tasks/status': () => json(tasksStatus()),
    })
    renderApp('/')
    const tile = await screen.findByTestId('tile-power')
    await waitFor(() => expect(tile).toHaveTextContent('—'))
    expect(tile).not.toHaveTextContent('kW')
  })
})
