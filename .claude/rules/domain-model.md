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

## Domain events

- `ShiftScheduled` (`ScheduledShiftId, Site, Date, Code, Start, End, Breaks, PatternVersion, Version, OccurredAt`):
  raised on creation and after every effective change. It carries the full current state; consumers keep the
  highest version.
- `ShiftCancelled` (`ScheduledShiftId, Site, Date, Code, Reason, Version, OccurredAt`): raised when a shift is
  cancelled. `OccurredAt` is the `now` the command received.

## Key use cases (internal/application/usecases)

- `Service` (ADR 0006): `DefinePattern`, `RedefinePattern`, `RetirePattern`, `GetPattern`, `ListPatterns`;
  `ScheduleShift` (from a pattern, one date), `ScheduleRange` (every date the pattern runs on in at most 92 days, one
  unit of work, taken dates skipped), `DeclareShift` (one-off), `RescheduleShift`, `CancelShift`, `GetShift`,
  `ListShifts` (keyset paging by date, start instant, id).
- Every command: read the clock once, one unit of work, `GetForUpdate`, aggregate command, `Save` with the loaded
  version, `EventSink.Append` of the raised events in the same unit. A refused command saves and appends nothing.
- Persistence (ADR 0007): `internal/adapters/outbound/postgres` implements the repositories and the unit of work over
  the embedded migrations; the repository contract runs against it on a real database (`make integration`).
- Not built yet: the CloudEvents encoding and the outbox (the REST surface, the idempotency store and its purge and the
  wiring of `cmd/api` to the database exist: ADR 0008).
