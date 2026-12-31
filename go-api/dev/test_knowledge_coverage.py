import io
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

import check_knowledge_coverage as gate


class KnowledgeGateTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.unit = self.profile(
            "unit",
            "core.go:1.1,2.2 9 0",
            "core.go:3.1,3.2 1 0",
            "integration.go:1.1,2.2 9 1",
            "integration.go:3.1,4.1 1 0",
        )
        self.live = self.profile(
            "live",
            "cmd/api/main.go:1.1,2.2 1 1",
            "cmd/worker/main.go:1.1,2.2 1 1",
            "core.go:1.1,2.2 9 1",
            "integration.go:1.1,2.2 9 0",
        )

    def profile(self, name, *rows):
        path = self.root / name
        path.write_text("mode: atomic\n" + "".join(gate.MODULE + row + "\n" for row in rows))
        return path

    def check(self, *paths, base=""):
        report = io.StringIO()
        with redirect_stdout(report):
            gate.verify(list(paths), {"core.go"}, {"integration.go"}, base)
        return report.getvalue()

    def test_disjoint_hits_and_repeated_zeroes(self):
        self.assertEqual(self.check(self.live, self.unit, self.live).count("9/10 Go statements"), 2)
        with self.assertRaisesRegex(SystemExit, "core coverage"):
            self.check(self.unit, self.live, self.profile("new", "core.go:5.1,6.1 1 0"))

    def test_missing_or_inconsistent_profiles(self):
        with self.assertRaisesRegex(ValueError, "missing command"):
            self.check(self.unit)
        with self.assertRaisesRegex(ValueError, "missing coverage"):
            self.check(self.profile("only", "cmd/api/main.go:1.1,2.2 1 1", "cmd/worker/main.go:1.1,2.2 1 1"))
        with self.assertRaisesRegex(ValueError, "inconsistent"):
            self.check(self.unit, self.live, self.profile("stale", "core.go:1.1,2.2 10 1"))

    @patch("check_knowledge_coverage.subprocess.check_output")
    def test_changed_block_cannot_hide_in_the_total(self, diff):
        diff.return_value = "+++ b/integration.go\n@@ -2,0 +4 @@\n+added\n"
        with self.assertRaisesRegex(SystemExit, "changed integration"):
            self.check(self.unit, self.live, base="base")
        diff.return_value = "+++ b/integration.go\n@@ -2 +2,0 @@\n-deleted\n@@ -4 +1,2 @@\n+hit\n"
        self.assertIn("changed integration: 9/9", self.check(self.unit, self.live, base="base"))
