#!/usr/bin/env python3
"""risk_tier: classify a pull request as risk:low, risk:medium or risk:high from what it changes (ADR 0002 decision 1).

Why it exists. 100 of the last 100 merged develop PRs in three service repos had no review at all, and the owner cannot
read ~50 repos' worth of diffs. The human's attention has to go where a change's blast radius sets it, not to every
line. The tier is COMPUTED from the changed paths and the diff size: no model call, no author input, no drift. The
change sets the tier, not the author.

  HIGH    anything that can weaken a gate or change production state irreversibly:
            .github/workflows/**, scripts/harness/**, .claude/settings.json, lefthook.yml, .golangci*, Makefile,
            migrations/**, terraform/**, a breaking contract change (--breaking, as `spec-breaking` reports it),
            or a diff over 1000 changed lines (generated files excluded).
  LOW     only docs, *.md, guides (.claude/rules|skills|agents), test-only files, pinned contract refreshes,
            regenerated .api.mdx; or a Dependabot patch/minor bump (--dependabot-minor).
  MEDIUM  everything else: domain, application and adapter code, additive spec changes, charts, go.mod.

Sync downgrade. A high-tier file that is byte-identical to the same path in the template checkout (--template DIR, at a
tagged harness version) counts as LOW: the template PR got the review once, so the ~50 sync PRs do not need it again.
A high file that differs from the template stays HIGH.

A per-repo `.github/risk-tiers.yml` may ADD globs under `high:`, `low:` and `generated:` (it never removes the
template's). Anything it adds to `low` only counts for files that no HIGH rule matches.

Usage
  risk_tier.py [--base REF] [--head REF]   REF defaults: merge-base with origin/develop (else origin/main), HEAD
               [--breaking] [--dependabot-minor] [--template DIR] [--json]
  Prints the tier and the reasons; exit 0 always (the check is advisory first, ADR 0002 consequences).
  --stdin      read `git diff --numstat` lines instead of running git (tests, other CI shapes)

stdlib only. classify() and parse_numstat() are pure so test_risk_tier.py drives them without a repository.
"""
from __future__ import annotations

import argparse
import fnmatch
import json
import re
import subprocess
import sys
from pathlib import Path

HIGH_GLOBS = (
    ".github/workflows/*", ".github/workflows/**",
    "scripts/harness/*", "scripts/harness/**",
    ".claude/settings.json", "lefthook.yml", ".golangci*", "Makefile",
    "migrations/*", "migrations/**", "*/migrations/*", "*/migrations/**",
    "terraform/*", "terraform/**",
)
GENERATED_GLOBS = (
    "*.api.mdx", "go.sum", "package-lock.json", "*.pb.go", "*.golden", "*.golden.json", "*_generated.go",
    "docs/docs/api/*", "docs/docs/api/**", "testdata/contracts/*", "testdata/contracts/**",
)
DOC_GLOBS = (
    "*.md", "*.mdx", "docs/*", "docs/**", ".claude/rules/*", ".claude/rules/**", ".claude/skills/*", ".claude/skills/**",
    ".claude/agents/*", ".claude/agents/**", "LICENSE",
)
TEST_GLOBS = ("*_test.go", "*/testdata/*", "*/testdata/**", "testdata/*", "testdata/**", "features/*.feature",
              "features/**", "test_*.py", "*/test_*.py", "*.test.ts", "*.test.tsx", "*.spec.ts")
CONTRACT_REFRESH_GLOBS = ("testdata/contracts/*", "testdata/contracts/**", "contracts/pinned*.json",
                          "internal/*/testdata/contracts/**")
BIG_DIFF_LINES = 1000


def matches(path: str, globs) -> bool:
    return any(fnmatch.fnmatchcase(path, g) for g in globs)


def parse_numstat(text: str) -> list[tuple[str, int, int]]:
    """`git diff --numstat` -> [(path, added, removed)]; binary files (`-`) count as 0 lines; renames use the new path."""
    out = []
    for line in text.splitlines():
        parts = line.split("\t")
        if len(parts) != 3:
            continue
        added, removed, path = parts
        if "=>" in path:  # `a/{old => new}/b` or `old => new`
            path = re.sub(r"\{[^{}]*=> ([^{}]*)\}", r"\1", path).replace("//", "/") if "{" in path else path.split(" => ")[-1]
        out.append((path.strip(), int(added) if added.isdigit() else 0, int(removed) if removed.isdigit() else 0))
    return out


def parse_config(text: str) -> dict[str, list[str]]:
    """The tiny YAML subset of .github/risk-tiers.yml: `high:` / `low:` / `generated:` followed by `  - glob` lines."""
    cfg: dict[str, list[str]] = {"high": [], "low": [], "generated": []}
    key = None
    for raw in text.splitlines():
        line = raw.split("#", 1)[0].rstrip()
        if not line.strip():
            continue
        if not line.startswith((" ", "\t", "-")) and line.endswith(":"):
            key = line[:-1].strip()
            if key not in cfg:
                raise ValueError(f"risk-tiers.yml: unknown key {key!r} (high, low, generated)")
        elif line.lstrip().startswith("- ") and key:
            cfg[key].append(line.lstrip()[2:].strip().strip("'\""))
        else:
            raise ValueError(f"risk-tiers.yml: cannot read line {raw!r}")
    return cfg


def classify(files, breaking: bool = False, dependabot_minor: bool = False, template_identical=frozenset(),
             extra: dict[str, list[str]] | None = None) -> tuple[str, list[str]]:
    """-> (tier, reasons). `files` is [(path, added, removed)]; `template_identical` the paths equal to the template."""
    extra = extra or {"high": [], "low": [], "generated": []}
    high_globs = HIGH_GLOBS + tuple(extra["high"])
    generated = GENERATED_GLOBS + tuple(extra["generated"])
    reasons: list[str] = []

    if not files:
        return "low", ["no changed files"]

    high_hits = []
    for path, _, _ in files:
        if matches(path, high_globs):
            if path in template_identical:
                reasons.append(f"{path}: high-tier path, byte-identical to the template (sync downgrade)")
            else:
                high_hits.append(path)
    if high_hits:
        reasons += [f"{p}: can weaken a gate or change production state" for p in high_hits]
    if breaking:
        high_hits.append("(breaking contract change)")
        reasons.append("a breaking contract change, as spec-breaking reports it")
    counted = sum(a + r for p, a, r in files if not matches(p, generated))
    if counted > BIG_DIFF_LINES:
        high_hits.append("(diff size)")
        reasons.append(f"{counted} changed lines outside generated files (limit {BIG_DIFF_LINES})")
    if high_hits:
        return "high", reasons

    if dependabot_minor:
        return "low", reasons + ["a Dependabot patch or minor bump"]

    low_globs = DOC_GLOBS + TEST_GLOBS + CONTRACT_REFRESH_GLOBS + GENERATED_GLOBS + tuple(extra["low"])
    not_low = [p for p, _, _ in files
               if not matches(p, low_globs) and not (p in template_identical and matches(p, high_globs))]
    if not not_low:
        return "low", reasons + ["only docs, guides, tests, pinned contracts, generated files or template-identical syncs"]
    return "medium", reasons + [f"{len(not_low)} file(s) change behaviour, e.g. {not_low[0]}"]


# --- git glue ---------------------------------------------------------------------------------------------------

def git(*args: str, cwd: str | None = None) -> str:
    return subprocess.run(["git", *args], capture_output=True, text=True, check=True, cwd=cwd).stdout


def default_base() -> str:
    for ref in ("origin/develop", "origin/main"):
        try:
            return git("merge-base", ref, "HEAD").strip()
        except subprocess.CalledProcessError:
            continue
    return "HEAD"


def template_identical(files, head: str, template: Path) -> set[str]:
    same = set()
    for path, _, _ in files:
        if not matches(path, HIGH_GLOBS):
            continue
        ours = subprocess.run(["git", "show", f"{head}:{path}"], capture_output=True)
        theirs = template / path
        if ours.returncode == 0 and theirs.is_file() and theirs.read_bytes() == ours.stdout:
            same.add(path)
    return same


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("--base")
    parser.add_argument("--head", default="HEAD")
    parser.add_argument("--breaking", action="store_true", help="spec-breaking reported a breaking contract change")
    parser.add_argument("--dependabot-minor", action="store_true")
    parser.add_argument("--template", type=Path, help="checkout of the template at a tagged harness version")
    parser.add_argument("--config", type=Path, default=Path(".github/risk-tiers.yml"))
    parser.add_argument("--stdin", action="store_true", help="read `git diff --numstat` from stdin")
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args(argv)

    try:
        extra = parse_config(args.config.read_text()) if args.config.is_file() else None
    except ValueError as error:
        print(f"WHAT: {error}\nWHY: a per-repo override must be readable or the tier is wrong.\n"
              "FIX: use `high:`, `low:` or `generated:` followed by `  - glob` lines.", file=sys.stderr)
        return 2
    if args.stdin:
        files, same = parse_numstat(sys.stdin.read()), set()
    else:
        base = args.base or default_base()
        files = parse_numstat(git("diff", "--numstat", f"{base}...{args.head}"))
        same = template_identical(files, args.head, args.template) if args.template else set()
    tier, reasons = classify(files, args.breaking, args.dependabot_minor, same, extra)
    if args.json:
        print(json.dumps({"tier": tier, "label": f"risk:{tier}", "reasons": reasons, "files": len(files)}))
    else:
        print(f"risk:{tier}")
        for reason in reasons:
            print(f"  - {reason}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
