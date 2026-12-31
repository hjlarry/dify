"""Run the focused KnowledgeFS gate from go-api/ against disposable services."""

from __future__ import annotations

import os
import re
import subprocess
import tempfile
from pathlib import Path

MODULE = "github.com/langgenius/dify/go-api/"
CORE = (
    *(
        f"internal/knowledge/*/{name}*.go"
        for name in ("space", "upgrade", "tidb", "mcp", "control_", "binding", "investigation")
    ),
    "internal/knowledge/domain/control/*.go",
)
# Dedicated integration files outside the Knowledge context. Exclude generated SQL.
INTEGRATION = (
    "cmd/internal/backend/spaces.go",
    "cmd/worker/space_*.go",
    "internal/app/usecase/workspace_cleanup.go",
    "internal/commercial/**/spaces.go",
    "internal/conversation/**/agent_investigation*.go",
    "internal/conversation/**/agent_knowledge.go",
    "internal/conversation/**/agent_space.go",
    "internal/conversation/repo/investigations.go",
    "internal/identity/*/knowledge_grants.go",
    "internal/identity/*/mcp_knowledge.go",
    "internal/identity/repo/membership_spaces.go",
    "internal/platform/config/space_worker.go",
    "internal/repo/spaceaccess/*.go",
    "internal/workflow/nodes/native_knowledge.go",
    "internal/workflow/nodes/space_rank.go",
    "internal/workflow/nodes/spaces.go",
)
ACCEPTANCE = "^Test(Knowledge|Space|WorkflowMiss|AgentSpace|WorkspaceCleanup|DatasetUpgrade|OpenKnowledgeFiles|LegacyKnowledge)"


def sources(patterns: tuple[str, ...]) -> set[str]:
    result = set()
    for pattern in patterns:
        paths = {
            str(path)
            for path in Path(".").glob(pattern)
            if not path.name.endswith("_test.go") and re.search(r"^func ", path.read_text(), re.MULTILINE)
        }
        if not paths:
            raise ValueError(f"no Go functions matched {pattern}")
        result.update(paths)
    return result


def run_tests(directory: Path, integration: set[str]) -> list[Path]:
    commands = directory / "commands"
    commands.mkdir()
    profiles = [directory / name for name in ("core.out", "integration.out", "commands.out")]
    packages = sorted({"./" + str(Path(path).parent) for path in integration})
    for profile, targets in zip(profiles, [["./internal/knowledge/..."], packages]):
        subprocess.run(
            [
                "go",
                "test",
                "-count=1",
                "-timeout=30m",
                "-covermode=atomic",
                "-coverpkg=" + ",".join(targets),
                f"-coverprofile={profile}",
                *targets,
            ],
            check=True,
        )
    subprocess.run(
        [
            "go",
            "test",
            "-race",
            "-tags=vectorinterop",
            "-count=1",
            "-timeout=25m",
            "-v",
            "./internal/acceptance",
            "-run",
            ACCEPTANCE,
        ],
        env={**os.environ, "DIFY_TEST_COVERDIR": str(commands)},
        check=True,
    )
    subprocess.run(["go", "tool", "covdata", "textfmt", f"-i={commands}", f"-o={profiles[-1]}"], check=True)
    return profiles


def changed_ranges(files: set[str], base: str) -> dict[str, list[range]]:
    if not base or not base.strip("0"):
        return {}
    diff = subprocess.check_output(
        [
            "git",
            "diff",
            "--no-ext-diff",
            "--no-renames",
            "--relative",
            "-U0",
            base,
            "HEAD",
            "--",
            *sorted(files),
        ],
        text=True,
    )
    changes: dict[str, list[range]] = {}
    for line in diff.splitlines():
        if line.startswith("+++ b/"):
            path = line.removeprefix("+++ b/")
            if path not in files:
                raise ValueError(f"unexpected integration file {path}")
            changes[path] = []
        elif match := re.match(r"^@@ -[0-9,]+ \+(\d+)(?:,(\d+))? @@", line):
            start, count = match.groups("1")
            changes[path].append(range(int(start), int(start) + int(count)))
    return changes


def verify(profiles: list[Path], core: set[str], integration: set[str], base: str) -> None:
    # A package may participate in several test binaries. Count each statement
    # block once and accept a hit from any unit, API or worker process.
    blocks: dict[str, int] = {}
    hits: set[str] = set()
    expected = core | integration
    seen: set[str] = set()
    for profile in profiles:
        with profile.open() as stream:
            if stream.readline().strip() != "mode: atomic":
                raise ValueError(f"invalid atomic coverage profile {profile}")
            for line in stream:
                location, count, executed = line.split()
                key = location.removeprefix(MODULE)
                path = key.partition(":")[0]
                if int(executed):
                    seen.add(path)
                if path not in expected:
                    continue
                if blocks.setdefault(key, int(count)) != int(count):
                    raise ValueError(f"inconsistent statement counts at {key}")
                if int(executed):
                    hits.add(key)
    for path in ("cmd/api/main.go", "cmd/worker/main.go"):
        if path not in seen:
            raise ValueError(f"missing command execution: {path}")
    if missing := expected - {key.partition(":")[0] for key in blocks}:
        raise ValueError(f"missing coverage for {sorted(missing)}")
    changes = changed_ranges(integration, base)
    groups: dict[str, list[str]] = {"core": [], "integration": [], "changed integration": []}
    for key in blocks:
        path, location = key.split(":")
        groups["core" if path in core else "integration"].append(key)
        if path in changes:
            first, last = (int(pos.split(".")[0]) for pos in location.split(","))
            if any(lines and first < lines.stop and last >= lines.start for lines in changes[path]):
                groups["changed integration"].append(key)
    for name, keys in groups.items():
        total = sum(blocks[key] for key in keys)
        if not total and name == "changed integration":
            continue
        covered = sum(blocks[key] for key in keys if key in hits)
        print(f"KnowledgeFS {name}: {covered}/{total} Go statements ({covered / max(total, 1):.2%})")
        if not total or covered * 100 < total * 90:
            raise SystemExit(f"KnowledgeFS {name} coverage is below 90%")


if __name__ == "__main__":
    core, integration = sources(CORE), sources(INTEGRATION)
    with tempfile.TemporaryDirectory() as tmp:
        verify(
            run_tests(Path(tmp), integration), core, integration, os.getenv("KNOWLEDGE_FS_COVERAGE_BASE", "")
        )
