# ADR 0006: The application layer and its ports

## Status

Accepted (2026-12-20).

## Context

ADR 0005 fixes the model of the shift calendar in pure Go. Before any adapter exists, the application layer has to
say how a command runs, which ports it needs, where events leave, and what every adapter of a port owes the use
cases. The next pull requests add the Postgres adapter, the outbox that encodes CloudEvents and the HTTP surface;
they must be able to start from this contract without reading the use cases.

## Decision

1. **One service, plain inputs, views out.** `usecases.Service` holds the commands (define, redefine and retire a
   pattern; schedule a shift from a pattern; schedule a range; declare a one-off shift; reschedule; cancel) and the
   queries (get and list patterns, get and list shifts). Inputs are plain strings and numbers (dates `YYYY-MM-DD`,
   clock times `HH:MM`, instants RFC 3339 with their offset, weekdays by English name); they are parsed into domain
   types before any unit of work starts, so a malformed request never opens a transaction. Queries return the DTOs of
   `internal/application/views`; no domain type leaves the application layer.
2. **Ports are interfaces only.** `internal/application/ports` declares `PatternRepo`, `ShiftRepo`, `UnitOfWork`,
   `Clock`, `IdGenerator` and `EventSink`, plus the `ErrNotFound` sentinel; the value types their signatures need (the
   shift filter and its keyset position) live in `internal/application/repository`. The architecture fitness test
   keeps structs and functions out of `ports`.
3. **One unit of work per command.** A command reads the clock once, runs inside `UnitOfWork.Do`, loads the aggregate
   with `GetForUpdate`, calls the aggregate with the time it read, saves it with the version it loaded and appends the
   events the aggregate raised, all in the same unit. A command the aggregate refuses saves nothing and appends
   nothing. A failure after some rows were saved (a failed save, a failed append) rolls the whole unit back, rows and
   events together. Queries run outside a unit of work.
4. **Optimistic concurrency by version.** `Save(aggregate, expectedVersion)` inserts when the expected version is 0 and
   otherwise updates only the row still holding that version. A stale version, or an insert of a key that exists, is
   `calendar.ErrConcurrentUpdate`; the caller may retry from a fresh load. Inserting an id that exists again for the very
   same shift (same natural key too) trips both guards, and an adapter may report either sentinel; inserting an existing
   id for a shift with another natural key can only be the id that clashes, and is always `ErrConcurrentUpdate`. A second shift with the natural key (site,
   local date, shift code) of another is `calendar.ErrShiftAlreadyScheduled`, whether the first shift is cancelled or
   not: a cancelled shift keeps its key. The use cases look the key up first to give an early, specific refusal; the
   repository enforces it as the backstop for a race.
5. **A range is one unit of work.** `ScheduleRange` creates every shift the pattern runs on in the inclusive range
   (at most `calendar.MaxScheduleRangeDays` days, checked before the unit starts), skips the dates whose natural key is
   taken and returns both lists. It is all or nothing: one date the pattern cannot produce (a wall-clock time the
   daylight saving change skips) refuses the range and nothing is saved.
6. **Lock order.** A command that reads a pattern while creating shifts locks the pattern first and then reads and
   inserts shift rows; reschedule and cancel lock one shift only; pattern commands lock one pattern only. No command
   takes a shift row and then a pattern, so these writers cannot deadlock each other.
7. **Events are appended inside the unit of work.** The use cases hand the events a `ScheduledShift` raised to
   `EventSink.Append` after its save succeeded and before the unit ends. The outbox adapter of a later change
   implements the port by encoding CloudEvents into the outbox table in the same transaction; this layer never writes to
   Kafka. A `ShiftPattern` raises no event: patterns are read through the API, not published. Idempotency of retried
   requests belongs to the HTTP adapter and is not part of the use cases.
8. **Errors.** The domain sentinels reach the caller unchanged (`errors.Is` works through the wrapping the use cases add
   for context). A missing pattern or shift wraps `ports.ErrNotFound` with what was asked for. The application adds two
   errors of its own: `usecases.ErrPatternAlreadyDefined` for a second definition of one site and shift code, and
   `usecases.ErrInvalidListQuery` for a bad limit, status or cursor.
9. **Keyset paging.** Shifts list in the order (local date, start instant, id) ascending. The page cursor is opaque to
   callers (a token holding that sort key); a page holds at most 500 rows and the default is 100.
   The local date is compared before the instant: a shift dated the 22nd that starts at an earlier instant than one
   dated the 21st still sorts after it.
10. **The in-memory twin is for tests only.** `internal/adapters/outbound/memory` implements every port, and a fixed
    clock and a sequential id generator for tests. A runtime binary never imports it (the runtime fitness test fails a
    `cmd/` file that does). The real clock and the real id generator, a UUIDv7 built per RFC 9562 from the system clock
    and `crypto/rand`, live in `internal/adapters/outbound/system`, which a binary may import. Ids minted inside one millisecond have no order among
    themselves (the random bits decide) and the clock may step back; only ids of different milliseconds sort by time.
    Nothing relies on it: the id is the last tiebreak of the keyset, not a creation order.
11. **The repository contract is the adapter obligation.** `internal/testing/repocontract` is one suite run against the
    twin and, in the next change, against Postgres on a real database. It covers: misses as `ErrNotFound`; the insert
    and the version guard; the natural key, including a cancelled shift holding it; keyset paging in order (local date
    first, then the instant, not the wall-clock reading, then the id), without a duplicate or a skip when rows are
    inserted between pages; every filter; shift codes ordering bytewise (a Postgres column needs the `C` collation); the
    round trip of a shift with the same instants and the offset of each instant, for a night shift in
    `America/Sao_Paulo` (-03:00), in `Europe/Lisbon` and in a zone with a half-hour offset, and for a Lisbon night shift
    that spans a daylight saving change, whose start and end carry different offsets (the consequence of ADR 0005: the
    offset of each instant is stored beside it, so an adapter keeps two offsets per shift, not one); eight writers
    racing on one natural key (one wins, the rest get `ErrShiftAlreadyScheduled`), writers serialised by `GetForUpdate`
    (none refused) and writers saving a stale version (one wins, the rest get `ErrConcurrentUpdate`); events read back
    in the order they were appended; a unit of work that fails or panics leaving no row and no event while keeping what
    earlier units committed. An adapter that does not pass it is not finished.
12. **A change that changes nothing is refused or accepted, by command.** `RescheduleShift` to the window and breaks the
    shift already has returns `calendar.ErrNoChange` to the caller: nothing is saved, no event is appended and the
    version does not move. `RedefinePattern` with a definition identical to the current one succeeds and bumps the
    version. The HTTP adapter maps the two as its own decision; the use cases do not hide either behind a success.

## Consequences

- The use cases are tested on the twin with table tests, a concurrency conflict, an all-or-nothing range and a rapid
  model test against a plain reference model; the Postgres adapter is tested by the same contract, so a behaviour the
  twin has and the database lacks fails in the adapter's pull request.
- Retrying a conflict is the caller's choice: the use cases return `ErrConcurrentUpdate` and do not loop.
- The pattern lock taken while scheduling serialises scheduling against a redefinition or retirement of the same
  pattern, so a shift records the pattern version it was built from.
- A `DeclareShift` that inserts the natural key a `ScheduleRange` is about to insert, between the range's lookup and its
  save, makes the whole range fail with `ErrShiftAlreadyScheduled`: all-or-nothing keeps the store consistent and a
  retry then reports that date as skipped. `DeclareShift` takes no pattern lock, so it does not wait for the range.
- The Postgres change must make its `UnitOfWork` roll back when the function passed to `Do` panics and let the panic
  continue to the caller, as the twin does; `system.IdGenerator` panics when the system has no entropy, so a panic
  inside a unit of work is a real path, not a theoretical one.
- The Postgres change must run the whole repository contract, concurrency cases included, against a real database, not
  only the single-threaded cases: a lookup followed by an insert, or a lock request that takes no row lock, passes the
  single-threaded cases and fails the concurrent ones.
- The Postgres change must store the offset of the start and the offset of the end beside the two `timestamptz`
  values, as two columns, and rebuild each instant with its own offset; a `timestamptz` alone drops the offset, and one
  offset per shift corrupts a night shift that spans a daylight saving change.
- The HTTP adapter, the outbox encoding and the Postgres adapter are separate changes that implement the ports above
  and map the errors of decision 8 to problem types.

## Related

- [ADR 0002](./0002-scheduled-shift-key.md): the `scheduled_shift_id` key, minted only here.
- [ADR 0005](./0005-shift-calendar-model.md): the model, its events and the offset the persistence layer must keep.
