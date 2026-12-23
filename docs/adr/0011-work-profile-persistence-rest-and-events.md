# ADR 0011: The work profile in Postgres, over REST, and announced as events

## Status

Accepted (2026-12-22).

## Context

ADR 0010 fixed the work profile as an aggregate and an application layer over the in-memory twin, and left three things
to the change that follows: a Postgres adapter whose schema honours the binding carries of that ADR, a REST surface with
its replay classes, and the two qualification events. This ADR records how they were built, what was decided where ADR
0010 left a choice, and what a consumer of the events must do. It builds on ADR 0007 (persistence), ADR 0008 (REST) and
ADR 0009 (events and the outbox) and changes none of their rules.

## Decision

### Postgres

1. **Two tables, migration `0004_work_profiles`.** `work_profiles` holds the contract and the version;
   `work_profile_qualifications` holds one row per held qualification, keyed `(associate_id, name)` with
   `ON DELETE CASCADE`. `associate_id`, `home_site` and the qualification `name` are `TEXT COLLATE "C"`, so `ORDER BY`
   and the keyset comparison follow byte order, the order of Go and of the twin. Instants are `timestamptz`
   (microseconds), days are `date`, read back as text built by `to_char` so nothing depends on the session's `DateStyle`
   or time zone.
2. **The CHECK constraints repeat the cheap invariants of the domain**: id, site and name of 1 to 64 bytes
   (`octet_length`), the two employment values, 0 to 4200 minutes, an end date exactly for `AGENCY`, `version >= 1`,
   `updated_at >= registered_at`, `valid_until >= valid_from`. They are a backstop for a writer that is not this
   service, not a second validation: a row that breaks an invariant the CHECKs do not cover (an id with surrounding
   blanks, a name with a control character, 65 qualifications) restores as `ErrInvalidSnapshot` naming the associate.
3. **The collation is pinned by a test on `information_schema.columns`** for the key, site and name columns, because the test image
   is alpine, whose libc sorts bytes: the contract would go green there and red on a Debian database.
4. **`Save(ctx, p, expected)`**: an insert when `expected` is 0 (the unique violation of the primary key, by constraint
   name, is `ErrProfileExists`); otherwise an `UPDATE ... WHERE associate_id = $1 AND version = $expected`, with no row
   affected as `ErrConcurrentUpdate`. The qualification rows are deleted and inserted again in the same transaction,
   after the profile row, so a refused update touches none of them. A profile holds at most 64 qualifications, so the
   replacement is small; a diff would save little and add a second code path to test.
5. **`GetForUpdate` locks with a statement of its own and reads with the next.** In one statement a writer that waited
   for the lock reads the profile row as the winner left it and the qualification rows, which that statement does not
   lock, as they were when it began: the winner's version with the older qualifications, so the writer's save would
   drop what the winner granted. The contract case `profile-concurrent-locked-updates` found this on real Postgres.
   `Get` reads the profile and all its qualifications in one statement, one snapshot.
6. **`List`** is a keyset on `associate_id COLLATE "C"` (the comparison names the collation again, so the boundary is a
   byte comparison whatever the column declares). The filters are `home_site`, `employment`, and
   `qualified_for` with `on`: a qualification of that exact name whose window contains the day, both ends inclusive.
   Every row carries all of its qualifications, not only the matching one. Indexes serve the filters: `(home_site,
   associate_id)`, `(employment, associate_id)` and `(name, valid_from, valid_until)` on the qualifications.
7. **`RunProfileRepoContract` is part of `repocontract.Run`.** The twin, Postgres in the default session and Postgres in
   a Tokyo session all run it, with no skip. The Postgres tests add the constraints at raw SQL level, corrupt rows,
   lost updates with N writers per version, `FOR UPDATE` blocking, two first registrations racing, and paging over 3000
   ids with multibyte and mixed-case ordering.

### REST

8. **Resources.** `POST /work-profiles` registers (201, `Location`), `GET /work-profiles/{associate_id}`,
   `GET /work-profiles` lists (`site`, `employment`, `qualified_for` with `on`, `limit`, `cursor`; `{items, nextCursor}`),
   `PUT /work-profiles/{associate_id}/contract` replaces the contract (200). Qualifications are command resources so a
   name with any character never travels in a path: `POST .../qualifications` grants or renews (201 when the name was
   not held, 200 when it was, expired or not) and `POST .../qualification-revocations` revokes (200). Every answer is
   the whole profile. There is no `DELETE`: erasure is an owner decision (release checklist, row 17). Every `POST` and
   `PUT` needs an `Idempotency-Key`.
9. **Status classes.** 404 a profile that is not there (`profile-not-found`); 409 a state the request does not fit
   (`profile-exists`, `qualification-not-held`, `too-many-qualifications`, `no-change`, `concurrent-update`); 422 a value
   the domain refuses (`invalid-associate-id`, `invalid-qualification-name`, `invalid-employment-type`,
   `invalid-contracted-minutes`, `engagement-end-required`, `engagement-end-forbidden`, `invalid-qualification-window`,
   `qualification-expired`). The detail of `profile-not-found` is `work profile <id> was not found`, with no internal
   package name. Revoking a name not held is 409, not 404: the profile, which is what the path names, exists;
   it is the state that does not fit, as cancelling a shift that is already cancelled is 409 in ADR 0008. The 65th
   qualification is 409 for the same reason (a revoke makes room) and its detail says how many of the held
   qualifications have expired, so a client knows to revoke.
10. **Replay classes.** `profile-not-found`, `qualification-not-held`, `too-many-qualifications` and `no-change` are
    RETRYABLE: another request can make the same request succeed, so the key is released. `profile-exists` is FINAL
    (nothing deletes a profile) and so is each 422: a window that has ended stays ended because the clock only moves
    forward. A grant is told new from renewed by the aggregate's state before the command, so a replay answers the stored
    201 and does not execute again.
11. **Edge rules are the calendar's.** Path parameters decode through `pathParam` (every spelling of an escape is one
    value, a control character is `400 invalid-path-parameter`), the body must be `application/json` and at most 64 KiB,
    unknown fields and trailing data are refused. Identifiers are taken as written: an id, site or name with surrounding
    whitespace is refused, not trimmed into another associate; so is a value that holds U+FFFD (Go's JSON decoder turns
    a lone surrogate such as `"\ud800"` into U+FFFD, a valid character, so the stored value would differ from the one
    the caller sent with no error; no id, site or certification holds the character), with the slug of the field's other
    refusals. A missing `contracted_weekly_minutes` is refused, not read
    as 0, since 0 is a legal contract. A query that names `on` without `qualified_for`, or the reverse, is
    `400 invalid-list-query`. The request catalogue is read first, so `400 invalid-path-parameter` wins over the 422 of
    the domain, and the profile catalogue before the calendar's, because a missing profile is also `ports.ErrNotFound`.
12. **A cursor is the associate id of the last row**, opaque base64url JSON, validated like an id when read. A cursor of
    another listing is only a position.

### Events

13. **Two types, both on the integration topic.** `com.warehouse.wms.workforce-scheduling.associate.QualificationGranted`
    and `...QualificationRevoked`, `dataschema` `urn:warehouse:workforce-scheduling:events:<Event>:v1`. The Kafka key and
    the `subject` are the associate id, so the outbox's claim gate keeps one associate's events in order. The payload is
    `associate_id`, `qualification`, `valid_from`, `valid_until` (omitted for a window that never ends), `version` and
    `occurred_at`; a revocation carries no window.
14. **A renewal is a `QualificationGranted`.** The aggregate raises one event for a grant and for a renewal (ADR 0010),
    and a consumer replaces the window it holds. Registering a profile and changing its contract raise nothing, so the
    versions a consumer sees are not consecutive (a grant on a fresh profile is version 2).
15. **What a consumer does.** Dedupe on `id`. Keep, per associate and qualification, the event with the highest
    `version`; a revocation that arrives before its grant is kept as a tombstone, so an older grant that arrives late
    does not bring the qualification back. Compare days against the window; the absence of an event is not expiry (ADR
    0010). The two messages are in `apis/asyncapi.yaml` with `x-no-consumer-reason`: workforce-management is the
    intended consumer and has no handler yet.
16. **Order per key** holds because the versioned `UPDATE` in `Save` locks the profile row before the use case appends
    its event, the same precondition ADR 0009 states for shifts. A writer that appended a profile event without saving
    the aggregate would break it and must not exist.
17. **The twin encodes the same way.** The memory store keeps real outbox messages for the profile events (the shim that
    recorded them without a message is gone), and the repository contract's outbox cases run for them on both. The
    sensor `TestEveryDomainEventHasAnEncoder` and the AsyncAPI drift test read the `profile` package as well as the
    calendar's, and ADR 0009's catalogue table lists the two types (the architecture test requires it).

### Wiring and tests

18. **`cmd/api` composes `ProfileService` over the Postgres repository and the outbox writer.** No new environment
    variable and no new route outside the profile resources. Added tests: HTTP handler tests on the twin for every route
    and slug, the first HTTP-level flows on real Postgres and Kafka (register, grant, renew, revoke, list by
    qualification and day, replay, refusals, with the topic read back for exactly one CloudEvent per effective command at
    versions 2, 3 and 4), the outbox rows against commit and rollback, writers racing on one profile, and godog scenarios
    in `features/profile_events.feature`.

## Consequences

- The work profile is served end to end by `cmd/api`; row 18 of the release checklist is done.
- The OpenAPI and AsyncAPI changes are additive only (checked against the previous base with the spec-breaking kit).
- A listing by `qualified_for` and `on` reads the qualification index, then the profiles; it is exact on the name, so
  `Forklift` and `forklift` are two filters (ADR 0010, decision 4).
- Versions in the events have gaps by design (decision 14). A consumer that waits for version N-1 would wait for ever.
- A contract change is visible to REST clients and to nobody else. When another context needs the home site or the
  contracted minutes, it needs an event, and that is a new type with a new ADR, not a field added to the two above.
- The associate id is the key of the topic. Erasure (row 17) will need a published fact next to a way to delete the
  profile; until then the events keep an opaque id and a qualification name, nothing else (ADR 0010, decision 11).

## Related

- [ADR 0007](./0007-postgres-persistence.md): the schema conventions, the unit of work, the keyset and the collation lesson.
- [ADR 0008](./0008-rest-surface.md): the resources, the problem catalogue, idempotency and the edge rules reused here.
- [ADR 0009](./0009-cloudevents-events-and-outbox.md): the envelope, the outbox, the relay and the order per key.
- [ADR 0010](./0010-work-profile-and-qualifications.md): the aggregate, the binding carries this ADR fulfils.
