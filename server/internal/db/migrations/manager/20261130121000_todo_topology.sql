ALTER TABLE todos
    ADD COLUMN split_from text NOT NULL DEFAULT '',
    ADD COLUMN merged_into text NOT NULL DEFAULT '';

ALTER TABLE todo_blockers
    DROP CONSTRAINT todo_blockers_state_check,
    DROP CONSTRAINT todo_blockers_kind_check,
    ADD COLUMN edge_epoch bigint NOT NULL DEFAULT 1 CHECK (edge_epoch > 0),
    ADD COLUMN observed_at timestamptz CHECK (observed_at >= created_at),
    ADD COLUMN legacy_after boolean NOT NULL DEFAULT false;

UPDATE todo_blockers
SET state = 'satisfied', observed_at = GREATEST(resolved_at, created_at)
WHERE state = 'resolved';

-- B1 retired merge-train waits. Preserve the receipts as terminal history.
UPDATE todo_blockers
SET state = 'cancelled', wake_pending = false, resolved_at = NULL
WHERE kind = 'merge_train';

UPDATE todo_blockers
SET kind = CASE kind
    WHEN 'todo_stage' THEN 'todo_done'
    WHEN 'write_conflict' THEN 'todo_done'
    WHEN 'external_pr' THEN 'pr_merged'
    ELSE 'manual_wait'
END
WHERE kind NOT IN ('todo_done', 'pr_merged', 'manual_wait');

-- Collapse legacy aliases of the same live wait before giving the graph a unique live edge.
WITH duplicate_edges AS (
    SELECT id, row_number() OVER (
        PARTITION BY todo_id, kind, CASE WHEN kind = 'pr_merged' THEN lower(rtrim(target_ref, '/')) ELSE target_ref END
        ORDER BY (state = 'active') DESC, wake_pending DESC, created_at, id
    ) AS position
    FROM todo_blockers WHERE state <> 'cancelled'
)
UPDATE todo_blockers AS edge
SET state = 'cancelled', wake_pending = false, resolved_at = NULL
FROM duplicate_edges
WHERE edge.id = duplicate_edges.id AND duplicate_edges.position > 1;

CREATE UNIQUE INDEX todo_blockers_live_target_idx ON todo_blockers (
    todo_id, kind, (CASE WHEN kind = 'pr_merged' THEN lower(rtrim(target_ref, '/')) ELSE target_ref END)
) WHERE state <> 'cancelled';

-- Bring in already approved waits that predate transactional blocker binding.
WITH queued_prs AS (
    SELECT t.id AS todo_id, ref, plan.created_at
    FROM task_plans plan
    CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(plan.tasks) = 'array' THEN plan.tasks ELSE '[]' END) AS task(value)
    JOIN todos t ON t.id = task.value->>'todo_id'
    CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(task.value->'blocked_by_pr') = 'array' THEN task.value->'blocked_by_pr' ELSE '[]' END) AS pr(ref)
    WHERE plan.state = 'started' AND jsonb_typeof(task.value->'queue') = 'object' AND ref <> ''
)
INSERT INTO todo_blockers (id, todo_id, kind, target_ref, created_at, updated_at)
SELECT 'blk_' || md5(todo_id || ':pr_merged:' || lower(rtrim(ref, '/'))), todo_id, 'pr_merged', ref, created_at, created_at
FROM queued_prs q
WHERE NOT EXISTS (
    SELECT 1 FROM todo_blockers b
    WHERE b.todo_id = q.todo_id AND b.kind = 'pr_merged' AND lower(rtrim(b.target_ref, '/')) = lower(rtrim(q.ref, '/'))
)
ON CONFLICT DO NOTHING;

UPDATE todo_blockers AS edge
SET legacy_after = true
FROM todos AS t
WHERE edge.todo_id = t.id AND edge.kind = 'todo_done' AND edge.state <> 'cancelled' AND edge.target_ref = ANY(t.after_ids);

INSERT INTO todo_blockers (id, todo_id, kind, target_ref, legacy_after, created_at, updated_at)
SELECT 'blk_' || md5(t.id || ':todo_done:' || dep), t.id, 'todo_done', dep, true, t.created_at, t.created_at
FROM todos t CROSS JOIN LATERAL unnest(t.after_ids) AS deps(dep)
WHERE dep <> '' AND dep <> t.id
ON CONFLICT DO NOTHING;

-- Legacy readiness used to see a reopened upstream even when its edge was already resolved.
UPDATE todo_blockers AS edge
SET state = 'active', edge_epoch = edge.edge_epoch + 1, updated_at = upstream.reopened_at,
    observed_at = NULL, resolved_at = NULL, wake_pending = false
FROM todos AS downstream, todos AS upstream
WHERE edge.kind = 'todo_done' AND edge.state = 'satisfied' AND edge.todo_id = downstream.id
  AND edge.target_ref = upstream.id AND upstream.done_at IS NULL AND upstream.reopened_at > edge.resolved_at
  AND downstream.done_at IS NULL AND COALESCE(downstream.execution_state, 'idle') IN ('idle', 'queued', 'start_failed')
  AND NOT EXISTS (SELECT 1 FROM todo_agents AS agent WHERE agent.todo_id = downstream.id AND agent.start_error = '');

ALTER TABLE todo_blockers
    ADD CONSTRAINT todo_blockers_kind_check CHECK (kind IN ('todo_done', 'pr_merged', 'manual_wait')),
    ADD CONSTRAINT todo_blockers_state_check CHECK (state IN ('active', 'satisfied', 'cancelled')),
    ADD CONSTRAINT todo_blockers_observation_check CHECK (state <> 'satisfied' OR observed_at IS NOT NULL),
    ADD CONSTRAINT todo_blockers_active_receipt_check CHECK (state <> 'active' OR (observed_at IS NULL AND NOT wake_pending));
