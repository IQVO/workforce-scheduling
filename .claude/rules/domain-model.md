# Domain model: ubiquitous language, aggregates, events, use cases

## Ubiquitous Language (use these exact names)

- **ShiftPattern**: a recurring shift of a site: a shift code, the weekdays it runs, local start and end times in
  an IANA zone, an explicit overnight flag and planned breaks. Identity is `(site, shift code)`; the pattern id IS
  the shift code. Retired, never deleted.
- **ScheduledShift**: one dated shift, built from a pattern occurrence or declared as a one-off. Identity is the
  `ScheduledShiftId`; natural key `(site, local date, shift code)`. It never changes day.
- **PlannedBreak**: a break inside a shift: `OffsetMinutes` after the shift start, `Minutes` long, paid or not.
- **ShiftCode**: the opaque shift token (the fleet's legacy `shift_id`, for example `S1`, `NIGHT`).
- **ScheduledShiftId**: a canonical lower-case version 7 UUID, minted only by this context (ADR 0002).
- **ReasonCode**: an upper-case code that explains a decision; never free text.
- **LocalDate / TimeOfDay**: a calendar day and a wall-clock time with no zone inside; the zone belongs to the pattern.
- **Window**: the start and end instants of one shift, each with its zone offset.
- **WorkProfile**: the work profile of one associate: home site, employment type, contracted weekly minutes, the end
  of an agency engagement and the qualifications held. Identity is the `AssociateId`.
- **AssociateId**: an opaque id, 1 to 64 bytes of valid UTF-8, trimmed, no control character, case preserved; a
  producer sends an id that passes this as it is. No name, contact data, pay or free text enters the
  profile. The constructors trim; the REST edge refuses what they would trim (ADR 0011, decision 11).
- **Qualification**: a name with `valid_from` and an optional `valid_until`, both days inclusive. **QualificationName**
  is the certification string of workforce-management: case preserved, compared exactly, never case-folded or
  Unicode-normalised (`caf\u00e9` and `cafe\u0301` are two names). The gate there wants a path family's lower-case
  catalogue `matchPrefix` (`pick`), resolved case-insensitively from the path id and matched exactly; the catalogue
  owner is process-path-management, the gate's owner workforce-management, and this context knows neither. A grant
  of `Pick` never qualifies anyone for the pick path.
- **EmploymentType**: `EMPLOYEE` or `AGENCY`.
- **WorkSchedule**: the roster of one site for a period of 1 to 42 days (`ScheduleKey` is `(site, from, to)`), made of
  assignments (an associate on a `ScheduledShiftId`, optionally for an intended path). `DRAFT` is private, `PUBLISHED`
  is terminal.

## Aggregates

- **ShiftPattern** (`internal/domain/calendar`): non-empty set of weekdays, `Start != End`, the overnight flag agrees
  with the clock times, nominal length 30 minutes to 16 hours, a canonical IANA zone name (`Europe/Lisbon` or `UTC`; not `Local`, not a wrong-case name, not a legacy link such as `EST`), a name of 1 to 60
  characters, valid breaks. `Redefine` replaces every definable field (version +1); `Retire` is final. A retired
  pattern is readable and produces no shifts. `Occurrence` follows the wall-clock rule: a skipped wall-clock time is
  refused, a repeated one resolves to its first occurrence, and the breaks are checked against the real length of
  that day, so `ScheduleFromPattern` can return `ErrInvalidBreaks` on a clock-change day. `DatesBetween` covers at most
  92 days and, unlike `Occurrence`, still returns dates for a retired pattern.
- **ScheduledShift** (`internal/domain/calendar`): end after start, length 30 minutes to 16 hours, the start's own
  local date equals `Date`, whole-minute instants (seconds or nanoseconds are refused), valid breaks. `Reschedule` only while scheduled and before the
  start, on the same local date, and a no-op is `ErrNoChange`. `Cancel` is final and allowed until the end.
  Every command takes `now`; the aggregate never reads a clock.
- Break rules (`ValidateBreaks`): at most 4, each 5 to 240 minutes, offset at or after the start, ending inside the
  shift, strictly ordered with a gap, and shorter than the shift in total.

- **WorkProfile** (`internal/domain/profile`, ADR 0010): contracted weekly minutes 0 to 4200; an `AGENCY` profile has
  an engagement end date and an `EMPLOYEE` profile has none; at most 64 qualifications, expired ones included; a
  qualification's window may not end before it starts. `Register` makes version 1 (no event). `ChangeContract`
  replaces the four contract fields (no event). `GrantQualification` adds a name, or renews its window when it is held
  with another one, and refuses a window that ended before the day of the grant (`ErrQualificationExpired`), the same
  window (`ErrNoChange`) and a 65th name (`ErrTooManyQualifications`). `RevokeQualification` removes a name
  (`ErrQualificationNotHeld`). `Holds(name, on)` and `QualifiedOn(on)` read the dates: expiry is derived, never an
  event or a job. Every effective command adds one to the version; every refused command changes nothing; every
  command takes `now` and the aggregate never reads a clock.

## Domain events

- `ShiftScheduled` (`ScheduledShiftId, Site, Date, Code, Start, End, Breaks, PatternVersion, Version, OccurredAt`):
  raised on creation and after every effective change. It carries the full current state; consumers keep the
  highest version.
- `ShiftCancelled` (`ScheduledShiftId, Site, Date, Code, Reason, Version, OccurredAt`): raised when a shift is
  cancelled. `OccurredAt` is the `now` the command received.

- `QualificationGranted` (`AssociateId, Qualification, ValidFrom, ValidUntil, Version, OccurredAt`): raised when a
  qualification is granted and again when its window is renewed; `ValidUntil` is the zero date when it does not
  expire. `QualificationRevoked` (`AssociateId, Qualification, Version, OccurredAt`). Both carry the version the command
  produced; a contract change moves the version without an event. No CloudEvents encoding exists for them yet.

## Key use cases (internal/application/usecases)

- `Service` (ADR 0006): `DefinePattern`, `RedefinePattern`, `RetirePattern`, `GetPattern`, `ListPatterns`;
  `ScheduleShift` (from a pattern, one date), `ScheduleRange` (every date the pattern runs on in at most 92 days, one
  unit of work, taken dates skipped), `DeclareShift` (one-off), `RescheduleShift`, `CancelShift`, `GetShift`,
  `ListShifts` (keyset paging by date, start instant, id).
- `ProfileService` (ADR 0010): `RegisterProfile`, `ChangeProfileContract`, `GrantQualification`, `RevokeQualification`,
  `GetProfile`, `ListProfiles` (keyset paging by associate id; filters site, employment type, qualified for a name on a
  day) and `ListQualified`. The day a grant is judged against is the UTC day of the clock. `ports.ProfileRepo.Save`
  inserts when the expected version is 0 and updates only over the version the use case loaded.
- Every command: read the clock once, one unit of work, `GetForUpdate`, aggregate command, `Save` with the loaded
  version, `EventSink.Append` of the raised events in the same unit. A refused command saves and appends nothing.
- Persistence (ADR 0007): `internal/adapters/outbound/postgres` implements the repositories and the unit of work over
  the embedded migrations; the repository contract runs against it on a real database (`make integration`).
- The work profile has all of them too (ADR 0011): the Postgres adapter and migration 0004, the `/work-profiles`
  resources, the two qualification events through the outbox, and the wiring of `cmd/api`.
- The work rule policy of a site (ADR 0012, package `internal/domain/rules`) is the third aggregate: one policy per site,
  five values set together, replaced and never removed, and one event type for the first definition and every change. Its
  longest shift narrows the calendar: `Service` reads the policy with a plain read inside the unit of work and refuses a
  window longer than it (`ErrShiftExceedsSiteMaximum`) when a shift is created, declared, scheduled in a range or
  rescheduled; a pattern is not judged and a shift already scheduled is never touched. The domain bounds are constants of
  the package (`MaxShiftMinutesMax` equals the calendar's ceiling, and a test pins them together).
- The work schedule (ADR 0013, package `internal/domain/schedule`) is the fourth aggregate. It reads no repository and no
  clock: every command takes `now` and the **facts** (the shifts, each associate's home site, qualifications, bookings in
  other schedules and unavailable windows, the site's policy) as values the application layer fetched with plain reads.
  `Assign` is refused by the first rule broken (shift, profile, home site, qualification, unavailability, double booking,
  rest, weekly minutes, days in a row); `Publish` judges the whole roster again, all or nothing, with every violation
  listed (100 at most, all counted). A draft raises nothing; a publication raises `SchedulePublished` then one
  `AssociateScheduled` per assignment at one version; an amendment raises one event, flagged `late` inside the policy's
  notice days. A shift the calendar cancels stays in the roster until the planner removes it. The double booking and the
  overlapping periods are enforced by two EXCLUDE constraints (`btree_gist`) and writers take advisory locks so a race is a
  refusal and never a deadlock. `ScheduleService` has `OpenSchedule`, `AssignAssociate`, `UnassignAssociate`,
  `PublishSchedule`, `GetSchedule` and `ListSchedules`; time off is the `AvailabilityPort`, whose only adapter blocks nobody.
- The coverage (ADR 0014, package `internal/domain/coverage`) is a projection beside the schedule, not part of its aggregate: the
  heads a labour plan of warehouse-planning requires for a scheduled shift and a path (`Requirement`, kept in a local copy,
  replaced only by a strictly higher version) against the heads of the PUBLISHED schedules (`Row`; drafts are counted
  beside and never count). `gap = max(0, required - published)`; the decision raises `CoverageGapDetected` only when the gap
  differs from the one last announced (a first computation with no gap raises nothing; a gap that closes is announced as
  zero). The schedule use cases call the `CoverageProjector` port in the unit of work of their write; the consumer calls it
  in the unit of work of its apply. A plan that names no scheduled shift is kept and unmatched; a plan of another site than
  the shift is flagged and never announced. The domain reads nothing and has no clock.
- The adherence (ADR 0016, package `internal/domain/adherence`) is a second projection beside the schedule: one `Row` per
  assignment of a PUBLISHED schedule (`pending`, `on_time`, `late`, `no_show`, `early_leave`, `cancelled`) judged from the
  attendance facts of workforce-management (`Attendance`: a start or an end of an associate at a site, kept in a local copy)
  and from the clock. `Match` gives each start to the window that holds it (or the next one within two hours) and each end
  to the start before it; `Judge` applies one precedence (no show, late, early leave, on time, pending) with three
  tolerances; `Recompute` rebuilds every row of a scope from the assignments and the stored facts, so the order of arrival
  never changes a row, and raises `ScheduleAdherenceMissed` only when a row's status is `late` or `no_show` and differs
  from the one it last announced (and not at all for a miss more than `MaxAnnounceAge`, 24 hours, after the start). The
  instant to judge at is a parameter. A fact without a site is kept and feeds no row. A row with no start is a no show
  only when `Config.FactsCollected` says the facts of the floor are collected (the consumer group is set); a row is
  created only for a window that has not started when it would be created. A fact up to `MaxFutureSkew` (1 hour) ahead
  of the clock is applied as of the clock (`Record.Clamped`).
  Adherence is a report, never an input: `schedule`, `rules`, `calendar`, `profile` and `coverage` do not import it
  (`TestAdherenceIsNeverAnInputOfTheSchedule`), and it holds no name, wage, cost or score.
- The time off request (ADR 0018, package `internal/domain/timeoff`) is the `TimeOffRequest` aggregate: a window of two
  whole-minute UTC instants (at most 366 days, the years 2000 to 2100; `DateWindow` writes it as local days through the
  calendar's DST rules), a reason that is a code of a closed list (no free text, no health reason), four states
  (`REQUESTED` to `APPROVED`, `DECLINED` or `CANCELLED`; `APPROVED` to `CANCELLED`) and a `version` of one plus the decisions
  taken. `Approve` is judged by the published assignments inside the window it is handed (`Facts`) and is refused whole
  (`ErrOverlapsSchedule`, naming at most `MaxListedAssignments`) while there are any; it alone raises `TimeOffApproved`. It
  reads no clock and no repository. The schedule does not import it: an approved window reaches the roster as
  `AssociateFact.TimeOff`, and `check` refuses an assignment inside it (`ErrAssignmentInsideTimeOff`) on assign and on publish.
  `schedule`, `coverage`, `adherence`, `rules`, `profile` and `calendar` never import the package
  (`TestNoDomainPackageButTheTimeOffImportsTheTimeOff`).
- The flex offer (ADR 0019, package `internal/domain/flex`) is the `FlexOffer` aggregate: a kind (`VET` voluntary extra time over a
  coverage gap, `VTO` voluntary time off over a surplus), 1 to 100 heads, a window of two whole-minute UTC instants (at most 14
  days; closing by the shift start for a VET and by its end for a VTO), a reason that is a code of the kind's closed list (no free
  text), three states (`OPEN` to `FILLED` or `CLOSED`, no way back) and a `version` of one plus the heads plus the end. The
  acceptances are facts, never more than the heads, one per associate; a second ask by the same associate is a replay. `Open` is
  judged by the `Shift` and the `Coverage` it is handed (a VET needs a gap and is capped by it, a VTO a surplus), `CloseIfStale` by
  the coverage after a change and `CloseIfOutsideShift` by a reschedule (`SHIFT_RESCHEDULED`); `CheckOpening` judges what a
  request says by itself before anything is closed; `ExpiredAt` is derived at a read, never stored; the aggregate reads no clock and no repository. An acceptance moves the roster through the use
  cases of the roster (`assignIn`, `changeIn`), so a refusal is the roster's own slug. The offer rows are the last rank of the lock
  order. `schedule`, `coverage`, `adherence`, `rules`, `profile`, `calendar` and `timeoff` never import the package
  (`TestNoDomainPackageButTheFlexImportsTheFlexOffers`), and it imports only `shared`; no wage, cost, performance or adherence
  field exists in it (`TestNoWageCostOrPerformanceFieldExistsInTheFlexOffers`).
- The schedule proposal (ADR 0020, package `internal/domain/proposal`) is not an aggregate: `Generate` is a pure function of its input
  that puts associates on the open gaps of a window by asking the roster itself, calling `WorkSchedule.Assign` on a private copy
  of the schedule, so every rule is the roster's and none is copied. It only adds, never more heads than the gap, in the one order
  (gap: day, start, shift id, path; candidate: fewest minutes in the window, fewest shifts on the day, associate id) and leaves
  each gap it cannot fill with a reason of a closed list. It reads no clock, draws no random number, iterates no map, stores
  and raises nothing; it imports only `schedule` and `shared`, no other domain package imports it
  (`TestNoDomainPackageImportsTheProposal`), and no wage, cost, score, performance or adherence is named in it
  (`TestNoWageCostScorePerformanceOrAdherenceIsAnInputOfAProposal`).
