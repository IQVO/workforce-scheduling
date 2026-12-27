---
paths:
  - "internal/adapters/inbound/http/**"
  - "apis/openapi*.yaml"
  - "apis/openapi/**"
---

# REST API (inbound adapter)

Routes, kept in sync with `apis/openapi.yaml` (`TestRoutesAndSpecAgree` fails on drift). ADR 0008 holds the reasons.

- `POST /sites/{site}/shift-patterns` -> `DefinePattern`
- `GET /sites/{site}/shift-patterns` -> `ListPatterns`
- `GET /sites/{site}/shift-patterns/{code}` -> `GetPattern`
- `PUT /sites/{site}/shift-patterns/{code}` -> `RedefinePattern`
- `POST /sites/{site}/shift-patterns/{code}/retirements` -> `RetirePattern`
- `POST /sites/{site}/shift-patterns/{code}/schedulings` -> `ScheduleRange`
- `POST /sites/{site}/scheduled-shifts` -> `ScheduleShift` (body names `pattern_code`) or `DeclareShift`
- `GET /sites/{site}/scheduled-shifts` -> `ListShifts` (`from`, `to`, `code`, `status`, `limit`, `cursor`)
- `GET /scheduled-shifts/{id}` -> `GetShift`
- `POST /scheduled-shifts/{id}/reschedules` -> `RescheduleShift`
- `POST /scheduled-shifts/{id}/cancellations` -> `CancelShift`
- `POST /work-profiles` -> `RegisterProfile`
- `GET /work-profiles` -> `ListProfiles` (`site`, `employment`, `qualified_for` with `on`, `limit`, `cursor`)
- `GET /work-profiles/{associate_id}` -> `GetProfile`
- `PUT /work-profiles/{associate_id}/contract` -> `ChangeProfileContract`
- `POST /work-profiles/{associate_id}/qualifications` -> `GrantQualification` (201 new, 200 renewed; the name is in the
  body, never in a path)
- `POST /work-profiles/{associate_id}/qualification-revocations` -> `RevokeQualification`
- `GET /healthz`, `GET /readyz`, `GET /metrics`

Profile problems (ADR 0011): 404 `profile-not-found`; 409 `profile-exists`, `qualification-not-held`,
`too-many-qualifications` (the detail counts the expired ones), `no-change`; 422 the domain's value refusals. No
`DELETE`: erasure is an owner decision. `404 profile-not-found`, `qualification-not-held`, `too-many-qualifications` and
`no-change` are RETRYABLE; `profile-exists` and the 422s are FINAL.

Work rules (ADR 0012): `PUT /sites/{site}/work-rules` (201 defined, 200 replaced, keyed), `GET /sites/{site}/work-rules`,
`GET /work-rules` (keyset by site). No `DELETE`: a policy is replaced. 404 `work-rules-not-found` and 409 `no-change` are
RETRYABLE; 422 `invalid-work-rules` (names every offending field) is FINAL; 422 `shift-exceeds-site-maximum`, returned by
the shift routes, is RETRYABLE.

Coverage (ADR 0014), reads only: `GET /coverage` (`site`, `scheduled_shift_id`, `path_id`, `gap=open|closed`, `limit` 1 to 500, `cursor`; keyset on the bytes of site, shift, path), `GET /coverage/{scheduled_shift_id}/{path_id}` (404 `coverage-not-found`, RETRYABLE) and `GET /coverage/unmatched` (the labour plans that name no scheduled shift, with the `count` of all of them). No mutation verb: the copy is fed by events only.

Adherence (ADR 0016), reads only: `GET /adherence` (`site`, `associate_id`, `scheduled_shift_id`, `status`, `from` and `to` as the local days of the shifts, `limit` 1 to 500, `cursor`; keyset on the bytes of site, shift, associate), `GET /adherence/{scheduled_shift_id}/{associate_id}` (404 `adherence-not-found`, RETRYABLE) and `GET /adherence/unmatched` (the attendance facts that name no site, with the `count` of all of them, keyset on the bytes of their event id). No mutation verb: the rows are fed by the roster and by events only.

Time off requests (ADR 0018): `POST /sites/{site}/time-off-requests` (201 `REQUESTED`; the window as `from_date`, `to_date` and `zone`, or as `from` and `to`; `reason_code` from the closed list), `GET /time-off-requests` (`site`, `associate_id`, `state`, `from` and `to` as a span, `limit` 1 to 500, `cursor`; keyset on the bytes of site, associate, id), `GET /time-off-requests/{id}` and the decisions `POST /time-off-requests/{id}/approvals`, `.../declinations`, `.../cancellations` (200, no body read), all `POST`s keyed. `time-off-not-found` and `time-off-overlaps-schedule` (an approval over published assignments, with `assignments` and `assignment_count`) are RETRYABLE; `illegal-time-off-transition`, `invalid-time-off-window`, `invalid-time-off-reason` and `invalid-time-off-id` are FINAL. `assignment-inside-time-off` (422, RETRYABLE) is a rule of the roster.

Flex offers (ADR 0019): `POST /sites/{site}/flex-offers` (201 `OPEN`; `scheduled_shift_id`, `path`, `kind` VET or VTO, `heads_offered` 1 to 100, `opens_at`, `closes_at`, `reason_code` of the kind's closed list), `GET /flex-offers` (`site`, `scheduled_shift_id`, `path`, `kind`, `state`, `limit` 1 to 500, `cursor`; keyset on the bytes of site, shift, path, id), `GET /flex-offers/{id}` (every offer says `expired`, derived at the read: `OPEN` and `now >= closes_at`; nothing stores or announces it), `POST /flex-offers/{id}/acceptances` (`associate_id`; 201 when a head was taken, 200 `replayed: true` when the associate held one) and `POST /flex-offers/{id}/closures` (200, no body read), all `POST`s keyed. A refused VET acceptance answers the roster's own slug and status and leaves the offer unchanged; a VTO acceptance by an associate who is not on the shift is 409 `associate-not-scheduled`. `flex-offer-not-open`, `invalid-flex-window`, `flex-window-after-shift`, `invalid-flex-kind`, `invalid-flex-reason`, `invalid-flex-heads`, `flex-site-mismatch`, `flex-shift-cancelled` and `invalid-flex-offer-id` are FINAL; `flex-offer-not-found`, `flex-offer-outside-window`, `flex-offer-exists`, `no-coverage-gap`, `no-coverage-surplus`, `flex-heads-above-coverage`, `associate-not-scheduled` and `flex-schedule-not-published` are RETRYABLE.

Schedule proposals (ADR 0020): `POST /sites/{site}/schedule-proposals` (200; `from`, `to` as the local days of the window, at most 14, optionally `paths`) is a read-only POST: it takes no `Idempotency-Key` (one that is sent is ignored), stores and announces nothing, and is marked `x-read-only-post` so the ruleset does not ask it for a key. The answer holds `proposed` (each the body of `POST .../assignments`), `unfilled` (a closed `reason`, and `rule` for a broken work rule), `truncated` and the `schedule` it was read from. `proposal-window-too-long` and `proposal-too-many-paths` are FINAL; `proposal-window-spans-schedules` and `proposal-too-many-gaps` are RETRYABLE; `work-schedule-not-found` is a 404 when no schedule of the site holds the window. REST only: no MCP tool.

Work schedules (ADR 0013): `POST /sites/{site}/work-schedules` (201 a draft), `GET /sites/{site}/work-schedules/{from}/{to}`
(with the assignments), `GET /work-schedules` (`site`, `status`, `limit`, `cursor`; keyset by site, then first day),
`POST .../assignments` (201), `POST .../unassignments` (200) and `POST .../publications` (200 with the published schedule; a request body is not read). No `DELETE`.
`schedule-exists`, `schedule-period-overlaps`, `schedule-already-published`, `shift-outside-site`, `shift-outside-period`
and `invalid-period` are FINAL; `work-schedule-not-found`, `already-assigned`, `not-assigned`, `too-many-assignments`,
`associate-double-booked` and every rule an assignment can break (`no-work-profile`, `shift-not-schedulable`,
`home-site-mismatch`, `qualification-missing`, `associate-unavailable`, `assignment-inside-time-off`, `rest-rule-broken`, `weekly-minutes-exceeded`,
`consecutive-days-exceeded`) and `schedule-not-publishable` are RETRYABLE. A refused publication is a 422 whose problem
adds `violations` (the first 100) and `violation_count`.

## Conventions

- Error shape: RFC 7807 `application/problem+json`, `type = https://errors.workforce-scheduling.warehouse-systems.dev/<slug>`.
  The catalogue (`errors.go`) maps each sentinel to a status, a slug and a replay class; a new sentinel needs a row,
  a spec mention and a class. 400 the request, 404 missing, 409 conflict or illegal state, 422 a value the domain
  refuses, 503 a transient database error (`Retry-After`).
- Every `POST` and `PUT` needs `Idempotency-Key`; replay answers carry `Idempotency-Replayed: true`. FINAL answers are
  stored, RETRYABLE ones release the key, a 5xx is never stored.
- Lists are `{items, nextCursor}` with `limit` and `cursor`; bodies are `snake_case`; dates `YYYY-MM-DD`.
- Bodies: `application/json` only (415), at most 64 KiB (413), both refused before the idempotency key is looked at.
  Every answer carries `Cache-Control: no-store` and `X-Content-Type-Options: nosniff`.
- Side effects of a handler (events, counters, outbound calls) live inside its unit of work: the losers of an
  idempotency race run their handler and are rolled back.
- Path parameters are decoded before they are validated (`pathParam`), so every spelling of an escape is one value.
- A transient database error (40001, 57014, class 08, 57P01-03, 53300, a network error) is `503` with `Retry-After`.
- `site` is validated at the edge with `shared.NewSiteCode`; query dates are parsed before any use case.
- Auth: none. The fleet reverted REST and MCP auth on 2026-09-11; `internal/architecture`'s
  `TestNoAuthMiddlewareReintroduced` keeps it out.
- Lint the spec with `make api-lint` (the fleet REST guideline, Spectral).
