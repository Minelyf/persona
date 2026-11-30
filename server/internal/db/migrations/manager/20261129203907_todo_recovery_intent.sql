-- The checkpoint also owns its latest interruption and any unsettled delivery.
-- Older managers continue reading and writing their existing checkpoint columns.
ALTER TABLE todo_recovery_state
    ADD COLUMN interrupt_epoch text NOT NULL DEFAULT '',
    ADD COLUMN operation_id text NOT NULL DEFAULT '',
    ADD COLUMN report_reason text NOT NULL DEFAULT '';

ALTER TABLE todo_recovery_session_state
    ADD COLUMN interrupt_epoch text NOT NULL DEFAULT '',
    ADD COLUMN operation_id text NOT NULL DEFAULT '',
    ADD COLUMN report_reason text NOT NULL DEFAULT '';

-- Older writers can replace the single checkpoint's session. Its intent
-- belongs to the original session and must never follow the replacement.
CREATE FUNCTION clear_moved_todo_recovery_intent() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.interrupt_epoch := '';
    NEW.operation_id := '';
    NEW.report_reason := '';
    RETURN NEW;
END;
$$;

CREATE TRIGGER todo_recovery_intent_session
BEFORE UPDATE OF machine_id, session_id ON todo_recovery_state
FOR EACH ROW WHEN ((OLD.machine_id, OLD.session_id) IS DISTINCT FROM (NEW.machine_id, NEW.session_id))
EXECUTE FUNCTION clear_moved_todo_recovery_intent();
