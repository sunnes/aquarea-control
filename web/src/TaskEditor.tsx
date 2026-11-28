import { useEffect, useId, useState, type FormEvent } from 'react'
import { ApiError, getErrors, isTrigger, isWhenEnds, type Block, type Cond, type HeatPumpError, type Setting, type Task, type TaskAction, type TaskInput, type TreeNode } from './api'
import { MODE_OPTIONS, modeLabel, monthDaysInput, parseMonthDays, settingLabel, settingUnit, shortRunNote, tankUntilNote, WEEK_ORDER, WEEKDAYS } from './labels'

/** Blocks may nest 3 deep (the server's limit). */
const MAX_BLOCK_DEPTH = 3

const COND_LABELS: Record<Cond['kind'], string> = {
  time_at: 'At time',
  time_between: 'Between times',
  weekday: 'Days',
  date: 'Date',
  month_day: 'Days of month',
  tank_temp: 'Tank temperature',
  outdoor_temp: 'Outdoor temperature',
  price: 'Price',
  error: 'Heat pump error',
}

// The service manual's error list, loaded once for every error condition.
let errorList: Promise<HeatPumpError[]> | null = null
function useErrorList(): HeatPumpError[] | null {
  const [list, setList] = useState<HeatPumpError[] | null>(null)
  useEffect(() => {
    let alive = true
    errorList ??= getErrors().then(
      (r) => r.errors,
      () => {
        errorList = null // try again next time
        return []
      },
    )
    errorList.then((l) => alive && setList(l))
    return () => {
      alive = false
    }
  }, [])
  return list
}

function defaultCond(kind: Cond['kind']): Cond {
  switch (kind) {
    case 'time_at':
      return { kind, time: '06:00' }
    case 'time_between':
      return { kind, from: '22:00', to: '06:00' }
    case 'weekday':
      return { kind, days: [] }
    case 'date':
      return { kind, date: new Date().toISOString().slice(0, 10) }
    case 'month_day':
      return { kind, days: [1] }
    case 'tank_temp':
      return { kind, op: 'below', value: 40 }
    case 'outdoor_temp':
      return { kind, op: 'below', value: 0 }
    case 'price':
      return { kind, op: 'at_most', value: 10 }
    case 'error':
      return { kind, code: 'H76', which: 'current' }
  }
}

const isBlock = (n: TreeNode): n is Block => 'children' in n

/** The editor's starting points for a new task. */
export const TEMPLATES: Array<{ key: string; label: string; task: TaskInput }> = [
  {
    key: 'time',
    label: 'At a time',
    task: { name: '', enabled: true, when: { op: 'all', children: [{ kind: 'time_at', time: '06:00' }] }, do: [{ kind: 'power', on: true }], stop: null, runMinutes: 0, stopDo: [] },
  },
  {
    key: 'condition',
    label: 'Run until a goal',
    task: {
      name: '', enabled: true,
      when: { op: 'all', children: [{ kind: 'tank_temp', op: 'below', value: 40 }] },
      do: [{ kind: 'mode', mode: 'tank' }, { kind: 'power', on: true }],
      stop: { op: 'all', children: [{ kind: 'tank_temp', op: 'above', value: 50 }] },
      runMinutes: 180,
      stopDo: [{ kind: 'mode', mode: 'heat' }, { kind: 'power', on: false }],
    },
  },
  {
    key: 'while',
    label: 'Run during a window',
    task: {
      name: '', enabled: true,
      when: { op: 'all', children: [{ kind: 'price', op: 'at_most', value: 10 }, { kind: 'time_between', from: '22:00', to: '07:00' }] },
      do: [{ kind: 'mode', mode: 'heat' }, { kind: 'power', on: true }],
      stop: { kind: 'when_ends' },
      runMinutes: 540,
      stopDo: [{ kind: 'power', on: false }],
    },
  },
  {
    key: 'error',
    label: 'On a heat pump error',
    task: {
      name: '', enabled: true,
      when: { op: 'all', children: [{ kind: 'error', code: 'H76', which: 'current' }] },
      do: [{ kind: 'reset_error' }],
      stop: null,
      runMinutes: 0,
      stopDo: [],
    },
  },
  {
    key: 'blank',
    label: 'Blank',
    task: { name: '', enabled: true, when: { op: 'all', children: [] }, do: [{ kind: 'power', on: true }], stop: null, runMinutes: 0, stopDo: [] },
  },
]

/** Problems with a tree, in words; empty when it can be saved. */
function treeErrors(n: TreeNode, out: string[]) {
  if (isBlock(n)) {
    if (n.op === 'not' && n.children.length !== 1) out.push('A NOT block needs exactly one condition or block.')
    if (n.op !== 'not' && n.children.length === 0) out.push('Add at least one condition to every AND / OR block.')
    n.children.forEach((c) => treeErrors(c, out))
    return
  }
  const time = /^([01]\d|2[0-3]):[0-5]\d$/
  switch (n.kind) {
    case 'time_at':
      if (!time.test(n.time)) out.push('Enter a time.')
      break
    case 'time_between':
      if (!time.test(n.from) || !time.test(n.to)) out.push('Enter both times.')
      else if (n.from === n.to) out.push('The two times must differ.')
      break
    case 'weekday':
      if (n.days.length === 0) out.push('Choose at least one day.')
      break
    case 'date':
      if (!/^\d{4}-\d{2}-\d{2}$/.test(n.date)) out.push('Choose a date.')
      break
    case 'month_day':
      if (n.days.length === 0) out.push('Enter days of the month like 10 or 4-6, 25 (1 to 31).')
      break
    case 'error':
      if (!n.code) out.push('Choose an error code.')
      break
    case 'price':
      if (!Number.isFinite(n.value)) out.push('Enter a price.')
      else if (n.value < -100 || n.value > 1000) out.push('A price must be between -100 and 1000 c/kWh.')
      break
    default:
      if (!Number.isFinite(n.value)) out.push('Enter a temperature.')
  }
}

export function TaskEditor({
  title,
  initial,
  settings,
  onSave,
  onCancel,
}: {
  title: string
  initial?: Task
  settings: Setting[]
  onSave: (t: TaskInput) => Promise<void>
  onCancel: () => void
}) {
  const id = useId()
  const [template, setTemplate] = useState<string | null>(initial ? 'edit' : null)
  const [t, setT] = useState<TaskInput>(() =>
    initial
      ? { name: initial.name, enabled: initial.enabled, when: initial.when, do: initial.do, stop: initial.stop, runMinutes: initial.runMinutes, stopDo: initial.stopDo }
      : TEMPLATES[0].task,
  )
  // Trigger: active while its conditions hold. Start/stop: from its start
  // conditions until its stop conditions or run time.
  const [kind, setKind] = useState<'trigger' | 'start_stop'>(() => (initial && !isTrigger(initial) ? 'start_stop' : 'trigger'))
  // Override settings: off hides the setting fields, and their values are not saved.
  const [override, setOverride] = useState(() => (initial?.do ?? []).some((a) => a.kind === 'setting'))
  const [stopOverride, setStopOverride] = useState(() => (initial?.stopDo ?? []).some((a) => a.kind === 'setting'))
  const [submitted, setSubmitted] = useState(false)
  const [saving, setSaving] = useState(false)
  const [serverError, setServerError] = useState<string | null>(null)
  const set = (patch: Partial<TaskInput>) => setT((x) => ({ ...x, ...patch }))

  if (!template) {
    return (
      <div className="card task-form" role="form" aria-label={title}>
        <h3 className="card-title">{title}</h3>
        <p className="muted small">How should the task start? You can change everything afterwards.</p>
        <div className="form-actions">
          {TEMPLATES.map((tp) => (
            <button
              key={tp.key}
              type="button"
              className="btn btn-secondary"
              onClick={() => {
                setT(structuredClone(tp.task))
                setKind(isTrigger(tp.task) ? 'trigger' : 'start_stop')
                setTemplate(tp.key)
              }}
            >
              {tp.label}
            </button>
          ))}
          <button type="button" className="btn btn-quiet" onClick={onCancel}>
            Cancel
          </button>
        </div>
      </div>
    )
  }

  // What gets saved: without Override settings, no setting actions.
  const actions = override ? t.do : t.do.filter((a) => a.kind !== 'setting')
  const stopActions = stopOverride ? t.stopDo : t.stopDo.filter((a) => a.kind !== 'setting')
  const startStop = kind === 'start_stop'
  const errors: string[] = []
  if (!t.name.trim()) errors.push('Enter a name.')
  if (actions.length === 0) errors.push('Choose at least one thing to change.')
  const whenErr: string[] = []
  treeErrors(t.when, whenErr)
  errors.push(...whenErr.map((e) => `${startStop ? 'Start conditions' : 'Conditions'}: ${e}`))
  if (startStop) {
    if (t.stop && !isWhenEnds(t.stop)) {
      const stopErr: string[] = []
      treeErrors(t.stop, stopErr)
      errors.push(...stopErr.map((e) => `Stop conditions: ${e}`))
    }
    if (!Number.isInteger(t.runMinutes) || (t.runMinutes !== 0 && (t.runMinutes < 10 || t.runMinutes > 1440))) {
      errors.push('The run time must be 0 (none) or 10 to 1440 minutes.')
    } else if (!t.stop && t.runMinutes === 0) {
      errors.push('A start/stop task needs stop conditions or a run time.')
    }
  }

  const tankNote = startStop ? tankUntilNote(actions, t.stop) : null
  const shortNote = startStop ? shortRunNote(t.when, t.stop, t.runMinutes) : null

  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    setSubmitted(true)
    if (errors.length > 0 || saving) return
    setSaving(true)
    setServerError(null)
    try {
      const body: TaskInput = startStop
        ? { ...t, name: t.name.trim(), do: actions, stopDo: stopActions }
        : { ...t, name: t.name.trim(), do: actions, stop: null, runMinutes: 0, stopDo: [] }
      await onSave(body)
    } catch (err) {
      setServerError(`Not saved: ${err instanceof ApiError ? err.message : 'unexpected error'}`)
      setSaving(false)
    }
  }

  return (
    <form className="card task-form" aria-label={title} onSubmit={onSubmit} noValidate>
      <h3 className="card-title">{title}</h3>
      <div className="task-grid">
        <div className="field task-field-wide">
          <label className="field-label" htmlFor={`${id}-name`}>
            Name
          </label>
          <input id={`${id}-name`} className="input" value={t.name} maxLength={60} onChange={(e) => set({ name: e.target.value })} />
        </div>
      </div>

      <div className="field">
        <label className="field-label" htmlFor={`${id}-type`}>
          Type
        </label>
        <select
          id={`${id}-type`}
          className="input"
          value={kind}
          onChange={(e) => {
            const k = e.target.value as 'trigger' | 'start_stop'
            setKind(k)
            if (k === 'start_stop' && !t.stop && !t.runMinutes) set({ stop: { kind: 'when_ends' } })
          }}
        >
          <option value="trigger">Trigger: active while its conditions hold</option>
          <option value="start_stop">Start/stop: from start conditions until stop conditions or run time</option>
        </select>
      </div>

      <fieldset className="task-section">
        <legend className="field-label">{startStop ? 'Start conditions' : 'Conditions'}</legend>
        <TreeEditor node={t.when} depth={0} onChange={(when) => set({ when })} />
      </fieldset>

      <fieldset className="task-section">
        <legend className="field-label">Actions</legend>
        <ActionsEditor actions={t.do} settings={settings} override={override} onOverride={setOverride} onChange={(d) => set({ do: d })} />
      </fieldset>

      {startStop ? (
        <fieldset className="task-section">
          <legend className="field-label">Stop</legend>
          <div className="field">
            <label className="field-label" htmlFor={`${id}-stop`}>
              Stop when
            </label>
            <select
              id={`${id}-stop`}
              className="input"
              value={t.stop === null ? 'none' : isWhenEnds(t.stop) ? 'when_ends' : 'tree'}
              onChange={(e) => {
                const v = e.target.value
                set({ stop: v === 'none' ? null : v === 'when_ends' ? { kind: 'when_ends' } : { op: 'all', children: [defaultCond('tank_temp')] } })
              }}
            >
              <option value="tree">Stop conditions hold</option>
              <option value="when_ends">Start conditions no longer hold</option>
              <option value="none">Only the run time</option>
            </select>
          </div>
          {t.stop && !isWhenEnds(t.stop) && <TreeEditor node={t.stop} depth={0} onChange={(stop) => set({ stop })} />}
          {shortNote && (
            <p className="hint" role="note" data-testid="short-run-note">
              {shortNote}
            </p>
          )}
          {tankNote && (
            <p className="muted small" role="note" data-testid="tank-note">
              {tankNote}
            </p>
          )}
          <div className="task-grid">
            <div className="field">
              <label className="field-label" htmlFor={`${id}-run`}>
                Run time <span className="muted">(minutes, 0 = none)</span>
              </label>
              <input
                id={`${id}-run`}
                className="input input-num"
                type="number"
                min={0}
                max={1440}
                value={Number.isFinite(t.runMinutes) ? t.runMinutes : ''}
                onChange={(e) => set({ runMinutes: e.target.value === '' ? NaN : Number(e.target.value) })}
              />
            </div>
          </div>
          <p className="field-label">Stop values: what the heat pump is set to when the task stops</p>
          <ActionsEditor actions={t.stopDo} settings={settings} override={stopOverride} onOverride={setStopOverride} onChange={(d) => set({ stopDo: d })} noReset />
          <p className="muted small">
            {stopActions.length === 0
              ? 'No stop values: the heat pump stays as the task left it.'
              : 'When it stops, these values apply only where no active task wants something else.'}
          </p>
        </fieldset>
      ) : (
        <p className="muted small">Active while its conditions hold; it changes nothing once they stop holding.</p>
      )}

      <div className="task-grid">
        <div className="field task-enabled">
          <button
            type="button"
            role="switch"
            aria-checked={t.enabled}
            aria-labelledby={`${id}-enabled`}
            className="switch"
            onClick={() => set({ enabled: !t.enabled })}
          >
            <span className="switch-thumb" aria-hidden="true" />
          </button>
          <span id={`${id}-enabled`}>Enabled</span>
        </div>
      </div>

      {submitted && errors.length > 0 && (
        <ul className="form-error task-errors">
          {errors.map((e) => (
            <li key={e}>{e}</li>
          ))}
        </ul>
      )}
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={saving}>
          {saving ? 'Saving…' : 'Save task'}
        </button>
        <button type="button" className="btn btn-quiet" onClick={onCancel} disabled={saving}>
          Cancel
        </button>
        {serverError && (
          <span className="form-error" role="alert">
            {serverError}
          </span>
        )}
      </div>
    </form>
  )
}

function TreeEditor({ node, depth, onChange, onRemove }: { node: TreeNode; depth: number; onChange: (n: TreeNode) => void; onRemove?: () => void }) {
  if (!isBlock(node)) {
    // A single condition at the top: adding another wraps both in an AND block.
    return (
      <div className="tree-root-leaf">
        <CondEditor cond={node} onChange={onChange} onRemove={onRemove} />
        {!onRemove && (
          <button type="button" className="btn btn-quiet btn-sm" aria-label="Add condition" onClick={() => onChange({ op: 'all', children: [node, defaultCond('tank_temp')] })}>
            + Condition
          </button>
        )}
      </div>
    )
  }
  const canAdd = node.op !== 'not' || node.children.length === 0
  const update = (i: number, n: TreeNode) => onChange({ ...node, children: node.children.map((c, k) => (k === i ? n : c)) })
  const remove = (i: number) => onChange({ ...node, children: node.children.filter((_, k) => k !== i) })
  return (
    <fieldset className={`tree-block op-${node.op}`} aria-label="Block">
      <div className="tree-head">
        <select
          className="input tree-op"
          aria-label="Block type"
          value={node.op}
          onChange={(e) => {
            const op = e.target.value as Block['op']
            onChange({ op, children: op === 'not' ? node.children.slice(0, 1) : node.children })
          }}
        >
          <option value="all">ALL of (and)</option>
          <option value="any">ANY of (or)</option>
          <option value="not">NOT</option>
        </select>
        {canAdd && (
          <>
            <button type="button" className="btn btn-quiet btn-sm" aria-label="Add condition" onClick={() => onChange({ ...node, children: [...node.children, defaultCond('tank_temp')] })}>
              + Condition
            </button>
            {depth + 1 < MAX_BLOCK_DEPTH && (
              <button
                type="button"
                className="btn btn-quiet btn-sm"
                aria-label="Add block"
                onClick={() => onChange({ ...node, children: [...node.children, { op: 'all', children: [defaultCond('tank_temp')] }] })}
              >
                + Block
              </button>
            )}
          </>
        )}
        {onRemove && (
          <button type="button" className="btn btn-quiet btn-sm" aria-label="Remove block" onClick={onRemove}>
            ✕
          </button>
        )}
      </div>
      <div className="tree-children">
        {node.children.length === 0 && <p className="muted small">No conditions yet.</p>}
        {node.children.map((c, i) =>
          isBlock(c) ? (
            <TreeEditor key={i} node={c} depth={depth + 1} onChange={(n) => update(i, n)} onRemove={() => remove(i)} />
          ) : (
            <CondEditor key={i} cond={c} onChange={(n) => update(i, n)} onRemove={() => remove(i)} />
          ),
        )}
      </div>
    </fieldset>
  )
}

function CondEditor({ cond, onChange, onRemove }: { cond: Cond; onChange: (c: Cond) => void; onRemove?: () => void }) {
  return (
    <div className="tree-cond">
      <select className="input" aria-label="Condition" value={cond.kind} onChange={(e) => onChange(defaultCond(e.target.value as Cond['kind']))}>
        {(Object.keys(COND_LABELS) as Cond['kind'][]).map((k) => (
          <option key={k} value={k}>
            {COND_LABELS[k]}
          </option>
        ))}
      </select>
      {cond.kind === 'time_at' && (
        <input className="input" type="time" aria-label="Time" value={cond.time} onChange={(e) => onChange({ ...cond, time: e.target.value })} />
      )}
      {cond.kind === 'time_between' && (
        <>
          <input className="input" type="time" aria-label="From" value={cond.from} onChange={(e) => onChange({ ...cond, from: e.target.value })} />
          <span className="muted">to</span>
          <input className="input" type="time" aria-label="To" value={cond.to} onChange={(e) => onChange({ ...cond, to: e.target.value })} />
        </>
      )}
      {cond.kind === 'weekday' && (
        <div className="day-chips">
          {WEEK_ORDER.map((d) => {
            const on = cond.days.includes(d)
            return (
              <label key={d} className={`day-chip${on ? ' is-selected' : ''}`}>
                <input
                  type="checkbox"
                  checked={on}
                  onChange={() => onChange({ ...cond, days: (on ? cond.days.filter((x) => x !== d) : [...cond.days, d]).sort((a, b) => a - b) })}
                />
                <span>{WEEKDAYS[d]}</span>
              </label>
            )
          })}
        </div>
      )}
      {cond.kind === 'date' && <input className="input" type="date" aria-label="Date" value={cond.date} onChange={(e) => onChange({ ...cond, date: e.target.value })} />}
      {cond.kind === 'month_day' && <MonthDaysField days={cond.days} onChange={(days) => onChange({ ...cond, days })} />}
      {(cond.kind === 'tank_temp' || cond.kind === 'outdoor_temp') && (
        <>
          <select className="input" aria-label="Comparison" value={cond.op} onChange={(e) => onChange({ ...cond, op: e.target.value as 'below' | 'above' })}>
            <option value="below">below</option>
            <option value="above">at or above</option>
          </select>
          <input
            className="input input-num"
            type="number"
            aria-label="Value"
            step={0.5}
            value={Number.isFinite(cond.value) ? cond.value : ''}
            onChange={(e) => onChange({ ...cond, value: e.target.value === '' ? NaN : Number(e.target.value) })}
          />
          <span className="muted">°C</span>
        </>
      )}
      {cond.kind === 'error' && (
        <>
          <select
            className="input"
            aria-label="Which error"
            title="Last error: what the dashboard shows as Last error (stays after the fault is gone). Current error: only while the fault is active."
            value={cond.which}
            onChange={(e) => onChange({ ...cond, which: e.target.value as 'last' | 'current' })}
          >
            <option value="current">current error</option>
            <option value="last">last error</option>
          </select>
          <span className="muted">is</span>
          <ErrorCodeSelect code={cond.code} onChange={(code) => onChange({ ...cond, code })} />
          {cond.which === 'last' && (
            <span className="muted small">The last error stays after the fault is gone, until a reset clears it or another error replaces it.</span>
          )}
        </>
      )}
      {cond.kind === 'price' && (
        <>
          <select className="input" aria-label="Comparison" value={cond.op} onChange={(e) => onChange({ ...cond, op: e.target.value as 'at_most' | 'at_least' })}>
            <option value="at_most">at most (≤)</option>
            <option value="at_least">at least (≥)</option>
          </select>
          <input
            className="input input-num"
            type="number"
            aria-label="Price"
            step={0.01}
            value={Number.isFinite(cond.value) ? cond.value : ''}
            onChange={(e) => onChange({ ...cond, value: e.target.value === '' ? NaN : Number(e.target.value) })}
          />
          <span className="muted">c/kWh</span>
          <select
            className="input"
            aria-label="Price basis"
            title="Consumer price: the chart's total (exchange with VAT plus fees). Exchange price: Nord Pool, no VAT."
            value={cond.basis ?? 'total'}
            onChange={(e) => {
              const { basis: _old, ...rest } = cond
              void _old
              onChange(e.target.value === 'exchange' ? { ...rest, basis: 'exchange' } : rest)
            }}
          >
            <option value="total">consumer price</option>
            <option value="exchange">exchange price (no VAT)</option>
          </select>
        </>
      )}
      {onRemove && (
        <button type="button" className="btn btn-quiet btn-sm" aria-label="Remove condition" onClick={onRemove}>
          ✕
        </button>
      )}
    </div>
  )
}

/** Days of month typed as "4-6, 10"; an entry that does not parse is kept as typed and saved as no days (an error). */
function MonthDaysField({ days, onChange }: { days: number[]; onChange: (days: number[]) => void }) {
  const [text, setText] = useState(() => monthDaysInput(days))
  const skipped = days.filter((d) => d >= 29)
  return (
    <>
      <span className="muted">every month on</span>
      <input
        className="input"
        aria-label="Days of month"
        placeholder="10 or 4-6, 25"
        value={text}
        onChange={(e) => {
          setText(e.target.value)
          onChange(parseMonthDays(e.target.value) ?? [])
        }}
      />
      {skipped.length > 0 && <span className="muted small">Months without day {skipped.join(', ')} are skipped.</span>}
    </>
  )
}

/** The manual's error codes; those whose number on the bus is not known yet cannot be chosen. */
function ErrorCodeSelect({ code, onChange }: { code: string; onChange: (code: string) => void }) {
  const list = useErrorList()
  return (
    <select className="input" aria-label="Error code" value={code} onChange={(e) => onChange(e.target.value)}>
      {!list?.some((e) => e.code === code) && <option value={code}>{code}</option>}
      {list?.map((e) => (
        <option key={e.code} value={e.code} disabled={e.raw === 0} title={`Check: ${e.check}`}>
          {e.code} {e.text}
          {e.raw === 0 ? ' (not recognisable yet)' : ''}
        </option>
      ))}
    </select>
  )
}

function ActionsEditor({
  actions,
  settings,
  override,
  onOverride,
  onChange,
  noReset = false,
}: {
  actions: TaskAction[]
  settings: Setting[]
  override: boolean
  onOverride: (on: boolean) => void
  onChange: (a: TaskAction[]) => void
  /** Stop values: reset error is an action, not a value to leave behind. */
  noReset?: boolean
}) {
  const id = useId()
  const power = actions.find((a) => a.kind === 'power') as Extract<TaskAction, { kind: 'power' }> | undefined
  const mode = actions.find((a) => a.kind === 'mode') as Extract<TaskAction, { kind: 'mode' }> | undefined
  const hasReset = actions.some((a) => a.kind === 'reset_error')
  // Replace, add or remove one kind of action, keeping the others in place.
  const put = (match: (a: TaskAction) => boolean, next: TaskAction | null) => {
    const i = actions.findIndex(match)
    if (next === null) onChange(actions.filter((_, k) => k !== i))
    else if (i >= 0) onChange(actions.map((a, k) => (k === i ? next : a)))
    else onChange([...actions, next])
  }
  const keys = [...new Set([...settings.map((s) => s.key), ...actions.filter((a) => a.kind === 'setting').map((a) => (a as { key: string }).key)])]
  return (
    <div className="task-grid">
      <div className="field">
        <label className="field-label" htmlFor={`${id}-power`}>
          Power
        </label>
        <select
          id={`${id}-power`}
          className="input"
          value={power ? (power.on ? 'on' : 'off') : ''}
          onChange={(e) => put((a) => a.kind === 'power', e.target.value === '' ? null : { kind: 'power', on: e.target.value === 'on' })}
        >
          <option value="">No change</option>
          <option value="on">On</option>
          <option value="off">Off</option>
        </select>
      </div>
      <div className="field">
        <label className="field-label" htmlFor={`${id}-mode`}>
          Mode
        </label>
        <select id={`${id}-mode`} className="input" value={mode?.mode ?? ''} onChange={(e) => put((a) => a.kind === 'mode', e.target.value === '' ? null : { kind: 'mode', mode: e.target.value })}>
          <option value="">No change</option>
          {mode && !(MODE_OPTIONS as readonly string[]).includes(mode.mode) && (
            <option value={mode.mode} disabled>
              {modeLabel(mode.mode)}
            </option>
          )}
          {MODE_OPTIONS.map((m) => (
            <option key={m} value={m}>
              {modeLabel(m)}
            </option>
          ))}
        </select>
      </div>
      {!noReset && (
      <div className="field">
        <span className="field-label" id={`${id}-reset`}>
          Reset error
        </span>
        <div className="task-switch">
          <button
            type="button"
            role="switch"
            aria-checked={hasReset}
            aria-labelledby={`${id}-reset`}
            className="switch"
            title="Reset the heat pump error, as the dashboard's Reset does"
            onClick={() => put((a) => a.kind === 'reset_error', hasReset ? null : { kind: 'reset_error' })}
          >
            <span className="switch-thumb" aria-hidden="true" />
          </button>
        </div>
        {hasReset && <p className="field-note">Sent while the task is active, at most once per protection period.</p>}
      </div>
      )}
      <div className="field">
        <span className="field-label" id={`${id}-override`}>
          Override settings
        </span>
        <div className="task-switch">
          <button
            type="button"
            role="switch"
            aria-checked={override}
            aria-labelledby={`${id}-override`}
            className="switch"
            title="Also change heat pump settings (set temperatures, curve) while this task runs"
            onClick={() => onOverride(!override)}
          >
            <span className="switch-thumb" aria-hidden="true" />
          </button>
        </div>
      </div>
      {override && keys.map((k) => {
        const s = settings.find((x) => x.key === k)
        const cur = actions.find((a) => a.kind === 'setting' && a.key === k) as Extract<TaskAction, { kind: 'setting' }> | undefined
        const unit = settingUnit(k)
        const hint = [unit, s ? `${s.min}–${s.max}` : ''].filter(Boolean).join(', ')
        return (
          <div className="field" key={k}>
            <label className="field-label" htmlFor={`${id}-s-${k}`}>
              {settingLabel(k)} {hint && <span className="muted">({hint})</span>}
            </label>
            <input
              id={`${id}-s-${k}`}
              className="input input-num"
              type="number"
              step={1}
              min={s?.min}
              max={s?.max}
              placeholder="—"
              title="Empty: no change"
              value={cur ? cur.value : ''}
              onChange={(e) =>
                put((a) => a.kind === 'setting' && a.key === k, e.target.value === '' ? null : { kind: 'setting', key: k, value: Number(e.target.value) })
              }
            />
          </div>
        )
      })}
    </div>
  )
}
