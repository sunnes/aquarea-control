# Task engine: how it works

The task engine is a **desired-state reconciler**. Tasks say what they want;
the engine merges those wishes in the owner's list order into one desired
state, compares it with the heat pump's reading, and sends only the
differences, at most once per protection period. There are no hidden rules:
every start, stop and send rule is on a task, on the Settings page, or in the
task report.

Code: `internal/automation/engine.go` (pure rules), `runner.go` (the loop),
`report.go`; `internal/device/{poller,queue}.go`.

1. [Components](#1-components)
2. [When a round runs](#2-when-a-round-runs)
3. [One round](#3-one-round)
4. [Activate: one task's state](#4-activate-one-tasks-state)
5. [Merge: the desired state](#5-merge-the-desired-state)
6. [Diff and Gate: what is sent, and when](#6-diff-and-gate-what-is-sent-and-when)
7. [ClearPending: when stop values are done](#7-clearpending-when-stop-values-are-done)
8. [Sending writes: the device queue](#8-sending-writes-the-device-queue)
9. [Conditions: true, false, unknown](#9-conditions-true-false-unknown)
10. [Example: the three merge cases](#10-example-the-three-merge-cases)

---

## 1. Components

```mermaid
flowchart LR
    ESP["ESP8266 / heat pump"]
    subgraph device["internal/device"]
        Q["Queue<br/>one ESP call at a time"]
        P["Poller<br/>state every POLL_INTERVAL (1 min)<br/>settings list every 10 min / after a settings write"]
    end
    subgraph automation["internal/automation"]
        R["Runner<br/>one round per wake-up"]
        E["engine.go<br/>Activate · Merge · Actual · Diff · Gate · ClearPending"]
        REP["BuildReport"]
    end
    subgraph db["Postgres"]
        T[("auto_tasks<br/>position, stop values,<br/>active_since, pending_stop")]
        KV[("kv<br/>protection period, last_batch, maintenance")]
        EV[("events, alerts")]
    end
    API["HTTP API / UI"]

    P -- "State read" --> Q
    Q <--> ESP
    P -- "OnTick(obs + settings)" --> R
    R --> E
    R -- "batch writes (Engine), wait for each" --> Q
    R -- "after a batch: PollSoon" --> P
    R <--> T
    R <--> KV
    R --> EV
    API -- "save task / order (state kept), Reload()" --> T
    API -- "owner power / mode / settings" --> Q
    API -- "Task report" --> REP
```

---

## 2. When a round runs

```mermaid
flowchart TD
    A["Poller reading (ok or failed)"] -- "Handle(obs)" --> W
    B["Every 15 s"] --> W
    C["Task saved / reordered, maintenance changed: Reload()"] --> W
    W{"Runner wakes"} --> L{"has an observation?"}
    L -- no --> W
    L -- yes --> PR["Process(obs)<br/>one round at a time"]
```

---

## 3. One round

```mermaid
flowchart TD
    S([Process]) --> LOAD["Load tasks, protection period,<br/>last batch time, maintenance"]
    LOAD -- "DB error" --> DBD["alert db_unavailable<br/>nothing sent"] --> X([end])
    LOAD --> SNAP["Snapshot of the reading (Fresh?), prices<br/>Actual = power, mode (fresh reading) + settings cache"]
    SNAP --> ACT["Activate every task (section 4)<br/>log task_active / task_inactive"]
    ACT --> MERGE["Merge → desired state (section 5)"]
    MERGE --> DIFF["Diff desired vs actual → writes (section 6)"]
    DIFF --> GATE{"writes, no maintenance,<br/>and Gate open?"}
    GATE -- no --> SAVE1["save changed task states"]
    GATE -- yes --> SAVE2["save changed task states<br/>+ last_batch = now<br/>(before anything is sent)"]
    SAVE1 --> CLEAR
    SAVE2 --> SEND["send the writes in order (Engine class)<br/>first failure → alert task_write_failed, stop<br/>all applied → clear that alert<br/>log state_batch, PollSoon"]
    SEND --> CLEAR["ClearPending (section 7), save"]
    CLEAR --> LOG["log events, set / clear alerts"] --> X
```

In maintenance mode, tasks still become active or stop and their states are
saved, but nothing is sent.

---

## 4. Activate: one task's state

A task with no stop conditions and no run time is a **trigger**; otherwise it
is a **start/stop** task. The engine keeps `active_since` and
`pending_stop` per task.

```mermaid
stateDiagram-v2
    direction LR
    state "Inactive" as I
    state "Active" as A
    state "Stopped (pending stop values)" as SP

    [*] --> I
    I --> A: trigger: conditions true<br/>start/stop: start conditions true
    A --> I: trigger: conditions not true (unknown counts as not)
    A --> SP: start/stop: stop conditions true (unknown keeps it active),<br/>now ≥ active_since + run time,<br/>or disabled
    SP --> I: ClearPending: every stop value matched or was sent
    SP --> A: start conditions true again<br/>(pending stop values dropped)
    A --> SP: disabled
```

On a stop, the task's **stop values** (declared on the task; none: the heat
pump stays as it left it) join `pending_stop` with the stop time, overwriting
per parameter. There is no restore from a snapshot: the resulting state is
always written on the task.

Saving a task never changes its state, unless the save disables it.

---

## 5. Merge: the desired state

```mermaid
flowchart TD
    M([Merge]) --> L1["Layer 1: every pending stop value of every task<br/>oldest time first; equal time: the higher task last"]
    L1 --> L2["Layer 2: every enabled active task's actions<br/>from the bottom of the list to the top"]
    L2 --> D["Later writes win per parameter<br/>→ an active task beats any stop value<br/>→ a higher active task beats a lower one<br/>→ the newer stop value beats an older one"]
    D --> ABS["Parameters no entry names are absent:<br/>never sent, left as they are"]
```

Why stop values are lowest: a task that stops gives up its priority to the
tasks still active.

---

## 6. Diff and Gate: what is sent, and when

```mermaid
flowchart TD
    D([Diff]) --> P{"for each desired parameter"}
    P -- "power, mode, setting" --> K{"actual value known?"}
    K -- no --> SKIP["not written (unknown)"]
    K -- "yes, differs" --> W["write"]
    K -- "yes, equal" --> OK["in sync"]
    P -- "reset error (no state to compare)" --> W
    W --> ORD["batch order: power on, mode, settings by key,<br/>reset error, power off"]

    G([Gate]) --> F{"reading Fresh?"}
    F -- no --> N1["no: no_reading"]
    F -- yes --> NW{"reading taken after<br/>the last batch?"}
    NW -- no --> N2["no: awaiting_reading"]
    NW -- yes --> PP{"now ≥ last batch +<br/>protection period?"}
    PP -- no --> N3["no: protection (held until …)"]
    PP -- yes --> YES["yes: send"]
```

The **protection period** (Settings, default 3 min, 0–1440) covers every
change the engine makes. The fresh-reading rule stops repeat sends when the
period is 0 or a poll fails. The engine never reads the ESP itself.

---

## 7. ClearPending: when stop values are done

Per parameter, a pending stop value is dropped when:

- the actual state already matches it, or
- a sent batch carried that value (whatever the write's result), or
- the task becomes active again (all of its pending values go).

An overridden stop value stays pending behind the active task that overrides
it, so it applies once that task stops (see case 2 below).

---

## 8. Sending writes: the device queue

```mermaid
flowchart TD
    IN([command]) --> CL{"class"}
    CL -- "Engine (task batch)" --> Y{"an owner Manual / Config command<br/>for the same parameter is queued?"}
    Y -- yes --> YL["the engine write yields (counts as failed)"]
    Y -- no --> SUP
    CL -- "Manual (dashboard)" --> SUP
    CL -- "Config (Parameters)" --> SUP
    CL -- "Read (poll)" --> Q
    SUP["older queued writes for the same parameter are dropped"] --> Q
    Q[["queue"]] --> PICK["Manual > Engine > Config > Read, then arrival;<br/>items past their lifetime expire"]
    PICK --> GAP["2 s gap"] --> CALL["ESP call"]
    CALL --> RES{"result"}
    RES -- "ESP unreachable" --> OUT["back off 5 s doubling to 60 s,<br/>retry until the lifetime ends"] --> Q
    RES -- "timeout / no_slot" --> RT{"retries left (5 s, 15 s, 45 s)?"}
    RT -- yes --> Q
    RT -- no --> DONE
    RES -- "answer" --> DONE["result to the caller"]
```

Lifetimes (Settings): Engine 5 min, Manual 5 min, Config 7 days.

---

## 9. Conditions: true, false, unknown

```mermaid
flowchart LR
    subgraph leaves["Leaf conditions"]
        TT["tank / outdoor temp<br/>unknown without a fresh reading"]
        PR["price ≤ / ≥<br/>unknown without a price"]
        TA["time at HH:MM: true for 5 min"]
        TB["time between A–B: A inclusive, B exclusive"]
        WD["weekday, date"]
        ER["error code current / last"]
    end
    leaves --> K["all / any / not, three-valued"]
    K --> USE{"used as"}
    USE -- "conditions / start conditions" --> W1["active only on true"]
    USE -- "stop conditions" --> U1["stop only on true;<br/>unknown keeps it active (run time is the cap)"]
```

---

## 10. Example: the three merge cases

Tasks: "Tank heating" (position 2, start tank < 32, stop tank > 44, stop
values mode heat, power off) and "Heat while price" (position 4, start price
≤ 34 and 22:00–07:00, stop when the start conditions no longer hold, stop
value power off).

```mermaid
sequenceDiagram
    participant H as Heat while price (pos 4)
    participant T as Tank heating (pos 2)
    participant M as Merge result
    Note over H,M: Case 1 — a stopped task under an active one
    H->>M: 22:00 active: power on, heat
    T->>M: 22:30 active: mode tank, power on
    Note over M: 22:30–23:00: power on, mode tank (pos 2 wins)
    T->>M: 23:00 stops: pending mode heat, power off @23:00
    Note over M: 23:01: power on (active Heat while price beats the stop value), heat — only mode heat is sent
    Note over H,M: Case 2 — an older stop value under a newer one
    H->>M: 21:00 active: power on, heat
    T->>M: 22:00 active: mode tank, power on
    H->>M: 22:45 stops: pending power off @22:45 (overridden by Tank)
    T->>M: 23:00 stops: pending mode heat, power off @23:00
    Note over M: 23:00: power off, heat (both stopped; newer values win)
    Note over H,M: Case 3 — two active tasks
    T->>M: 22:30 active: mode tank
    H->>M: 22:45 active: mode heat
    Note over M: mode tank — the higher task wins, whatever started later
```
