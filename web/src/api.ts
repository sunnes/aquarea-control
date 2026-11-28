// The one place the app talks to the Go API. Every URL is relative to the
// base path the app was built for (import.meta.env.BASE_URL, e.g. /aquarea/),
// requests carry the session cookie, bodies are JSON (the server's CSRF guard
// requires Content-Type: application/json on every write), and a 401 from any
// call except login itself sends the owner back to the login page.

export type Mode = 'heat' | 'cool' | 'auto' | 'tank' | 'heat+tank' | 'cool+tank' | 'auto+tank'

export interface DeviceState {
  at: string
  power: boolean
  mode: string
  tankTemp: number
  tankSet: number | null
  valid: boolean
  tankAgeSeconds: number
  /** Heat pump error codes: register 20 (current) and 24 (last); null when not reported. */
  errorCode?: number | null
  lastErrorCode?: number | null
  /** Readings, null when the heat pump does not report them. */
  outdoorTemp?: number | null
  flowTemp?: number | null
  returnTemp?: number | null
  compressorHz?: number | null
  defrost?: boolean | null
  heatPowerW?: number | null
  coolPowerW?: number | null
  tankPowerW?: number | null
  /** Quiet mode (outdoor fan slower) and heater switch (backup heater allowed); null on firmware without them. */
  /** Current / last error named from the service manual's table ("H76 Indoor - …"); absent when none. */
  errorText?: string
  lastErrorText?: string
  /** Where to look for the current error (manual: primary location to verify). */
  errorCheck?: string
  quiet?: boolean | null
  heater?: boolean | null
}

export interface Alert {
  key: string
  message: string
  since: string
}

export interface StateResponse {
  state: DeviceState | null
  fresh: boolean
  unreachable: boolean
  tankSet: number | null
  alerts: Alert[]
  alertsUnavailable?: boolean
  /** Maintenance mode: whether tasks are paused, and until when. */
  maintenance?: Maintenance
}

export interface HistoryResponse {
  hours: number
  states: DeviceState[]
}

export interface Event {
  id: number
  at: string
  kind: string
  message: string
  data?: Record<string, unknown>
}

/** One condition (or block) explained by the engine: see automation.Part. */
export interface ReportPart {
  kind: string
  met: 'true' | 'false' | 'unknown'
  value?: string
  needs?: string
  gap?: string
  children?: ReportPart[]
}

export interface ReportTask {
  id: number
  name: string
  position: number
  enabled: boolean
  type: 'trigger' | 'start_stop'
  activeSince?: string
  runEnds?: string
  start: ReportPart
  /** Explained while the task is active. */
  stop?: ReportPart
  pending?: Record<string, StopValue>
}

/** One parameter of the merged desired state against the heat pump. */
export interface ReportParam {
  param: string
  want: string
  /** The task's name. */
  from: string
  /** From a stopped task's stop values. */
  stop: boolean
  actual?: string
  status: 'in_sync' | 'will_send' | 'held' | 'no_reading'
}

export interface Report {
  at: string
  /** The zone the server's texts use; times here are shown in it too. */
  timezone?: string
  reading: { at?: string; fresh: boolean; tank?: number; outdoor?: number; price?: number; error: string }
  desired: ReportParam[]
  heldUntil?: string
  waiting?: string
  tasks: ReportTask[]
  summary: string
}

export interface Command {
  id: number
  class: string
  kind: string
  key?: string
  value: string
  status: string
  result: string
  createdAt: string
  expiresAt: string
  /** "task:<id>" when a task sent it; absent for the owner's commands. */
  source?: string
}

export interface Setting {
  key: string
  reg: number
  min: number
  max: number
  value: number | null
  command: Command | null
}

export interface SettingsResponse {
  settings: Setting[]
  stale: boolean
  fetchedAt: string
  commandsAvailable: boolean
}

/** A condition (leaf) of a task's WHEN / UNTIL tree. */
export type Cond =
  | { kind: 'time_at'; time: string }
  | { kind: 'time_between'; from: string; to: string }
  | { kind: 'weekday'; days: number[] }
  | { kind: 'date'; date: string }
  /** Any of these days (1–31) of every month; a month without a listed day skips it. */
  | { kind: 'month_day'; days: number[] }
  | { kind: 'tank_temp' | 'outdoor_temp'; op: 'below' | 'above'; value: number }
  /** Price of the current 15-minute slot in c/kWh: consumer total (default) or bare exchange price. */
  | { kind: 'price'; op: 'at_most' | 'at_least'; value: number; basis?: 'total' | 'exchange' }
  /** The heat pump's last error (default; the dashboard's "Last error") or current error is this code. */
  /** Which error: last (register 24, stays after the fault is gone) or current (only while it is active). */
  | { kind: 'error'; code: string; which: 'last' | 'current' }

/** UNTIL that ends the task as soon as its WHEN no longer holds. */
export interface WhenEnds {
  kind: 'when_ends'
}

/** A task's UNTIL: a condition tree or "WHEN no longer holds". */
export type Until = TreeNode | WhenEnds

export const isWhenEnds = (u: Until | null | undefined): u is WhenEnds => !!u && !('children' in u) && u.kind === 'when_ends'
/** A task with no stop conditions and no run time: active while its conditions hold. */
export const isTrigger = (t: Pick<TaskInput, 'stop' | 'runMinutes'>) => t.stop === null && !t.runMinutes

/** A block: ALL (and), ANY (or), NOT (exactly one child). */
export interface Block {
  op: 'all' | 'any' | 'not'
  children: TreeNode[]
}

export type TreeNode = Block | Cond

export type TaskAction =
  | { kind: 'power'; on: boolean }
  | { kind: 'mode'; mode: string }
  | { kind: 'setting'; key: string; value: number }
  /** Reset the heat pump error, as the dashboard's Reset does (sent while the error is shown). */
  | { kind: 'reset_error' }

/** A value a stopped task left behind, and the time it stands for. */
export interface StopValue {
  value: string
  at: string
}

/**
 * A task as sent to the API. No stop conditions and no run time: a trigger,
 * active while its conditions hold. Otherwise a start/stop task.
 */
export interface TaskInput {
  name: string
  enabled: boolean
  when: TreeNode
  do: TaskAction[]
  /** Stop conditions, "start conditions no longer hold" (when_ends), or none. */
  stop: Until | null
  /** 0: none; otherwise 10–1440. */
  runMinutes: number
  /** Stop values: what the task sets when it stops (empty: the heat pump stays as it left it). */
  stopDo: TaskAction[]
}

export interface TaskState {
  activeSince: string | null
  pending: Record<string, StopValue> | null
}

export interface Task extends TaskInput {
  id: number
  /** 1 = top of the list = wins. */
  position: number
  state: TaskState
}

export interface TasksResponse {
  timezone: string
  tasks: Task[]
}

/** One enabled task on the dashboard: its activity and definition. */
export interface TaskStatusLine {
  id: number
  name: string
  active: boolean
  since?: string
  pending?: Record<string, string>
  when: TreeNode
  do: TaskAction[]
  stop: Until | null
  runMinutes: number
  stopDo: TaskAction[]
}

/** The dashboard's view: every enabled task, top of the list first. */
export interface TasksStatus {
  timezone: string
  tasks: TaskStatusLine[]
}

/** One price slot: start time and exchange price in EUR/MWh. */
export interface PriceSlot {
  t: string
  eurMwh: number
}

/** Consumer price rates: VAT on the exchange price, other parts in c/kWh with VAT. */
export interface PriceComponents {
  vatPercent: number
  network: number
  renewable: number
  supplySecurity: number
  excise: number
  margin: number
}

export interface PricesResponse {
  components?: PriceComponents
  /** The day's local midnights as instants: bars are placed between them. */
  from: string
  to: string
  day: string
  today: string
  timezone: string
  prevDay: string | null
  nextDay: string | null
  prices: PriceSlot[]
}

export interface DisplaySettings {
  showPrices: boolean
}

export interface Timeouts {
  engineMinutes: number
  manualMinutes: number
  configMinutes: number
}

export interface TaskSettings {
  /** The heat pump state is changed at most once per this many minutes (0–1440). */
  protectionMinutes: number
}

/** Hours maintenance mode can be started for. */
export const MAINTENANCE_HOURS = [1, 2, 3, 6, 12, 24] as const

export interface Maintenance {
  /** True while every task is paused. */
  active: boolean
  /** When a timed pause ends; null when off or with no end. */
  until: string | null
  /** On until the owner ends it. */
  indefinite?: boolean
}

export class ApiError extends Error {
  readonly status: number
  /** Seconds from a Retry-After header, when the server sent one. */
  readonly retryAfter: number | null

  constructor(status: number, message: string, retryAfter: number | null = null) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.retryAfter = retryAfter
  }
}

let onUnauthorized: () => void = () => {}

/** Sets what happens when an API call answers 401 (the app routes to login). */
export function setUnauthorizedHandler(fn: () => void): void {
  onUnauthorized = fn
}

/** The URL of an API path, below the base path the app was built for. */
export function apiUrl(path: string): string {
  let base = import.meta.env.BASE_URL || '/'
  if (!base.endsWith('/')) base += '/'
  return base + 'api/' + path.replace(/^\/+/, '')
}

interface RequestOptions {
  body?: unknown
  /** Login handles its own 401 (wrong password); don't route away. */
  noAuthRedirect?: boolean
}

async function request<T>(method: string, path: string, opts: RequestOptions = {}): Promise<T> {
  const init: RequestInit = {
    method,
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
  }
  if (method !== 'GET') {
    init.headers = { Accept: 'application/json', 'Content-Type': 'application/json' }
    init.body = JSON.stringify(opts.body ?? {})
  }
  let res: Response
  try {
    res = await fetch(apiUrl(path), init)
  } catch {
    throw new ApiError(0, 'The server cannot be reached.')
  }
  if (res.status === 401 && !opts.noAuthRedirect) {
    onUnauthorized()
  }
  if (!res.ok) {
    let message = res.statusText || `HTTP ${res.status}`
    try {
      const b = (await res.json()) as { error?: string }
      if (b && typeof b.error === 'string') message = b.error
    } catch {
      // not JSON; keep the status text
    }
    const ra = Number.parseInt(res.headers.get('Retry-After') ?? '', 10)
    throw new ApiError(res.status, message, Number.isFinite(ra) && ra >= 0 ? ra : null)
  }
  if (res.status === 204) return undefined as T
  const text = await res.text()
  return (text ? JSON.parse(text) : undefined) as T
}

export const login = (password: string) =>
  request<{ expiresAt: string }>('POST', 'login', { body: { password }, noAuthRedirect: true })
export const logout = () => request<void>('POST', 'logout', { noAuthRedirect: true })
export const getState = () => request<StateResponse>('GET', 'state')
export const getHistory = (hours = 24) => request<HistoryResponse>('GET', `history?hours=${encodeURIComponent(hours)}`)
export const getEvents = (limit = 100) =>
  request<{ events: Event[] }>('GET', `events?limit=${encodeURIComponent(limit)}`)
export const getCommands = (limit = 100) =>
  request<{ commands: Command[] }>('GET', `commands?limit=${encodeURIComponent(limit)}`)
export interface RangeOpts {
  from: Date
  to: Date
}
const rangeQuery = (r: RangeOpts) =>
  `from=${encodeURIComponent(r.from.toISOString())}&to=${encodeURIComponent(r.to.toISOString())}`
/** Every event in [from, to), newest first; truncated when the server cut the list at 2000. */
export const getEventsRange = (r: RangeOpts) =>
  request<{ events: Event[]; truncated?: boolean }>('GET', `events?${rangeQuery(r)}`)
/** Every command created in [from, to), newest first; truncated as for events. */
export const getCommandsRange = (r: RangeOpts) =>
  request<{ commands: Command[]; truncated?: boolean }>('GET', `commands?${rangeQuery(r)}`)
export const getCommand = (id: number) => request<Command>('GET', `commands/${encodeURIComponent(id)}`)
export const setPower = (on: boolean) => request<{ commandId: number }>('POST', 'power', { body: { on } })
export const setQuiet = (on: boolean) => request<{ commandId: number }>('POST', 'quiet', { body: { on } })
export const setHeater = (on: boolean) => request<{ commandId: number }>('POST', 'heater', { body: { on } })
export const setMode = (mode: Mode) => request<{ commandId: number }>('POST', 'mode', { body: { mode } })
export const clearAlerts = () => request<{ cleared: number }>('POST', 'alerts/clear', { body: {} })
export const resetError = () => request<{ commandId: number }>('POST', 'reset_error', { body: {} })
export const getSettings = () => request<SettingsResponse>('GET', 'settings')
export const setSetting = (key: string, value: number) =>
  request<{ commandId: number }>('POST', `settings/${encodeURIComponent(key)}`, { body: { value } })
/** A heat pump error from the service manual's table; raw 0: its number on the bus is not known yet. */
export interface HeatPumpError {
  code: string
  text: string
  raw: number
  check: string
}
export const getErrors = () => request<{ errors: HeatPumpError[] }>('GET', 'errors')
export const getTasks = () => request<TasksResponse>('GET', 'tasks')
export const getTasksStatus = () => request<TasksStatus>('GET', 'tasks/status')
export const createTask = (t: TaskInput) => request<Task>('POST', 'tasks', { body: t })
export const updateTask = (id: number, t: TaskInput) => request<Task>('PUT', `tasks/${encodeURIComponent(id)}`, { body: t })
export const deleteTask = (id: number) => request<void>('DELETE', `tasks/${encodeURIComponent(id)}`)
/** Stores the list order: every task id, top first. */
export const putTaskOrder = (ids: number[]) => request<void>('PUT', 'tasks/order', { body: { ids } })
export const getPrices = (day?: string) =>
  request<PricesResponse>('GET', day ? `prices?day=${encodeURIComponent(day)}` : 'prices')
export const getPriceComponents = () => request<PriceComponents>('GET', 'config/prices')
export const putPriceComponents = (c: PriceComponents) => request<PriceComponents>('PUT', 'config/prices', { body: c })
export const postTaskReport = () => request<Report>('POST', 'tasks/report', { body: {} })
export const refreshPrices = () => request<{ slots: number }>('POST', 'prices/refresh', { body: {} })

export type PriceFetchMode = 'auto' | 'interval' | 'times' | 'off'
/** Periods the interval schedule offers, in minutes. */
export const PRICE_INTERVALS = [15, 30, 60, 120, 180, 360, 720, 1440] as const
/** Most daily times the times schedule takes. */
export const MAX_PRICE_TIMES = 8

export interface PriceSchedule {
  mode: PriceFetchMode
  everyMinutes?: number
  /** "HH:MM" in the server's time zone. */
  times?: string[]
}

/** A price source plugin the server has registered. */
export interface PriceProvider {
  id: string
  name: string
  note: string
  defaultUrl: string
}

export interface PriceFetch {
  /** False when the server has price fetching off (PRICES_URL=off). */
  enabled: boolean
  schedule: PriceSchedule
  /** The chosen price source (a provider id) and all the server offers. */
  provider: string
  providers: PriceProvider[]
  /** The owner's price API URL; "" uses defaultUrl (the chosen provider's). */
  url: string
  defaultUrl: string
  timezone: string
  status: {
    lastAt: string | null
    lastOk: boolean
    lastError?: string
    lastSlots: number
    lastKind?: string
    /** Provider id the last fetch used. */
    lastSource?: string
    nextAt: string | null
  }
}

export const getPriceFetch = () => request<PriceFetch>('GET', 'config/price-fetch')
export const putPriceFetch = (b: { schedule: PriceSchedule; provider: string; url: string }) =>
  request<PriceFetch>('PUT', 'config/price-fetch', { body: b })
export const getDisplay = () => request<DisplaySettings>('GET', 'config/display')
export const putDisplay = (d: DisplaySettings) => request<DisplaySettings>('PUT', 'config/display', { body: d })
export const getTimeouts = () => request<Timeouts>('GET', 'config/timeouts')
export const putTimeouts = (t: Timeouts) => request<Timeouts>('PUT', 'config/timeouts', { body: t })
/** How often the heat pump is read through the proxy. */
export interface PollSettings {
  /** 1–300 seconds. */
  intervalSeconds: number
}
export const getPollSettings = () => request<PollSettings>('GET', 'config/poll')
export const putPollSettings = (p: PollSettings) => request<PollSettings>('PUT', 'config/poll', { body: p })
export const getTaskSettings = () => request<TaskSettings>('GET', 'config/tasks')
export const putTaskSettings = (t: TaskSettings) => request<TaskSettings>('PUT', 'config/tasks', { body: t })
export const getMaintenance = () => request<Maintenance>('GET', 'config/maintenance')
/** Pause the tasks for the given hours from now, or with no end (null). */
export const startMaintenance = (hours: number | null) =>
  request<Maintenance>('PUT', 'config/maintenance', { body: hours === null ? { indefinite: true } : { hours } })
export const endMaintenance = () => request<Maintenance>('DELETE', 'config/maintenance')
