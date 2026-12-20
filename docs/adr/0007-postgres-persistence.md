# ADR 0007: Postgres persistence for the shift calendar

## Status

Accepted (2026-12-20).

## Context

ADR 0005 makes the aggregate snapshot the persistence format and says that an adapter keeps the offset of each
instant beside it. ADR 0006 defines the ports, the unit of work and the repository contract every adapter must pass,
and lists what the Postgres adapter owes: roll back when the function panics, run the whole contract on a real
database (concurrency cases included) and store the start offset and the end offset beside the two timestamps. This
decision records how the first adapter does it. It adds no HTTP surface, no outbox and no consumer.

## Decision

1. **Two tables, one row per aggregate.** `shift_patterns` is keyed by `(site, code)` and `scheduled_shifts` by `id`.
   A row holds the whole snapshot. The breaks are a `jsonb` array of `{offset_minutes, minutes, paid}` (always an
   array, `[]` when there are none, restored as no breaks), the weekdays a `smallint[]` numbered like Go's
   `time.Weekday` (0 is Sunday), and the clock times of a pattern are text written `HH:MM`, read back through
   `shared.ParseTimeOfDay`. Both tables carry `created_at` and `updated_at`, which no use case reads. The migration is
   `migrations/0001_shift_calendar.{up,down}.sql`, embedded in the binary; the down migration drops both tables and
   nothing else. `site`, `code` and `cancel_reason` use the `C` collation, so `ORDER BY code` is bytewise, the order of
   the twin and of ADR 0006 decision 11; a test pins the collation of each column.
2. **Two offsets beside two instants.** A shift stores `start_at` and `end_at` as `timestamptz`, which keep the
   instant and drop the offset, and `start_offset_seconds` and `end_offset_seconds` as two integer columns. Restore
   rebuilds each instant in `time.FixedZone` of its own offset, so a Lisbon night shift that spans a daylight saving
   change comes back with two different offsets. The local date is a `date` column, written as `YYYY-MM-DD` and read
   with `to_char`, and the domain checks on restore that the start falls on that date in the offset it carries: a row
   whose offset and instant disagree with its date is `calendar.ErrInvalidSnapshot`, not a shift on another day.
3. **The natural key is a constraint.** `UNIQUE (site, shift_date, code)` backs the lookup the use cases do first. A
   cancelled shift keeps its row, so it keeps its key. A unique violation is told apart by the name of the constraint:
   the primary key (an id that exists, including the same id reused for another natural key) is
   `calendar.ErrConcurrentUpdate`, the natural key is `calendar.ErrShiftAlreadyScheduled`; a pattern key that exists
   is `calendar.ErrConcurrentUpdate`, as in the twin. A same-id, same-key insert can trip either index and the port
   accepts both sentinels (ADR 0006 decision 4). The violation is returned, not swallowed, so the surrounding
   transaction is aborted and rolls back; no use case continues after a refused save.
4. **The version guard and the locks.** `Save` with expected version 0 inserts. Otherwise it runs
   `UPDATE ... WHERE <key> AND version = <expected>`, and zero rows is `calendar.ErrConcurrentUpdate`, whether the row
   is missing or moved on. `GetForUpdate` is `SELECT ... FOR UPDATE` on the row. A pattern or shift that is not there is
   `ports.ErrNotFound` carrying the key; an id that is not a valid shift id is a miss too. The lock order of ADR 0006
   decision 6 (the pattern, then its shifts; reschedule and cancel one shift; pattern commands one pattern) is what keeps
   the writers deadlock-free, and a test runs overlapping ranges, redefinitions and cancellations together on real
   transactions and fails on any database error.
5. **Keyset listing.** `List` orders by `(shift_date, start_at, id)` and continues strictly after the cursor with the
   row comparison `(shift_date, start_at, id) > (...)`. The statement is assembled from constant predicates, one per
   field the filter sets, with every value bound as a parameter, so the planner sees plain comparisons. The index
   `scheduled_shifts_keyset (site, shift_date, start_at, id)` serves a listing of a site over a range of dates in the
   sort order with no sort node, with or without a cursor; a test reads the plan on 5000 rows. The id output column is
   aliased `id_text`: a bare `ORDER BY id` would resolve to the text output column and could not use the index. A listing
   narrowed by a code or a status without a date range is served by the natural key index plus a sort, or a scan of the
   site, which is fine for the volume of one site's calendar; a further index waits for a listing that needs it.
6. **The unit of work.** `Do` begins a transaction and carries it in the context (package `pgtx`). When the context
   already carries one, `Do` joins it: the outermost call owns the commit and the rollback, so the inner failure or the
   outer failure takes the inner rows down. It commits when `fn` returns nil, and rolls back when `fn` returns an error
   (the error is returned unchanged) or panics (the panic goes on to the caller, and the connection is released). The
   rollback runs on a context that survives the cancellation of the request. A repository called outside a unit of
   work runs each statement on its own connection.
7. **No dependence on the session.** The adapter sets no time zone or date style. Instants travel as typed parameters
   and come back as UTC, the offset is applied from the stored column, dates are written as ISO text with an explicit
   `::date` and read with `to_char`. The whole repository contract runs again against connections set to
   `Asia/Tokyo` and the `SQL,DMY` date style.
8. **The database refuses what the domain refuses cheaply.** CHECK constraints mirror the cheap invariants: the status
   sets, `version >= 1`, `end_at > start_at`, a cancel reason when and only when the shift is cancelled, the shape of
   the clock times, one to seven distinct weekday numbers, at most four breaks, lengths of names and codes. The rest
   (zones, break arithmetic, an offset that disagrees with the date, a weekday list out of order) is the domain's
   restore, which turns the row into `calendar.ErrInvalidSnapshot` wrapped with the key. A corrupt row never panics and
   every read path (`Get`, `GetForUpdate`, `GetByNaturalKey`, `List`, `ListBySite`) reports it.
9. **Pool and migrations.** `NewPool` opens a `pgxpool` with ten connections and a statement timeout. `Migrator` and
   `RunMigrations` run the embedded migrations through golang-migrate; `MigrationsURL` picks a separate direct URL when
   the caller has one, so DDL can bypass a transaction pooler. The service binary reads no database URL yet.
10. **Tests.** Every integration test boots Postgres through testcontainers (`internal/testing/pgtest`: one container
    per test binary, a template database with the migrations applied, one clone per test) and carries the `integration`
    build tag. None reads `DATABASE_URL` and none skips when Docker is missing. The repository contract runs whole,
    against a fresh database per case, and so does the race detector run in `make integration`. A flow through
    `usecases.Service` on these adapters, with a recording event sink that writes in the unit's transaction, proves the
    events and the rows commit and roll back together.

## Deliberately not here

- **The outbox table and the event encoding.** `ports.EventSink` is implemented by the outbox change; the tests record
  events in a table the test creates, not in the schema.
- **Idempotency of retried requests and processed-event records.** They belong to the HTTP adapter and the consumers.
- **The HTTP surface and the wiring in `cmd/api`.** The binary stays liveness-only until the REST change, which is also
  when its boot starts to need `DATABASE_URL`. Postgres is not added to the runtime image or the chart here.
- **A Postgres role per job and grants.** The deployment change owns the roles.

## Consequences

- A behaviour the twin has and the database lacks fails the contract in this adapter's tests; the contract is the same
  code for both.
- The migration is not shipped yet, so it may still be edited in place; once released, every change is a new numbered
  pair and an existing migration is never edited.
- The natural key backstop makes a race between two writers of one key end in `ErrShiftAlreadyScheduled` for the loser,
  exactly as the twin does under its lock.
- Listings that filter on a code or a status without a range of dates may read a whole site; the plan test pins the
  listings the calendar views use.

## Related

- [ADR 0005](./0005-shift-calendar-model.md): the snapshots and the offset an adapter must keep.
- [ADR 0006](./0006-application-layer-and-ports.md): the ports, the unit of work and the repository contract.
