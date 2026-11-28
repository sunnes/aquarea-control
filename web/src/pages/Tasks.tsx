import { useCallback, useEffect, useId, useState } from 'react'
import { ApiError, createTask, deleteTask, getDisplay, getSettings, getTasks, isTrigger, putTaskOrder, updateTask, type Setting, type Task, type TaskInput, type TasksResponse } from '../api'
import { doText, paramText, priceThresholds, stopLineText, treeText } from '../labels'
import PriceChart from '../PriceChart'
import { TaskEditor } from '../TaskEditor'
import { usePolling } from '../usePolling'

function errText(err: unknown): string {
  if (err instanceof ApiError) return err.status === 0 ? 'The server cannot be reached.' : err.message
  return 'Unexpected error.'
}

/** The input a Task was made from (what PUT expects). */
function toInput(t: Task): TaskInput {
  const { name, enabled, when, do: d, stop, runMinutes, stopDo } = t
  return { name, enabled, when, do: d, stop, runMinutes, stopDo }
}

/** HH:MM in the task zone. */
function hhmm(iso: string, tz: string): string {
  const opts: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hour12: false }
  try {
    return new Date(iso).toLocaleTimeString('en-GB', { ...opts, timeZone: tz || undefined })
  } catch {
    return new Date(iso).toLocaleTimeString('en-GB', opts)
  }
}


export default function Tasks() {
  const id = useId()
  const [data, setData] = useState<TasksResponse | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [settings, setSettings] = useState<Setting[]>([])
  const [editing, setEditing] = useState<number | 'new' | null>(null)
  const [rowError, setRowError] = useState<{ id: number; text: string } | null>(null)
  const [dragId, setDragId] = useState<number | null>(null)
  const [showPrices, setShowPrices] = useState(false)

  useEffect(() => {
    let alive = true
    getDisplay().then(
      (d) => alive && setShowPrices(d.showPrices),
      () => {},
    )
    return () => {
      alive = false
    }
  }, [])

  const load = useCallback(
    (isLatest: () => boolean = () => true) =>
      getTasks().then(
        (r) => {
          if (!isLatest()) return
          setData(r)
          setLoadError(null)
        },
        (err) => {
          if (isLatest() && !(err instanceof ApiError && err.status === 401)) setLoadError(errText(err))
        },
      ),
    [],
  )
  usePolling(load, 30_000)
  const loadSettings = useCallback(
    (isLatest: () => boolean) => getSettings().then((s) => isLatest() && setSettings(s.settings), () => {}),
    [],
  )
  usePolling(loadSettings, 5 * 60_000)

  async function toggle(t: Task) {
    setRowError(null)
    try {
      await updateTask(t.id, { ...toInput(t), enabled: !t.enabled })
    } catch (err) {
      setRowError({ id: t.id, text: `Not saved: ${errText(err)}` })
    }
    void load()
  }

  // Moves a task in the list; every move stores the whole order (top first).
  async function move(from: number, to: number) {
    if (!data || from === to || to < 0 || to >= data.tasks.length) return
    const ids = data.tasks.map((t) => t.id)
    const [moved] = ids.splice(from, 1)
    ids.splice(to, 0, moved)
    setRowError(null)
    try {
      await putTaskOrder(ids)
    } catch (err) {
      setRowError({ id: moved, text: `Order not saved: ${errText(err)}` })
    }
    void load()
  }

  async function remove(t: Task) {
    setRowError(null)
    try {
      await deleteTask(t.id)
    } catch (err) {
      setRowError({ id: t.id, text: `Not deleted: ${errText(err)}` })
    }
    void load()
  }

  const tz = data?.timezone ?? ''
  return (
    <div className="page">
      <h1 className="page-title">Tasks</h1>
      <p className="page-intro muted">
        Every automation is a task. A <strong>trigger</strong> is active while its conditions hold; a <strong>start/stop</strong>{' '}
        task is active from its start conditions until its stop conditions or run time, then sets its stop values. Tasks
        higher in the list win when two active tasks set the same thing. A stopped task's values apply only where no active
        task disagrees. The heat pump is changed at most once per protection period (Settings).
      </p>

      {showPrices && <PriceChart thresholds={data ? priceThresholds(data.tasks) : []} />}

      <section className="tasks-section" aria-labelledby={`${id}-t`}>
        <div className="section-head">
          <h2 id={`${id}-t`} className="section-title">
            Tasks
          </h2>
          {editing === null && (
            <button type="button" className="btn btn-primary btn-sm" onClick={() => setEditing('new')}>
              Add task
            </button>
          )}
        </div>
        <p className="muted small section-intro">
          Drag a task, or use the arrows, to change the order.{tz && <> Times are in {tz}.</>}
        </p>

        {editing === 'new' && (
          <TaskEditor
            title="New task"
            settings={settings}
            onCancel={() => setEditing(null)}
            onSave={async (t) => {
              await createTask(t)
              setEditing(null)
              void load()
            }}
          />
        )}
        {loadError && !data && (
          <p className="form-error" role="alert">
            Cannot load the tasks: {loadError}
          </p>
        )}
        {!data && !loadError && <p className="muted">Loading…</p>}
        {data && data.tasks.length === 0 && editing !== 'new' && <p className="muted">No tasks yet.</p>}
        {data && data.tasks.length > 0 && (
          <ul className="task-list">
            {data.tasks.map((t, i) =>
              editing === t.id ? (
                <li key={t.id} className="task-row is-editing">
                  <TaskEditor
                    title="Edit task"
                    initial={t}
                    settings={settings}
                    onCancel={() => setEditing(null)}
                    onSave={async (input) => {
                      await updateTask(t.id, input)
                      setEditing(null)
                      void load()
                    }}
                  />
                </li>
              ) : (
                <TaskRow
                  key={t.id}
                  t={t}
                  tz={tz}
                  first={i === 0}
                  last={i === data.tasks.length - 1}
                  error={rowError?.id === t.id ? rowError.text : null}
                  busy={editing !== null}
                  onToggle={() => void toggle(t)}
                  onEdit={() => setEditing(t.id)}
                  onDelete={() => void remove(t)}
                  onMove={(d) => void move(i, i + d)}
                  onDragStart={() => setDragId(t.id)}
                  onDrop={() => {
                    const from = data.tasks.findIndex((x) => x.id === dragId)
                    setDragId(null)
                    if (from >= 0) void move(from, i)
                  }}
                />
              ),
            )}
          </ul>
        )}
      </section>
    </div>
  )
}

function TaskRow({
  t,
  tz,
  first,
  last,
  error,
  busy,
  onToggle,
  onEdit,
  onDelete,
  onMove,
  onDragStart,
  onDrop,
}: {
  t: Task
  tz: string
  first: boolean
  last: boolean
  error: string | null
  busy: boolean
  onToggle: () => void
  onEdit: () => void
  onDelete: () => void
  onMove: (delta: number) => void
  onDragStart: () => void
  onDrop: () => void
}) {
  const id = useId()
  const [confirm, setConfirm] = useState(false)
  const active = t.enabled && t.state.activeSince !== null
  const pending = Object.entries(t.state.pending ?? {})
  const trigger = isTrigger(t)
  return (
    <li
      className={`task-row${t.enabled ? '' : ' is-off'}${active ? ' is-running' : ''}`}
      data-testid={`task-${t.id}`}
      draggable={!busy}
      onDragStart={onDragStart}
      onDragOver={(e) => e.preventDefault()}
      onDrop={(e) => {
        e.preventDefault()
        onDrop()
      }}
    >
      <div className="task-main">
        <div className="task-head">
          <span className="task-drag" aria-hidden="true" title="Drag to change the order">
            ⠿
          </span>
          <span className="task-name">{t.name}</span>
          <span className="badge badge-off">{trigger ? 'Trigger' : 'Start/stop'}</span>
          {active && <span className="badge badge-on">Active since {hhmm(t.state.activeSince!, tz)}</span>}
          {pending.length > 0 && (
            <span className="badge badge-off">Pending: {pending.map(([p, v]) => paramText(p, v.value)).join(', ')}</span>
          )}
          {!t.enabled && <span className="badge badge-off">Off</span>}
        </div>
        <p className="task-when">
          <span className="task-kw">{trigger ? 'When' : 'Start'}</span> {treeText(t.when)}
        </p>
        <p className="task-what">
          <span className="task-kw">Do</span> {doText(t.do)}
        </p>
        {!trigger && (
          <p className="task-what muted">
            <span className="task-kw">Stop</span> {stopLineText(t)}
          </p>
        )}
      {error && (
          <p className="form-error" role="alert">
            {error}
          </p>
        )}
      </div>
      <div className="task-actions">
        <button type="button" className="btn btn-quiet btn-sm" aria-label={`${t.name}: move up`} onClick={() => onMove(-1)} disabled={busy || first}>
          ↑
        </button>
        <button type="button" className="btn btn-quiet btn-sm" aria-label={`${t.name}: move down`} onClick={() => onMove(1)} disabled={busy || last}>
          ↓
        </button>
        <button type="button" role="switch" aria-checked={t.enabled} aria-label={`${t.name}: enabled`} className="switch" onClick={onToggle} disabled={busy}>
          <span className="switch-thumb" aria-hidden="true" />
        </button>
        <button type="button" className="btn btn-quiet btn-sm" onClick={onEdit} disabled={busy}>
          Edit
        </button>
        <button type="button" className="btn btn-quiet btn-sm" onClick={() => setConfirm(true)} disabled={busy}>
          Delete
        </button>
      </div>
      {confirm && (
        <div className="confirm task-confirm" role="alertdialog" aria-labelledby={`${id}-cf`}>
          <p id={`${id}-cf`} className="confirm-title">
            Delete “{t.name}”?{active ? ' It is active; what it set stays as it is.' : ''}
          </p>
          <div className="confirm-actions">
            <button type="button" className="btn btn-quiet" onClick={() => setConfirm(false)} autoFocus>
              Keep it
            </button>
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => {
                setConfirm(false)
                onDelete()
              }}
            >
              Delete task
            </button>
          </div>
        </div>
      )}
    </li>
  )
}
