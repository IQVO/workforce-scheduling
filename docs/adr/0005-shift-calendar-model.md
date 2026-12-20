# ADR 0005: The shift calendar model

## Status

Accepted (2026-12-19).

## Context

ADR 0001 makes this context the owner of which associates work which dated shift, and ADR 0002 introduces the
`scheduled_shift_id` key and the shift window that other contexts consume through events. Before any use case,
adapter or event encoding exists, the domain needs a precise model of the shift calendar itself: what a recurring
shift is, what one dated shift is, how its window behaves across daylight saving changes, and what a consumer can
rely on when a shift changes.

## Decision

1. **Natural key.** A `ScheduledShift` is unique by `(site, local date, shift code)`, beside its
   `scheduled_shift_id` (ADR 0002). The local date is the date the shift STARTS on, in the offset its start
   instant carries; a night shift that crosses midnight belongs to the day it starts.
2. **The pattern id is the shift code.** A `ShiftPattern` is identified by `(site, shift code)`; the shift code is the
   fleet's legacy `shift_id` string (`S1`, `NIGHT`), so existing callers keep their vocabulary. A one-off shift
   declared on a date has no pattern: its pattern version is zero.
3. **The window is an instant with its offset.** A pattern stores wall-clock times and an IANA zone. A scheduled
   shift stores `start` and `end` as instants that carry the zone's offset at that instant, so RFC 3339 with offset
   round-trips. Occurrences follow the wall-clock rule: on a daylight saving day the shift keeps its local clock
   times and the real duration may differ from the nominal one. A wall-clock time that does not exist (the hour
   skipped when clocks go forward) is refused; a time that exists twice (the hour repeated when clocks go back)
   resolves to its first occurrence. The real length must still be 30 minutes to 16 hours.
4. **The overnight flag is explicit.** A pattern states `crosses midnight` itself and it must agree with the clock
   times: an end before the start requires it, an end after the start forbids it. Equal start and end are refused.
5. **A scheduled shift never changes day.** Rescheduling moves the window and the breaks within the same local
   date; moving to another day is cancelling the shift and scheduling another. Rescheduling is allowed only while
   the shift is scheduled and has not started; cancelling is allowed until the shift ends.
6. **`ShiftScheduled` carries the full current state.** It is raised on creation and again after every effective
   change of window or breaks, with the new version. Consumers keep the highest version they have seen. A change
   that leaves the shift as it is raises nothing. `ShiftCancelled` carries a reason code, never free text.
7. **Domain ceiling of 16 hours.** A shift is 30 minutes to 16 hours long, with at most four breaks. A per-site
   maximum from a work-rule policy can arrive later and can only narrow this ceiling, never widen it.
8. **Retired patterns.** A pattern is retired, never deleted: it stays readable, refuses redefinition, and produces
   no new shifts. Shifts already scheduled from it are not touched.
9. **Commands take the time.** Aggregates never read a clock; every command that cares about time receives `now`,
   and it stamps the events raised.

## Consequences

- The aggregates, their errors and their events are pure Go in `internal/domain/shared` and
  `internal/domain/calendar`; the CloudEvents encoding, the use cases and the persistence are later work.
- A pattern whose clock times fall in a skipped hour cannot be scheduled on that one day; the planner declares a
  one-off shift instead. This is rare (shifts rarely start at 02:00) and the failure is explicit.
- A reschedule that crosses the date is a cancel plus a new schedule, so the new shift gets its own id and version
  history.

## Related

- [ADR 0001](./0001-workforce-scheduling-bounded-context.md): the context and its boundaries.
- [ADR 0002](./0002-scheduled-shift-key.md): the `scheduled_shift_id` key and the shift window.
