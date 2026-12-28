"""Require evidence for this slice and its prerequisites from the current checkout."""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.request import urlopen

import check_architecture
import golden_runner
import yaml
from lock_spec_hashes import ROOT

TASKS_FILE = ROOT / "spec/TASKS.yaml"
# Same Community profile for Flask reference checks and Go HTTP fixtures.
FIXTURE_ENV = {
    "DEPLOYMENT_EDITION": "COMMUNITY",
    "RBAC_ENABLED": "false",
    "LOGIN_DISABLED": "false",
    "ENABLE_EMAIL_PASSWORD_LOGIN": "true",
    "ENABLE_EMAIL_CODE_LOGIN": "false",
    "ENABLE_SOCIAL_OAUTH_LOGIN": "false",
    "ALLOW_REGISTER": "false",
    "MAIL_TYPE": "",
    "ENABLE_CHANGE_EMAIL": "true",
    "ENABLE_LEARN_APP": "true",
    "WEBAPP_PUBLIC_ACCESS_ENABLED": "true",
    "ENABLE_STEP_BY_STEP_TOUR": "false",
    "MARKETPLACE_ENABLED": "true",
    "CREATORS_PLATFORM_FEATURES_ENABLED": "true",
    "OPS_AGENT_TRACE_ENABLED": "false",
    "APP_WEB_URL": "https://apps.example.test/share/",
    "CONSOLE_WEB_URL": "https://console.example.test/studio/",
}


def load_plan() -> dict:
    plan = yaml.safe_load(TASKS_FILE.read_text())
    if plan["version"] != 2 or plan["target_module"] != check_architecture.MODULE or not plan["slices"]:
        raise ValueError("invalid task manifest")
    seen = set()
    seen_tests = set()
    for task in plan["slices"]:
        sid = task["id"]
        if not re.fullmatch(r"[SG][0-9]{2}", sid) or sid in seen or not set(task["depends_on"]) <= seen:
            raise ValueError(f"{sid}: duplicate, invalid or out-of-order dependency")
        seen.add(sid)
        if task["status"] not in ("done", "pending") or task["exit_gate"] != f"./harness/verify_slice.sh {sid}":
            raise ValueError(f"{sid}: invalid status or exit gate")
        tests = task["required_tests"]
        if not tests or not all(re.fullmatch(r"[a-z][a-z0-9_/]*/Test[A-Z0-9]\w*", test) for test in tests):
            raise ValueError(f"{sid}: expected package/TestName requirements")
        if seen_tests.intersection(tests) or len(tests) != len(set(tests)):
            raise ValueError(f"{sid}: duplicate test requirement")
        seen_tests.update(tests)
        if type(task["http"]) is not bool or task["http"] != any(golden_runner.FIXTURES_DIR.glob(f"{sid}_*.json")):
            raise ValueError(f"{sid}: HTTP fixture set does not match the manifest")
    return plan


def prerequisites(tasks: list[dict], sid: str) -> list[dict]:
    pending = {sid}
    selected = []
    for task in reversed(tasks):
        if task["id"] in pending:
            pending.remove(task["id"])
            pending.update(task["depends_on"])
            selected.append(task)
    if pending:
        raise ValueError(f"unknown slice: {sid}")
    return selected[::-1]


def check_results(lines, required: set[str]) -> None:
    """Only a passing top-level test in the required context counts. Skips fail."""
    missing = required.copy()
    skipped = []
    for line in lines:
        event = json.loads(line)
        package = event.get("Package", "").removeprefix(check_architecture.MODULE + "/internal/")
        action = event.get("Action")
        test = event.get("Test")
        if action in ("output", "build-output"):
            output = event["Output"]
            if output.strip() != "PASS" and not output.startswith(("=== ", "--- PASS:", "    --- PASS:")):
                print(output, end="")
        if test and action == "skip":
            skipped.append(f"{package}/{test}")
        if test and action == "pass":
            for name in required:
                prefix, target = name.rsplit("/", 1)
                if test == target and (package == prefix or package.startswith(prefix + "/")):
                    missing.discard(name)
    if skipped or missing:
        raise ValueError(f"required Go test evidence missing: {sorted(missing)}, skipped: {skipped}")


def check_http(tasks: list[dict]) -> None:
    # Run the binary directly so the process we reap is the one serving requests.
    with tempfile.TemporaryDirectory(prefix="dify-go-verify-") as directory:
        binary = Path(directory) / "api"
        subprocess.run(["go", "build", "-o", binary, "./cmd/api"], check=True)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", int(os.getenv("VERIFY_PORT", "0"))))
            addr = f"127.0.0.1:{sock.getsockname()[1]}"
        target = f"http://{addr}"
        with subprocess.Popen([binary], env={**os.environ, **FIXTURE_ENV, "GO_API_ADDR": addr}) as server:
            try:
                for _ in range(60):
                    if server.poll() is not None:
                        raise ValueError("Go API exited during startup")
                    try:
                        with urlopen(target + "/healthz", timeout=0.3) as response:
                            if response.status == 200:
                                break
                    except OSError:
                        pass
                    time.sleep(0.1)
                else:
                    raise ValueError("Go API readiness timeout")
                for task in tasks:
                    if task["http"]:
                        sid = task["id"]
                        if golden_runner.main(["--mode", "verify", "--target", target, "--slice", sid]):
                            raise ValueError(f"{sid}: HTTP verification failed")
                if server.poll() is not None:
                    raise ValueError("Go API exited during verification")
            finally:
                server.terminate()
                try:
                    server.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    server.kill()


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("slice", nargs="?", default="S00")
    args = parser.parse_args()
    os.chdir(ROOT)
    try:
        subprocess.run([sys.executable, "harness/lock_spec_hashes.py", "--verify"], check=True)
        tasks = prerequisites(load_plan()["slices"], args.slice)
        print("Verifying " + ", ".join(t["id"] for t in tasks), flush=True)
        if check_architecture.main():
            return 1
        subprocess.run(
            [sys.executable, "-B", "-m", "unittest", "discover", "-s", "harness"],
            check=True,
        )
        subprocess.run(["go", "build", "./..."], check=True)
        subprocess.run(["go", "vet", "./..."], check=True)
        if shutil.which("golangci-lint"):
            subprocess.run(["golangci-lint", "run", "./..."], check=True)
        required = {name for task in tasks for name in task["required_tests"]}
        # Keep test logs out of memory for large or verbose packages.
        with tempfile.TemporaryFile(mode="w+") as output:
            run = subprocess.run(
                ["go", "test", "-race", "-count=1", "-json", "./..."],
                stdout=output,
                check=False,
            )
            output.seek(0)
            check_results(output, required)
            run.check_returncode()
        if any(t["http"] for t in tasks):
            check_http(tasks)
        subprocess.run([sys.executable, "harness/lock_spec_hashes.py", "--verify"], check=True)
    except (
        ValueError,
        KeyError,
        OSError,
        subprocess.CalledProcessError,
        yaml.YAMLError,
    ) as exc:
        print(f"[FAIL] {args.slice}: {exc}", file=sys.stderr)
        return 1
    print(f"PASS: {args.slice} and dependencies")
    return 0


if __name__ == "__main__":
    sys.exit(main())
