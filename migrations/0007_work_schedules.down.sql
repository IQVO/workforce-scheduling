DROP INDEX IF EXISTS work_schedule_assignments_shift;
DROP INDEX IF EXISTS work_schedule_assignments_associate_day;
DROP TABLE IF EXISTS work_schedule_assignments;
DROP TABLE IF EXISTS work_schedules;
-- btree_gist belongs to migration 0006 and goes with its down.
