"""Exercise dependency drift and sync/tidy failures without Go downloads."""

import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]


class GoModulesTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="go-modules-test-")
        self.addCleanup(self.temp.cleanup)
        self.repo = Path(self.temp.name)
        self.run_command("git", "init", "-q")
        self.run_command("git", "config", "user.email", "test@example.invalid")
        self.run_command("git", "config", "user.name", "Dependency test")
        (self.repo / "hack").mkdir()
        shutil.copy(ROOT / "Makefile", self.repo / "Makefile")
        shutil.copy(ROOT / "hack/check-go-module-diff.sh", self.repo / "hack")
        (self.repo / "go.work").write_text("go 1.26.5\n\nuse (\n\t./first\n\t./second\n)\n")
        for name in ("first", "second"):
            module = self.repo / name
            module.mkdir()
            (module / "go.mod").write_text(f"module example.invalid/{name}\n\ngo 1.26.5\n")
            (module / "go.sum").write_text("")
        self.commit()

    def run_command(self, *args, check=True, env=None):
        return subprocess.run(args, cwd=self.repo, env=env, text=True,
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=check)

    def commit(self):
        self.run_command("git", "add", ".")
        self.run_command("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture")

    def check_diff(self):
        return self.run_command("bash", "hack/check-go-module-diff.sh", check=False)

    def fake_go_env(self, **extra):
        tools = self.repo / "tools"
        tools.mkdir()
        go = tools / "go"
        go.write_text("""#!/bin/sh
printf '%s|%s|%s\n' "$*" "$PWD" "$GOWORK" >> "$COMMAND_LOG"
if [ "$*" = 'work sync' ] && [ "$FAIL_SYNC" = 1 ]; then exit 17; fi
if [ "$*" = 'mod tidy -x' ] && [ "$FAIL_TIDY" = 1 ] && [ "${PWD##*/}" = first ]; then exit 19; fi
""")
        go.chmod(0o755)
        return {**os.environ, "PATH": f"{tools}:{os.environ['PATH']}",
                "COMMAND_LOG": str(self.repo / "commands.log"), "GOWORK": "off",
                "FAIL_SYNC": "0", "FAIL_TIDY": "0", **extra}

    def test_clean_tree_and_unrelated_edits_pass(self):
        (self.repo / "notes.md").write_text("unrelated\n")
        self.assertEqual(self.check_diff().returncode, 0)

    def test_tracked_dependency_changes_fail(self):
        for name in ("first/go.mod", "first/go.sum", "go.work"):
            with self.subTest(path=name):
                path = self.repo / name
                original = path.read_text()
                path.write_text(original + "changed\n")
                result = self.check_diff()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(name, result.stdout)
                path.write_text(original)

    def test_staged_changes_fail(self):
        (self.repo / "first/go.sum").write_text("changed\n")
        self.run_command("git", "add", "first/go.sum")
        self.assertNotEqual(self.check_diff().returncode, 0)

    def test_deleted_dependency_file_fails(self):
        (self.repo / "first/go.mod").unlink()
        self.assertNotEqual(self.check_diff().returncode, 0)

    def test_new_dependency_files_fail(self):
        for name in ("go.work.sum", "new/go.mod", "new/go.sum"):
            with self.subTest(path=name):
                path = self.repo / name
                path.parent.mkdir(exist_ok=True)
                path.write_text("new\n")
                result = self.check_diff()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(name, result.stdout)
                path.unlink()

    def test_reviewed_and_committed_changes_pass(self):
        (self.repo / "first/go.sum").write_text("changed\n")
        self.assertNotEqual(self.check_diff().returncode, 0)
        self.commit()
        self.assertEqual(self.check_diff().returncode, 0)

    def test_sync_then_standalone_tidy(self):
        result = self.run_command("make", "verify-go-modules", env=self.fake_go_env(), check=False)
        self.assertEqual(result.returncode, 0, result.stdout)
        lines = (self.repo / "commands.log").read_text().splitlines()
        self.assertEqual(lines, [f"work sync|{self.repo}|{self.repo}/go.work",
                                 f"mod tidy -x|{self.repo}/first|off",
                                 f"mod tidy -x|{self.repo}/second|off"])

    def test_sync_failure_stops_before_tidy(self):
        result = self.run_command("make", "verify-go-modules",
                                  env=self.fake_go_env(FAIL_SYNC="1"), check=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(len((self.repo / "commands.log").read_text().splitlines()), 1)

    def test_first_tidy_failure_is_not_masked(self):
        result = self.run_command("make", "verify-go-modules",
                                  env=self.fake_go_env(FAIL_TIDY="1"), check=False)
        self.assertNotEqual(result.returncode, 0)
        lines = (self.repo / "commands.log").read_text().splitlines()
        self.assertEqual(len(lines), 2)
        self.assertIn("/first|off", lines[-1])

    def test_verify_target_rejects_dependency_drift(self):
        (self.repo / "second/go.mod").write_text("changed\n")
        result = self.run_command("make", "verify-go-modules", env=self.fake_go_env(), check=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Go dependency files are not synchronized", result.stdout)


if __name__ == "__main__":
    unittest.main()
