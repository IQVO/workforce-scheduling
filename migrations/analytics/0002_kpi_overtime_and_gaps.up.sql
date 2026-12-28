-- The overtime share and the gap announcements of the KPI projection (ADR 0023). Still a projection of the service's own events,
-- still disposable: rebuild it by replaying the topic from offset 0 into an empty database.
--
-- Overtime is computed per SHIFT: the minutes of a shift beyond the regular shift of its site are overtime. An assignment row
-- keeps the length of its shift and the regular shift that was in effect WHEN IT WAS PROJECTED, so a policy that changes later
-- never rewrites what was projected, and a replay in the same order lands on the same figures. No column holds an associate,
-- a week of an associate or a sum per associate: a weekly overtime would need one and is out of scope.

-- The regular shift of a site as WorkRulePolicyChanged last said it (highest version); NULL is a policy that defines none.
CREATE TABLE kpi_work_rules (
    site                  text   NOT NULL COLLATE "C" PRIMARY KEY,
    regular_shift_minutes int    CHECK (regular_shift_minutes IS NULL OR (regular_shift_minutes >= 60 AND regular_shift_minutes <= 960)),
    version               bigint NOT NULL CHECK (version >= 1)
);

ALTER TABLE kpi_assignments
    ADD COLUMN shift_minutes   int NOT NULL DEFAULT 0 CHECK (shift_minutes >= 0 AND shift_minutes <= 960),
    ADD COLUMN regular_minutes int CHECK (regular_minutes IS NULL OR (regular_minutes >= 60 AND regular_minutes <= 960));

-- The last CoverageGapDetected of a (scheduled shift, path) (highest version): the count of gap announcements that are open.
-- The coverage itself is kpi_coverage, written by CoverageEvaluated alone.
CREATE TABLE kpi_coverage_gaps (
    scheduled_shift_id text   NOT NULL COLLATE "C",
    path_id            text   NOT NULL COLLATE "C",
    site               text   NOT NULL COLLATE "C",
    gap_heads          int    NOT NULL CHECK (gap_heads >= 0),
    version            bigint NOT NULL CHECK (version >= 1),
    PRIMARY KEY (scheduled_shift_id, path_id)
);
