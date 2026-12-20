-- The shift calendar: shift patterns (the recurring definitions) and scheduled shifts (the
-- dated occurrences). The whole snapshot of an aggregate lives in one row.
--
-- Text keys and codes that are compared or ordered in Go use the "C" collation so ORDER BY
-- follows byte order, the order the in-memory twin uses.
--
-- Nothing here depends on the session time zone: instants are timestamptz (stored as UTC),
-- the offset of each instant is stored beside it, and dates are `date` values.

CREATE TABLE shift_patterns (
    site             TEXT COLLATE "C" NOT NULL,
    code             TEXT COLLATE "C" NOT NULL,
    name             TEXT        NOT NULL,
    zone             TEXT        NOT NULL,
    -- weekdays follow Go's time.Weekday: 0 is Sunday, 6 is Saturday; sorted, no repeats.
    weekdays         SMALLINT[]  NOT NULL,
    -- local clock times, HH:MM; the end may be earlier than the start when the shift crosses midnight.
    start_time       TEXT        NOT NULL,
    end_time         TEXT        NOT NULL,
    crosses_midnight BOOLEAN     NOT NULL,
    -- [{"offset_minutes": int, "minutes": int, "paid": bool}], minutes counted from the shift start.
    breaks           JSONB       NOT NULL DEFAULT '[]'::jsonb,
    status           TEXT        NOT NULL,
    -- version starts at 1, grows by one per accepted change and guards every UPDATE.
    version          BIGINT      NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (site, code),
    CONSTRAINT shift_patterns_site_check CHECK (site <> ''),
    CONSTRAINT shift_patterns_code_check CHECK (char_length(code) BETWEEN 1 AND 32),
    CONSTRAINT shift_patterns_name_check CHECK (char_length(name) BETWEEN 1 AND 60),
    CONSTRAINT shift_patterns_weekdays_check CHECK (
        cardinality(weekdays) BETWEEN 1 AND 7 AND weekdays <@ ARRAY[0, 1, 2, 3, 4, 5, 6]::SMALLINT[]),
    CONSTRAINT shift_patterns_start_time_check CHECK (start_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    CONSTRAINT shift_patterns_end_time_check CHECK (end_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    CONSTRAINT shift_patterns_breaks_check CHECK (jsonb_typeof(breaks) = 'array' AND jsonb_array_length(breaks) <= 4),
    CONSTRAINT shift_patterns_status_check CHECK (status IN ('ACTIVE', 'RETIRED')),
    CONSTRAINT shift_patterns_version_check CHECK (version >= 1)
);

CREATE TABLE scheduled_shifts (
    id                   UUID        PRIMARY KEY,
    site                 TEXT COLLATE "C" NOT NULL,
    -- the local date of the shift in the zone of its start: a calendar day, no zone inside.
    shift_date           DATE        NOT NULL,
    code                 TEXT COLLATE "C" NOT NULL,
    start_at             TIMESTAMPTZ NOT NULL,
    end_at               TIMESTAMPTZ NOT NULL,
    -- the zone offset of each instant, seconds east of UTC. A timestamptz keeps the instant
    -- only; the start and the end of one shift can differ across a daylight saving change.
    start_offset_seconds INTEGER     NOT NULL,
    end_offset_seconds   INTEGER     NOT NULL,
    breaks               JSONB       NOT NULL DEFAULT '[]'::jsonb,
    status               TEXT        NOT NULL,
    cancel_reason        TEXT COLLATE "C" NOT NULL DEFAULT '',
    pattern_version      BIGINT      NOT NULL,
    version              BIGINT      NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- The backstop of the natural key. A cancelled shift keeps its row, so it keeps its key.
    CONSTRAINT scheduled_shifts_natural_key UNIQUE (site, shift_date, code),
    CONSTRAINT scheduled_shifts_site_check CHECK (site <> ''),
    CONSTRAINT scheduled_shifts_code_check CHECK (char_length(code) BETWEEN 1 AND 32),
    CONSTRAINT scheduled_shifts_window_check CHECK (end_at > start_at),
    CONSTRAINT scheduled_shifts_offsets_check CHECK (
        start_offset_seconds BETWEEN -86400 AND 86400 AND end_offset_seconds BETWEEN -86400 AND 86400),
    CONSTRAINT scheduled_shifts_breaks_check CHECK (jsonb_typeof(breaks) = 'array' AND jsonb_array_length(breaks) <= 4),
    CONSTRAINT scheduled_shifts_status_check CHECK (status IN ('SCHEDULED', 'CANCELLED')),
    -- a reason when, and only when, the shift is cancelled
    CONSTRAINT scheduled_shifts_cancel_reason_check CHECK ((status = 'CANCELLED') = (cancel_reason <> '')),
    CONSTRAINT scheduled_shifts_pattern_version_check CHECK (pattern_version >= 0),
    CONSTRAINT scheduled_shifts_version_check CHECK (version >= 1)
);

-- The keyset listing: filtered by site and a range of dates, ordered by (shift_date, start_at, id).
CREATE INDEX scheduled_shifts_keyset ON scheduled_shifts (site, shift_date, start_at, id);
