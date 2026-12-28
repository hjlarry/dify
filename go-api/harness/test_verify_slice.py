"""Regression tests for the evidence gate and the overnight orchestrator."""

import io
import json
import os
import re
import subprocess
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

import golden_runner
import lock_spec_hashes
import run_overnight
import verify_slice

MODULE = verify_slice.check_architecture.MODULE


def event(action, name="TestSession", package="identity/transport"):
    return json.dumps({"Action": action, "Package": f"{MODULE}/internal/{package}", "Test": name})


class GateTests(unittest.TestCase):
    def test_dependency_closure_and_unknown_slice(self):
        tasks = verify_slice.load_plan()["slices"]
        self.assertEqual(verify_slice.prerequisites(tasks, "S14"), tasks)
        self.assertEqual([s["id"] for s in verify_slice.prerequisites(tasks, "S01")], ["S00", "S01"])
        with self.assertRaisesRegex(ValueError, "unknown slice"):
            verify_slice.prerequisites(tasks, "S99")

    def test_graphon_dependencies_and_cutover(self):
        plan = verify_slice.load_plan()
        self.assertEqual(plan["graphon_version"], "0.10.0")
        tasks = plan["slices"]

        def closure(sid):
            return {s["id"] for s in verify_slice.prerequisites(tasks, sid)}

        graphon = {f"G{i:02}" for i in range(11)}
        self.assertEqual(closure("G00"), {"S00", "G00"})
        self.assertEqual(closure("G07"), {"S00"} | {f"G{i:02}" for i in range(8)})
        self.assertLessEqual({"G07", "S02", "S03", "S13"}, closure("G09"))
        for sid in ("S08", "S09"):
            self.assertIn("G09", closure(sid))
        self.assertLessEqual(graphon | {"S08", "S09"}, closure("G10"))
        self.assertIn("G10", closure("S14"))
        with self.assertRaisesRegex(ValueError, "unknown slice"):
            verify_slice.prerequisites(tasks, "S04")

    def test_schema_excludes_forbidden_tables_and_retains_shared_contracts(self):
        spec = verify_slice.TASKS_FILE.parent
        rules = verify_slice.check_architecture.load_scope(spec / "FORBIDDEN_SCOPE.yaml")
        tables = set(re.findall(r"CREATE TABLE public\.(\w+)", (spec / "schema.sql").read_text()))
        self.assertFalse(tables & rules["forbidden_tables"])
        self.assertFalse(any(name.startswith("knowledge_fs_") for name in tables))
        required = {
            "dify_setups",
            "resource_access_tokens",
            "resource_access_tokens_relation",
            "trigger_subscriptions",
            "workflow_pauses",
            "human_input_forms",
            "agent_workspace_bindings",
            "message_agent_thoughts",
            "dataset_api_token_bindings",
            "dataset_permissions",
            "dataset_process_rules",
            "document_segments",
            "child_chunks",
            "embeddings",
        }
        self.assertFalse(required - tables, required - tables)

    def test_manifest_requires_http_fixtures(self):
        with (
            tempfile.TemporaryDirectory() as folder,
            patch.object(golden_runner, "FIXTURES_DIR", Path(folder)),
            self.assertRaisesRegex(ValueError, "HTTP fixture"),
        ):
            verify_slice.load_plan()

    def test_test_must_pass_in_the_right_package(self):
        required = {"identity/TestSession"}
        verify_slice.check_results([event("pass")], required)
        for events in (
            [],
            [event("run")],
            [event("fail")],
            [event("pass", package="identity_other")],
            [event("pass", name="TestSession/one")],
            [event("pass"), event("skip", name="TestSession/one")],
        ):
            with (
                self.subTest(events=events),
                self.assertRaisesRegex(ValueError, "TestSession"),
            ):
                verify_slice.check_results(events, required)

    def test_lock_covers_harness_and_new_files(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            (root / "AGENTS.md").touch()
            (root / "harness").mkdir()
            lock = root / "harness/spec_hashes.sha256"
            code = root / "harness/gate.py"
            code.touch()
            with (
                patch.object(lock_spec_hashes, "ROOT", root),
                patch.object(lock_spec_hashes, "LOCK_FILE", lock),
                patch("sys.argv", ["lock_spec_hashes.py", "--verify"]),
                redirect_stdout(io.StringIO()),
            ):
                self.assertEqual(lock_spec_hashes.main(), 1)
                with patch("sys.argv", ["lock_spec_hashes.py"]):
                    self.assertEqual(lock_spec_hashes.main(), 0)
                self.assertEqual(lock_spec_hashes.main(), 0)
                code.write_text("changed")
                self.assertEqual(lock_spec_hashes.main(), 1)
                code.write_text("")
                (root / "harness/new.py").touch()
                self.assertEqual(lock_spec_hashes.main(), 1)

    def test_restart_uses_reachable_completions_and_dependencies(self):
        tasks = verify_slice.load_plan()["slices"]
        names = {s["id"]: run_overnight.completion_subject(s) for s in tasks}
        with patch.object(
            subprocess, "check_output", return_value=names["G01"] + "\nwip(go-api): blocked slice G00"
        ) as log:
            self.assertEqual(run_overnight.recorded_slices(tasks), {"S00"})
            log.return_value += "\n" + names["G00"]
            self.assertEqual(run_overnight.recorded_slices(tasks), {"S00", "G00", "G01"})

    def test_no_automatic_commit_of_unrelated_changes(self):
        with (
            patch.object(subprocess, "check_output", return_value=b"?? local.go\n"),
            self.assertRaisesRegex(RuntimeError, "Uncommitted"),
        ):
            run_overnight.check_clean_start()

    @patch.object(run_overnight, "recorded_slices", side_effect=lambda tasks: {"S00"})
    @patch.object(run_overnight, "check_clean_start")
    def test_overnight_stops_if_child_relocks(self, clean, recorded):
        plan = verify_slice.load_plan()
        plan["slices"] = plan["slices"][:2]
        plan["slices"][1]["status"] = "pending"
        with (
            patch.object(run_overnight, "load_plan", return_value=plan),
            patch.dict(os.environ, AGENT_CMD="agent {prompt}"),
            patch.object(run_overnight, "run_gate", return_value=(True, "")) as gate,
            patch.object(
                run_overnight,
                "compute_hashes",
                side_effect=[{"gate": "a"}, {"gate": "b"}],
            ),
            patch.object(run_overnight, "LOCK_FILE") as lock,
            patch.object(subprocess, "run", return_value=subprocess.CompletedProcess([], 0)) as launch,
            redirect_stdout(io.StringIO()),
        ):
            lock.read_bytes.side_effect = [b"original", b"changed"]
            with self.assertRaisesRegex(RuntimeError, "Protected files changed"):
                run_overnight.main()
            gate.assert_called_once_with("S00")
            self.assertEqual(launch.call_count, 2)
            self.assertEqual(launch.call_args.args[0][0], "agent")

    @patch.object(run_overnight, "recorded_slices", side_effect=lambda tasks: {"S00"})
    @patch.object(run_overnight, "check_clean_start")
    def test_only_initial_g00_can_record_graphon_references(self, clean, recorded):
        plan = verify_slice.load_plan()
        tasks = {task["id"]: task for task in plan["slices"]}
        for sid, existing in (("G00", False), ("G00", True), ("S01", False), ("S01", True)):
            with self.subTest(sid=sid, existing=existing), tempfile.TemporaryDirectory() as folder:
                root = Path(folder)
                case = root / "case.json"
                if existing:
                    case.write_text("recorded")
                plan["slices"] = [tasks["S00"], tasks[sid]]

                def launch(cmd, *, case=case, **kwargs):
                    if cmd[0] == "agent":
                        case.write_text("new")
                    return subprocess.CompletedProcess(cmd, 0)

                with (
                    patch.object(run_overnight, "load_plan", return_value=plan),
                    patch.dict(os.environ, AGENT_CMD="agent {prompt}"),
                    patch.object(run_overnight, "run_gate", return_value=(True, "")),
                    patch.object(run_overnight, "write_report"),
                    patch.object(run_overnight, "GRAPHON_CORPUS", root),
                    patch.object(lock_spec_hashes, "ROOT", root),
                    patch.object(run_overnight, "compute_hashes", return_value={}),
                    patch.object(subprocess, "run", side_effect=launch) as run,
                    redirect_stdout(io.StringIO()),
                ):
                    if sid == "G00" and not existing:
                        self.assertEqual(run_overnight.main(), 0)
                    else:
                        with self.assertRaisesRegex(RuntimeError, "Graphon reference corpus"):
                            run_overnight.main()
                        self.assertFalse(any(call.args[0][0] == "git" for call in run.call_args_list))


if __name__ == "__main__":
    unittest.main()
