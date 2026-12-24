DROP INDEX IF EXISTS work_schedule_assignments_shift;
DROP INDEX IF EXISTS work_schedule_assignments_associate_day;
DROP TABLE IF EXISTS work_schedule_assignments;
DROP TABLE IF EXISTS work_schedules;
-- btree_gist is left installed: another database object may use it, and an extension is not ours to drop.
