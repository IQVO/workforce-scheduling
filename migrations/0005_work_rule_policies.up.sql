-- The work rule policy: one row per site, the five values the scheduler enforces and the version that
-- guards every UPDATE. A policy is replaced, never removed: there is no delete path.
--
-- The site is compared and ordered in Go and in the keyset listing, so it uses the "C" collation: ORDER BY
-- and the keyset comparison follow byte order, the order the in-memory twin and the domain use. A default
-- collation orders a1, A1, aa, b1, B2 differently and breaks the keyset between pages.
--
-- The CHECKs mirror the domain (internal/domain/rules): ranges, the weekly cap that must hold the longest
-- shift, and the instants. The longest shift is at most 960 minutes, the ceiling of the shift calendar.
-- Instants are timestamptz (microseconds, stored as UTC): nothing here depends on the session time zone.

CREATE TABLE work_rule_policies (
    site                 TEXT COLLATE "C" PRIMARY KEY,
    max_shift_minutes    INTEGER     NOT NULL,
    min_rest_minutes     INTEGER     NOT NULL,
    max_weekly_minutes   INTEGER     NOT NULL,
    max_consecutive_days INTEGER     NOT NULL,
    publish_notice_days  INTEGER     NOT NULL,
    -- version starts at 1, grows by one per effective change and guards every UPDATE.
    version              BIGINT      NOT NULL,
    defined_at           TIMESTAMPTZ NOT NULL,
    updated_at           TIMESTAMPTZ NOT NULL,
    CONSTRAINT work_rule_policies_site_check CHECK (octet_length(site) BETWEEN 1 AND 64),
    CONSTRAINT work_rule_policies_max_shift_check CHECK (max_shift_minutes BETWEEN 60 AND 960),
    CONSTRAINT work_rule_policies_min_rest_check CHECK (min_rest_minutes BETWEEN 0 AND 2880),
    CONSTRAINT work_rule_policies_max_weekly_check CHECK (max_weekly_minutes BETWEEN 60 AND 10080),
    CONSTRAINT work_rule_policies_max_consecutive_check CHECK (max_consecutive_days BETWEEN 1 AND 31),
    CONSTRAINT work_rule_policies_publish_notice_check CHECK (publish_notice_days BETWEEN 0 AND 60),
    -- a week holds at least one longest shift
    CONSTRAINT work_rule_policies_weekly_holds_shift_check CHECK (max_weekly_minutes >= max_shift_minutes),
    CONSTRAINT work_rule_policies_version_check CHECK (version >= 1),
    CONSTRAINT work_rule_policies_instants_check CHECK (updated_at >= defined_at)
);
