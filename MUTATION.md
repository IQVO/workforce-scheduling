# Mutation testing

> Tool: gremlins v0.6.0 with the repo's `.gremlins.yaml` (workers 1, timeout coefficient 30, thresholds `efficacy: 99` and
> `mutant-coverage: 99`, plain numbers, so the gate is live).

## What runs where

- **Every PR** (`mutation-fast` CI job, `make mutation`): one `gremlins unleash` per package in `MUTATION_FAST_PKGS`
  (`./internal/domain/shared`, `./internal/domain/calendar`), stopping at the first package below a threshold.
- **Nightly / dispatch** (`mutation` CI job, `make mutation-full`): `gremlins unleash ./internal/domain`.

The property and model-based tests (`TestProp*`) run inside gremlins' test command (no build tags), at rapid's default 100 checks.

## Per package (measured 2026-12-20, `gremlins unleash <package>` on this branch, after the review fixes)

Killed / lived / not covered, test efficacy, mutator coverage.

| Package | Class | Measured |
|---|---|---|
| `internal/domain/shared` | B | 101 / 0 / 0, 100.00%, 100.00% (54 s) |
| `internal/domain/calendar` | A | 103 / 0 / 0, 100.00%, 100.00% (1 min 7 s) |

## Code shapes written for the gate

- `calendar.MaxShiftMinutes` is the literal `960` (16 hours), not `16 * 60`: gremlins reports an arithmetic mutant inside a
  constant expression as NOT COVERED, because no statement covers it.
- `nominalMinutes` no longer tests `start == end` and `(end < start) != crosses` beside the length range. The overnight flag adds a
  day, so a flag that disagrees with the clock times, and a start equal to the end, already give a length outside 30 minutes to
  16 hours; the range check refuses them all with the same error. The explicit tests of those cases stay. The earlier shape had a
  `<` versus `<=` boundary that was equivalent at equality (lived).
- No tagless `switch` anywhere in the domain: conditions are `if` chains, which Go's coverage opens a block for.

## Equivalent mutants

None: no mutant lived in either package.

Gremlins has no operator on two guards that were removed because they could never decide an outcome: `end after start` in
window validation and in `Occurrence`. `lengthMinutes` is zero or negative whenever the end is not after the start, so the
length range already refuses it. Hand mutants (a build overlay) that removed them survived, which is why they are gone.
The package no longer embeds the zone database (`time/tzdata`); the runtime image installs it.
