-- The optional regular shift of a site's work rules: the length of one shift, in minutes, up to which the minutes are regular
-- (the minutes of a shift beyond it are overtime). NULL means the site defines none; the aggregate's zero is stored as NULL.
--
-- The CHECK mirrors the domain (internal/domain/rules): at least 60 minutes and at most the longest shift of the same row.
-- It is a threshold of one shift, not of a week or a person. Existing rows are untouched and keep NULL.

ALTER TABLE work_rule_policies ADD COLUMN regular_shift_minutes INTEGER;

ALTER TABLE work_rule_policies ADD CONSTRAINT work_rule_policies_regular_shift_check
    CHECK (regular_shift_minutes IS NULL OR (regular_shift_minutes >= 60 AND regular_shift_minutes <= max_shift_minutes));
