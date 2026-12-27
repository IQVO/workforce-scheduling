ALTER TABLE coverage DROP CONSTRAINT coverage_evaluated_check;
ALTER TABLE coverage DROP COLUMN evaluated_required, DROP COLUMN evaluated_published;
