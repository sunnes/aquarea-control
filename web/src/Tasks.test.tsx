import { describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { json, mockFetch, renderApp, settingsBody, type Route } from './test-utils'

const activeSince = new Date(Date.now() - 20 * 60_000).toISOString()
const tankTask = {
  id: 1, name: 'Tank heating', enabled: true, position: 1,
  when: { op: 'all', children: [{ kind: 'tank_temp', op: 'below', value: 40 }, { kind: 'time_between', from: '22:00', to: '06:00' }] },
  do: [{ kind: 'mode', mode: 'tank' }, { kind: 'power', on: true }],
  stop: { kind: 'tank_temp', op: 'above', value: 50 }, runMinutes: 180, stopDo: [{ kind: 'mode', mode: 'heat' }, { kind: 'power', on: false }],
  state: { activeSince, pending: null },
}
const morning = {
  id: 2, name: 'Morning', enabled: false, position: 2,
  when: { op: 'all', children: [{ kind: 'time_at', time: '06:00' }, { kind: 'weekday', days: [1, 2, 3, 4, 5] }] },
  do: [{ kind: 'power', on: true }, { kind: 'setting', key: 'tank_set', value: 50 }],
  stop: null, runMinutes: 0, stopDo: [],
  state: { activeSince: null, pending: null },
}
const cheap = {
  id: 3, name: 'Cheap heat', enabled: true, position: 3,
  when: { op: 'all', children: [{ kind: 'price', op: 'at_most', value: 10 }] },
  do: [{ kind: 'mode', mode: 'heat' }, { kind: 'power', on: true }],
  stop: { kind: 'when_ends' }, runMinutes: 0, stopDo: [{ kind: 'power', on: false }],
  state: { activeSince: null, pending: { power: { value: '0', at: activeSince } } },
}

const hhmmTallinn = (iso: string) =>
  new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: 'Europe/Tallinn' })

function setup(tasks: unknown[] = [tankTask, morning]) {
  const calls: Array<{ method: string; url: string; body: unknown }> = []
  const rec: Route = (url, init) => {
    const body = init.body ? JSON.parse(String(init.body)) : undefined
    calls.push({ method: String(init.method), url, body })
    if (init.method === 'DELETE') return new Response(null, { status: 204 })
    if (url.endsWith('/tasks/order')) return new Response(null, { status: 204 })
    return json({ id: 9, position: 9, state: { activeSince: null, pending: null }, ...(body as object) }, init.method === 'POST' ? 201 : 200)
  }
  mockFetch({
    'GET /api/tasks': () => json({ timezone: 'Europe/Tallinn', tasks }),
    'GET /api/settings': () => json(settingsBody([{ key: 'tank_set', reg: 137, min: 40, max: 55, value: 50, command: null }])),
    'GET /api/config/display': () => json({ showPrices: false }),
    'GET /api/errors': () =>
      json({ errors: [
        { code: 'H62', text: 'Water flow switch abnormality', raw: 0, check: 'Water flow switch' },
        { code: 'H72', text: 'Tank sensor abnormal', raw: 38, check: 'Tank sensor' },
        { code: 'H76', text: 'Indoor - control panel communication abnormality', raw: 156, check: 'Indoor - control panel (defective or disconnected)' },
      ] }),
    'POST /api/tasks': rec,
    'PUT /api/tasks/1': rec,
    'PUT /api/tasks/2': rec,
    'PUT /api/tasks/order': rec,
    'DELETE /api/tasks/1': rec,
  })
  renderApp('/tasks')
  return calls
}

describe('Tasks page: list', () => {
  it('shows every task in list order with its type, start, stop, activity and pending values', async () => {
    setup([tankTask, morning, cheap])
    const tank = await screen.findByTestId('task-1')
    expect(tank).toHaveTextContent('Tank heating')
    expect(tank).toHaveTextContent('Start/stop')
    expect(tank).toHaveTextContent('Start tank < 40 °C and 22:00–06:00')
    expect(tank).toHaveTextContent('Do Tank · power on')
    expect(tank).toHaveTextContent('Stop tank ≥ 50 °C or after 3 h · then Heat · power off')
    expect(tank).toHaveTextContent(`Active since ${hhmmTallinn(activeSince)}`)
    expect(tank).not.toHaveTextContent(/priority/i)
    const m = screen.getByTestId('task-2')
    expect(m).toHaveTextContent('Trigger')
    expect(m).toHaveTextContent('When at 06:00 and Mon–Fri')
    expect(m).toHaveTextContent('Do power on · Tank set temp 50 °C')
    expect(m).toHaveTextContent(/off/i)
    expect(m).not.toHaveTextContent(/active since/i)
    const c = screen.getByTestId('task-3')
    expect(c).toHaveTextContent('Stop start conditions no longer hold · then power off')
    expect(c).toHaveTextContent('Pending: power off')
    expect(screen.getByText(/Europe\/Tallinn/)).toBeInTheDocument()
    // The first task cannot move up, the last cannot move down.
    expect(within(tank).getByRole('button', { name: /move up/i })).toBeDisabled()
    expect(within(c).getByRole('button', { name: /move down/i })).toBeDisabled()
  })

  it('moving a task down stores the whole order, top first', async () => {
    const calls = setup([tankTask, morning, cheap])
    fireEvent.click(within(await screen.findByTestId('task-1')).getByRole('button', { name: /tank heating: move down/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toMatchObject({ method: 'PUT', body: { ids: [2, 1, 3] } })
    expect(calls[0].url).toMatch(/\/api\/tasks\/order$/)
  })

  it('is called Tasks in the nav and /rule opens it', async () => {
    setup([])
    renderApp('/rule')
    expect((await screen.findAllByRole('heading', { level: 1, name: /^tasks$/i })).length).toBeGreaterThan(0)
  })
})

describe('Tasks page: editor', () => {
  it('creates a condition task from its template with the exact body', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /run until a goal/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Night boost' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).toEqual({
      name: 'Night boost', enabled: true,
      when: { op: 'all', children: [{ kind: 'tank_temp', op: 'below', value: 40 }] },
      do: [{ kind: 'mode', mode: 'tank' }, { kind: 'power', on: true }],
      stop: { op: 'all', children: [{ kind: 'tank_temp', op: 'above', value: 50 }] },
      runMinutes: 180, stopDo: [{ kind: 'mode', mode: 'heat' }, { kind: 'power', on: false }],
    })
  })

  it('creates a "run during a window" price task with the exact body', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /run during a window/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Cheap night heat' } })
    // The template starts with price ≤ … and 22:00–07:00; set the price to 6.5 c/kWh.
    fireEvent.change(within(form).getAllByLabelText(/^price$/i)[0], { target: { value: '6.5' } })
    expect(within(form).getByLabelText(/^stop when$/i)).toHaveValue('when_ends')
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).toEqual({
      name: 'Cheap night heat', enabled: true,
      when: { op: 'all', children: [{ kind: 'price', op: 'at_most', value: 6.5 }, { kind: 'time_between', from: '22:00', to: '07:00' }] },
      do: [{ kind: 'mode', mode: 'heat' }, { kind: 'power', on: true }],
      stop: { kind: 'when_ends' },
      runMinutes: 540, stopDo: [{ kind: 'power', on: false }],
    })
  })

  it('edits a price condition: comparison, basis, and an empty value is an error', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /^blank$/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Expensive' } })
    fireEvent.click(within(form).getByRole('button', { name: /add condition/i }))
    fireEvent.change(within(form).getByLabelText(/^condition$/i), { target: { value: 'price' } })
    fireEvent.change(within(form).getByLabelText(/^comparison$/i), { target: { value: 'at_least' } })
    fireEvent.change(within(form).getByLabelText(/^price basis$/i), { target: { value: 'exchange' } })
    fireEvent.change(within(form).getByLabelText(/^price$/i), { target: { value: '' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    expect(within(form).getByText(/enter a price/i)).toBeInTheDocument()
    fireEvent.change(within(form).getByLabelText(/^price$/i), { target: { value: '25' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect((calls[0].body as { when: unknown }).when).toEqual({ op: 'all', children: [{ kind: 'price', op: 'at_least', value: 25, basis: 'exchange' }] })
  })

  it('the editor has the same Enabled switch as the list', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /^at a time$/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Off for now' } })
    const sw = within(form).getByRole('switch', { name: /^enabled$/i })
    expect(sw).toHaveClass('switch')
    expect(sw).toHaveAttribute('aria-checked', 'true')
    fireEvent.click(sw)
    expect(sw).toHaveAttribute('aria-checked', 'false')
    expect(within(form).queryByRole('checkbox', { name: /enabled/i })).toBeNull()
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect((calls[0].body as { enabled: boolean }).enabled).toBe(false)
  })

  it('creates an "on an error" task: H76 → reset error, with the exact body', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /on a heat pump error/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Reset H76' } })
    const code = within(form).getByLabelText(/^error code$/i) as HTMLSelectElement
    await waitFor(() => expect(within(code).getByRole('option', { name: /H76 Indoor - control panel communication abnormality/ })).toBeInTheDocument())
    expect(code.value).toBe('H76')
    // Codes whose number on the bus is not known yet are listed but cannot be chosen.
    expect(within(code).getByRole('option', { name: /H62 Water flow switch abnormality/ })).toBeDisabled()
    // The condition says which error it checks; the template starts with the current error.
    expect(within(form).getByLabelText(/^which error$/i)).toHaveValue('current')
    // What a reset does is said next to it.
    expect(within(form).getByText(/sent while the task is active, at most once per protection period/i)).toBeInTheDocument()
    // Reset error is a switch like Enabled, labelled like the other Do fields.
    const reset = within(form).getByRole('switch', { name: /^reset error$/i })
    expect(reset).toHaveClass('switch')
    expect(reset).toHaveAttribute('aria-checked', 'true')
    expect(within(form).queryByRole('checkbox', { name: /reset error/i })).toBeNull()
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).toEqual({
      name: 'Reset H76', enabled: true,
      when: { op: 'all', children: [{ kind: 'error', code: 'H76', which: 'current' }] },
      do: [{ kind: 'reset_error' }],
      stop: null, runMinutes: 0, stopDo: [],
    })
  })

  it('an error condition can check the last error instead, saved explicitly', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /on a heat pump error/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Now' } })
    fireEvent.change(within(form).getByLabelText(/^which error$/i), { target: { value: 'last' } })
    expect(within(form).getByText(/the last error stays after the fault is gone, until a reset clears it or another error replaces it/i)).toBeInTheDocument()
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect((calls[0].body as { when: unknown }).when).toEqual({ op: 'all', children: [{ kind: 'error', code: 'H76', which: 'last' }] })
  })

  it('a trigger has no stop section; start/stop shows it and saves fixed stop values', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /^at a time$/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    expect(within(form).getByLabelText(/^type$/i)).toHaveValue('trigger')
    expect(within(form).queryByLabelText(/^stop when$/i)).toBeNull()
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Evening' } })
    fireEvent.change(within(form).getByLabelText(/^type$/i), { target: { value: 'start_stop' } })
    // Switching defaults to "start conditions no longer hold"; there is no restore option.
    expect(within(form).getByLabelText(/^stop when$/i)).toHaveValue('when_ends')
    expect(within(form).queryByLabelText(/^when it stops$/i)).toBeNull()
    expect(within(form).queryByText(/restore the state/i)).toBeNull()
    // No stop values yet: said plainly.
    expect(within(form).getByText(/no stop values: the heat pump stays as the task left it/i)).toBeInTheDocument()
    const stop = within(form).getByRole('group', { name: /^stop$/i })
    // Reset error is an action, not a stop value.
    expect(within(stop).queryByRole('switch', { name: /reset error/i })).toBeNull()
    fireEvent.change(within(stop).getByLabelText(/^power$/i), { target: { value: 'off' } })
    fireEvent.change(within(form).getByLabelText(/^run time/i), { target: { value: '30' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).toEqual({
      name: 'Evening', enabled: true,
      when: { op: 'all', children: [{ kind: 'time_at', time: '06:00' }] },
      do: [{ kind: 'power', on: true }],
      stop: { kind: 'when_ends' }, runMinutes: 30, stopDo: [{ kind: 'power', on: false }],
    })
  })

  it('fixed stop values may be empty: the task changes nothing when it stops', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /run until a goal/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Leave it' } })
    const stop = within(form).getByRole('group', { name: /^stop$/i })
    fireEvent.change(within(stop).getByLabelText(/^mode$/i), { target: { value: '' } })
    fireEvent.change(within(stop).getByLabelText(/^power$/i), { target: { value: '' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).toMatchObject({ stopDo: [] })
    expect(calls[0].body).not.toHaveProperty('stopRestore')
  })

  it('a start/stop task needs stop conditions or a run time, and a valid run time', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /run until a goal/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'X' } })
    fireEvent.change(within(form).getByLabelText(/^stop when$/i), { target: { value: 'none' } })
    fireEvent.change(within(form).getByLabelText(/^run time/i), { target: { value: '0' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    expect(within(form).getByText(/needs stop conditions or a run time/i)).toBeInTheDocument()
    fireEvent.change(within(form).getByLabelText(/^run time/i), { target: { value: '5' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    expect(within(form).getByText(/run time must be 0 \(none\) or 10 to 1440/i)).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('adds a "Days of month" condition from days and ranges, active every month on those dates', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /^blank$/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Monthly' } })
    fireEvent.click(within(form).getByRole('button', { name: /add condition/i }))
    fireEvent.change(within(form).getByLabelText(/^condition$/i), { target: { value: 'month_day' } })
    const days = within(form).getByLabelText(/^days of month$/i)
    for (const bad of ['0', '4-40', '6-4', 'x', '']) {
      fireEvent.change(days, { target: { value: bad } })
      fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
      expect(within(form).getByText(/enter days of the month like 10 or 4-6, 25/i)).toBeInTheDocument()
    }
    fireEvent.change(days, { target: { value: '30-31' } })
    expect(within(form).getByText(/months without day 30, 31 are skipped/i)).toBeInTheDocument()
    fireEvent.change(days, { target: { value: '4-6, 10' } })
    expect(within(form).queryByText(/are skipped/i)).toBeNull()
    expect(calls).toHaveLength(0)
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect((calls[0].body as { when: unknown }).when).toEqual({ op: 'all', children: [{ kind: 'month_day', days: [4, 5, 6, 10] }] })
  })

  it('shows a days-of-month condition in words in the list and back in the editor', async () => {
    setup([{ ...morning, enabled: true, when: { op: 'all', children: [{ kind: 'month_day', days: [4, 5, 6, 10] }, { kind: 'time_at', time: '06:00' }] } }])
    const row = await screen.findByTestId('task-2')
    expect(row).toHaveTextContent('When on days 4–6, 10 of the month and at 06:00')
    fireEvent.click(within(row).getByRole('button', { name: /edit/i }))
    expect(within(screen.getByRole('form', { name: /edit task/i })).getByLabelText(/^days of month$/i)).toHaveValue('4-6, 10')
  })

  it('builds AND / OR / NOT blocks', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /at a time/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Cold nights' } })
    const when = within(form).getByRole('group', { name: /^conditions$/i })
    // Root block: ALL; add an OR block with two conditions and a NOT block.
    fireEvent.click(within(when).getAllByRole('button', { name: /add block/i })[0])
    let types = within(when).getAllByRole('combobox', { name: /block type/i })
    fireEvent.change(types[1], { target: { value: 'any' } })
    const orBlock = within(when).getAllByRole('group', { name: /block/i })[1]
    fireEvent.change(within(orBlock).getAllByRole('combobox', { name: /^condition$/i })[0], { target: { value: 'outdoor_temp' } })
    fireEvent.change(within(orBlock).getByLabelText(/^value$/i), { target: { value: '-10' } })
    fireEvent.click(within(orBlock).getByRole('button', { name: /add condition/i }))
    const orConds = within(orBlock).getAllByRole('combobox', { name: /^condition$/i })
    fireEvent.change(orConds[1], { target: { value: 'time_between' } })
    fireEvent.click(within(when).getAllByRole('button', { name: /add block/i })[0])
    types = within(when).getAllByRole('combobox', { name: /block type/i })
    fireEvent.change(types[2], { target: { value: 'not' } })
    const notBlock = within(when).getAllByRole('group', { name: /block/i })[2]
    fireEvent.change(within(notBlock).getByRole('combobox', { name: /^condition$/i }), { target: { value: 'weekday' } })
    fireEvent.click(within(notBlock).getByRole('checkbox', { name: 'Sat' }))
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect((calls[0].body as { when: unknown }).when).toEqual({
      op: 'all',
      children: [
        { kind: 'time_at', time: '06:00' },
        { op: 'any', children: [{ kind: 'outdoor_temp', op: 'below', value: -10 }, { kind: 'time_between', from: '22:00', to: '06:00' }] },
        { op: 'not', children: [{ kind: 'weekday', days: [6] }] },
      ],
    })
  })

  it('checks the form before saving', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /^blank$/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^power$/i), { target: { value: '' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    expect(within(form).getByText(/enter a name/i)).toBeInTheDocument()
    expect(within(form).getByText(/choose at least one thing to change/i)).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('notes a tank stop condition above 51 °C but still saves', async () => {
    const calls = setup([{ ...tankTask, stop: { kind: 'tank_temp', op: 'above', value: 55 } }])
    fireEvent.click(within(await screen.findByTestId('task-1')).getByRole('button', { name: /edit/i }))
    const form = screen.getByRole('form', { name: /edit task/i })
    expect(within(form).getByTestId('tank-note')).toHaveTextContent(/at most 51 °C/)
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
  })

  it('warns that an At time start with "start conditions no longer hold" stops after 5 minutes, but still saves', async () => {
    const short = {
      ...tankTask,
      when: { op: 'all', children: [{ kind: 'time_at', time: '06:15' }] },
      stop: { kind: 'when_ends' }, runMinutes: 45,
    }
    const calls = setup([short])
    fireEvent.click(within(await screen.findByTestId('task-1')).getByRole('button', { name: /edit/i }))
    const form = screen.getByRole('form', { name: /edit task/i })
    const note = within(form).getByTestId('short-run-note')
    expect(note).toHaveTextContent(/5 minutes/)
    expect(note).toHaveTextContent(/45 min/)
    // Between times instead: no warning.
    fireEvent.change(within(form).getByLabelText(/^condition$/i), { target: { value: 'time_between' } })
    expect(within(form).queryByTestId('short-run-note')).toBeNull()
    fireEvent.change(within(form).getByLabelText(/^condition$/i), { target: { value: 'time_at' } })
    expect(within(form).getByTestId('short-run-note')).toBeInTheDocument()
    // Stop conditions instead: no warning either.
    fireEvent.change(within(form).getByLabelText(/^stop when$/i), { target: { value: 'tree' } })
    expect(within(form).queryByTestId('short-run-note')).toBeNull()
    fireEvent.change(within(form).getByLabelText(/^stop when$/i), { target: { value: 'when_ends' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
  })

  it('does not warn when At time is only one alternative of an OR block', async () => {
    setup([{
      ...tankTask,
      when: { op: 'any', children: [{ kind: 'time_at', time: '06:15' }, { kind: 'tank_temp', op: 'below', value: 35 }] },
      stop: { kind: 'when_ends' },
    }])
    fireEvent.click(within(await screen.findByTestId('task-1')).getByRole('button', { name: /edit/i }))
    const form = screen.getByRole('form', { name: /edit task/i })
    expect(within(form).queryByTestId('short-run-note')).toBeNull()
  })

  it('hides the settings behind an Override settings switch, off by default', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /^at a time$/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    const sw = within(form).getByRole('switch', { name: /override settings/i })
    expect(sw).toHaveAttribute('aria-checked', 'false')
    expect(within(form).queryByLabelText(/tank set temp/i)).toBeNull()
    fireEvent.click(sw)
    fireEvent.change(within(form).getByLabelText(/tank set temp/i), { target: { value: '52' } })
    // Off again: the field goes and its value is not saved.
    fireEvent.click(sw)
    expect(within(form).queryByLabelText(/tank set temp/i)).toBeNull()
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Plain' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect((calls[0].body as { do: unknown }).do).toEqual([{ kind: 'power', on: true }])
  })

  it('saves an overridden setting while the switch is on', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /^at a time$/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.click(within(form).getByRole('switch', { name: /override settings/i }))
    fireEvent.change(within(form).getByLabelText(/tank set temp/i), { target: { value: '52' } })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Hot' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect((calls[0].body as { do: unknown }).do).toEqual([{ kind: 'power', on: true }, { kind: 'setting', key: 'tank_set', value: 52 }])
  })

  it('opens a task that changes a setting with Override settings on', async () => {
    setup()
    fireEvent.click(within(await screen.findByTestId('task-2')).getByRole('button', { name: /edit/i }))
    const form = screen.getByRole('form', { name: /edit task/i })
    expect(within(form).getByRole('switch', { name: /override settings/i })).toHaveAttribute('aria-checked', 'true')
    expect(within(form).getByLabelText(/tank set temp/i)).toHaveValue(50)
  })

  it('a task that only overrides a setting needs the switch on', async () => {
    const calls = setup([])
    fireEvent.click(await screen.findByRole('button', { name: /add task/i }))
    fireEvent.click(screen.getByRole('button', { name: /^blank$/i }))
    const form = screen.getByRole('form', { name: /new task/i })
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Only setting' } })
    fireEvent.change(within(form).getByLabelText(/^power$/i), { target: { value: '' } })
    const sw = within(form).getByRole('switch', { name: /override settings/i })
    fireEvent.click(sw)
    fireEvent.change(within(form).getByLabelText(/tank set temp/i), { target: { value: '45' } })
    fireEvent.click(sw)
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    expect(within(form).getByText(/choose at least one thing to change/i)).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('keeps an Auto mode it does not offer', async () => {
    setup([{ ...morning, do: [{ kind: 'mode', mode: 'auto' }] }])
    fireEvent.click(within(await screen.findByTestId('task-2')).getByRole('button', { name: /edit/i }))
    const form = screen.getByRole('form', { name: /edit task/i })
    const sel = within(form).getByLabelText(/^mode$/i) as HTMLSelectElement
    expect(sel.value).toBe('auto')
    expect(within(sel).queryByRole('option', { name: 'Auto + Tank' })).toBeNull()
  })

  it('edits a task with PUT and keeps its trees', async () => {
    const calls = setup()
    fireEvent.click(within(await screen.findByTestId('task-1')).getByRole('button', { name: /edit/i }))
    const form = screen.getByRole('form', { name: /edit task/i })
    expect(within(form).getByLabelText(/^name$/i)).toHaveValue('Tank heating')
    fireEvent.change(within(form).getByLabelText(/^name$/i), { target: { value: 'Tank' } })
    fireEvent.click(within(form).getByRole('button', { name: /save task/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].method).toBe('PUT')
    expect(calls[0].body).toEqual({
      name: 'Tank', enabled: true, when: tankTask.when, do: tankTask.do,
      stop: tankTask.stop, runMinutes: 180, stopDo: tankTask.stopDo,
    })
  })

  it('switches a task on and asks before deleting', async () => {
    const calls = setup()
    fireEvent.click(within(await screen.findByTestId('task-2')).getByRole('switch', { name: /morning/i }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0].body).toMatchObject({ enabled: true, name: 'Morning', stop: null, runMinutes: 0 })
    const row = screen.getByTestId('task-1')
    fireEvent.click(within(row).getByRole('button', { name: /delete/i }))
    fireEvent.click(within(within(row).getByRole('alertdialog')).getByRole('button', { name: /^delete task$/i }))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1].method).toBe('DELETE')
  })
})
