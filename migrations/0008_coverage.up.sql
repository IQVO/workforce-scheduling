-- The coverage of the roster: the heads a labour plan requires against the heads of the published schedules.
--
-- labour_plan_requirements is the local, version-guarded copy of warehouse-planning's LabourPlanCommitted, one row
-- per (site, shift id, path) as the producer keys it. A row is replaced only by a strictly higher version (the
-- upsert's WHERE guard), so a redelivered or reordered older message never rolls the copy back. A plan that names a
-- scheduled shift feeds one coverage row; a legacy plan that names none (scheduled_shift_id is NULL) is only kept.
--
-- coverage is the read model: one row per (scheduled shift, path), recomputed from the assignment table in the same
-- transaction as whatever made it stale. There is no foreign key to the calendar: a plan may arrive for a shift this
-- database does not hold, and the row is kept all the same. gap_heads is a stored value that a CHECK ties to the
-- heads it is made of, last_gap_announced is the gap of the last CoverageGapDetected raised for the row (NULL while
-- none was) and version moves by one on every change of what the row says.
--
-- consumed_events is the claim of a Kafka consumer on a CloudEvents id, written in the transaction that applies the
-- message so a rolled-back apply releases it.
--
-- Every opaque key is COLLATE "C": the ORDER BY and the keyset comparison of the listings follow byte order, the
-- order the in-memory twin and the domain use.

CREATE TABLE labour_plan_requirements (
    site               TEXT COLLATE "C" NOT NULL,
    shift_id           TEXT COLLATE "C" NOT NULL,
    path_id            TEXT COLLATE "C" NOT NULL,
    -- the scheduled shift the plan names; NULL for a legacy plan that carries only the shift id.
    scheduled_shift_id UUID,
    planned_heads      INTEGER          NOT NULL,
    hours              DOUBLE PRECISION NOT NULL,
    shift_start        TIMESTAMPTZ,
    heads_source       TEXT             NOT NULL,
    version            BIGINT           NOT NULL,
    received_at        TIMESTAMPTZ      NOT NULL,
    PRIMARY KEY (site, shift_id, path_id),
    CONSTRAINT labour_plan_requirements_site_check CHECK (octet_length(site) BETWEEN 1 AND 64),
    CONSTRAINT labour_plan_requirements_shift_check CHECK (octet_length(shift_id) BETWEEN 1 AND 64),
    CONSTRAINT labour_plan_requirements_path_check CHECK (octet_length(path_id) BETWEEN 1 AND 64),
    CONSTRAINT labour_plan_requirements_heads_check CHECK (planned_heads >= 0),
    CONSTRAINT labour_plan_requirements_hours_check CHECK (hours > 0),
    CONSTRAINT labour_plan_requirements_source_check CHECK (heads_source IN ('request', 'forecast')),
    CONSTRAINT labour_plan_requirements_version_check CHECK (version >= 1)
);

-- The plans that name a shift, found by the coverage row they feed.
CREATE INDEX labour_plan_requirements_scheduled ON labour_plan_requirements (scheduled_shift_id, path_id) WHERE scheduled_shift_id IS NOT NULL;
-- The legacy plans, listed in the byte order of their key.
CREATE INDEX labour_plan_requirements_unmatched ON labour_plan_requirements (site, shift_id, path_id) WHERE scheduled_shift_id IS NULL;

CREATE TABLE coverage (
    scheduled_shift_id UUID        NOT NULL,
    path_id            TEXT COLLATE "C" NOT NULL,
    site               TEXT COLLATE "C" NOT NULL,
    required_heads     INTEGER     NOT NULL,
    -- the version of the plan the required heads were read from; 0 while no plan names the key.
    required_version   BIGINT      NOT NULL,
    published_heads    INTEGER     NOT NULL,
    draft_heads        INTEGER     NOT NULL,
    gap_heads          INTEGER     NOT NULL,
    -- the plan is of another site than the shift: kept, and never announced.
    site_mismatch      BOOLEAN     NOT NULL,
    last_gap_announced INTEGER,
    version            BIGINT      NOT NULL,
    updated_at         TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (scheduled_shift_id, path_id),
    CONSTRAINT coverage_site_check CHECK (octet_length(site) BETWEEN 1 AND 64),
    CONSTRAINT coverage_path_check CHECK (octet_length(path_id) BETWEEN 1 AND 64),
    CONSTRAINT coverage_required_check CHECK (required_heads >= 0),
    CONSTRAINT coverage_required_version_check CHECK (required_version >= 0 AND (required_version > 0 OR required_heads = 0)),
    CONSTRAINT coverage_published_check CHECK (published_heads >= 0),
    CONSTRAINT coverage_draft_check CHECK (draft_heads >= 0),
    CONSTRAINT coverage_gap_check CHECK (gap_heads = GREATEST(0, required_heads - published_heads)),
    CONSTRAINT coverage_announced_check CHECK (last_gap_announced IS NULL OR last_gap_announced >= 0),
    CONSTRAINT coverage_version_check CHECK (version >= 1)
);

-- The listing, in the byte order of (site, scheduled shift, path), whole and for the open gaps only.
CREATE INDEX coverage_by_site ON coverage (site, scheduled_shift_id, path_id);
CREATE INDEX coverage_open ON coverage (site, scheduled_shift_id, path_id) WHERE gap_heads > 0;
-- The listing of one path across sites and shifts.
CREATE INDEX coverage_by_path ON coverage (path_id, site, scheduled_shift_id);

CREATE TABLE consumed_events (
    consumer    TEXT COLLATE "C" NOT NULL,
    event_id    TEXT COLLATE "C" NOT NULL,
    consumed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer, event_id),
    CONSTRAINT consumed_events_consumer_check CHECK (octet_length(consumer) BETWEEN 1 AND 64),
    CONSTRAINT consumed_events_event_check CHECK (octet_length(event_id) BETWEEN 1 AND 256)
);

-- The recompute counts the assignments of a shift for a path: the index leads with the shift, as the one it
-- replaces did (the assignments that stand on a cancelled shift), and adds the path.
DROP INDEX work_schedule_assignments_shift;
CREATE INDEX work_schedule_assignments_shift_path ON work_schedule_assignments (scheduled_shift_id, intended_path);
