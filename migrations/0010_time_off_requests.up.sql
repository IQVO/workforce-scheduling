-- Time off requests: the span of time an associate asks not to be scheduled, and the decision that makes it count.
--
-- One row per request. The window is two instants (timestamptz, UTC, microseconds), the start included and the end
-- excluded, of whole minutes, at most 366 days of 24 hours and an hour (the length of 366 local days across the clock change
-- that turns the clocks back) and inside the years 2000 to 2100: the domain's own bounds, repeated so a row no code writes is
-- refused. The reason is a code of a closed list, never free text, and there is no health reason in it.
--
-- The state says which stamps the row has: an approval, a decline and a cancellation each set their own instant, once, and the
-- version is one plus the number of stamps, so the CHECK constraints below refuse every combination the code never writes (an
-- approval stamp on a request that is only REQUESTED, a decline stamp on a cancelled one, a version that does not match the
-- decisions taken, a stamp that comes before the one it follows). A cancelled request keeps the approval stamp when it was
-- approved first. updated_at is the latest stamp.
--
-- Only an APPROVED request blocks the roster. Two reads rest on that and on the window: the windows of the approved requests
-- of an associate that overlap a span (read by every assignment and every publication), served by the partial GiST index
-- below, and the assignments of PUBLISHED schedules inside a window (read by an approval), served by the exclusion constraint
-- of work_schedule_assignments (migration 0007), whose index is on (associate_id, the window). Both need btree_gist
-- (migration 0006).
--
-- There is no foreign key and no exclusion constraint between this table and the roster: a request and a schedule are
-- aggregates saved on their own. The rule that an approved request and a live assignment never overlap is kept by the
-- application under the advisory lock of the associate (ADR 0017), the same lock the save of an assignment takes (ADR 0013).
-- Every opaque key is COLLATE "C": the ORDER BY and the keyset comparison of the listing follow byte order, the order the
-- in-memory twin and the domain use.

CREATE TABLE time_off_requests (
    id           UUID        PRIMARY KEY,
    site         TEXT COLLATE "C" NOT NULL,
    associate_id TEXT COLLATE "C" NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    window_end   TIMESTAMPTZ NOT NULL,
    reason_code  TEXT        NOT NULL,
    state        TEXT        NOT NULL,
    version      BIGINT      NOT NULL,
    requested_at TIMESTAMPTZ NOT NULL,
    approved_at  TIMESTAMPTZ,
    declined_at  TIMESTAMPTZ,
    cancelled_at TIMESTAMPTZ,
    updated_at   TIMESTAMPTZ NOT NULL,
    CONSTRAINT time_off_requests_site_check CHECK (octet_length(site) BETWEEN 1 AND 64),
    CONSTRAINT time_off_requests_associate_check CHECK (octet_length(associate_id) BETWEEN 1 AND 64),
    CONSTRAINT time_off_requests_window_check CHECK (window_end > window_start),
    -- whole minutes: the seconds since the epoch are a multiple of 60 (independent of the zone of the session).
    CONSTRAINT time_off_requests_minutes_check CHECK (extract(epoch FROM window_start) % 60 = 0 AND extract(epoch FROM window_end) % 60 = 0),
    -- 366 days and one hour: 527100 minutes.
    CONSTRAINT time_off_requests_length_check CHECK (extract(epoch FROM (window_end - window_start)) <= 31626000),
    CONSTRAINT time_off_requests_years_check CHECK (window_start >= '2000-01-01 00:00:00+00' AND window_end < '2101-01-01 00:00:00+00'),
    CONSTRAINT time_off_requests_reason_check CHECK (reason_code IN ('ANNUAL_LEAVE', 'PERSONAL', 'FAMILY', 'PUBLIC_DUTY', 'STUDY', 'UNPAID', 'OTHER')),
    CONSTRAINT time_off_requests_state_check CHECK (state IN ('REQUESTED', 'APPROVED', 'DECLINED', 'CANCELLED')),
    -- an instant that is a real one: 'infinity' sorts after every stamp.
    CONSTRAINT time_off_requests_instants_check CHECK (isfinite(requested_at) AND isfinite(updated_at)),
    -- which stamp a state has: the approval of an approved request, the decline of a declined one, the cancellation of a
    -- cancelled one, and the approval of a cancelled one that was approved first; a request nobody decided has none.
    CONSTRAINT time_off_requests_approved_at_check CHECK (
        CASE state WHEN 'APPROVED' THEN approved_at IS NOT NULL
                   WHEN 'CANCELLED' THEN true
                   ELSE approved_at IS NULL END),
    CONSTRAINT time_off_requests_declined_at_check CHECK ((state = 'DECLINED') = (declined_at IS NOT NULL)),
    CONSTRAINT time_off_requests_cancelled_at_check CHECK ((state = 'CANCELLED') = (cancelled_at IS NOT NULL)),
    -- one plus the decisions taken: 1 requested, 2 approved, declined or cancelled from requested, 3 cancelled after an approval.
    CONSTRAINT time_off_requests_version_check CHECK (
        version = 1 + (approved_at IS NOT NULL)::int + (declined_at IS NOT NULL)::int + (cancelled_at IS NOT NULL)::int),
    -- every decision comes after the one before it, and the update time is the latest stamp.
    CONSTRAINT time_off_requests_order_check CHECK (
        (approved_at IS NULL OR approved_at >= requested_at)
        AND (declined_at IS NULL OR declined_at >= requested_at)
        AND (cancelled_at IS NULL OR cancelled_at >= COALESCE(approved_at, requested_at))
        AND updated_at = GREATEST(requested_at, approved_at, declined_at, cancelled_at))
);

-- The windows of the approved requests of an associate that overlap a span, read by every assignment and every publication.
CREATE INDEX time_off_requests_approved_window ON time_off_requests USING gist (associate_id, tstzrange(window_start, window_end, '[)')) WHERE state = 'APPROVED';
-- The listings, in the byte order of (site, associate, id), whole and by each filter.
CREATE INDEX time_off_requests_by_site ON time_off_requests (site, associate_id, id);
CREATE INDEX time_off_requests_by_associate ON time_off_requests (associate_id, site, id);
CREATE INDEX time_off_requests_by_state ON time_off_requests (state, site, associate_id, id);
-- The requests whose window overlaps a span, whatever site, associate or state.
CREATE INDEX time_off_requests_by_window ON time_off_requests USING gist (tstzrange(window_start, window_end, '[)'));
