-- Empty for existing submissions and writers without tagged projection support.
ALTER TABLE share_submission_receipts ADD COLUMN input_tag text NOT NULL DEFAULT '';
