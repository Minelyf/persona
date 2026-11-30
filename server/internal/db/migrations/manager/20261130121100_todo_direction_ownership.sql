-- A saved empty direction is an explicit unassigned placement. Older rows with an
-- empty direction can still use the legacy projection.
ALTER TABLE todos ADD COLUMN direction_stored boolean NOT NULL DEFAULT false;
