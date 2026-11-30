-- A segment's execution identity is its spec (docs/assistant/execution-spec.md "Execution identity"): the runtime and
-- channel beside the model and effort. Empty means a segment written before specs, read through its launcher alias.
ALTER TABLE conversation_segments
 ADD COLUMN IF NOT EXISTS runtime text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS channel text NOT NULL DEFAULT '';
