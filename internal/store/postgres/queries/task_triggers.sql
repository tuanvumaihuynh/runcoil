-- name: TaskTriggerSync :exec
-- @ids holds a new ID per name, used only when the trigger is new.
WITH removed AS (
    DELETE FROM task_triggers
    WHERE task_id = @task_id::uuid AND event_name <> ALL (@event_names::text[])
)
INSERT INTO task_triggers (id, project_id, task_id, event_name)
SELECT u.id, @project_id::uuid, @task_id::uuid, u.event_name
FROM (SELECT unnest(@event_names::text[]) AS event_name, unnest(@ids::uuid[]) AS id) AS u
ON CONFLICT (task_id, event_name) DO NOTHING;

-- name: TaskTriggerListForEvents :many
-- Read in the processor's transaction, so a batch follows every Register committed
-- before it. A trigger counts only the Events stored after it.
SELECT e.id AS event_id, t.task_id
FROM events e
JOIN task_triggers t ON t.project_id = e.project_id AND t.event_name = e.name
                    AND e.created_at >= t.created_at
WHERE e.id = ANY (@event_ids::uuid[])
ORDER BY e.id, t.task_id;
