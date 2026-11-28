-- +goose Up
-- An error condition says which error it checks (last or current); there is no
-- hidden default any more. Conditions saved without it meant the last error.
-- jsonb prints keys shortest first, so an error condition without "which"
-- always ends in "kind": "error"}.
UPDATE auto_tasks
SET when_tree = replace(when_tree::text, '"kind": "error"}', '"kind": "error", "which": "last"}')::jsonb
WHERE when_tree::text LIKE '%"kind": "error"}%';
UPDATE auto_tasks
SET stop_tree = replace(stop_tree::text, '"kind": "error"}', '"kind": "error", "which": "last"}')::jsonb
WHERE stop_tree::text LIKE '%"kind": "error"}%';

-- +goose Down
SELECT 1;
