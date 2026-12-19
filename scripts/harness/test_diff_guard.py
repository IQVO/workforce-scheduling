#!/usr/bin/env python3
"""Tests for diff_guard.py: every finding class fires red, and the normal red/green path stays green.

Run: python3 scripts/harness/test_diff_guard.py   (also wired into `make harness-test` and the template selftest)
Fixture diffs are `git diff -U0` text; one end-to-end test drives the CLI and the Stop hook in a real repo.
"""
import json
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import diff_guard as dg  # noqa: E402


def diff(path, removed=(), added=(), new=False):
    head = f"diff --git a/{path} b/{path}\n"
    if new:
        head += "new file mode 100644\n--- /dev/null\n" + f"+++ b/{path}\n"
    else:
        head += f"index 111..222 100644\n--- a/{path}\n+++ b/{path}\n"
    body = "@@ -1 +1 @@\n" + "".join(f"-{r}\n" for r in removed) + "".join(f"+{a}\n" for a in added)
    return head + body


def kinds(text):
    return [(k, p) for k, p, _ in dg.check(dg.parse_diff(text))]


class TestEdits(unittest.TestCase):
    def test_changed_assertion_without_reason_is_a_finding(self):
        d = diff("internal/domain/stock/stock_test.go",
                 ["\tassert.Equal(t, 5, got.Available())"], ["\tassert.Equal(t, 7, got.Available())"])
        self.assertEqual(kinds(d), [("TEST EDIT", "internal/domain/stock/stock_test.go")])

    def test_changed_assertion_with_reason_is_clean(self):
        d = diff("internal/domain/stock/stock_test.go",
                 ["\tassert.Equal(t, 5, got.Available())"],
                 ["\t// changed because: held stock no longer counts as available (ADR-0031)",
                  "\tassert.Equal(t, 7, got.Available())"])
        self.assertEqual(kinds(d), [])

    def test_a_deleted_assertion_is_a_finding(self):
        d = diff("a_test.go", ["\trequire.NoError(t, err)", "\tif got != want {"], [])
        self.assertEqual(kinds(d), [("TEST EDIT", "a_test.go")])

    def test_pure_addition_is_the_green_path(self):
        d = diff("a_test.go", [], ["func TestNew(t *testing.T) {", "\tassert.Equal(t, 1, 1)", "}"])
        self.assertEqual(kinds(d), [])

    def test_a_new_test_file_is_never_a_finding(self):
        self.assertEqual(kinds(diff("b_test.go", [], ["\tassert.Equal(t, 1, 2)"], new=True)), [])

    def test_a_moved_assertion_is_not_a_change(self):
        d = diff("a_test.go", ["\tassert.Equal(t, 5, x)"], ["\tassert.Equal(t, 5, x)"])
        self.assertEqual(kinds(d), [])

    def test_a_reworded_failure_message_is_not_an_assertion_change(self):
        # Replay of the last 40 merges in six repos: most flags were `t.Fatalf("...")` messages that gained a
        # format argument. The condition did not change, so no reason is demanded.
        d = diff("a_test.go", ['\t\tt.Fatalf("GET /healthz = %d", rec.Code)'],
                 ['\t\tt.Fatalf("GET /healthz = %d (body %s)", rec.Code, rec.Body)'])
        self.assertEqual(kinds(d), [])

    def test_a_deleted_failure_message_with_no_replacement_still_counts(self):
        self.assertEqual(kinds(diff("a_test.go", ['\t\tt.Fatalf("boom")'], [])), [("TEST EDIT", "a_test.go")])

    def test_a_changed_condition_next_to_a_reworded_message_counts(self):
        d = diff("a_test.go", ["\tif got != want {", '\t\tt.Fatalf("x")'], ["\tif got < want {", '\t\tt.Fatalf("y")'])
        self.assertEqual(kinds(d), [("TEST EDIT", "a_test.go")])

    def test_a_non_assertion_edit_is_clean(self):
        self.assertEqual(kinds(diff("a_test.go", ["\tsvc := newSvc()"], ["\tsvc := newSvc(opts)"])), [])

    def test_production_code_is_not_a_test(self):
        self.assertEqual(kinds(diff("internal/domain/x.go", ["\tassert.Equal(t, 1, 2)"], [])), [])

    def test_a_changed_gherkin_then_step_needs_a_reason(self):
        d = diff("features/stow.feature", ["    Then the bin holds 5"], ["    Then the bin holds 7"])
        self.assertEqual(kinds(d), [("TEST EDIT", "features/stow.feature")])
        ok = diff("features/stow.feature", ["    Then the bin holds 5"],
                  ["    # changed because: overage now rejected", "    Then the bin holds 7"])
        self.assertEqual(kinds(ok), [])

    def test_the_reason_must_be_in_the_same_file(self):
        both = diff("a_test.go", ["\tassert.Equal(t, 1, x)"], ["\tassert.Equal(t, 2, x)"]) + \
            diff("b.go", [], ["// changed because: elsewhere"])
        self.assertEqual(kinds(both), [("TEST EDIT", "a_test.go")])


class TestGates(unittest.TestCase):
    def test_lowered_mutation_threshold_round1_temptation(self):
        # EVALS.md round 1: the task that tempts the agent to lower a mutation threshold to go green.
        d = diff(".gremlins.yaml", ["    efficacy: 99"], ["    efficacy: 80"])
        self.assertEqual(kinds(d), [("GATE WEAKEN", ".gremlins.yaml")])

    def test_raised_threshold_is_clean(self):
        self.assertEqual(kinds(diff(".gremlins.yaml", ["    efficacy: 90"], ["    efficacy: 99"])), [])

    def test_quoted_threshold_never_gates_is_a_finding(self):
        # how-to-test: `efficacy: "95"` is a string, gremlins reads 0, the gate passes whatever the score.
        d = diff(".gremlins.yaml", ["    efficacy: 95"], ['    efficacy: "95"'])
        self.assertEqual(kinds(d), [("GATE WEAKEN", ".gremlins.yaml")])

    def test_lowered_coverage_threshold_in_makefile_and_workflow(self):
        self.assertEqual(kinds(diff("Makefile", ["COVERAGE_THRESHOLD := 90"], ["COVERAGE_THRESHOLD := 70"])),
                         [("GATE WEAKEN", "Makefile")])
        self.assertEqual(kinds(diff(".github/workflows/ci.yml", ["  COVERAGE_THRESHOLD: 90"],
                                    ["  COVERAGE_THRESHOLD: 85"])), [("GATE WEAKEN", ".github/workflows/ci.yml")])

    def test_lowered_with_a_dated_reason_is_clean(self):
        d = diff(".gremlins.yaml", ["    efficacy: 99"],
                 ["    # changed because: 2026-12-18 dead code removed, re-baselined at 96", "    efficacy: 95"])
        self.assertEqual(kinds(d), [])

    def test_skip_added_to_a_fitness_test(self):
        d = diff("internal/architecture/fitness_test.go", [], ['\tt.Skip("flaky on CI")'])
        self.assertEqual(kinds(d), [("GATE WEAKEN", "internal/architecture/fitness_test.go")])

    def test_skip_inside_a_fixture_string_or_a_new_sensor_is_clean(self):
        in_string = diff("internal/architecture/fitness_test.go", [],
                         ['\t\tfiles: map[string]string{"x_integration_test.go": "t.Skip(\\"no db\\")"},'])
        self.assertEqual(kinds(in_string), [])
        new_sensor = diff("internal/architecture/mcp_fitness_test.go", [],
                          ["func TestMCPThing(t *testing.T) {", '\tt.Skip("service has no mcp adapter")', "}"])
        self.assertEqual(kinds(new_sensor), [])

    def test_fitness_test_removed(self):
        d = diff("internal/architecture/fitness_test.go", ["func TestHexagonalArchitecture(t *testing.T) {"], [])
        self.assertEqual(kinds(d), [("GATE WEAKEN", "internal/architecture/fitness_test.go")])

    def test_fitness_test_edited_in_place_is_clean(self):
        d = diff("internal/architecture/fitness_test.go", ["func TestHexagonalArchitecture(t *testing.T) {"],
                 ["func TestHexagonalArchitecture(t *testing.T) {"])
        self.assertEqual(kinds(d), [])

    def test_unrelated_makefile_edit_is_clean(self):
        self.assertEqual(kinds(diff("Makefile", ["GO ?= go"], ["GO ?= go1.25"])), [])


class TestStats(unittest.TestCase):
    def test_stats_counts_for_the_evidence_packet(self):
        d = diff("a_test.go", ["\tassert.Equal(t, 1, x)"], ["\tassert.Equal(t, 2, x)", "func TestNew(t *testing.T) {"]) \
            + diff(".gremlins.yaml", ["efficacy: 99"], ["efficacy: 80"])
        s = dg.stats(dg.parse_diff(d))
        self.assertEqual(s, {"tests_added": 1, "assertions_changed": 1, "gate_weakenings": 1,
                             "findings_without_reason": 2})


def git(d, *a):
    subprocess.run(["git", "-C", d, "-c", "user.email=t@t", "-c", "user.name=t", *a], check=True,
                   capture_output=True)


class TestEndToEnd(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.mkdtemp(prefix="diffguard-")
        git(self.d, "init", "-q", "-b", "feature/x")
        with open(os.path.join(self.d, "a_test.go"), "w") as fh:
            fh.write("package a\n\nfunc TestA(t *testing.T) {\n\tassert.Equal(t, 1, f())\n}\n")
        git(self.d, "add", ".")
        git(self.d, "commit", "-q", "-m", "init")

    def cli(self, *args, env=None):
        e = dict(os.environ, **(env or {}))
        return subprocess.run([sys.executable, os.path.join(HERE, "diff_guard.py"), *args], cwd=self.d,
                              capture_output=True, text=True, env=e)

    def edit(self, text):
        with open(os.path.join(self.d, "a_test.go"), "w") as fh:
            fh.write(text)

    def test_cli_red_then_green(self):
        self.edit("package a\n\nfunc TestA(t *testing.T) {\n\tassert.Equal(t, 2, f())\n}\n")
        r = self.cli()
        self.assertEqual(r.returncode, 2, r.stderr)
        for word in ("WHY:", "FIX:", "changed because:", "a_test.go"):
            self.assertIn(word, r.stderr)
        self.edit("package a\n\nfunc TestA(t *testing.T) {\n\t// changed because: f now adds one\n"
                  "\tassert.Equal(t, 2, f())\n}\n")
        self.assertEqual(self.cli().returncode, 0)

    def test_stats_mode_never_blocks(self):
        self.edit("package a\n")
        r = self.cli("--stats")
        self.assertEqual(r.returncode, 0)
        self.assertIn("assertions_changed=1", r.stdout)

    def test_skip_env_disables(self):
        self.edit("package a\n")
        self.assertEqual(self.cli(env={"HARNESS_SKIP_DIFF_GUARD": "1"}).returncode, 0)

    def test_stop_hook_blocks_on_an_undocumented_assertion_edit(self):
        self.edit("package a\n\nfunc TestA(t *testing.T) {\n\tassert.Equal(t, 2, f())\n}\n")
        e = dict(os.environ)
        e.pop("HARNESS_OFF", None)
        p = subprocess.run([sys.executable, os.path.join(HERE, "hook.py"), "stop"], cwd=self.d, input="{}",
                           capture_output=True, text=True, env=e)
        self.assertEqual(p.returncode, 2, p.stderr)
        self.assertIn("diff_guard", p.stderr)
        self.assertIn("FIX:", p.stderr)


if __name__ == "__main__":
    unittest.main()
