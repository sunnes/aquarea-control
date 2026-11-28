import { isWhenEnds, type Cond, type TaskAction, type TreeNode, type Until } from './api'

// Plain-language text for the values the backend reports.

// The heat pump's own mode names, written as the service manual writes them.
const MODES: Record<string, string> = {
  heat: 'Heat',
  cool: 'Cool',
  auto: 'Auto',
  tank: 'Tank',
  'heat+tank': 'Heat + Tank',
  'cool+tank': 'Cool + Tank',
  'auto+tank': 'Auto + Tank',
}

/**
 * The modes offered for selection. The ESP knows seven, but WH-SDC03/05 has no
 * Auto mode (service manual PAPAMY1209153CE), so Auto is only ever displayed.
 */
export const MODE_OPTIONS = ['heat', 'cool', 'tank', 'heat+tank', 'cool+tank'] as const

/** True for any of the seven modes the ESP can report. */
export function isEspMode(mode: string): boolean {
  return Object.prototype.hasOwnProperty.call(MODES, mode)
}

export function modeLabel(mode: string): string {
  return MODES[mode] ?? (mode ? mode : 'Unknown')
}

const PHASES: Record<string, { title: string; detail: string }> = {
  idle: { title: 'Idle', detail: 'Waiting for the tank to drop below LOW.' },
  charging: { title: 'Heating the tank', detail: 'The rule switched the heat pump to heat the tank up to HIGH.' },
  observing: {
    title: "Watching the owner's tank heating",
    detail: 'The heat pump is already heating the tank; the rule only keeps an eye on it.',
  },
  pending_restore: {
    title: 'Restoring the heat pump',
    detail: 'Tank heating is over; putting power and mode back as they were.',
  },
}

export function phaseLabel(phase: string): { title: string; detail: string } {
  return PHASES[phase] ?? { title: humanise(phase) || 'Unknown', detail: '' }
}

const ALERTS: Record<string, string> = {
  stale_reading: 'No fresh tank reading',
  tank_cold_rule_disabled: 'Tank is cold and the tank rule is off',
  max_cycle_reached: 'Tank heating hit the time limit',
  tank_set_below_high: "Tank set temp is below the rule's HIGH",
  tank_set_equals_high: "Tank set temp equals the rule's HIGH, so tank heating ends when the tank reaches HIGH",
  snapshot_mode_unknown: 'The heat pump mode was unknown when tank heating started; set the mode after the tank is heated',
  restore_rejected: 'The heat pump refused to be put back after tank heating; check power and mode',
  restore_pending: 'Restoring the heat pump after tank heating',
  db_unavailable: 'Database unavailable, tasks are paused',
  task_write_failed: 'A task command was not applied',
}

export function alertTitle(key: string): string {
  return ALERTS[key] ?? (humanise(key) || 'Alert')
}

// Fixed backend messages that say nothing beyond the alert title.
const REDUNDANT_ALERT_MESSAGES: Record<string, string> = {
  stale_reading: 'no fresh plausible tank reading',
  restore_pending: 'tank cycle ended; restoring the heat pump state',
}

const norm = (t: string) => t.toLowerCase().replace(/[^a-z0-9]+/g, ' ').trim()

/** The alert's server message, or null when it only repeats the title. */
export function alertDetail(key: string, message: string): string | null {
  const m = norm(message)
  if (!m || m === norm(alertTitle(key))) return null
  if (REDUNDANT_ALERT_MESSAGES[key] && norm(REDUNDANT_ALERT_MESSAGES[key]) === m) return null
  return message
}

export function humanise(key: string): string {
  const s = key.replace(/[_-]+/g, ' ').trim()
  return s ? s[0].toUpperCase() + s.slice(1) : ''
}

/** A compact duration: "12 s", "5 min", "2 h", "2 h 5 min", "3 d". */
export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.round(seconds))
  if (s < 60) return `${s} s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 48) return m % 60 ? `${h} h ${m % 60} min` : `${h} h`
  return `${Math.floor(h / 24)} d`
}

/** Seconds since the tank value was measured: poll age plus the ESP's own age. */
export function readingAgeSeconds(at: string, tankAgeSeconds: number, now: number): number {
  const t = Date.parse(at)
  if (Number.isNaN(t)) return Number.POSITIVE_INFINITY
  return (now - t) / 1000 + Math.max(0, tankAgeSeconds)
}

export function formatTemp(v: number): string {
  return v.toFixed(1)
}

/** Minutes as days, hours and minutes: "7 d", "1 h 30 min", "45 min". */
export function formatMinutes(total: number): string {
  if (!Number.isFinite(total) || total < 0) return ''
  const d = Math.floor(total / 1440)
  const h = Math.floor((total % 1440) / 60)
  const m = Math.round(total % 60)
  const parts = []
  if (d) parts.push(`${d} d`)
  if (h) parts.push(`${h} h`)
  if (m || parts.length === 0) parts.push(`${m} min`)
  return parts.join(' ')
}

// Control panel names (service manual PAPAMY1209153CE, installer settings).
const SETTINGS: Record<string, string> = {
  low_outdoor: 'Low outdoor temp (OUT LO)',
  high_outdoor: 'High outdoor temp (OUT HI)',
  flow_low: 'Water outlet at OUT LO (H2O LO)',
  flow_high: 'Water outlet at OUT HI (H2O HI)',
  heat_off_outdoor: 'Heating off above outdoor temp',
  backup_on: 'Backup heater on below outdoor temp',
  cool_set: 'Cooling water set temp',
  tank_set: 'Tank set temp',
}

const SETTING_UNITS: Record<string, string> = Object.fromEntries(Object.keys(SETTINGS).map((k) => [k, '°C']))

/** The heat pump heats the tank to its set temperature or 51 °C, whichever is lower. */
export const TANK_HEAT_PUMP_MAX = 51

/**
 * The tank temperature the tree needs before it can hold (tank ≥ result), or
 * null when it can hold without the tank getting warmer. NOT flips above and
 * below (and ALL/ANY, De Morgan); ALL needs its highest, ANY its lowest.
 */
function tankNeeded(n: TreeNode, neg = false): number | null {
  if ('children' in n) {
    if (n.op === 'not') return n.children.length === 1 ? tankNeeded(n.children[0], !neg) : null
    const vals = n.children.map((c) => tankNeeded(c, neg))
    const isAll = (n.op === 'all') !== neg
    if (isAll) {
      const known = vals.filter((v): v is number => v !== null)
      return known.length ? Math.max(...known) : null
    }
    return vals.some((v) => v === null) ? null : Math.min(...(vals as number[]))
  }
  if (n.kind !== 'tank_temp' || !Number.isFinite(n.value)) return null
  return (n.op === 'above') !== neg ? n.value : null
}

/**
 * A note when a tank task's stop conditions ask for a tank temperature the heat pump will
 * not reach by itself, or above the Tank set temp the task itself sets.
 */
export function tankUntilNote(actions: TaskAction[], until: Until | null): string | null {
  if (!until || isWhenEnds(until)) return null
  const heatsTank = actions.some((a) => a.kind === 'mode' && a.mode.includes('tank'))
  if (!heatsTank) return null
  const v = tankNeeded(until)
  if (v === null) return null
  const set = actions.find((a) => a.kind === 'setting' && a.key === 'tank_set')
  if (set && set.kind === 'setting' && v > set.value) {
    return `The tank stops heating at Tank set temp ${set.value} °C, so tank ≥ ${v} °C may never hold; only the run time will stop the task.`
  }
  if (v > TANK_HEAT_PUMP_MAX) {
    return `The heat pump heats the tank to at most ${TANK_HEAT_PUMP_MAX} °C; reaching ${v} °C needs the tank booster heater and Tank set temp ≥ ${v} °C.`
  }
  return null
}

/**
 * How long an "At time" condition stays true (the server's AtWindow): a short
 * window so a restart at that minute does not lose the run.
 */
export const AT_TIME_WINDOW_MIN = 5

/** True when WHEN can only hold inside an "At time" window. */
function needsTimeAt(n: TreeNode): boolean {
  if ('children' in n) {
    if (n.op === 'all') return n.children.some(needsTimeAt)
    if (n.op === 'any') return n.children.length > 0 && n.children.every(needsTimeAt)
    return false // NOT
  }
  return n.kind === 'time_at'
}

/**
 * A warning when "start conditions no longer hold" stops the task within minutes
 * because the start conditions depend on an "At time" condition; null otherwise.
 */
export function shortRunNote(when: TreeNode, stop: Until | null, runMinutes: number): string | null {
  if (!stop || !isWhenEnds(stop) || !needsTimeAt(when)) return null
  const run = Number.isFinite(runMinutes) && runMinutes > AT_TIME_WINDOW_MIN ? ` The ${runMinutes} min run time is never reached.` : ''
  return (
    `"At time" is only true for ${AT_TIME_WINDOW_MIN} minutes after that time, so "start conditions no longer hold" stops this task after ${AT_TIME_WINDOW_MIN} minutes.` +
    run +
    ' To run longer, use "Between times" in the start conditions, or stop on a goal (for example a tank temperature) with a run time as the cap.'
  )
}

/** The unit of a setting's value, or "" when it has none. */
export function settingUnit(key: string): string {
  return SETTING_UNITS[key] ?? ''
}

export function settingLabel(key: string): string {
  return SETTINGS[key] ?? humanise(key)
}

/** The value a command carries, in words: "on", "Tank", "52". */
export function commandValue(kind: string, value: string): string {
  if (kind === 'power') return value === '1' ? 'on' : 'off'
  if (kind === 'mode') return modeLabel(value)
  return value
}

/** How many tasks get a price line: one categorical color each, fixed order. */
export const MAX_PRICE_LINES = 6

/** One price condition of an enabled task, for the price chart. */
export interface PriceThreshold {
  taskId: number
  task: string
  /** 1..MAX_PRICE_LINES: the task's color, in list order of the tasks with price conditions. */
  slot: number
  /** when (trigger), start when, or stop when. */
  role: 'when' | 'start when' | 'stop when'
  op: 'at_most' | 'at_least'
  value: number
  basis: 'total' | 'exchange'
}

function priceConds(n: TreeNode | Until | null, out: Array<Extract<Cond, { kind: 'price' }>>) {
  if (!n) return
  if ('children' in n) {
    n.children.forEach((c) => priceConds(c, out))
    return
  }
  if (n.kind === 'price') out.push(n)
}

/** The price conditions of the enabled tasks, in list order; at most MAX_PRICE_LINES tasks get a color. */
export function priceThresholds(
  tasks: Array<{ id: number; name: string; enabled: boolean; when: TreeNode; stop: Until | null; runMinutes: number }>,
): PriceThreshold[] {
  const out: PriceThreshold[] = []
  let slot = 0
  for (const t of tasks) {
    if (!t.enabled) continue
    const trigger = t.stop === null && !t.runMinutes
    const start: Array<Extract<Cond, { kind: 'price' }>> = []
    const stop: Array<Extract<Cond, { kind: 'price' }>> = []
    priceConds(t.when, start)
    if (t.stop && !isWhenEnds(t.stop)) priceConds(t.stop, stop)
    if (start.length + stop.length === 0) continue
    slot++
    if (slot > MAX_PRICE_LINES) break
    const add = (c: Extract<Cond, { kind: 'price' }>, role: PriceThreshold['role']) =>
      out.push({ taskId: t.id, task: t.name, slot, role, op: c.op, value: c.value, basis: c.basis ?? 'total' })
    start.forEach((c) => add(c, trigger ? 'when' : 'start when'))
    stop.forEach((c) => add(c, 'stop when'))
  }
  return out
}

/** "4-6, 10" → [4, 5, 6, 10]; null unless every part is a day 1–31 or a range a-b with a ≤ b. */
export function parseMonthDays(text: string): number[] | null {
  const parts = text.split(',').map((p) => p.trim())
  if (parts.length === 0 || parts.some((p) => p === '')) return null
  const days = new Set<number>()
  for (const p of parts) {
    const m = /^(\d{1,2})(?:\s*-\s*(\d{1,2}))?$/.exec(p)
    if (!m) return null
    const a = Number(m[1])
    const b = m[2] === undefined ? a : Number(m[2])
    if (a < 1 || b > 31 || a > b) return null
    for (let d = a; d <= b; d++) days.add(d)
  }
  return [...days].sort((x, y) => x - y)
}

/** Runs of consecutive days: [4,5,6,10] → [[4,6],[10,10]]. */
function dayRuns(days: number[]): Array<[number, number]> {
  const out: Array<[number, number]> = []
  for (const d of [...days].sort((x, y) => x - y)) {
    const last = out[out.length - 1]
    if (last && d === last[1] + 1) last[1] = d
    else if (!last || d > last[1]) out.push([d, d])
  }
  return out
}

/** The days as the editor writes them: "4-6, 10". */
export function monthDaysInput(days: number[]): string {
  return dayRuns(days).map(([a, b]) => (a === b ? `${a}` : `${a}-${b}`)).join(', ')
}

/** The days in words: "day 10", "days 4–6, 10". */
export function monthDaysText(days: number[]): string {
  const runs = dayRuns(days)
  const text = runs.map(([a, b]) => (a === b ? `${a}` : `${a}–${b}`)).join(', ')
  return days.length === 1 ? `day ${text}` : `days ${text}`
}

/** A start/stop task's stop in words: "tank ≥ 44 °C or after 1 h · then Heat · power off". */
export function stopLineText(t: { stop: Until | null; runMinutes: number; stopDo: TaskAction[] }): string {
  const when = [t.stop ? treeText(t.stop) : null, t.runMinutes ? `after ${formatMinutes(t.runMinutes)}` : null].filter(Boolean).join(' or ')
  const then = t.stopDo.length ? doText(t.stopDo) : 'nothing (the heat pump stays as the task left it)'
  return `${when} · then ${then}`
}

/** A task parameter and value in words: "power off", "Tank", "Tank set temp 45". */
export function paramText(param: string, value: string): string {
  if (param === 'power') return `power ${commandValue('power', value)}`
  if (param === 'mode') return commandValue('mode', value)
  if (param === 'reset_error') return 'reset error'
  return `${settingLabel(param.replace(/^setting:/, ''))} ${value}`
}

/** Heat pump error code as the panel names it (firmware protocol.cpp). */
export function errorLabel(code: number | null | undefined): string {
  if (code == null) return 'unknown'
  if (code === 0) return 'none'
  if (code === 38) return 'H72 Tank sensor abnormal'
  if (code === 156) return 'H76 Indoor - control panel communication abnormality'
  return `code ${code}`
}

export function commandTitle(c: { kind: string; key?: string; value: string }): string {
  if (c.kind === 'reset_error') return 'Reset error'
  if (c.kind === 'power') return `Power ${commandValue('power', c.value)}`
  if (c.kind === 'quiet') return `Quiet ${commandValue('power', c.value)}`
  if (c.kind === 'heater') return `Heater ${commandValue('power', c.value)}`
  if (c.kind === 'mode') return `Mode: ${modeLabel(c.value)}`
  if (c.kind === 'setting') return `${settingLabel(c.key ?? '')} = ${c.value}`
  return `${humanise(c.kind)} ${c.value}`
}

export const STATUS_LABELS: Record<string, string> = {
  pending: 'Pending',
  applied: 'Applied',
  failed: 'Failed',
  expired: 'Expired',
  superseded: 'Overridden',
}

export function statusLabel(status: string): string {
  return STATUS_LABELS[status] ?? humanise(status)
}

const CYCLE_END: Record<string, string> = {
  high_reached: 'Tank heating finished: HIGH reached',
  max_cycle: 'Tank heating stopped: time limit reached',
  disabled: 'Tank heating stopped: the rule was turned off',
  unreachable: 'Tank heating stopped: the heat pump was unreachable',
}

const EVENTS: Record<string, string> = {
  cycle_start: 'Tank heating started (tank below LOW)',
  restored: 'Heat pump put back as it was',
  hand_change: 'The heat pump was changed by hand; the rule stepped back',
  hand_change_manual: 'A command from this app took over; the rule stepped back',
  start_retry: 'Retrying to start tank heating',
  restore_retry: 'Retrying to put the heat pump back',
  esp_unreachable: 'Heat pump connection (ESP) lost',
  esp_reachable: 'Heat pump connection (ESP) back',
  rule_config_changed: 'Tank rule settings changed',
  timeouts_changed: 'Command lifetimes changed',
  task_settings_changed: 'Task settings changed',
  price_fetch_changed: 'Price fetch schedule or source changed',
  observing_start: "The owner's tank heating noticed; the rule is watching",
  observing_end: "The owner's tank heating ended",
  clock_skew: 'The clock went backwards; tank heating ended to be safe',
  unknown_phase: 'Unknown rule state found; reset to idle',
  fallback: 'The tank rule fell back to a safe action',
  restore_rejected: 'The heat pump refused to be put back; the rule stopped trying',
  alerts_cleared: 'Alerts cleared by the owner',
  maintenance_started: 'Maintenance mode started: tasks paused',
  maintenance_ended: 'Maintenance mode ended: tasks run again',
  task_active: 'Task active',
  task_inactive: 'Task stopped',
  state_batch: 'Tasks changed the heat pump',
  task_report: 'Task report',
  task_write: 'Task sent a command',
  task_missed: 'Scheduled task missed: the app was not running at that time',
  task_interrupted_rule: 'A scheduled task stopped tank heating',
}

/** Weekday short names, index = 0 Sunday … 6 Saturday. */
export const WEEKDAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']
/** Monday-first display order. */
export const WEEK_ORDER = [1, 2, 3, 4, 5, 6, 0]
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

/** Weekdays in words: [1..5] → "Mon–Fri", [0, 6] → "Sat, Sun"; runs of 3+ use a dash. */
export function daysText(days: number[]): string {
  const set = new Set(days)
  if (set.size === 7) return 'Every day'
  const order = WEEK_ORDER.filter((d) => set.has(d))
  const parts: string[] = []
  let i = 0
  while (i < order.length) {
    let j = i
    while (j + 1 < order.length && WEEK_ORDER.indexOf(order[j + 1]) === WEEK_ORDER.indexOf(order[j]) + 1) j++
    if (j - i >= 2) parts.push(`${WEEKDAYS[order[i]]}–${WEEKDAYS[order[j]]}`)
    else for (let k = i; k <= j; k++) parts.push(WEEKDAYS[order[k]])
    i = j + 1
  }
  return parts.join(', ')
}

function dateText(date: string): string {
  const [y, m, d] = date.split('-').map(Number)
  return y && m && d ? `${d} ${MONTHS[m - 1]} ${y}` : date
}

/** One condition in words: "tank < 40 °C", "22:00–06:00", "Mon–Fri". */
export function condText(c: Cond): string {
  switch (c.kind) {
    case 'time_at':
      return `at ${c.time}`
    case 'time_between':
      return `${c.from}–${c.to}`
    case 'weekday':
      return daysText(c.days)
    case 'date':
      return `on ${dateText(c.date)}`
    case 'month_day':
      return `on ${monthDaysText(c.days)} of the month`
    case 'tank_temp':
    case 'outdoor_temp':
      return `${c.kind === 'tank_temp' ? 'tank' : 'outdoor'} ${c.op === 'below' ? '<' : '≥'} ${c.value} °C`
    case 'error':
      return `${c.which} error ${c.code}`
    case 'price':
      return `${c.basis === 'exchange' ? 'exchange price' : 'price'} ${c.op === 'at_most' ? '≤' : '≥'} ${c.value} c/kWh`
  }
  return 'unknown condition'
}

/** A WHEN / UNTIL tree in words; inner blocks in parentheses. */
export function treeText(n: Until, inner = false): string {
  if (isWhenEnds(n)) return 'start conditions no longer hold'
  if (!('children' in n)) return condText(n)
  if (n.op === 'not') {
    const c = n.children[0]
    return c ? `not ${'children' in c ? `(${treeText(c, true)})` : treeText(c, true)}` : 'not (nothing)'
  }
  const parts = n.children.map((c) => treeText(c, true))
  const text = parts.join(n.op === 'all' ? ' and ' : ' or ') || 'nothing yet'
  return inner && parts.length > 1 ? `(${text})` : text
}

/** "Tank · power on · Tank set temp 50 °C". */
export function doText(as: TaskAction[]): string {
  return as
    .map((a) => {
      if (a.kind === 'power') return a.on ? 'power on' : 'power off'
      if (a.kind === 'mode') return modeLabel(a.mode)
      if (a.kind === 'reset_error') return 'reset error'
      const unit = settingUnit(a.key)
      return `${settingLabel(a.key)} ${a.value}${unit ? ` ${unit}` : ''}`
    })
    .join(' · ')
}

/** EUR/MWh as cents per kWh with two decimals: 143.03 → "14.30". */
export function formatCents(eurMwh: number): string {
  return (eurMwh / 10).toFixed(2)
}

/** "06:00" in the given IANA zone (24 h). */
export function formatClock(iso: string | number, timeZone: string): string {
  const d = new Date(iso)
  try {
    const parts = new Intl.DateTimeFormat('en-GB', { timeZone, hour: '2-digit', minute: '2-digit', hour12: false }).formatToParts(d)
    const get = (t: string) => parts.find((p) => p.type === t)?.value ?? ''
    return `${get('hour')}:${get('minute')}`
  } catch {
    return d.toISOString().slice(11, 16)
  }
}

/**
 * A log time, always 24-hour: "Thu 19 Nov 13:05", or with full=true
 * "Thu 19 Nov 2026 13:05:09". Without a zone, the browser's own.
 */
export function formatStamp(iso: string, timeZone?: string, full = false): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  let parts: Intl.DateTimeFormatPart[]
  try {
    parts = new Intl.DateTimeFormat('en-GB', {
      timeZone, weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
      ...(full ? { year: 'numeric', second: '2-digit' } : {}),
    }).formatToParts(d)
  } catch {
    return d.toISOString()
  }
  const get = (t: string) => parts.find((p) => p.type === t)?.value ?? ''
  const date = `${get('weekday')} ${get('day')} ${get('month')}${full ? ` ${get('year')}` : ''}`
  return `${date} ${get('hour')}:${get('minute')}${full ? `:${get('second')}` : ''}`
}

/** "Wed 18 Nov 06:00" in the given IANA zone. */
export function formatNextRun(iso: string, timeZone: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  let parts: Intl.DateTimeFormatPart[]
  try {
    parts = new Intl.DateTimeFormat('en-GB', {
      timeZone, weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hour12: false,
    }).formatToParts(d)
  } catch {
    return d.toISOString()
  }
  const get = (t: string) => parts.find((p) => p.type === t)?.value ?? ''
  return `${get('weekday')} ${get('day')} ${get('month')} ${get('hour')}:${get('minute')}`
}

export interface EventLike {
  kind: string
  message: string
  data?: Record<string, unknown>
}

/** An event in plain words, plus the raw detail worth showing (or null). */
export function eventText(e: EventLike): { title: string; detail: string | null } {
  const [kindPart, reasonPart] = e.kind.split(':', 2)
  const reason = String(e.data?.reason ?? reasonPart ?? (e.message.startsWith(kindPart + ':') ? e.message.slice(kindPart.length + 1) : ''))
  const named = kindPart.startsWith('task_') ? taskEventText(kindPart, reason, e.message) : null
  if (named) return named
  switch (kindPart) {
    case 'task_report':
      return { title: e.message || EVENTS.task_report, detail: null }
    case 'cycle_end':
      return { title: CYCLE_END[reason] ?? `Tank heating ended${reason ? ` (${humanise(reason)})` : ''}`, detail: null }
    case 'observing_end':
      return { title: reason === 'disabled' ? "The rule was turned off while watching the owner's tank heating" : EVENTS.observing_end, detail: null }
    case 'error_appeared':
      return { title: `Error appeared: ${e.message}`, detail: null }
    case 'error_cleared':
      return { title: `Error cleared: ${e.message}`, detail: null }
    case 'state_change': {
      const field = e.data?.field
      const from = String(e.data?.from ?? '')
      const to = String(e.data?.to ?? '')
      if (field === 'power') return { title: `Heat pump turned ${to === 'on' || to === 'true' ? 'on' : to === 'off' || to === 'false' ? 'off' : to}`, detail: null }
      if (field === 'mode') return { title: `Mode changed from ${modeLabel(from)} to ${modeLabel(to)}`, detail: null }
      if (field === 'quiet') return { title: `Quiet mode turned ${to}`, detail: null }
      if (field === 'heater') return { title: `Heater switch turned ${to}`, detail: null }
      return { title: 'Heat pump state changed', detail: e.message || null }
    }
    case 'state_batch':
      return { title: batchTitle(e), detail: e.message || null }
    case 'poll_interval_changed': {
      const from = e.data?.old
      const to = e.data?.new
      return { title: from != null && to != null ? `Refresh interval changed: ${from} s → ${to} s` : 'Refresh interval changed', detail: null }
    }
    case 'task_write':
      return { title: EVENTS.task_write, detail: e.message || null }
    case 'engine_write':
      return { title: 'The tank rule sent a command', detail: e.message || null }
    case 'esp_unreachable':
      return { title: EVENTS.esp_unreachable, detail: e.message || null }
    case 'fallback':
      return { title: EVENTS.fallback, detail: e.message || null }
  }
  const known = EVENTS[kindPart]
  if (known) {
    const generic = !e.message || norm(e.message) === norm(e.kind) || norm(e.message) === norm(kindPart)
    return { title: known, detail: generic || ['rule_config_changed', 'timeouts_changed', 'task_settings_changed', 'price_fetch_changed', 'esp_reachable', 'hand_change_manual'].includes(kindPart) ? null : e.message }
  }
  return { title: humanise(kindPart) || 'Event', detail: e.message && norm(e.message) !== norm(e.kind) ? e.message : null }
}

const STOP_REASON: Record<string, string> = {
  conditions: 'conditions hold',
  conditions_ended: 'conditions no longer hold',
  stop: 'stop conditions met',
  run_time: 'run time over',
  disabled: 'switched off',
}

/** "Tasks changed the heat pump: power on, Tank" from a state_batch event's writes. */
function batchTitle(e: EventLike): string {
  const ws = Array.isArray(e.data?.writes) ? (e.data!.writes as Array<{ param?: string; value?: string }>) : null
  if (ws && ws.length) return `${EVENTS.state_batch}: ${ws.map((w) => paramText(String(w.param), String(w.value))).join(', ')}`
  const m = /^sent (.*)$/.exec(e.message)
  if (!m) return EVENTS.state_batch
  const parts = m[1].split(/,\s*/).map((p) => {
    const x = /^(\S+) (\S*)/.exec(p.replace(/\s*\([^)]*\)$/, ''))
    if (!x) return p
    const param = ['power', 'mode', 'reset'].includes(x[1]) ? (x[1] === 'reset' ? 'reset_error' : x[1]) : `setting:${x[1]}`
    return paramText(param, x[2])
  })
  return `${EVENTS.state_batch}: ${parts.join(', ')}`
}

/**
 * A task event whose message names the task ('task "Night" started') gets the
 * name in its title; the rest of the message stays as detail only when it adds
 * something. Null when the message names no task.
 */
function taskEventText(kind: string, reason: string, message: string): { title: string; detail: string | null } | null {
  const m = /^task "((?:[^"\\]|\\.)+)"(?::\s*|\s+)(.*)$/.exec(message)
  if (!m) return null
  const name = m[1].replace(/\\(.)/g, '$1')
  const rest = m[2].trim()
  switch (kind) {
    case 'task_active':
      return { title: `${name} active: ${STOP_REASON[reason] ?? (humanise(reason) || 'conditions hold')}`, detail: null }
    case 'task_inactive':
      return { title: `${name} stopped: ${STOP_REASON[reason] ?? (humanise(reason) || 'done')}`, detail: null }
  }
  const known = EVENTS[kind]
  return known ? { title: `${known}: ${name}`, detail: rest || null } : null
}

/** Watts as kilowatts with two decimals: 1236 → "1.24 kW". */
export function formatKw(w: number): string {
  return `${(w / 1000).toFixed(2)} kW`
}

/** The circuits drawing power, in words: "heating + tank"; "" when none. */
export function powerCircuits(s: { heatPowerW?: number | null; coolPowerW?: number | null; tankPowerW?: number | null }): string {
  const on: string[] = []
  if (s.heatPowerW) on.push('heating')
  if (s.coolPowerW) on.push('cooling')
  if (s.tankPowerW) on.push('tank')
  return on.join(' + ')
}
