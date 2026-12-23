-- The work profile: one row per associate, and the qualifications it holds, one row each. The profile
-- row carries the contract and the version that guards every UPDATE; the qualification rows are replaced
-- inside the transaction of the save, so a reader never sees a profile with half of its qualifications.
--
-- Keys and names that are compared or ordered in Go use the "C" collation, so ORDER BY and the keyset
-- comparison follow byte order, the order the in-memory twin and the domain use. A default collation
-- orders a1, A1, aa, b1, B2 differently and breaks the keyset between pages. The qualification name is
-- compared exactly, case included (the name is the certification string of another context).
--
-- Instants are timestamptz (microseconds, stored as UTC) and days are `date` values: nothing here depends
-- on the session time zone or DateStyle.

CREATE TABLE work_profiles (
    associate_id              TEXT COLLATE "C" PRIMARY KEY,
    home_site                 TEXT COLLATE "C" NOT NULL,
    employment                TEXT        NOT NULL,
    contracted_weekly_minutes INTEGER     NOT NULL,
    -- the last day of an agency engagement: present for AGENCY and absent for EMPLOYEE.
    engagement_ends_on        DATE,
    -- version starts at 1, grows by one per effective change and guards every UPDATE.
    version                   BIGINT      NOT NULL,
    registered_at             TIMESTAMPTZ NOT NULL,
    updated_at                TIMESTAMPTZ NOT NULL,
    CONSTRAINT work_profiles_associate_id_check CHECK (octet_length(associate_id) BETWEEN 1 AND 64),
    CONSTRAINT work_profiles_home_site_check CHECK (octet_length(home_site) BETWEEN 1 AND 64),
    CONSTRAINT work_profiles_employment_check CHECK (employment IN ('EMPLOYEE', 'AGENCY')),
    CONSTRAINT work_profiles_minutes_check CHECK (contracted_weekly_minutes BETWEEN 0 AND 4200),
    -- an end date when, and only when, the associate is an agency worker
    CONSTRAINT work_profiles_engagement_check CHECK ((employment = 'AGENCY') = (engagement_ends_on IS NOT NULL)),
    CONSTRAINT work_profiles_version_check CHECK (version >= 1),
    CONSTRAINT work_profiles_instants_check CHECK (updated_at >= registered_at)
);

CREATE TABLE work_profile_qualifications (
    associate_id TEXT COLLATE "C" NOT NULL REFERENCES work_profiles (associate_id) ON DELETE CASCADE,
    name         TEXT COLLATE "C" NOT NULL,
    -- both days inclusive; no valid_until means the qualification does not expire.
    valid_from   DATE NOT NULL,
    valid_until  DATE,
    PRIMARY KEY (associate_id, name),
    CONSTRAINT work_profile_qualifications_name_check CHECK (octet_length(name) BETWEEN 1 AND 64),
    CONSTRAINT work_profile_qualifications_window_check CHECK (valid_until IS NULL OR valid_until >= valid_from)
);

-- The listing filters: the home site and the employment type, each in key order so the keyset page of a
-- filtered listing reads its rows in order.
CREATE INDEX work_profiles_site ON work_profiles (home_site, associate_id);
CREATE INDEX work_profiles_employment ON work_profiles (employment, associate_id);

-- The qualified-on-a-day filter: the name, then the window it must contain the day of.
CREATE INDEX work_profile_qualifications_window ON work_profile_qualifications (name, valid_from, valid_until);
