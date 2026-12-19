---
paths:
  - "**/*_test.go"
  - "**/*.prop.test.ts"
  - "**/*.prop.test.tsx"
  - "**/test_*.py"
  - "Makefile"
  - ".gremlins.yaml"
  - "stryker.config.*"
---

# Fleet rule: model-based, property-based, fuzz and mutation testing

Every application carries all four. Example tests pin the cases someone thought of. Properties and fuzzing go
looking for the cases nobody thought of. Mutation testing checks whether the tests would notice a bug at all.

Sources: J. Hughes, "How to Specify It!" (TFP 2019, LNCS 12053), which describes five kinds of property;
F. Hebert, "Property-Based Testing with PropEr, Erlang, and Elixir" (Pragmatic, 2019), ch. 9-10 on stateful
properties; M. Aniche, "Effective Software Testing" (Manning, 2022), ch. 5; go.dev/doc/security/fuzz;
rapid `statemachine.go`; fast-check "Model based testing"; Hypothesis "Stateful tests"; StrykerJS docs
(vitest runner, incremental mode); gremlins.dev; mutmut docs.

## Libraries (one per language)

| Concern | Go | TypeScript | Python |
|---|---|---|---|
| Properties + model-based | `pgregory.net/rapid` (`t.Repeat`) | `fast-check` + `@fast-check/vitest` (`fc.commands` + `fc.modelRun`) | `hypothesis` (`RuleBasedStateMachine`) |
| Fuzzing | native `testing.F` | fast-check `fc.string`/`fc.jsonValue`/`fc.anything` on parsers | hypothesis `st.binary`/`st.text` on parsers |
| Mutation | gremlins (`.gremlins.yaml`, thresholds are plain numbers) | StrykerJS + `@stryker-mutator/vitest-runner` | mutmut 3 |

Schemathesis (the `contract` job) still covers REST black-box fuzzing. The tests in this rule cover what it
cannot reach: the domain, the use cases, projectors, Kafka/CloudEvents, MCP/A2A argument decoding, parsers.

## 1. Choose the kind of property per package

Sort every domain package into one of these classes and write the matching test. Record the class in `PBT.md`.

- **A. Stateful aggregate or entity with commands** -> a model-based test (section 2). This is required for each
  one, not only the richest.
- **B. Pure policy, math or value object** -> stateless properties from Hughes's five kinds:
  - invariants: the result is always well formed (non-negative, sorted, within bounds)
  - postconditions: what must be true after the call (`find k (insert k v t) == v`)
  - metamorphic relations: a known change to the input causes a predictable change to the output (monotonic
    in quantity, independent of the order of the input, scaling)
  - inductive or algebraic laws: round trip, idempotence, identity, associativity
  - a reference oracle: a deliberately naive implementation (a sorted list, a linear scan) compared with the
    real one
- **C. Read model or projection** -> replay properties. Replaying the events gives the same model. A duplicate
  CloudEvent id does nothing. Where the ADR says order does not matter, a different order gives the same model.
- **D. Untrusted-input decoder** -> a fuzz target (section 3).
- **E. Nothing to test** (constants, wiring) -> say why in `PBT.md`.

Write properties as specifications. Never restate the implementation. A property that calls the same helper as
the code under test proves nothing.

## 2. Model-based (stateful) tests

The structure follows Hebert's description: a model, commands, preconditions and postconditions.

1. **Model:** the simplest data structure that predicts what the system should do. Use maps, counters and the
   state enum. Never copy the aggregate's own code. fast-check's guidance applies: "the model should not be a
   carbon copy of the system". Keep the model deterministic.
2. **Commands:** one per public command method of the aggregate, plus a read/observe command. Draw the arguments
   from generators that include boundary values (0, 1, max, empty, duplicates, unknown ids). Most of all, include
   **illegal commands** for the current state: they must be rejected with the documented error (`errors.Is`) and
   must leave the state and the pending events unchanged.
3. **Preconditions:** `t.Skip` (rapid), `check()` (fast-check) or `@precondition` (Hypothesis). Use them only for
   commands the API can never receive. Do not use a precondition to dodge the illegal transitions you are
   supposed to be testing.
4. **Postconditions:** after every command, compare each return value, error and emitted domain event with what
   the model predicts. "No panic" is not enough.
5. **Invariants:** the `""` action (rapid), `@invariant` (Hypothesis) or a check command. Typical invariants:
   quantities never go negative, reserved stays at or below on hand, the state is in the legal set, a terminal
   state stays terminal, version numbers are monotonic. If the aggregate has Snapshot/Restore, check that
   `Restore(Snapshot(x))` equals x in the invariant. That check is how the fleet found states that a command
   accepted but Restore refused.
6. **Generator coverage:** a model test that never reaches the interesting states passes without testing anything
   ("test your generators", Hughes section 4). Count the actions and the states reached across the run. Assert
   that every action ran at least once and every non-initial state was reached (rapid: counters in the harness
   checked in a `TestProp...Coverage`; fast-check: `fc.statistics`; Hypothesis: `event()` plus a coverage
   assertion).
7. **Shape (Go):** a harness struct with one method per action, run with
   `t.Repeat(map[string]func(*rapid.T){"cmd": h.cmd, ..., "": h.check})`. This keeps gocognit under 20. If
   `t.Repeat` cannot reach a deep state, use an explicit loop of 5-80 steps and say why in `PBT.md`.
8. **Application layer:** add at least one model-based test of the main use case service, run against the
   in-memory adapters. Check it against the model: idempotency keys (the same key returns the same result and
   produces no second event), published CloudEvents (type, subject, count), and repository state.
9. **Replay:** print the seed (rapid prints it; fast-check prints `seed`, `path` and `replayPath`). Commit a
   shrunk counterexample as a regression test. Delete `testdata/rapid/` before you commit.

## 3. Fuzz tests

- Every decoder of untrusted bytes gets a target: request DTOs, query/cursor/Idempotency-Key parsing, the
  CloudEvents envelope and `data` in Kafka consumers, MCP tool arguments, A2A messages, value-object parsers. The
  oracle says "never panics, returns a typed error", plus a round trip where one is defined.
- Keep targets fast and deterministic, with no global state (go.dev: targets run in parallel and in
  nondeterministic order). Do not use network listeners. Use `httptest.NewRecorder`.
- Commit the seed corpus under `testdata/fuzz/<Target>/`. A crasher is real input: commit it with the fix.

## 4. Mutation testing (measures the tests above)

- Go: the `mutation-fast` job runs gremlins per package on every PR. The nightly or weekly `mutation` job runs the
  full set. Thresholds are plain numbers. Never quote them: gremlins reads a quoted value as 0, so the gate never
  fails. Never lower a threshold. Property and model tests must run inside gremlins' test command, so do not hide
  them behind build tags.
- TypeScript: a StrykerJS `mutation` job on PRs runs with `--incremental`, caching `reports/stryker-incremental.json`
  by branch, with `thresholds.break` set at the measured baseline floored to an integer. A weekly job runs the full
  set. Mutate `src/**` logic only (not stories, styles or generated clients).
- Python: a `mutation` job runs mutmut against the package code with a minimum-score check. A weekly job runs the
  full set.
- A surviving mutant is either an equivalent mutant (list it in `MUTATION.md` with file:line, mutator and the
  reason) or a weak oracle or generator (strengthen the test). Never delete defensive code to raise the score.

## 5. CI gates (GitHub Actions, mandatory)

- `prop-fuzz` on every PR: Go runs `make prop` (`-rapid.checks=1000`, names contain `Prop`) and
  `make fuzz-smoke`; TS runs `FC_RUNS=2000 npm run test:prop`; Python runs Hypothesis with the `ci` profile.
- `mutation-fast` / `mutation` as described in section 4.
- `repo_lint` R14 (always on) fails a repo with no property/fuzz tests, no `prop-fuzz` job or no `fuzz-nightly.yml`.
- `fuzz-nightly.yml`: each fuzz target runs for the full 5 minutes, and properties run at 50k fast-check runs or 10k
  Hypothesis examples. A crash uploads its artifact and opens the `harness:red` issue. It never blocks a PR.
  Go nightlies are sharded so targets x 5m never meets the job timeout: a `plan` job lists the targets
  (`scripts/fuzz-smoke.sh --list`) and `scripts/fuzz_split.py` cuts them into shards of at most 6 (it fails if a
  target is left out), one matrix job per shard runs its slice, and one `report` job opens the `harness:red` issue
  if any shard failed or timed out. Never shrink FUZZTIME (or set `FUZZ_BUDGET`) to make a nightly fit; add a shard.
  `FUZZ_BUDGET` in `fuzz-smoke.sh` is for local or ad-hoc runs that must end by a deadline.

## 6. Rules that still hold

- A property must be able to fail. Mutate the code by hand once (invert a guard), watch the property fail and
  shrink, then revert.
- Never loosen a property to make it pass. A finding is fixed in its own commit, with the shrunk input as a
  regression test. A fix that changes visible behaviour or a contract becomes an Observation in `PBT.md` and goes
  to the owner. It is not fixed silently.
- CloudEvents 1.0 only. Tests assume no auth. process-path-management and labor-performance use local fakes
  only.
