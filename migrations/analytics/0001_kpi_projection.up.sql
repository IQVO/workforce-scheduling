-- The KPI projection of workforce-scheduling (ADR 0021): the analytical database, written only by scheduling-projector and
-- read (read-only) by scheduling-reports. Every table is a projection of the service's own events on
-- warehouse.workforce-scheduling.events: disposable, rebuilt by replaying the topic from offset 0 into an empty database.
--
-- No table holds an associate id: an assignment is a row of a one-way reference (32 hex digits), so a report cannot
-- expose an associate, whatever a query says. Text columns are COLLATE "C" so every order is the order of the bytes.

-- Every event applied, once: the dedupe on the CloudEvents id and the freshness of the reports (the time of the newest).
CREATE TABLE kpi_consumed_events (
    event_id   text        NOT NULL COLLATE "C" PRIMARY KEY,
    event_type text        NOT NULL COLLATE "C",
    event_time timestamptz NOT NULL,
    applied_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX kpi_consumed_events_by_time ON kpi_consumed_events (event_time DESC);

-- A scheduled shift as the calendar last announced it (highest version): the day every report is cut by.
CREATE TABLE kpi_shifts (
    scheduled_shift_id text    NOT NULL COLLATE "C" PRIMARY KEY,
    site               text    NOT NULL COLLATE "C",
    shift_date         date    NOT NULL,
    shift_code         text    NOT NULL COLLATE "C",
    cancelled          boolean NOT NULL,
    version            bigint  NOT NULL CHECK (version >= 1)
);
CREATE INDEX kpi_shifts_by_site_date ON kpi_shifts (site, shift_date, scheduled_shift_id);

-- The heads a plan requires and the heads of the published rosters, per shift and path (highest version).
CREATE TABLE kpi_coverage (
    scheduled_shift_id text   NOT NULL COLLATE "C",
    path_id            text   NOT NULL COLLATE "C",
    site               text   NOT NULL COLLATE "C",
    required_heads     int    NOT NULL CHECK (required_heads >= 0),
    published_heads    int    NOT NULL CHECK (published_heads >= 0),
    version            bigint NOT NULL CHECK (version >= 1),
    PRIMARY KEY (scheduled_shift_id, path_id)
);

-- One row per assignment: whether it stands (the roster events) and how it missed (the adherence events), each with its own
-- version. associate_ref is a one-way reference, never the id.
CREATE TABLE kpi_assignments (
    scheduled_shift_id text        NOT NULL COLLATE "C",
    associate_ref      text        NOT NULL COLLATE "C" CHECK (associate_ref ~ '^[0-9a-f]{32}$'),
    present            boolean     NOT NULL DEFAULT false,
    shift_start        timestamptz,
    assign_version     bigint      NOT NULL DEFAULT 0 CHECK (assign_version >= 0),
    miss_outcome       text        CHECK (miss_outcome IN ('late', 'no_show')),
    miss_version       bigint      NOT NULL DEFAULT 0 CHECK (miss_version >= 0),
    PRIMARY KEY (scheduled_shift_id, associate_ref)
);

-- A change made inside the notice window, one row per event (the event id is the key, so a replay adds nothing).
CREATE TABLE kpi_late_changes (
    event_id           text NOT NULL COLLATE "C" PRIMARY KEY,
    scheduled_shift_id text NOT NULL COLLATE "C",
    kind               text NOT NULL CHECK (kind IN ('added', 'removed'))
);
CREATE INDEX kpi_late_changes_by_shift ON kpi_late_changes (scheduled_shift_id);

-- A flex offer in its latest state (highest version).
CREATE TABLE kpi_flex_offers (
    flex_offer_id      text   NOT NULL COLLATE "C" PRIMARY KEY,
    site               text   NOT NULL COLLATE "C",
    scheduled_shift_id text   NOT NULL COLLATE "C",
    path_id            text   NOT NULL COLLATE "C",
    kind               text   NOT NULL CHECK (kind IN ('VET', 'VTO')),
    heads_offered      int    NOT NULL CHECK (heads_offered >= 1),
    heads_accepted     int    NOT NULL CHECK (heads_accepted >= 0 AND heads_accepted <= heads_offered),
    close_reason       text   COLLATE "C",
    version            bigint NOT NULL CHECK (version >= 1)
);
CREATE INDEX kpi_flex_offers_by_shift ON kpi_flex_offers (scheduled_shift_id);
