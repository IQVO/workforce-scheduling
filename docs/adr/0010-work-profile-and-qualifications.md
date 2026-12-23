# ADR 0010: The work profile and the qualification registry

## Status

Accepted (2026-12-22).

## Context

ADR 0001 gives this context the associate's work profile: home site, employment type, contracted hours and
qualifications with validity dates. ADR 0003 and ADR 0004 move the qualification registry here from
workforce-management, where `CertifyAssociate` grants a certification that never expires and no other context can
see days ahead. A schedule is made days ahead, so it needs a qualification as a fact with dates, not a flag read at
the start of a shift. This ADR fixes the second aggregate of the context in pure Go and the application layer
around it. The Postgres adapter, the REST surface and the CloudEvents encoding come in the changes that follow and
start from the port and the contract written here.

## Decision

1. **One aggregate per associate.** `WorkProfile` (package `internal/domain/profile`) is identified by the
   `AssociateId`. It holds the home site, the employment type (`EMPLOYEE` or `AGENCY`), the contracted weekly
   minutes (0 to 4200, that is up to 70 hours; a part-timer or an agency worker may have 0), the end of the
   engagement, the qualifications, a version that starts at 1 and moves by one on every effective change, and the
   two instants of registration and last change. The aggregate never reads a clock and never mints an id: every
   command receives the time it needs, and the day a qualification is judged against.
2. **An agency profile has an end date.** `engagement_ends_on` is required for `AGENCY` and refused for `EMPLOYEE`.
   `ChangeContract` replaces the home site, the employment type, the minutes and the end date together, so a switch
   between the two types is one command that cannot leave the pair inconsistent. Nothing consumes a contract change
   yet, so it raises no event.
3. **Why the registry lives here, and what stays in workforce-management.** The registry (grant, revoke, validity)
   is a fact about a person that scheduling needs ahead of time, so it moves here. The gate stays where the
   assignment is: workforce-management keeps a version-guarded copy built from `QualificationGranted` and
   `QualificationRevoked` and keeps refusing an assignment to a path whose certification the associate lacks. A
   station's capability in fulfillment-execution is not an associate qualification and is untouched. The strangler
   steps (a union of the copy and the legacy list, then the old endpoint answering 410) belong to the changes that
   publish and consume the events, not to this one.
4. **A qualification name is the certification string of workforce-management, byte for byte.** The gate there
   requires, for a process path, the certification equal to the path family's canonical `matchPrefix` as the process
   path catalogue declares it (lower case, for example `pick`, `pack`, `rebin`, `slam`), resolved case-insensitively
   from the path id the caller gives (`PICK`, `pick-zone-a`); the comparison against the certifications an associate
   holds is an exact map lookup. process-path-management owns the canonical spelling and workforce-management owns
   the gate; this context owns only the registry, stays ignorant of the catalogue and makes no call to it. So
   `QualificationName` is trimmed, 1 to 64 bytes of valid UTF-8 without a control character, its case is preserved
   and it is compared exactly: `Forklift`, `forklift` and `FORKLIFT` are three qualifications, in `Holds`, in a
   listing and in the store. There is no Unicode normalisation either: the precomposed `caf\u00e9` and the
   decomposed `cafe\u0301` are two names (and, as associate ids, two profiles), because the consumers compare bytes
   and a fold here would grant what they do not recognise. A qualification granted as `Pick` or `PICK` is a person
   who is never qualified for the pick path, with no error anywhere; an operator who grants a path-gating
   qualification must write the lower-case `matchPrefix`, and the grant documentation of this context says so.
   **Carry, binding for the consumer in workforce-management that copies `QualificationGranted` and
   `QualificationRevoked`:** (1) store and compare the name exactly as published, never folding case in the copy;
   (2) keep the gate's present resolution (the catalogue family's `matchPrefix`, then an exact lookup in the copy),
   so a copy holding `pick` satisfies the paths `PICK` and `pick-zone-a`; (3) test it against the real catalogue
   values (`pick`, `pack`, `rebin`, `slam`, `relocate`): a granted `pick` qualifies and a granted `Pick` does not;
   (4) log a WARN and count `qualification_name_case_mismatch` when a consumed name equals a catalogue `matchPrefix`
   ignoring case but not exactly, so the silent case becomes visible. Folding case in the copy is rejected: it
   changes the gate's exact-match contract for every certification. **Producers satisfy the associate id rule
   too:** workforce-management accepts any non-empty string as an associate id, with no length cap and no trim,
   but an id that is not 1 to 64 bytes of valid UTF-8, trimmed, without a control character cannot get a profile
   here (a 400, loud), so whoever registers a profile must send an id that passes `NewAssociateId` as it is.
5. **Expiry is derived from dates, never raised.** A qualification is `{name, valid_from, valid_until?}`, both days
   inclusive. `Holds(name, on)` is true when `valid_from <= on` and there is no `valid_until` or `on <= valid_until`;
   `QualifiedOn(on)` lists the names held that day, sorted. Nothing happens on the day after the last one: there is
   no event, no sweep and no background job, and a consumer that needs to know reads the dates. An inverted window is
   `ErrInvalidQualificationWindow`. A grant that has already expired on the day of the grant is
   `ErrQualificationExpired`; a window ending on the day of the grant is still valid.
6. **Grant, renew, revoke.** Granting a name that is not held adds it; granting a name held with another window
   replaces the window (a renewal); granting the same window is `ErrNoChange`. Revoking removes a qualification,
   expired or not, and a name that is not held is `ErrQualificationNotHeld`. A profile holds at most 64
   qualifications, expired ones included, so a 65th distinct name is `ErrTooManyQualifications`; a renewal at the
   limit works, and revoking an expired qualification makes room. Every refused command leaves the aggregate as it
   was, tested with a model test over random command sequences.
7. **Version and event contract.** Every effective command adds one to the version. `QualificationGranted` (new or
   renewed) and `QualificationRevoked` carry the version the command produced and the time it received; events are
   pulled once and in the order they were raised. A contract change moves the version without an event, so a consumer
   keeps the highest version it has seen and never expects the versions of the events it receives to be consecutive.
   The use cases append the events through the existing `EventSink`, in the unit of work of the command, exactly as
   `ShiftScheduled` is: the sink's element type is the one-method interface every domain event satisfies, so the
   port did not change. The CloudEvents encoding of the two events, their AsyncAPI messages and the extension of the
   sensor that matches domain events with encoders (it scans the calendar package only) come with the events change;
   until then the twin records them without a message.
8. **`today` is the UTC day of the clock.** The use case passes the UTC calendar day of the instant it read to the
   aggregate. A site-local day would need the site's zone, which only a shift pattern knows today; the difference is a
   few hours around midnight for the single check "has this window already ended", and `Holds` itself takes the day
   its caller asks about, so scheduling is not affected.
9. **The repository saves over the version the caller loaded.** `ports.ProfileRepo.Save(p, expectedVersion)` has
   the shape of the calendar repositories: 0 inserts (a stored profile is `profile.ErrProfileExists`), any other
   value updates only when the stored version is exactly that one (`profile.ErrConcurrentUpdate` for another stored
   version and for none). The aggregate's own version plays no part in the guard, so a profile that took two
   commands since it was loaded is saved over the version it loaded and is refused over a row another writer moved,
   even by exactly one version. The use cases pass the version they read right after the lock, and 0 for a
   registration. `profile.ErrConcurrentUpdate` is `shared.ErrConcurrentUpdate`, the same value the calendar returns,
   so one row of the HTTP error table and one replay class serve both. `Get` answers `ports.ErrNotFound`;
   `GetForUpdate` is a row lock in Postgres and a plain read in the twin; `List` is a keyset page by associate id,
   compared bytewise, with the filters home site, employment type and qualified-for-on-a-day, and refuses with
   `repository.ErrInvalidProfileFilter` a limit below 1, a qualification without a day and a day without a
   qualification. A listing filter names the qualification exactly and the day inclusively at both ends of the
   window; a listed row carries every qualification of the profile, not only the one that matched. **Instants:** the
   aggregate keeps whatever the clock gives and the clock port rounds nothing; an adapter must keep at least
   microseconds (a `timestamptz` does) and must not truncate to a coarser unit. `Restore` refuses an `updated_at`
   before the `registered_at`, because the clock port can go backwards.
10. **The application layer.** `usecases.ProfileService` (inputs are plain text, dates `YYYY-MM-DD`, parsed before a
    unit of work starts) offers `RegisterProfile`, `ChangeProfileContract`, `GrantQualification`,
    `RevokeQualification`, `GetProfile`, `ListProfiles` and `ListQualified`, which is `ListProfiles` for one
    qualification on one day, optionally at one site. It is a service of its own beside the calendar's, over its own
    dependencies, so neither grows the other. Registering reads the profile under lock first and answers
    `ErrProfileExists`; the repository refuses the same insert as the backstop for a race. A listing serves at most
    500 rows, 100 by default, with an opaque cursor holding the last associate id; a view never carries a nil list.
11. **Privacy.** Associates are opaque ids. The profile holds no name, contact detail, pay or free text, and no
    individual performance data enters this context (ADR 0001). Even so, an associate id with its home site and
    qualifications can be personal data once a person can be told apart by it. Erasing a profile is therefore a
    decision for later, recorded in the release checklist: the aggregate has no delete today, and a deletion
    would also need a published fact for the copies other contexts keep.
12. **The twin passes the shared contract.** `repocontract.RunProfileRepoContract` holds the cases every adapter
    runs: the miss, the round trip with both instants (with microseconds, in any zone), the duplicate insert, the
    version guard (a stale loser, a profile never stored, an update over a version that was never stored), two
    commands saved over the loaded version, a lost update refused (two commands over a row another writer moved by
    one), the persistence of each kind of change, a profile with 64 qualifications, ids and names of 64 bytes (ASCII
    and 32 two-byte runes) saved, paged and filtered, ids compared exactly, the precomposed and decomposed spellings
    of an id or a name as two identities, keyset paging in byte order with a boundary id and rows inserted between
    pages, every filter, a listed row carrying every qualification, the qualified-on-a-day filter at the first and
    the last day of a window and one-day windows, qualification names compared exactly, the invalid filters, the
    rollback of a failed unit of work and racing writers (one insert wins, one stale update wins, locked updates all
    succeed). The suite is called beside `Run` today; the Postgres task moves it into `Run` (see the consequences).

## Consequences

- A qualification can be read by day without a clock, which is what a roster and a coverage count need.
- A consumer must not infer expiry from the absence of an event. It reads the window from the last
  `QualificationGranted` it has, and compares the day it cares about.
- Expired qualifications stay until revoked and count against the limit of 64; a person with sixty expired
  entries needs a revoke before a new grant. The limit keeps one profile small; a retention rule can come with the
  first real data.
- The case rule couples this context to the catalogue's spelling (decision 4); the carry there binds the consumer
  that copies the qualification events.
- **Binding for the Postgres adapter, the next change:** (1) `associate_id TEXT COLLATE "C"`, and the qualification
  name column `COLLATE "C"` wherever it is keyed or compared, because Go orders by bytes and a default collation
  orders `a1, A1, aa, b1, B2, é1, Z9` and breaks the keyset (`associate_id > $after`) between pages; the shift code
  does the same (ADR 0007); (2) a test on `information_schema.columns` pins `collation_name = 'C'` for those
  columns, because the test image is alpine, whose libc sorts bytes, so the contract goes green there and red on a
  Debian database; (3) `RunProfileRepoContract` moves into `Run` with `env.Profiles` set, with no skip; (4) the
  insert maps the unique violation to `profile.ErrProfileExists` by constraint name and the update is
  `WHERE associate_id = $1 AND version = $expected` with zero rows affected as `profile.ErrConcurrentUpdate`;
  (5) instants are `timestamptz`, never truncated below microseconds; (6) the migration is part of the unshipped
  set, edited in place if develop does not carry it yet.
- The next changes also add the REST resources with their replay classes (the refused 65th qualification should name
  how many entries are expired, so a client knows to revoke; no DELETE route exists, see decision 11), and the two
  events with their encoders and AsyncAPI messages.

## Related

- [ADR 0001](./0001-workforce-scheduling-bounded-context.md): the context, the profile it owns and the rule that no
  personal or performance data enters it.
- [ADR 0003](./0003-local-copies-consumed-contracts-and-event-catalogue.md) and
  [ADR 0004](./0004-decisions-and-behaviour-moves.md): the qualification events and the move of the registry.
- [ADR 0005](./0005-shift-calendar-model.md): the model conventions this aggregate follows (snapshots, versions,
  commands that take the time).
- [ADR 0006](./0006-application-layer-and-ports.md): the unit of work, the event sink and the repository contract.
