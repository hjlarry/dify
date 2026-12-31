"""Run real Git diffs and ast-grep rules for the incremental test-double guard."""

from __future__ import annotations

import shutil
import subprocess
import sys
import textwrap
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parents[2]
SCRIPT = REPO_ROOT / "scripts" / "check_no_new_test_doubles.py"
TEST_PATH = "dify-agent/tests/test_example.py"


def git(repo: Path, *args: str) -> str:
    return subprocess.run(["git", *args], cwd=repo, capture_output=True, text=True, check=True).stdout.strip()


def write_source(repo: Path, source: str, path: str = TEST_PATH) -> None:
    target = repo / path
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(textwrap.dedent(source).lstrip(), encoding="utf-8")


def commit(repo: Path) -> str:
    git(repo, "add", ".")
    git(repo, "commit", "-m", "test fixture")
    return git(repo, "rev-parse", "HEAD")


@pytest.fixture(scope="module")
def _template_repo(tmp_path_factory: pytest.TempPathFactory) -> Path:
    repo = tmp_path_factory.mktemp("guard-template")
    git(repo, "init", "-b", "main")
    git(repo, "config", "user.name", "Guard Tests")
    git(repo, "config", "user.email", "guard@example.com")
    write_source(repo, "value = 1\n")
    commit(repo)
    return repo


@pytest.fixture
def repo(_template_repo: Path, tmp_path: Path) -> Path:
    dest = tmp_path / "repo"
    shutil.copytree(_template_repo, dest)
    return dest


def run_guard(repo: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run([sys.executable, str(SCRIPT), *args], cwd=repo, capture_output=True, text=True, check=False)


def check_source(repo: Path, source: str) -> subprocess.CompletedProcess[str]:
    write_source(repo, source)
    git(repo, "add", TEST_PATH)
    return run_guard(repo, "--staged")


@pytest.mark.parametrize(
    "source",
    [
        "value = Mock()",
        "value = MagicMock(return_value=1)",
        "value = SimpleNamespace(id='id')",
        "value = unittest.mock.Mock()",
        "value = mock.MagicMock()",
        "value = types.SimpleNamespace()",
        "from unittest.mock import Mock as Factory\nvalue = Factory()",
        "from unittest.mock import (MagicMock as Factory, patch)\nvalue = Factory()",
        "from types import SimpleNamespace as Record\nvalue = Record(id=1)",
        "from unittest import mock as doubles\nvalue = doubles.Mock()",
        "import types as values\nvalue = values.SimpleNamespace()",
        "factory = Mock\nvalue = factory()",
        "factory = mock.MagicMock\nvalue = factory()",
        "factory = types.SimpleNamespace\nvalue = factory()",
        "value = Mock(\n    name='value',\n)",
        "def fixture():\n    return [Mock() for _ in range(2)]",
    ],
)
def test_rejects_new_mock_calls(repo: Path, source: str) -> None:
    result = check_source(repo, source)
    assert result.returncode == 1, result.stderr
    assert f"{TEST_PATH}:" in result.stderr
    assert "no-new-mock" in result.stderr


@pytest.mark.parametrize(
    "source",
    [
        "# Mock()\nvalue = 'MagicMock() SimpleNamespace()'",
        "value = RealModel(id='id')",
        "value = AsyncMock()",  # Not included in this three-constructor rule.
        "from other_library import Mock as Builder\nvalue = Builder()",
        "from other_library import SimpleNamespace as Builder\nvalue = Builder()",
        "def Mock():\n    return 1",  # A declaration is not a constructor call.
    ],
)
def test_ignores_strings_comments_and_unrelated_constructors(repo: Path, source: str) -> None:
    result = check_source(repo, source)
    assert result.returncode == 0, result.stderr


def test_detects_new_alias_binding_even_when_call_line_is_unchanged(repo: Path) -> None:
    source = "from domain import RealModel as Factory\n\nvalue = Factory()\n"
    write_source(repo, source)
    baseline = commit(repo)
    write_source(repo, source.replace("from domain import RealModel", "from unittest.mock import Mock"))
    commit(repo)
    result = run_guard(repo, "--base-rev", baseline)
    assert result.returncode == 1, result.stderr
    assert "no-new-mock" in result.stderr


def test_keeps_unchanged_baseline_but_rejects_an_additional_identical_call(repo: Path) -> None:
    source = "value = Mock()\nclass Legacy(ModelInstance):\n    def __init__(self): pass\n"
    write_source(repo, source)
    baseline = commit(repo)
    write_source(repo, source + "answer = 42\n")
    commit(repo)
    result = run_guard(repo, "--base-rev", baseline)
    assert result.returncode == 0, result.stderr
    write_source(repo, source + "another = Mock()\n")
    commit(repo)
    result = run_guard(repo, "--base-rev", baseline)
    assert result.returncode == 1, result.stderr
    assert "no-new-mock" in result.stderr


def test_replacing_one_mock_with_another_is_not_grandfathered(repo: Path) -> None:
    write_source(repo, "value = Mock()\n")
    baseline = commit(repo)
    write_source(repo, "value = MagicMock()\n")
    commit(repo)
    result = run_guard(repo, "--base-rev", baseline)
    assert result.returncode == 1, result.stderr


def test_patched_method_invocations_are_not_mock_constructors(repo: Path) -> None:
    write_source(repo, "def setup(client):\n    client.run = Mock()\n")
    baseline = commit(repo)
    write_source(repo, "def setup(client):\n    client.run = Mock()\n\ndef invoke(client):\n    client.run()\n")
    commit(repo)

    result = run_guard(repo, "--base-rev", baseline)

    assert result.returncode == 0, result.stderr


@pytest.mark.parametrize("change_value", [False, True])
def test_consolidation_preserves_import_aliases_but_rejects_changed_arguments(repo: Path, change_value: bool) -> None:
    source = "import datetime\nfrom unittest.mock import Mock\nvalue = Mock(return_value=datetime.timedelta(days=1))\n"
    write_source(repo, source)
    baseline = commit(repo)
    (repo / TEST_PATH).unlink()
    moved = source.replace("import datetime", "import datetime as dates").replace(
        "datetime.timedelta", "dates.timedelta"
    )
    moved = moved.replace("import Mock", "import Mock as Factory").replace("= Mock(", "= Factory(")
    if change_value:
        moved = moved.replace("days=1", "days=2")
    write_source(repo, moved, "dify-agent/tests/test_moved.py")
    commit(repo)

    result = run_guard(repo, "--base-rev", baseline)

    assert result.returncode == int(change_value), result.stderr


def test_mock_rule_applies_outside_tests(repo: Path) -> None:
    write_source(repo, "class Specialized(ModelInstance):\n    def __init__(self): pass\n", "dify-agent/src/example.py")
    git(repo, "add", ".")
    result = run_guard(repo, "--staged")
    assert result.returncode == 0, result.stderr
    write_source(repo, "value = SimpleNamespace()\n", "dify-agent/src/example.py")
    git(repo, "add", ".")
    result = run_guard(repo, "--staged")
    assert result.returncode == 1, result.stderr
    assert "dify-agent/src/example.py:1:" in result.stderr


def test_staged_mode_does_not_read_unstaged_content(repo: Path) -> None:
    write_source(repo, "value = RealModel()\n")
    git(repo, "add", TEST_PATH)
    write_source(repo, "value = Mock()\n")
    result = run_guard(repo, "--staged")
    assert result.returncode == 0, result.stderr


@pytest.mark.parametrize("mode", ["staged", "base"])
@pytest.mark.parametrize("add_violation", [False, True])
@pytest.mark.parametrize("filename", ["test_renamed.py", "test renamed.py"])
def test_renamed_files_keep_baseline_but_reject_new_violations(
    repo: Path, mode: str, add_violation: bool, filename: str
) -> None:
    legacy = "value = Mock()\n"
    added = "another = MagicMock()\n"
    source = "".join(f"# unchanged context {index}\n" for index in range(40)) + legacy
    write_source(repo, source)
    baseline = commit(repo)
    destination = f"dify-agent/tests/{filename}"
    git(repo, "mv", TEST_PATH, destination)
    write_source(repo, source + (added if add_violation else ""), destination)
    git(repo, "add", ".")
    assert git(repo, "diff", "--cached", "--name-status", "--find-renames").startswith("R")
    if mode == "base":
        commit(repo)
        result = run_guard(repo, "--base-rev", baseline)
    else:
        result = run_guard(repo, "--staged")
    assert result.returncode == int(add_violation), result.stderr
    if add_violation:
        assert destination in result.stderr


def test_invalid_revision_fails_closed(repo: Path) -> None:
    result = run_guard(repo, "--base-rev", "missing-revision")
    assert result.returncode == 2
    assert result.stderr


@pytest.mark.parametrize("mode", ["staged", "base"])
@pytest.mark.parametrize("change", ["move", "copy", "duplicate", "different"])
def test_consolidation_keeps_only_removed_matching_baselines(repo: Path, mode: str, change: str) -> None:
    source = 'def legacy():\n    return Mock(\n        name="legacy",\n    )\n'
    write_source(repo, source)
    baseline = commit(repo)
    if change != "copy":
        (repo / TEST_PATH).unlink()
    moved = source.replace("legacy", "new") if change == "different" else source
    consolidated = "class TestConsolidated:\n" + textwrap.indent(moved, "    ")
    if change == "duplicate":
        consolidated += textwrap.indent(source, "    ")
    destination = "dify-agent/tests/test_consolidated.py"
    write_source(repo, consolidated, destination)
    git(repo, "add", ".")
    if mode == "base":
        commit(repo)
        result = run_guard(repo, "--base-rev", baseline)
    else:
        result = run_guard(repo, "--staged")

    assert result.returncode == int(change != "move"), result.stderr
    if change != "move":
        assert destination in result.stderr


def test_requires_an_explicit_diff_source(repo: Path) -> None:
    assert run_guard(repo).returncode == 2
    assert run_guard(repo, "--staged", "--base-rev", "HEAD").returncode == 2


@pytest.mark.parametrize("add_violation", [False, True])
def test_pr_merge_uses_the_tested_target_revision(repo: Path, add_violation: bool) -> None:
    stale_base = git(repo, "rev-parse", "HEAD")
    violation = "value = Mock()\n"
    git(repo, "checkout", "-b", "feature")
    pr_path = "dify-agent/tests/test_pr.py"
    write_source(repo, violation if add_violation else "value = RealModel()\n", pr_path)
    commit(repo)
    git(repo, "checkout", "main")
    write_source(repo, violation)
    target_revision = commit(repo)
    git(repo, "merge", "--no-ff", "feature", "-m", "PR merge")

    # The stale event base incorrectly reports changes already in the target branch.
    stale_result = run_guard(repo, "--base-rev", stale_base)
    assert stale_result.returncode == 1, stale_result.stderr
    assert TEST_PATH in stale_result.stderr
    assert git(repo, "rev-parse", "HEAD^1") == target_revision

    result = run_guard(repo, "--base-rev", "HEAD^1")
    assert result.returncode == int(add_violation), result.stderr
    assert TEST_PATH not in result.stderr
    if add_violation:
        assert pr_path in result.stderr


def test_guard_only_checks_requested_projects(repo: Path) -> None:
    baseline = git(repo, "rev-parse", "HEAD")
    for folder in ("dify-agent", "fixtures"):
        write_source(repo, "value = Mock()\n", f"{folder}/example.py")
    commit(repo)
    result = run_guard(repo, "--base-rev", baseline, "--paths", "dify-agent")
    assert result.returncode == 1, result.stderr
    assert "dify-agent/example.py" in result.stderr
    assert "fixtures/example.py" not in result.stderr


def test_multiline_chain_reports_mock_constructors(repo: Path) -> None:
    result = check_source(repo, "value = (client\n    .fetch(SimpleNamespace(id=1))\n)\n")
    assert result.returncode == 1, result.stderr
    assert "no-new-mock" in result.stderr
