-- Flex offers: a site's offer of extra heads (a VET, voluntary extra time) or of time off (a VTO, voluntary time off) on one
-- scheduled shift and process path, driven by the gap or the surplus the coverage shows (ADR 0019).
--
-- flex_offers holds one row per offer. The window is two instants (timestamptz, UTC), the opening included and the closing
-- excluded, whole minutes, at most 14 days and inside the years 2000 to 2100: the domain's own bounds, repeated so a row no code
-- writes is refused. The reason is a code of a closed list that depends on the kind, never free text. There is no column for a
-- wage, a cost, a score or an associate: an offer is decided on the coverage and the roster.
--
-- The state says which fields the row has, and the CHECK constraints below refuse every combination the code never writes: an
-- OPEN offer has no close reason and no close stamp and has heads left; a FILLED one says FILLED and holds every head it offered;
-- a CLOSED one says a reason that fits its kind (a gap closes a VET and a surplus gone ends a VTO; a shift cancelled or
-- rescheduled past the bound of the window, a withdrawal and an ended window end either) and has heads left. The reasons that
-- say where the end is in the window are checked against it: a fill and a withdrawal come before the closing instant, the end
-- of the window at or after it. What needs another row (the acceptances against the count, the positions with no gap) is kept by
-- the code and a test, not by a CHECK. The version is one plus the heads accepted plus one for the end:
-- each head and the end are transitions, each a version.
--
-- The rule "at most one OPEN offer for one scheduled shift and path" is a partial unique index, the database's own guard behind
-- the check of the use case. The same index serves the read of the open offers of a shift and of a set of keys, which every change
-- of the coverage makes (ADR 0019).
--
-- flex_offer_acceptances holds the heads taken: one row per associate and offer. The primary key is the unique guard that keeps an
-- associate from holding two heads of one offer, and the position (1 for the first head) keeps the order they were taken in and
-- cannot repeat. The count of the rows is flex_offers.heads_accepted, written in the same transaction; a test holds that they agree.
--
-- There is no foreign key to the calendar or the roster: an offer and a schedule are aggregates saved on their own, as the coverage
-- has none either (ADR 0014). Every opaque key is COLLATE "C": the ORDER BY and the keyset comparison of the listing follow byte
-- order, the order the in-memory twin and the domain use.

CREATE TABLE flex_offers (
    id                 UUID        PRIMARY KEY,
    site               TEXT COLLATE "C" NOT NULL,
    scheduled_shift_id UUID        NOT NULL,
    path_id            TEXT COLLATE "C" NOT NULL,
    kind               TEXT        NOT NULL,
    heads_offered      INTEGER     NOT NULL,
    heads_accepted     INTEGER     NOT NULL,
    opens_at           TIMESTAMPTZ NOT NULL,
    closes_at          TIMESTAMPTZ NOT NULL,
    reason_code        TEXT        NOT NULL,
    state              TEXT        NOT NULL,
    close_reason       TEXT,
    version            BIGINT      NOT NULL,
    opened_at          TIMESTAMPTZ NOT NULL,
    closed_at          TIMESTAMPTZ,
    updated_at         TIMESTAMPTZ NOT NULL,
    CONSTRAINT flex_offers_site_check CHECK (octet_length(site) BETWEEN 1 AND 64),
    CONSTRAINT flex_offers_path_check CHECK (octet_length(path_id) BETWEEN 1 AND 64),
    CONSTRAINT flex_offers_kind_check CHECK (kind IN ('VET', 'VTO')),
    CONSTRAINT flex_offers_heads_check CHECK (heads_offered BETWEEN 1 AND 100 AND heads_accepted BETWEEN 0 AND heads_offered),
    CONSTRAINT flex_offers_window_check CHECK (closes_at > opens_at),
    -- whole minutes: the seconds since the epoch are a multiple of 60 (independent of the zone of the session).
    CONSTRAINT flex_offers_minutes_check CHECK (extract(epoch FROM opens_at) % 60 = 0 AND extract(epoch FROM closes_at) % 60 = 0),
    -- 14 days: 20160 minutes.
    CONSTRAINT flex_offers_length_check CHECK (extract(epoch FROM (closes_at - opens_at)) <= 1209600),
    CONSTRAINT flex_offers_years_check CHECK (opens_at >= '2000-01-01 00:00:00+00' AND closes_at < '2101-01-01 00:00:00+00'),
    -- the closed list of each kind
    CONSTRAINT flex_offers_reason_check CHECK (
        (kind = 'VET' AND reason_code IN ('UNDERSTAFFED', 'ABSENCES', 'DEMAND_SPIKE', 'PLAN_CHANGE', 'OTHER'))
        OR (kind = 'VTO' AND reason_code IN ('OVERSTAFFED', 'LOW_VOLUME', 'PLAN_CHANGE', 'OTHER'))),
    CONSTRAINT flex_offers_state_check CHECK (state IN ('OPEN', 'FILLED', 'CLOSED')),
    -- what each state says of the end of the offer
    CONSTRAINT flex_offers_end_check CHECK (
        CASE state
            WHEN 'OPEN' THEN close_reason IS NULL AND closed_at IS NULL AND heads_accepted < heads_offered
            WHEN 'FILLED' THEN close_reason = 'FILLED' AND closed_at IS NOT NULL AND heads_accepted = heads_offered AND closed_at < closes_at
            ELSE closed_at IS NOT NULL AND heads_accepted < heads_offered AND (
                close_reason IN ('SHIFT_CANCELLED', 'SHIFT_RESCHEDULED', 'WITHDRAWN', 'WINDOW_ENDED')
                OR (kind = 'VET' AND close_reason = 'GAP_CLOSED')
                OR (kind = 'VTO' AND close_reason = 'SURPLUS_GONE'))
                -- where the end is in the window, for the reasons that say it: a withdrawal and the fill come while the window is
                -- open, the end of the window at or after its closing instant
                AND (close_reason <> 'WITHDRAWN' OR closed_at < closes_at)
                AND (close_reason <> 'WINDOW_ENDED' OR closed_at >= closes_at)
        END),
    -- an instant that is a real one: 'infinity' sorts after every stamp.
    CONSTRAINT flex_offers_instants_check CHECK (isfinite(opened_at) AND isfinite(updated_at)),
    -- one plus a version for each head and one for the end.
    CONSTRAINT flex_offers_version_check CHECK (version = 1 + heads_accepted + (state <> 'OPEN')::int),
    -- the end comes after the opening and is the last stamp; an offer nobody touched was updated when it was opened.
    CONSTRAINT flex_offers_order_check CHECK (
        updated_at >= opened_at
        AND (closed_at IS NULL OR (closed_at >= opened_at AND updated_at = closed_at))
        AND (heads_accepted > 0 OR closed_at IS NOT NULL OR updated_at = opened_at))
);

-- At most one OPEN offer for a scheduled shift and path, and the read of the open offers of a shift or of a set of keys that every
-- change of the coverage and of the calendar makes (ADR 0019).
CREATE UNIQUE INDEX flex_offers_one_open_per_key ON flex_offers (scheduled_shift_id, path_id) WHERE state = 'OPEN';
-- The listing, in the byte order of (site, scheduled shift, path, id), whole and by each filter.
CREATE INDEX flex_offers_by_site ON flex_offers (site, scheduled_shift_id, path_id, id);
CREATE INDEX flex_offers_by_shift ON flex_offers (scheduled_shift_id, site, path_id, id);
CREATE INDEX flex_offers_by_path ON flex_offers (path_id, site, scheduled_shift_id, id);
CREATE INDEX flex_offers_by_kind ON flex_offers (kind, site, scheduled_shift_id, path_id, id);
CREATE INDEX flex_offers_by_state ON flex_offers (state, site, scheduled_shift_id, path_id, id);

CREATE TABLE flex_offer_acceptances (
    flex_offer_id UUID        NOT NULL REFERENCES flex_offers (id) ON DELETE CASCADE,
    associate_id  TEXT COLLATE "C" NOT NULL,
    accepted_at   TIMESTAMPTZ NOT NULL,
    position      INTEGER     NOT NULL,
    -- the unique guard: an associate holds at most one head of an offer.
    CONSTRAINT flex_offer_acceptances_pkey PRIMARY KEY (flex_offer_id, associate_id),
    CONSTRAINT flex_offer_acceptances_position_key UNIQUE (flex_offer_id, position),
    CONSTRAINT flex_offer_acceptances_associate_check CHECK (octet_length(associate_id) BETWEEN 1 AND 64),
    CONSTRAINT flex_offer_acceptances_position_check CHECK (position BETWEEN 1 AND 100),
    CONSTRAINT flex_offer_acceptances_instant_check CHECK (isfinite(accepted_at))
);
