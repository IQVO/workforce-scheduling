-- The work schedule: the roster of one site for one period of 1 to 42 days, and the assignments in it (an
-- associate on a scheduled shift). The schedule row carries the status, the version that guards every
-- UPDATE and the counter of late changes; the assignment rows are synchronised inside the transaction of
-- the save, so a reader never sees a schedule with half of its assignments.
--
-- Two rules are enforced by the database itself, because the aggregate of one schedule cannot see the other
-- schedules and two requests can race: no two schedules of one site cover a common day, and one associate is
-- never on two shifts whose windows overlap, in any schedule of any site. Both are EXCLUDE constraints, which
-- the database checks against the rows other transactions have written and, where one of them is still
-- uncommitted, after waiting for its outcome. That is why they need the btree_gist extension (migration 0006, a
-- file of its own so that a role that may not create extensions fails on that one statement and leaves this
-- schema untouched): it lets a gist index compare TEXT with = next to a range with &&. A read-then-write check
-- in Go would let two concurrent requests both pass.
--
-- Keys and names that are compared or ordered in Go use the "C" collation, so ORDER BY and the keyset
-- comparison follow byte order, the order the in-memory twin and the domain use. Instants are timestamptz
-- (microseconds, stored as UTC) and days are `date` values: nothing here depends on the session time zone.

CREATE TABLE work_schedules (
    site         TEXT COLLATE "C" NOT NULL,
    -- the first and the last day of the period, both inclusive.
    from_date    DATE        NOT NULL,
    to_date      DATE        NOT NULL,
    status       TEXT        NOT NULL,
    -- version starts at 1, grows by one per accepted command and guards every UPDATE.
    version      BIGINT      NOT NULL,
    -- the changes of a published schedule that came inside the notice days of the policy.
    late_changes INTEGER     NOT NULL,
    opened_at    TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL,
    -- present when, and only when, the schedule is published.
    published_at TIMESTAMPTZ,
    PRIMARY KEY (site, from_date, to_date),
    CONSTRAINT work_schedules_site_check CHECK (octet_length(site) BETWEEN 1 AND 64),
    CONSTRAINT work_schedules_period_check CHECK (to_date >= from_date AND to_date - from_date <= 41),
    CONSTRAINT work_schedules_status_check CHECK (status IN ('DRAFT', 'PUBLISHED')),
    CONSTRAINT work_schedules_version_check CHECK (version >= 1),
    CONSTRAINT work_schedules_late_changes_check CHECK (late_changes >= 0),
    CONSTRAINT work_schedules_published_check CHECK ((status = 'PUBLISHED') = (published_at IS NOT NULL)),
    CONSTRAINT work_schedules_instants_check CHECK (updated_at >= opened_at),
    -- one site never has two schedules that cover the same day.
    CONSTRAINT work_schedules_no_overlapping_periods EXCLUDE USING gist (site WITH =, daterange(from_date, to_date, '[]') WITH &&)
);

CREATE TABLE work_schedule_assignments (
    site               TEXT COLLATE "C" NOT NULL,
    from_date          DATE        NOT NULL,
    to_date            DATE        NOT NULL,
    associate_id       TEXT COLLATE "C" NOT NULL,
    scheduled_shift_id UUID        NOT NULL,
    -- the qualification of the path the associate is meant to work; empty when there is none.
    intended_path      TEXT COLLATE "C" NOT NULL DEFAULT '',
    -- the local day the shift starts on, and its window as two instants.
    shift_date         DATE        NOT NULL,
    shift_start        TIMESTAMPTZ NOT NULL,
    shift_end          TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (site, from_date, to_date, associate_id, scheduled_shift_id),
    -- the assignments belong to the schedule row and go with it.
    FOREIGN KEY (site, from_date, to_date) REFERENCES work_schedules (site, from_date, to_date) ON DELETE CASCADE,
    CONSTRAINT work_schedule_assignments_associate_check CHECK (octet_length(associate_id) BETWEEN 1 AND 64),
    CONSTRAINT work_schedule_assignments_path_check CHECK (octet_length(intended_path) <= 64),
    CONSTRAINT work_schedule_assignments_window_check CHECK (shift_end > shift_start),
    -- one associate is never on two shifts that overlap, in any schedule of any site. The window is half open:
    -- a shift that ends when the next one starts does not overlap it.
    CONSTRAINT work_schedule_assignments_no_double_booking EXCLUDE USING gist (associate_id WITH =, tstzrange(shift_start, shift_end, '[)') WITH &&)
);

-- The bookings of an associate over a range of days, read by every assignment and every publication.
CREATE INDEX work_schedule_assignments_associate_day ON work_schedule_assignments (associate_id, shift_date);
-- The assignments that stand on a shift the calendar cancelled.
CREATE INDEX work_schedule_assignments_shift ON work_schedule_assignments (scheduled_shift_id);
