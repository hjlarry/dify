"""Reject net-new Mock, MagicMock and SimpleNamespace calls in changed Python sources.

The guard tracks qualified names and aliases. Existing calls can move between
files or be renamed without failing the check. Copies and new arguments count
as new calls. AsyncMock and method patching are outside this rule's scope.
"""

from __future__ import annotations

import argparse
import ast
import sys
import textwrap
from collections import Counter
from dataclasses import replace

from ast_grep_guard import (
    Match,
    Violation,
    filter_moved_matches,
    git_output,
    is_python_source_path,
    match_key,
    parse_args,
    print_violations,
    rule_path,
    run_ast_grep,
)


def changed_file_versions(args: argparse.Namespace) -> dict[str, tuple[str, str]]:
    """Read Git blobs, preserving rename baselines and NUL-delimited filenames."""
    revisions = ["--cached"] if args.staged else [f"{args.base_rev}..HEAD"]
    status_text = git_output(
        "diff",
        "--name-status",
        "-z",
        "--find-renames",
        "--diff-filter=AMRD",
        "--no-ext-diff",
        *revisions,
        "--",
        *args.paths,
    )
    if not status_text:
        return {}
    fields = iter(status_text.rstrip("\0").split("\0"))
    old_revision = "HEAD" if args.staged else args.base_rev
    new_revision = "" if args.staged else "HEAD"
    versions: dict[str, tuple[str, str]] = {}
    for status in fields:
        try:
            old_path = next(fields)
            path = next(fields) if status.startswith("R") else old_path
        except StopIteration as exc:
            raise RuntimeError("Incomplete Git name-status output") from exc
        if not is_python_source_path(path):
            continue
        old_source = "" if status == "A" else git_output("show", f"{old_revision}:{old_path}")
        new_source = "" if status == "D" else git_output("show", f"{new_revision}:{path}")
        versions[path] = (old_source, new_source)
    return versions


def mock_matches(source: str) -> list[Match]:
    """Keep import renames from turning existing constructors into new calls."""
    bindings: dict[str, str] = {}
    for node in ast.parse(source).body:
        if isinstance(node, ast.Import):
            for alias in node.names:
                bindings[alias.asname or alias.name.split(".")[0]] = (
                    alias.name if alias.asname else alias.name.split(".")[0]
                )
        elif isinstance(node, ast.ImportFrom):
            for alias in node.names:
                bindings[alias.asname or alias.name] = alias.name
    matches = []
    for match in run_ast_grep(source, rule=rule_path("no_new_mock.yml")):
        # A call can be part of a multiline chain inside enclosing parentheses.
        tree = ast.parse(f"({textwrap.dedent(match.text)})")
        for node in ast.walk(tree):
            if isinstance(node, ast.Name) and node.id in bindings:
                node.id = bindings[node.id]
        matches.append(replace(match, text=ast.unparse(tree)))
    return matches


def find_new_mock_calls(changed: dict[str, tuple[str, str]]) -> list[Violation]:
    """Keep identical baseline calls, but catch alias changes outside their hunks."""
    removed: Counter[str] = Counter()
    added: list[tuple[str, Match]] = []
    for path, (old_source, new_source) in changed.items():
        if old_source == new_source:
            continue
        old_calls = Counter(match_key(match) for match in mock_matches(old_source))
        for match in mock_matches(new_source):
            key = match_key(match)
            if old_calls[key]:
                old_calls[key] -= 1
                continue
            added.append((path, match))
        removed.update(old_calls)
    return [
        Violation(
            path,
            match.line_number,
            "no-new-mock: instantiate a real class instead of Mock, MagicMock or SimpleNamespace",
        )
        for path, match in filter_moved_matches(added, removed)
    ]


def main() -> int:
    try:
        args = parse_args(__doc__)
        changed = changed_file_versions(args)
        violations = find_new_mock_calls(changed)
    except (OSError, RuntimeError) as exc:
        print(str(exc), file=sys.stderr)
        return 2
    print_violations(sorted(violations, key=lambda item: (item.path, item.line_number)))
    return 1 if violations else 0


if __name__ == "__main__":
    raise SystemExit(main())
