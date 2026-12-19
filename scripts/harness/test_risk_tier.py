#!/usr/bin/env python3
"""Tests for risk_tier.py: each tier rule fires, the sync downgrade holds, and the CLI works in a real repo.

Run: python3 scripts/harness/test_risk_tier.py   (also wired into the template selftest)
The named incident cases come from ADR 0002's measurement: 100 of the last 100 develop merges had no review; the
fleet-sync PRs are byte-identical template files and must not need a human each; a 1,000-line PR is where reviews
find things.
"""
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import risk_tier as rt  # noqa: E402


def f(path, added=5, removed=0):
    return (path, added, removed)


def tier(files, **kw):
    return rt.classify(files, **kw)[0]


class High(unittest.TestCase):
    def test_every_gate_or_production_path_is_high(self):
        for path in (".github/workflows/ci.yml", ".github/workflows/deep/x.yml", "scripts/harness/hook.py",
                     ".claude/settings.json", "lefthook.yml", ".golangci.yml", "Makefile",
                     "migrations/0007_add.up.sql", "internal/adapters/outbound/postgres/migrations/0001.sql",
                     "terraform/10-platform/main.tf"):
            with self.subTest(path=path):
                self.assertEqual(tier([f(path)]), "high")

    def test_one_high_file_among_docs_makes_the_whole_pr_high(self):
        self.assertEqual(tier([f("README.md"), f("docs/a.md"), f(".github/workflows/ci.yml")]), "high")

    def test_a_breaking_contract_change_is_high(self):
        self.assertEqual(tier([f("apis/openapi.yaml")], breaking=True), "high")

    def test_a_diff_over_1000_lines_is_high_but_1000_is_not(self):
        self.assertEqual(tier([f("internal/domain/a.go", 600, 401)]), "high")
        self.assertEqual(tier([f("internal/domain/a.go", 600, 400)]), "medium")

    def test_generated_files_do_not_count_toward_the_size(self):
        big_generated = [f("docs/docs/api/orders.api.mdx", 4000, 0), f("go.sum", 900, 0), f("internal/domain/a.go", 30, 5)]
        self.assertEqual(tier(big_generated), "medium")

    def test_a_repo_override_adds_high_globs(self):
        extra = {"high": ["apis/*.yaml"], "low": [], "generated": []}
        self.assertEqual(rt.classify([f("apis/openapi.yaml")], extra=extra)[0], "high")
        self.assertEqual(rt.classify([f("apis/openapi.yaml")])[0], "medium")


class Low(unittest.TestCase):
    def test_docs_guides_and_tests_only_is_low(self):
        files = [f("README.md"), f("docs/adr/0003-x.md"), f(".claude/rules/rest-api.md"),
                 f("internal/domain/stock/stock_test.go"), f("features/pick.feature"),
                 f("docs/docs/api/orders.api.mdx"), f("testdata/contracts/inventory.asyncapi.yaml")]
        self.assertEqual(tier(files), "low")

    def test_one_code_file_among_docs_makes_it_medium(self):
        self.assertEqual(tier([f("README.md"), f("internal/application/usecases/pick.go")]), "medium")

    def test_a_dependabot_minor_bump_is_low_even_with_go_mod(self):
        self.assertEqual(tier([f("go.mod", 1, 1), f("go.sum", 2, 2)], dependabot_minor=True), "low")

    def test_dependabot_does_not_downgrade_a_workflow_edit(self):
        self.assertEqual(tier([f(".github/workflows/ci.yml")], dependabot_minor=True), "high")

    def test_an_empty_diff_is_low(self):
        self.assertEqual(tier([]), "low")


class Medium(unittest.TestCase):
    def test_domain_adapter_chart_and_go_mod_are_medium(self):
        for path in ("internal/domain/stock/stock.go", "internal/adapters/inbound/http/orders.go",
                     "charts/x/templates/deployment.yaml", "go.mod", "apis/openapi.yaml", "cmd/api/main.go"):
            with self.subTest(path=path):
                self.assertEqual(tier([f(path)]), "medium")


class SyncDowngrade(unittest.TestCase):
    """The 50 fleet-sync PRs are byte-identical template files: the template PR got the review once."""

    def test_incident_fleet_sync_of_template_files_is_low(self):
        files = [f(".github/workflows/ci.yml", 3, 3), f("scripts/harness/hook.py", 20, 4), f("Makefile", 2, 1)]
        same = {p for p, _, _ in files}
        tier_, reasons = rt.classify(files, template_identical=same)
        self.assertEqual(tier_, "low")
        self.assertTrue(any("sync downgrade" in r for r in reasons))

    def test_one_drifted_file_keeps_the_pr_high(self):
        files = [f(".github/workflows/ci.yml"), f("scripts/harness/hook.py")]
        self.assertEqual(tier(files, template_identical={".github/workflows/ci.yml"}), "high")

    def test_a_sync_next_to_a_code_change_is_medium_not_low(self):
        files = [f("Makefile"), f("internal/domain/a.go")]
        self.assertEqual(tier(files, template_identical={"Makefile"}), "medium")

    def test_identity_does_not_excuse_a_breaking_change_or_a_huge_diff(self):
        self.assertEqual(tier([f("Makefile")], template_identical={"Makefile"}, breaking=True), "high")
        self.assertEqual(tier([f("scripts/harness/hook.py", 1500, 0)], template_identical={"scripts/harness/hook.py"}), "high")


class Parsing(unittest.TestCase):
    def test_numstat_lines_and_binary_files(self):
        text = "12\t3\tinternal/a.go\n-\t-\tdocs/logo.png\n0\t7\tREADME.md\n"
        self.assertEqual(rt.parse_numstat(text), [("internal/a.go", 12, 3), ("docs/logo.png", 0, 0), ("README.md", 0, 7)])

    def test_renames_use_the_new_path(self):
        self.assertEqual(rt.parse_numstat("1\t1\tinternal/{old => new}/a.go\n")[0][0], "internal/new/a.go")
        self.assertEqual(rt.parse_numstat("1\t1\told.md => new.md\n")[0][0], "new.md")

    def test_config_subset(self):
        cfg = rt.parse_config("# per repo\nhigh:\n  - apis/*.yaml\n  - 'charts/**'\nlow:\n  - notes/*\n")
        self.assertEqual(cfg, {"high": ["apis/*.yaml", "charts/**"], "low": ["notes/*"], "generated": []})

    def test_config_rejects_unknown_keys(self):
        with self.assertRaises(ValueError):
            rt.parse_config("medium:\n  - x\n")


class Cli(unittest.TestCase):
    def run_cli(self, *args, stdin=None, cwd=None):
        return subprocess.run([sys.executable, os.path.join(HERE, "risk_tier.py"), *args], input=stdin,
                              capture_output=True, text=True, cwd=cwd)

    def test_stdin_numstat(self):
        r = self.run_cli("--stdin", "--json", stdin="3\t1\tREADME.md\n", cwd=tempfile.gettempdir())
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn('"label": "risk:low"', r.stdout)

    def test_bad_override_file_is_a_what_why_fix_error(self):
        with tempfile.TemporaryDirectory() as tmp:
            cfg = Path(tmp) / "risk-tiers.yml"
            cfg.write_text("nonsense:\n  - x\n")
            r = self.run_cli("--stdin", "--config", str(cfg), stdin="1\t1\tREADME.md\n")
        self.assertEqual(r.returncode, 2)
        for word in ("WHAT:", "WHY:", "FIX:"):
            self.assertIn(word, r.stderr)

    def test_real_repo_with_template_identity(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo, template = Path(tmp, "svc"), Path(tmp, "template")
            (template / "scripts/harness").mkdir(parents=True)
            (template / "scripts/harness/hook.py").write_text("same\n")
            (repo / "scripts/harness").mkdir(parents=True)

            def g(*a):
                subprocess.run(["git", "-c", "user.email=t@t", "-c", "user.name=t", *a], cwd=repo, check=True,
                               capture_output=True)
            g("init", "-q", "-b", "develop")
            (repo / "README.md").write_text("x\n")
            g("add", "-A")
            g("commit", "-q", "-m", "base")
            base = subprocess.run(["git", "rev-parse", "HEAD"], cwd=repo, capture_output=True, text=True).stdout.strip()
            (repo / "scripts/harness/hook.py").write_text("same\n")
            g("add", "-A")
            g("commit", "-q", "-m", "sync")
            plain = self.run_cli("--base", base, cwd=repo)
            synced = self.run_cli("--base", base, "--template", str(template), cwd=repo)
            (template / "scripts/harness/hook.py").write_text("newer\n")
            drifted = self.run_cli("--base", base, "--template", str(template), cwd=repo)
        self.assertTrue(plain.stdout.startswith("risk:high"), plain.stdout)
        self.assertTrue(synced.stdout.startswith("risk:low"), synced.stdout)
        self.assertTrue(drifted.stdout.startswith("risk:high"), drifted.stdout)


if __name__ == "__main__":
    unittest.main()
