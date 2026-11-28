import { describe, expect, it } from 'vitest'
import { monthDaysInput, monthDaysText, parseMonthDays, alertTitle, doText, commandTitle, errorLabel, eventText, formatKw, MODE_OPTIONS, modeLabel, formatCents, powerCircuits, settingLabel, settingUnit, tankUntilNote, shortRunNote, treeText, formatStamp } from './labels'

describe('labels', () => {
  it('offers the five modes of the service manual (no Auto on WH-SDC03/05)', () => {
    expect(MODE_OPTIONS.map(modeLabel)).toEqual(['Heat', 'Cool', 'Tank', 'Heat + Tank', 'Cool + Tank'])
  })

  it('still names an Auto mode the ESP reports', () => {
    expect(modeLabel('auto')).toBe('Auto')
    expect(modeLabel('auto+tank')).toBe('Auto + Tank')
  })

  it('names the settings as the control panel and service manual do, in °C', () => {
    expect(settingLabel('low_outdoor')).toBe('Low outdoor temp (OUT LO)')
    expect(settingLabel('high_outdoor')).toBe('High outdoor temp (OUT HI)')
    expect(settingLabel('flow_low')).toBe('Water outlet at OUT LO (H2O LO)')
    expect(settingLabel('flow_high')).toBe('Water outlet at OUT HI (H2O HI)')
    expect(settingLabel('heat_off_outdoor')).toBe('Heating off above outdoor temp')
    expect(settingLabel('backup_on')).toBe('Backup heater on below outdoor temp')
    expect(settingLabel('cool_set')).toBe('Cooling water set temp')
    expect(settingLabel('tank_set')).toBe('Tank set temp')
    for (const k of ['low_outdoor', 'high_outdoor', 'flow_low', 'flow_high', 'heat_off_outdoor', 'backup_on', 'cool_set', 'tank_set']) {
      expect(settingUnit(k)).toBe('°C')
    }
  })

  it('reads NOT, ANY and empty fields correctly in the tank note', () => {
    const tank = [{ kind: 'mode' as const, mode: 'tank' }, { kind: 'setting' as const, key: 'tank_set', value: 45 }]
    const above = (v: number) => ({ kind: 'tank_temp' as const, op: 'above' as const, value: v })
    const below = (v: number) => ({ kind: 'tank_temp' as const, op: 'below' as const, value: v })
    // not(tank ≥ 55) means tank < 55: holds at once, no note.
    expect(tankUntilNote(tank, { op: 'not', children: [above(55)] })).toBeNull()
    // not(tank < 60) means tank ≥ 60.
    expect(tankUntilNote(tank, { op: 'not', children: [below(60)] })).toMatch(/tank ≥ 60 °C/)
    // any ends at its easiest branch.
    expect(tankUntilNote(tank, { op: 'any', children: [above(44), above(55)] })).toBeNull()
    expect(tankUntilNote(tank, { op: 'any', children: [above(44), { kind: 'time_at' as const, time: '06:00' }] })).toBeNull()
    expect(tankUntilNote(tank, { op: 'all', children: [above(44), above(55)] })).toMatch(/tank ≥ 55 °C/)
    // a cleared field does not hide the note.
    expect(tankUntilNote(tank, { op: 'all', children: [above(60), above(NaN)] })).toMatch(/tank ≥ 60 °C/)
  })

  it('notes a tank UNTIL the heat pump cannot reach', () => {
    const until = (v: number) => ({ op: 'all' as const, children: [{ kind: 'tank_temp' as const, op: 'above' as const, value: v }] })
    const tank = [{ kind: 'mode' as const, mode: 'tank' }]
    expect(tankUntilNote(tank, until(50))).toBeNull()
    expect(tankUntilNote(tank, until(55))).toMatch(/51 °C/)
    expect(tankUntilNote([{ kind: 'mode' as const, mode: 'heat+tank' }], until(52))).toMatch(/booster/)
    expect(tankUntilNote([{ kind: 'mode' as const, mode: 'heat' }], until(55))).toBeNull()
    expect(tankUntilNote(tank, null)).toBeNull()
    const withSet = [...tank, { kind: 'setting' as const, key: 'tank_set', value: 45 }]
    expect(tankUntilNote(withSet, until(48))).toMatch(/Tank set temp 45 °C/)
  })

  it('formats power in kW and names the active circuits', () => {
    expect(formatKw(1236)).toBe('1.24 kW')
    expect(formatKw(0)).toBe('0.00 kW')
    expect(powerCircuits({ heatPowerW: 1200, coolPowerW: 0, tankPowerW: 400 })).toBe('heating + tank')
    expect(powerCircuits({ heatPowerW: 0, coolPowerW: 900, tankPowerW: null })).toBe('cooling')
    expect(powerCircuits({ heatPowerW: 0, coolPowerW: 0, tankPowerW: 0 })).toBe('')
  })

  it('names heat pump error codes', () => {
    expect(errorLabel(0)).toBe('none')
    expect(errorLabel(38)).toBe('H72 Tank sensor abnormal')
    expect(errorLabel(156)).toBe('H76 Indoor - control panel communication abnormality')
    expect(errorLabel(7)).toBe('code 7')
    expect(errorLabel(null)).toBe('unknown')
    expect(errorLabel(undefined)).toBe('unknown')
  })

  it('titles the reset_error command', () => {
    expect(commandTitle({ kind: 'reset_error', value: '' })).toBe('Reset error')
  })

  it('maps the fallback event kind to plain words', () => {
    const t = eventText({ kind: 'fallback', message: 'fallback: restore by power off' })
    expect(t.title).toMatch(/fell back/i)
    expect(t.detail).toBe('fallback: restore by power off')
  })

  it('maps the new alert keys and the restore_rejected event to plain words', () => {
    expect(alertTitle('tank_set_equals_high')).toMatch(/tank set temp equals/i)
    expect(alertTitle('snapshot_mode_unknown')).toMatch(/mode was unknown/i)
    expect(alertTitle('restore_rejected')).toMatch(/refused/i)
    const t = eventText({ kind: 'restore_rejected', message: 'restore write refused: bad mode' })
    expect(t.title).toMatch(/refused/i)
    expect(t.detail).toBe('restore write refused: bad mode')
  })
})

describe('task labels', () => {
  it('treeText', () => {
    expect(treeText({ kind: 'tank_temp', op: 'below', value: 40 })).toBe('tank < 40 °C')
    expect(
      treeText({
        op: 'all',
        children: [
          { kind: 'time_at', time: '06:00' },
          { op: 'any', children: [{ kind: 'outdoor_temp', op: 'below', value: -10 }, { kind: 'time_between', from: '22:00', to: '06:00' }] },
          { op: 'not', children: [{ kind: 'weekday', days: [0, 6] }] },
        ],
      }),
    ).toBe('at 06:00 and (outdoor < -10 °C or 22:00–06:00) and not Sat, Sun')
    expect(treeText({ kind: 'date', date: '2026-12-24' })).toBe('on 24 Dec 2026')
    expect(treeText({ kind: 'tank_temp', op: 'above', value: 50 })).toBe('tank ≥ 50 °C')
  })
  it('doText', () => {
    expect(doText([{ kind: 'mode', mode: 'heat+tank' }, { kind: 'power', on: true }, { kind: 'setting', key: 'tank_set', value: 50 }])).toBe(
      'Heat + Tank · power on · Tank set temp 50 °C',
    )
  })
  it('task events', () => {
    expect(eventText({ kind: 'task_active', message: 'x' }).title).toBe('Task active')
    expect(eventText({ kind: 'task_inactive', message: 'x' }).title).toBe('Task stopped')
    expect(eventText({ kind: 'state_batch', message: 'x' }).title).toBe('Tasks changed the heat pump')
    expect(eventText({ kind: 'poll_interval_changed', message: 'refresh interval changed', data: { old: 60, new: 5 } })).toEqual({
      title: 'Refresh interval changed: 60 s → 5 s',
      detail: null,
    })
  })
})

describe('price labels', () => {
  it('formatCents', () => {
    expect(formatCents(143.03)).toBe('14.30')
    expect(formatCents(-12)).toBe('-1.20')
  })
})

describe('task alert titles', () => {
  it('names the task alerts in plain words', () => {
    expect(alertTitle('db_unavailable')).toMatch(/tasks are paused/i)
    expect(alertTitle('task_write_failed')).toMatch(/not applied/i)
  })
})

describe('quiet and heater labels', () => {
  it('titles the switch commands and their History events', () => {
    expect(commandTitle({ kind: 'quiet', value: '1' })).toBe('Quiet on')
    expect(commandTitle({ kind: 'heater', value: '0' })).toBe('Heater off')
    expect(eventText({ kind: 'state_change', message: 'quiet off->on', data: { field: 'quiet', from: 'off', to: 'on' } }).title).toBe('Quiet mode turned on')
    expect(eventText({ kind: 'state_change', message: 'heater on->off', data: { field: 'heater', from: 'on', to: 'off' } }).title).toBe('Heater switch turned off')
  })
})

describe('price condition labels', () => {
  it('describes price conditions and the WHEN-ends UNTIL', () => {
    expect(treeText({ op: 'all', children: [{ kind: 'price', op: 'at_most', value: 5 }, { kind: 'time_between', from: '22:00', to: '07:00' }] })).toBe(
      'price ≤ 5 c/kWh and 22:00–07:00',
    )
    expect(treeText({ kind: 'price', op: 'at_least', value: 20.5, basis: 'exchange' })).toBe('exchange price ≥ 20.5 c/kWh')
    expect(treeText({ kind: 'when_ends' })).toBe('start conditions no longer hold')
  })
})

describe('error task labels', () => {
  it('describes the error condition, the reset action and the error History events', () => {
    expect(treeText({ kind: 'error', code: 'H76', which: 'last' })).toBe('last error H76')
    expect(treeText({ kind: 'error', code: 'H76', which: 'current' })).toBe('current error H76')
    expect(doText([{ kind: 'reset_error' }])).toBe('reset error')
    expect(eventText({ kind: 'error_appeared', message: 'H76 Indoor - control panel communication abnormality', data: { code: 'H76', raw: 156 } }).title).toBe(
      'Error appeared: H76 Indoor - control panel communication abnormality',
    )
    expect(eventText({ kind: 'error_cleared', message: 'H76 Indoor - control panel communication abnormality (after 3 min)', data: { code: 'H76' } }).title).toBe(
      'Error cleared: H76 Indoor - control panel communication abnormality (after 3 min)',
    )
  })
})


describe('shortRunNote', () => {
  const at = { kind: 'time_at', time: '06:15' } as const
  const between = { kind: 'time_between', from: '06:15', to: '07:00' } as const
  const ends = { kind: 'when_ends' } as const
  it('warns when WHEN needs an At time and the task runs as long as WHEN stays true', () => {
    expect(shortRunNote(at, ends, 45)).toMatch(/5 minutes.*45 min run time/)
    expect(shortRunNote({ op: 'all', children: [{ op: 'all', children: [at] }, between] }, ends, 45)).not.toBeNull()
    expect(shortRunNote({ op: 'any', children: [at, { ...at, time: '18:00' }] }, ends, 45)).not.toBeNull()
  })
  it('stays quiet otherwise', () => {
    expect(shortRunNote(at, null, 0)).toBeNull()
    expect(shortRunNote(at, { kind: 'tank_temp', op: 'above', value: 45 }, 45)).toBeNull()
    expect(shortRunNote(between, ends, 45)).toBeNull()
    expect(shortRunNote({ op: 'any', children: [at, between] }, ends, 45)).toBeNull()
    expect(shortRunNote({ op: 'not', children: [at] }, ends, 45)).toBeNull()
  })
})

describe('formatStamp', () => {
  it('is 24-hour, with weekday and date', () => {
    expect(formatStamp('2026-11-19T13:05:09Z', 'UTC')).toBe('Thu 19 Nov 13:05')
    expect(formatStamp('2026-11-19T00:07:00Z', 'UTC')).toBe('Thu 19 Nov 00:07')
    expect(formatStamp('2026-11-19T13:05:09Z', 'UTC', true)).toBe('Thu 19 Nov 2026 13:05:09')
  })
})

describe('eventText: task events name the task in the title', () => {
  it('active, inactive with the reason, and batches', () => {
    expect(eventText({ kind: 'task_active', message: 'task "Tank heating" active: conditions hold', data: { taskId: 1, reason: 'conditions' } })).toEqual({
      title: 'Tank heating active: conditions hold',
      detail: null,
    })
    const stopped = (reason: string) => eventText({ kind: 'task_inactive', message: `task "Tank heating" inactive: x`, data: { taskId: 1, reason } }).title
    expect(stopped('run_time')).toBe('Tank heating stopped: run time over')
    expect(stopped('stop')).toBe('Tank heating stopped: stop conditions met')
    expect(stopped('conditions_ended')).toBe('Tank heating stopped: conditions no longer hold')
    expect(stopped('disabled')).toBe('Tank heating stopped: switched off')
    expect(eventText({ kind: 'state_batch', message: 'sent power 1 (Tank heating), mode tank (Tank heating)' })).toEqual({
      title: 'Tasks changed the heat pump: power on, Tank',
      detail: 'sent power 1 (Tank heating), mode tank (Tank heating)',
    })
  })
})


describe('days of month', () => {
  it('parses days and ranges, and formats them back', () => {
    expect(parseMonthDays('10')).toEqual([10])
    expect(parseMonthDays(' 4-6, 10 ,4 ')).toEqual([4, 5, 6, 10])
    expect(parseMonthDays('1-31')).toHaveLength(31)
    for (const bad of ['', '0', '32', '4-40', '6-4', '4-', 'x', '1.5', '4,,5']) expect(parseMonthDays(bad)).toBeNull()
    expect(monthDaysInput([4, 5, 6, 10])).toBe('4-6, 10')
    expect(monthDaysText([10])).toBe('day 10')
    expect(monthDaysText([4, 5, 6, 10])).toBe('days 4–6, 10')
  })
})
