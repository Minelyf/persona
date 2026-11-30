-- A receipt and its recoverable input are one row. Terminal receipts retain the
-- provider ID for deduplication and release the message body and attachments.
CREATE TABLE IF NOT EXISTS plugin_channel_admissions (
    seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id text NOT NULL,
    message_id text NOT NULL,
    topic_id text NOT NULL,
    generation bigint NOT NULL CHECK (generation >= 0),
    idle_ttl bigint NOT NULL,
    payload bytea,
    checkpoint bytea,
    revision bigint NOT NULL DEFAULT 0,
    state text NOT NULL DEFAULT 'accepted' CHECK (state IN ('accepted', 'delivered', 'failed')),
    notice text NOT NULL DEFAULT '',
    UNIQUE (channel_id, message_id),
    CHECK ((state = 'accepted') = (payload IS NOT NULL)),
    CHECK (state = 'accepted' OR checkpoint IS NULL)
);

CREATE INDEX IF NOT EXISTS plugin_channel_admissions_pending
    ON plugin_channel_admissions (seq) WHERE state = 'accepted';

CREATE INDEX IF NOT EXISTS plugin_channel_admissions_notices
    ON plugin_channel_admissions (seq) WHERE notice <> '';
