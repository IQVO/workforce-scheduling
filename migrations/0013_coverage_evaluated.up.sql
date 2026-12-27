-- The last CoverageEvaluated raised for a coverage row: the heads it required and the heads scheduled on its path, as the
-- event said them; both 0 until one was raised (a key that requires nothing and has nothing scheduled says nothing a consumer
-- lacks). A row is evaluated again when either differs from the heads it holds now (a draft roster, the version of the plan and
-- the gap, a function of the two, are not news), so an idempotent recompute announces nothing. Rows that exist before this
-- migration are evaluated once, at the version they hold, by their next recompute.

ALTER TABLE coverage ADD COLUMN evaluated_required INTEGER NOT NULL DEFAULT 0, ADD COLUMN evaluated_published INTEGER NOT NULL DEFAULT 0;

ALTER TABLE coverage ADD CONSTRAINT coverage_evaluated_check CHECK (evaluated_required >= 0 AND evaluated_published >= 0);
