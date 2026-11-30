CREATE INDEX IF NOT EXISTS assistant_feed_machine_handoff_pending
    ON assistant_feed (at, id)
    WHERE kind = 'machine_handoff' AND body->>'state' = 'pending';

CREATE INDEX IF NOT EXISTS assistant_feed_machine_handoff_updated
    ON assistant_feed (conversation, updated_at)
    WHERE kind = 'machine_handoff';
