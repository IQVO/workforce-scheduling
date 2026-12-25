-- The adherence of the roster: whether the associates of a PUBLISHED schedule came to work as scheduled.
--
-- attendance_records is the local copy of workforce-management's AssociateShiftStarted and AssociateShiftEnded, one row
-- per CloudEvents id (the primary key: a second delivery of an id is refused by the claim in consumed_events, which is
-- written in the same transaction, and by this key). occurred_at is the instant the producer stamped (UTC, microseconds).
-- site is NULL when the producer omitted site_code (a roster entry created before the site was recorded): such a fact is
-- kept and counted and feeds no adherence row.
--
-- schedule_adherence is the read model: one row per assignment of a published schedule, recomputed from the assignment
-- table and the attendance copy in the same transaction as whatever made it stale (a publication, an amendment, a fact,
-- the sweeper). The row snapshots the window of the shift; status says the verdict; started_at and ended_at are the
-- first start and the last end matched to the assignment; last_missed_announced is the status last announced through
-- ScheduleAdherenceMissed (NULL while none was) and version moves by one on every change of what the row says. There is
-- no foreign key to the calendar or to the schedule: the recompute is what keeps the row in line, and a row of an
-- assignment that was removed is kept, cancelled.
--
-- Every opaque key is COLLATE "C": the ORDER BY and the keyset comparison of the listings follow byte order, the order
-- the in-memory twin and the domain use.

CREATE TABLE attendance_records (
    event_id     TEXT COLLATE "C" NOT NULL,
    associate_id TEXT COLLATE "C" NOT NULL,
    site         TEXT COLLATE "C",
    kind         TEXT        NOT NULL,
    occurred_at  TIMESTAMPTZ NOT NULL,
    received_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (event_id),
    CONSTRAINT attendance_records_event_check CHECK (octet_length(event_id) BETWEEN 1 AND 256),
    CONSTRAINT attendance_records_associate_check CHECK (octet_length(associate_id) BETWEEN 1 AND 64),
    CONSTRAINT attendance_records_site_check CHECK (site IS NULL OR octet_length(site) BETWEEN 1 AND 64),
    CONSTRAINT attendance_records_kind_check CHECK (kind IN ('started', 'ended')),
    -- an instant that is a real one: 'infinity' sorts after every fact and would never leave a recompute's window
    CONSTRAINT attendance_records_instants_check CHECK (isfinite(occurred_at) AND isfinite(received_at))
);

-- The facts a recompute reads: one associate at one site over a span of instants.
CREATE INDEX attendance_records_by_associate ON attendance_records (associate_id, site, occurred_at) WHERE site IS NOT NULL;
-- The facts that name no site, in the byte order of their id.
CREATE INDEX attendance_records_unmatched ON attendance_records (event_id) WHERE site IS NULL;

CREATE TABLE schedule_adherence (
    scheduled_shift_id    UUID        NOT NULL,
    associate_id          TEXT COLLATE "C" NOT NULL,
    site                  TEXT COLLATE "C" NOT NULL,
    -- the schedule the assignment belongs to.
    from_date             DATE        NOT NULL,
    to_date               DATE        NOT NULL,
    -- the local day the shift starts on, and its window as two instants.
    shift_date            DATE        NOT NULL,
    scheduled_start       TIMESTAMPTZ NOT NULL,
    scheduled_end         TIMESTAMPTZ NOT NULL,
    status                TEXT        NOT NULL,
    started_at            TIMESTAMPTZ,
    ended_at              TIMESTAMPTZ,
    minutes_late          INTEGER     NOT NULL,
    minutes_early         INTEGER     NOT NULL,
    evaluated_at          TIMESTAMPTZ NOT NULL,
    version               BIGINT      NOT NULL,
    last_missed_announced TEXT,
    PRIMARY KEY (scheduled_shift_id, associate_id),
    CONSTRAINT schedule_adherence_site_check CHECK (octet_length(site) BETWEEN 1 AND 64),
    CONSTRAINT schedule_adherence_associate_check CHECK (octet_length(associate_id) BETWEEN 1 AND 64),
    CONSTRAINT schedule_adherence_period_check CHECK (to_date >= from_date AND shift_date BETWEEN from_date AND to_date),
    CONSTRAINT schedule_adherence_window_check CHECK (scheduled_end > scheduled_start),
    CONSTRAINT schedule_adherence_status_check CHECK (status IN ('pending', 'on_time', 'late', 'no_show', 'early_leave', 'cancelled')),
    -- a start is matched exactly when the verdict rests on one; an end only ever belongs to a start.
    CONSTRAINT schedule_adherence_started_check CHECK ((status IN ('on_time', 'late', 'early_leave')) = (started_at IS NOT NULL)),
    CONSTRAINT schedule_adherence_ended_check CHECK (ended_at IS NULL OR started_at IS NOT NULL),
    -- minutes are measured from a start (late) and from an end (early), so a row with no start has none, and an end the
    -- verdict rests on is there; an end never comes before its start.
    CONSTRAINT schedule_adherence_minutes_late_check CHECK (started_at IS NOT NULL OR (minutes_late = 0 AND minutes_early = 0)),
    CONSTRAINT schedule_adherence_minutes_early_check CHECK (minutes_early = 0 OR ended_at IS NOT NULL),
    CONSTRAINT schedule_adherence_early_leave_check CHECK (status <> 'early_leave' OR ended_at IS NOT NULL),
    CONSTRAINT schedule_adherence_order_check CHECK (ended_at IS NULL OR ended_at >= started_at),
    CONSTRAINT schedule_adherence_cancelled_check CHECK (status <> 'cancelled' OR (minutes_late = 0 AND minutes_early = 0)),
    CONSTRAINT schedule_adherence_minutes_check CHECK (minutes_late >= 0 AND minutes_early >= 0),
    CONSTRAINT schedule_adherence_version_check CHECK (version >= 1),
    CONSTRAINT schedule_adherence_announced_check CHECK (last_missed_announced IS NULL OR last_missed_announced IN ('late', 'no_show')),
    -- a row that is late or a no show has announced exactly that.
    CONSTRAINT schedule_adherence_missed_check CHECK (status NOT IN ('late', 'no_show') OR (last_missed_announced IS NOT NULL AND last_missed_announced = status))
);

-- The rows of one schedule, locked and read by a publication or an amendment.
CREATE INDEX schedule_adherence_by_schedule ON schedule_adherence (site, from_date, to_date, scheduled_shift_id, associate_id);
-- The rows of one associate at one site around an instant, locked and read by a fact that arrived.
CREATE INDEX schedule_adherence_by_associate ON schedule_adherence (associate_id, site, scheduled_start);
-- The sweeper's due query: the rows nothing arrived for, earliest first.
CREATE INDEX schedule_adherence_due ON schedule_adherence (scheduled_start, scheduled_shift_id, associate_id) WHERE status = 'pending';
-- The listings, in the byte order of (site, scheduled shift, associate), whole and by each filter.
CREATE INDEX schedule_adherence_by_site ON schedule_adherence (site, scheduled_shift_id, associate_id);
CREATE INDEX schedule_adherence_by_associate_key ON schedule_adherence (associate_id, site, scheduled_shift_id);
CREATE INDEX schedule_adherence_by_status ON schedule_adherence (status, site, scheduled_shift_id, associate_id);
CREATE INDEX schedule_adherence_by_day ON schedule_adherence (shift_date, site, scheduled_shift_id, associate_id);

-- The assignments of the schedules that are published already get their rows, pending, when the shift has not started
-- yet: no attendance was collected before this migration, so a window that began earlier is never judged.
INSERT INTO schedule_adherence (scheduled_shift_id, associate_id, site, from_date, to_date, shift_date, scheduled_start, scheduled_end,
                                status, minutes_late, minutes_early, evaluated_at, version)
SELECT a.scheduled_shift_id, a.associate_id, a.site, a.from_date, a.to_date, a.shift_date, a.shift_start, a.shift_end, 'pending', 0, 0, now(), 1
FROM work_schedule_assignments a
JOIN work_schedules s ON s.site = a.site AND s.from_date = a.from_date AND s.to_date = a.to_date
WHERE s.status = 'PUBLISHED' AND a.shift_start > now();
