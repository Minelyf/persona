-- The manager reads the legacy facts until an FSM writer materializes a state.
-- Adding nullable state and constant epoch defaults leaves existing rows intact.
ALTER TABLE todos
    ADD COLUMN lifecycle text,
    ADD COLUMN close_reason text,
    ADD COLUMN execution_state text,
    ADD COLUMN reopen_epoch bigint NOT NULL DEFAULT 0 CHECK (reopen_epoch >= 0),
    ADD COLUMN run_epoch bigint NOT NULL DEFAULT 0 CHECK (run_epoch >= 0),
    ADD COLUMN execution_ask_id text,
    ADD COLUMN execution_wait_actor text,
    ADD COLUMN execution_can_wait boolean,
    ADD COLUMN execution_wait_source text,
    ADD COLUMN execution_wait_ref text,
    ADD COLUMN execution_wake text,
    ADD COLUMN execution_wake_at bigint,
    ADD COLUMN state_legacy_basis jsonb,
    ADD COLUMN state_revision bigint NOT NULL DEFAULT 0 CHECK (state_revision >= 0),
    ADD CONSTRAINT todos_state_legacy_basis_valid CHECK (
        jsonb_typeof(state_legacy_basis) = 'array'
        AND jsonb_typeof(state_legacy_basis->0) IS NOT DISTINCT FROM 'array'
        AND jsonb_typeof(state_legacy_basis->1) IS NOT DISTINCT FROM 'array'
        AND state_legacy_basis->2 IS NULL
        OR state_legacy_basis IS NULL
    ),
    ADD CONSTRAINT todos_lifecycle_valid CHECK (lifecycle IN ('open', 'someday', 'delivered', 'closed', 'cancelled')),
    ADD CONSTRAINT todos_close_reason_valid CHECK (
        (lifecycle IS NOT DISTINCT FROM 'closed') = (close_reason IS NOT NULL)
        AND close_reason IN ('user_done', 'accepted', 'concern_reported', 'merged_into')
    ),
    ADD CONSTRAINT todos_execution_state_valid CHECK (execution_state IN (
        'idle', 'queued', 'running', 'waiting_agent_input', 'waiting_owner', 'waiting_external', 'needs_review', 'start_failed'
    )),
    ADD CONSTRAINT todos_execution_ask_valid CHECK (
        COALESCE(execution_state IN ('waiting_agent_input', 'waiting_owner'), false) = (execution_ask_id IS NOT NULL)
        AND (execution_state IS NOT DISTINCT FROM 'waiting_agent_input') = (execution_wait_actor IS NOT NULL)
        AND (execution_state IS NOT DISTINCT FROM 'waiting_owner') = (execution_can_wait IS NOT NULL)
        AND execution_ask_id <> '' AND execution_wait_actor IN ('supervisor', 'owner')
    ),
    ADD CONSTRAINT todos_execution_wake_valid CHECK (
        (execution_state IS NOT DISTINCT FROM 'waiting_external') = (execution_wait_source IS NOT NULL)
        AND (execution_state IS NOT DISTINCT FROM 'waiting_external') = (execution_wait_ref IS NOT NULL)
        AND (execution_state IS NOT DISTINCT FROM 'waiting_external') = (execution_wake IS NOT NULL)
        AND (execution_wake IS NOT DISTINCT FROM 'at_time') = (execution_wake_at IS NOT NULL)
        AND execution_wait_source <> '' AND execution_wait_ref <> ''
        AND execution_wake IN ('manual', 'on_event', 'at_time') AND execution_wake_at <> 0
    );
