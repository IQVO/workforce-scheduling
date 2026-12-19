# ADR 0004: Decisions D1 to D9 and the behaviour that moves

## Status

Accepted (2026-12-19), by the owner.

## Decisions

| Id | Decision | Taken |
|---|---|---|
| D1 | Name | `workforce-scheduling` |
| D2 | Tier | WMS |
| D3 | Classification | Generic, built behind a vendor-shaped published language |
| D4 | Qualification ownership | Moves here; workforce-management keeps a local copy that gates assignment |
| D5 | Schedule generation | Manual with validation first, greedy proposal later, solver later still |
| D6 | Individual performance as a scheduling input | No |
| D7 | Measured-rate and idle-share head proposal | Stays in workforce-management (the plan's move M4 is withdrawn) |
| D8 | Work-rule source in workforce-management | Site policy copy, env var `MAX_HOURS_PER_SHIFT` as fallback |
| D9 | Shift identity | New fleet-wide key (ADR 0002) |

## Moves into this context (all additive first, retirement per repo in its own ADR)

| Id | Behaviour | From | Mechanism |
|---|---|---|---|
| M1 | Qualification registry | workforce-management (`CertifyAssociate`, `certifications` on shift start) | `QualificationGranted/Revoked`; copy gates `AssignLabor`; union with the legacy list during the window; then the old endpoint answers 410 |
| M2 | Shift window | caller-supplied or derived in warehouse-planning | `ShiftScheduled`; an explicit caller value still wins |
| M3 | Work rules | workforce-management env var | `WorkRulePolicyChanged`; env var is the fallback |
| M5 | Attendance facts | workforce-management analytics topic only | Stay owned there; promoted to the integration topic |
| M6 | Planned breaks | nobody | Part of the shift pattern here; actual breaks stay in workforce-management |

fulfillment-execution is unaffected: its "certification" is a station capability, not an associate qualification.

## Consequences

The full wave plan, risks and KPIs live in the plan file named in ADR 0001; this ADR is the record of the choices.
