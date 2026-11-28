# Tasks

Every automation is a **task** on the **Tasks** page. There are two kinds:

- **Trigger:** active while its **conditions** hold; its **actions** are wanted only then.
- **Start/stop:** active from the moment its **start conditions** hold until its **stop conditions** hold
  ("Stop conditions hold", "Start conditions no longer hold", or only the run time) or its **run time**
  (minutes, 0 = none) is over. When it stops it sets its **stop values**, declared on the task (none: the heat
  pump stays as the task left it). The resulting state is always written on the task; nothing is restored from
  a hidden snapshot.

Conditions are AND / OR / NOT blocks (nested up to 3 deep): time at HH:MM, between two times, days of the
week, a date, days of the month (e.g. `10` or `4-6, 25`, every month; a month without a listed day skips it), tank temperature below / at or above, outdoor temperature below / at or above, electricity
price at most (≤) / at least (≥) X c/kWh, the heat pump's last error or current error (the condition always
says which) is a code from the service manual (e.g. H76). Actions: power on/off, mode, Parameters values, and
reset error (sent while the task is active, at most once per protection period).

**How tasks combine.** Tasks higher in the list win when two active tasks set the same thing (drag a task,
or use the arrows, to reorder). A stopped task's values have the lowest priority: they apply only where no
active task wants something else, and between two stopped tasks the newer values win. Nothing that no task names is ever changed.

**When the heat pump is changed.** Only the differences between the desired state and the reading are sent,
as one batch, at most once per **protection period** (Settings, default 3 min) and only on a fresh reading
taken after the last batch. Changes you make on the dashboard or the panel show up in the reading; if an active
task wants something else, it is put back after the protection period. **Maintenance mode** is the way to take
manual control. A reading that is not current sends nothing. The **Task report** on the History page shows the
desired state against the heat pump, and every task's state and conditions; every activation, stop and batch
is in **History**.

Names follow the Panasonic service manual for WH-SDC03/05 (PAPAMY1209153CE). This model has no Auto mode,
so the app offers Heat, Cool, Tank, Heat + Tank and Cool + Tank; a reported Auto is shown, not offered.
In Tank mode the heat pump heats the tank to the Tank set temp or 51 °C, whichever is lower; above that only
the tank booster heater helps. The task editor notes a stop condition with a tank threshold above 51 °C, or above
the Tank set temp the task sets, since that condition may never hold and only the run time would stop the task.

On the first start after the upgrade the old tank rule becomes the task "Tank heating" and old scheduled
tasks become time tasks, ordered by their old priorities. Set `TIMEZONE` in `.env` so times are local. Once your
tasks copy the panel's weekly timer, **switch the panel's own timer off**.

## Maintenance mode

**Settings → Maintenance mode** pauses every task for 1, 2, 3, 6, 12 or 24 hours, or with **No end** until
you end it (for servicing or work on the heat pump). While it is on, tasks send no commands and nothing starts;
tasks still become active or stop as usual, but no batch is sent until maintenance ends. Readings, History and the Dashboard controls keep working, and the
dashboard shows a banner. Choosing a period again while it is on sets a new end counted from now; **End now**
ends it.
History records the start and the end (by the owner or because the time was up). It is kept in the database,
so a restart does not lose it.

## Heat pump errors

The app names errors from the service manual's error code table (16.4): the dashboard alert shows the
description and where to check, and History records when each error appeared and when it cleared (with how
long it lasted). The ESP reports errors as numbers; only H72 (38) and H76 (156) have been seen on the bus so
far, so only those can be chosen in a task (the others are listed but disabled; any other number shows as
"code N"). Example ("On a heat pump error" template): current error H76 → reset error: active only while the
fault is present, and a reset is sent at most once per protection period until it clears. With "last error"
the task is active while the panel still remembers H76 (also after the fault is gone); the heat pump's reset
clears the last error too, so the task sends one reset and then goes inactive.

## Price conditions

A price condition compares the price of the current 15-minute slot: by default the consumer price the Tasks
chart shows (exchange price with VAT plus the fees from Settings), or the bare Nord Pool exchange price
(without VAT). No price for the slot counts as unknown: it starts nothing, and a running task keeps going until
its safety limit. Example, "heat on cheap night electricity": WHEN price ≤ 10 c/kWh and 22:00–07:00, DO Heat,
power on, as long as WHEN stays true, at most 9 h, then put back (the "Run during a window" template). With
tomorrow's prices known (after about 14:00), the dashboard shows when such a task starts next.

[← README](../README.md)
