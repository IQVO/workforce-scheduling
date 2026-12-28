DROP TABLE IF EXISTS kpi_coverage_gaps;
ALTER TABLE kpi_assignments DROP COLUMN IF EXISTS regular_minutes, DROP COLUMN IF EXISTS shift_minutes;
DROP TABLE IF EXISTS kpi_work_rules;
