import { describe, expect, it } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import TaskReport from './TaskReport'
import type { Report } from './api'

const report: Report = {
  at: '2026-11-28T09:14:00Z',
  timezone: 'UTC',
  reading: { at: '2026-11-28T09:13:50Z', fresh: true, tank: 24, error: 'none' },
  desired: [
    { param: 'power', want: '1', from: 'Tank heating', stop: false, actual: '1', status: 'in_sync' },
    { param: 'mode', want: 'tank', from: 'Tank heating', stop: false, actual: 'heat', status: 'held' },
    { param: 'setting:tank_set', want: '45', from: 'Cheap heat', stop: true, status: 'no_reading' },
  ],
  heldUntil: '2026-11-28T09:16:00Z',
  tasks: [
    {
      id: 1, name: 'Tank heating', position: 1, enabled: true, type: 'start_stop',
      activeSince: '2026-11-28T09:00:00Z', runEnds: '2026-11-28T10:00:00Z',
      start: { kind: 'tank_temp', met: 'true', value: '24 °C', needs: '< 32 °C' },
      stop: { kind: 'tank_temp', met: 'false', value: '24 °C', needs: '≥ 44 °C', gap: '20 °C too cold' },
    },
    {
      id: 3, name: 'Cheap heat', position: 2, enabled: true, type: 'start_stop',
      start: { kind: 'price', met: 'false', value: '40.00 c/kWh', needs: '≤ 34 c/kWh' },
      pending: { 'setting:tank_set': { value: '45', at: '2026-11-28T08:45:00Z' } },
    },
  ],
  summary: '1 active, 1 inactive, 0 off',
}

describe('TaskReport', () => {
  it('shows desired vs actual with statuses, and each task', () => {
    render(<TaskReport report={report} />)
    fireEvent.click(screen.getByText(/show report/i))
    const table = screen.getByRole('table', { name: /desired vs actual/i })
    const rows = within(table).getAllByRole('row').map((r) => r.textContent)
    expect(rows[1]).toMatch(/power.*on.*Tank heating.*on.*in sync/)
    expect(rows[2]).toMatch(/mode.*Tank.*Tank heating.*Heat.*held until 09:16/)
    expect(rows[3]).toMatch(/Tank set temp.*45.*Cheap heat \(stopped\).*no reading/)
    const tank = screen.getByTestId('report-task-1')
    expect(tank).toHaveTextContent('Tank heating · 1 · active since 09:00 · run time ends 10:00')
    expect(tank).toHaveTextContent('✓ tank 24 °C, needs < 32 °C')
    expect(tank).toHaveTextContent(/stops when:\s*✗ tank 24 °C, needs ≥ 44 °C \(20 °C too cold\)/)
    expect(tank).not.toHaveTextContent(/start state/i)
    const cheap = screen.getByTestId('report-task-3')
    expect(cheap).toHaveTextContent('Cheap heat · 2 · inactive')
    expect(cheap).toHaveTextContent('pending: Tank set temp 45 since 08:45')
  })
})

describe('TaskReport in maintenance mode', () => {
  it('says nothing is sent', () => {
    render(<TaskReport report={{ ...report, heldUntil: undefined, waiting: 'maintenance mode: nothing is sent' }} />)
    fireEvent.click(screen.getByText(/show report/i))
    expect(screen.getByText(/maintenance mode: nothing is sent/i)).toBeInTheDocument()
    const rows = within(screen.getByRole('table', { name: /desired vs actual/i })).getAllByRole('row')
    expect(rows[2]).toHaveTextContent(/held: maintenance mode/)
  })
})

describe('TaskReport from the old task engine', () => {
  it('does not crash on a report saved before the switch-over', () => {
    const old = {
      at: '2026-11-28T09:14:00Z', timezone: 'UTC', summary: '0 running, 4 waiting',
      reading: { fresh: true, tank: 24, error: 'none' },
      tasks: [{ id: 1, name: 'Tank heating', priority: 5, state: 'waiting_clear', text: 'condition holds, but…', when: { kind: 'tank_temp', met: 'true' } }],
    } as unknown as Report
    render(<TaskReport report={old} />)
    fireEvent.click(screen.getByText(/show report/i))
    expect(screen.getByText(/made by the old task engine/i)).toBeInTheDocument()
  })
})
