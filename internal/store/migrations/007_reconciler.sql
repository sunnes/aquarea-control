-- +goose Up
-- The task engine becomes a desired-state reconciler: tasks are ordered by
-- position (1 = top = wins), a start/stop task declares its stop values, and
-- the engine keeps one visible state per task (active since, pending stop
-- values).
-- Runs, arming, skip waits and put-back go.
ALTER TABLE auto_tasks
    ADD COLUMN position     INTEGER,
    ADD COLUMN stop_actions JSONB NOT NULL DEFAULT '[]',
    ADD COLUMN active_since TIMESTAMPTZ,
    ADD COLUMN pending_stop JSONB;

UPDATE auto_tasks t SET position = o.rn
FROM (SELECT id, row_number() OVER (ORDER BY priority DESC, id) AS rn FROM auto_tasks) o
WHERE t.id = o.id;

-- No guesses: THEN off becomes the stop value power off; restore and none
-- become no stop values (the owner declares them in the task editor).
UPDATE auto_tasks SET stop_actions = '[{"kind":"power","on":false}]'
WHERE then_mode = 'off' AND until_tree IS NOT NULL;

ALTER TABLE auto_tasks ALTER COLUMN position SET NOT NULL;
ALTER TABLE auto_tasks RENAME COLUMN until_tree TO stop_tree;
ALTER TABLE auto_tasks RENAME COLUMN limit_minutes TO run_minutes;
ALTER TABLE auto_tasks
    DROP COLUMN priority,
    DROP COLUMN then_mode,
    DROP COLUMN armed,
    DROP COLUMN blocked,
    DROP COLUMN rearm_at;

-- A run in progress at the switch-over becomes its task's state: a running
-- task is active since it started; a put-back in progress becomes pending
-- stop values.
UPDATE auto_tasks t SET active_since = (r.data->>'startedAt')::timestamptz
FROM auto_run r
WHERE r.data->>'phase' = 'running' AND t.id = (r.data->>'taskId')::bigint;
UPDATE auto_tasks t SET
    pending_stop = (SELECT jsonb_object_agg(e.key, jsonb_build_object('value', e.value, 'at', r.data->>'startedAt'))
                    FROM jsonb_each(r.data->'expected') e)
FROM auto_run r
WHERE r.data->>'phase' = 'restoring' AND t.id = (r.data->>'taskId')::bigint;

DROP TABLE auto_run;

-- History of event kinds and alerts the new engine no longer has.
DELETE FROM events
WHERE kind IN ('task_rearmed', 'task_skipped', 'task_restored', 'task_restore_failed', 'task_started', 'task_fired')
   OR kind LIKE 'task_finished:%';
DELETE FROM alerts
WHERE key IN ('task_limit_reached', 'task_restore_failed', 'task_snapshot_mode_unknown', 'task_snapshot_settings');

-- +goose Down
-- Not reversible: the old engine's run and arming state cannot be rebuilt.
SELECT 1;
