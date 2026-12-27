"""Exercise the real wrapper only in disposable repositories."""

from pathlib import Path
import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

PYTHON = [sys.executable, "-B", "-c"]
SETUP = """import os, sys
from pathlib import Path
work = Path(os.environ["IMGEN_CHECK_DIR"])
assert all(not os.getenv(key, "").startswith(str(work)) for key in ("GOTMPDIR", "TMPDIR"))
assert os.environ["PYTHONDONTWRITEBYTECODE"] == "1"
"""


class CheckWorkspaceTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.repo = Path(temp.name).resolve()
        self.dist = self.repo / ".dist"
        self.pool = self.dist / "checks-v1"
        script = self.repo / "scripts/check-workspace.py"
        script.parent.mkdir()
        shutil.copyfile(Path(__file__).with_name(script.name), script)
        self.wrapper = [sys.executable, "-B", str(script), "--"]

    def check(self, command="pass", code=0):
        result = subprocess.run(self.wrapper + PYTHON + [SETUP + command], capture_output=True, timeout=15)
        self.assertEqual(result.returncode, code, result.stderr)
        return result

    def expire(self, run):
        marker = run / ".imgen-check"
        prefix = marker.read_text().rsplit(" ", 1)[0]
        marker.write_text(f"{prefix} {int(time.time()) - 7 * 86400 - 1}\n")

    def test_success_and_failure(self):
        self.check('(work / "file").write_text("mock")')
        self.assertEqual(list(self.pool.iterdir()), [])
        self.check('(work / "image").write_text("mock"); sys.exit(17)', 17)
        run, = self.pool.iterdir()
        self.assertEqual({f.name for f in run.iterdir()}, {".imgen-check", "failure.json"})
        self.assertEqual((run / "failure.json").read_text(), '{"exit_code":17}\n')
        self.check()
        self.assertTrue(run.exists())
        self.expire(run)
        self.check()
        self.assertEqual(run.exists(), shutil.which("lsof") is None)

    @unittest.skipUnless(shutil.which("lsof"), "lsof required to verify open files")
    def test_open_elsewhere_and_unknown_occupancy(self):
        self.check("sys.exit(2)", 2)
        run, = self.pool.iterdir()
        self.expire(run)
        with (run / "failure.json").open():
            self.check()
            self.assertTrue(run.exists())
        result = subprocess.run(self.wrapper + PYTHON + ["pass"], env=dict(os.environ, PATH=""),
                                capture_output=True, timeout=15)
        self.assertEqual(result.returncode, 0)
        self.assertTrue(run.exists())
        self.check()
        self.assertFalse(run.exists())

    def test_transient_descendant_lease(self):
        command = """
import subprocess
subprocess.Popen(["sleep", "0.25"], close_fds=False, stdin=subprocess.DEVNULL,
                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
"""
        self.check(command)
        self.assertEqual(list(self.pool.iterdir()), [])
        self.check(command + "sys.exit(17)", 17)
        run, = self.pool.iterdir()
        self.assertEqual({f.name for f in run.iterdir()}, {".imgen-check", "failure.json"})

    def test_persistent_lease_reports_incomplete_cleanup(self):
        # Keep the descendant alive until the test closes stdin, including during another sweep.
        command = SETUP + """
import subprocess
subprocess.Popen(["cat"], close_fds=False, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
"""
        with subprocess.Popen(self.wrapper + PYTHON + [command], stdin=subprocess.PIPE,
                              stderr=subprocess.PIPE) as wrapper:
            self.assertEqual(wrapper.wait(timeout=10), 1)
            self.assertIn(b"still in use", wrapper.stderr.read())
            run, = self.pool.iterdir()
            self.expire(run)
            result = subprocess.run(self.wrapper + PYTHON + ["pass"], capture_output=True, timeout=3)
            self.assertEqual(result.returncode, 0)
            self.assertTrue((run / "work").is_dir())

    def test_live_child_after_wrapper_killed(self):
        command = SETUP + """
(work / "scratch").write_text("test")
print(work, flush=True)
sys.stdin.read()
"""
        with subprocess.Popen(self.wrapper + PYTHON + [command], stdin=subprocess.PIPE,
                              stdout=subprocess.PIPE, text=True) as wrapper:
            work = Path(wrapper.stdout.readline().strip())
            self.assertTrue((work / "scratch").exists())
            self.expire(work.parent)
            self.check()
            self.assertTrue(work.exists())
            wrapper.kill()
            wrapper.wait(timeout=10)
            self.check()
            self.assertTrue(work.exists())
            wrapper.stdin.close()
            wrapper.stdout.read()  # EOF when the surviving child exits.
        with (work / "scratch").open():
            self.check()
            self.assertTrue(work.exists())
        self.check()
        self.assertEqual(work.parent.exists(), shutil.which("lsof") is None)

    def test_unknown_and_protected_entries(self):
        self.check("sys.exit(2)", 2)
        run, = self.pool.iterdir()
        self.expire(run)
        copied = self.pool / ("0" * 32)
        shutil.copytree(run, copied)
        (run / ".imgen-check").unlink()
        (run / ".imgen-check").symlink_to(copied / ".imgen-check")
        (self.pool / ("1" * 32)).symlink_to(copied)
        for name in [".dist/release", ".dist/old-checks", ".data/ledger", "output/image",
                     "configs/config.yaml", "imgen", "skill-sync", ".dist/checks-v1/" + "2" * 32 + "/pending"]:
            file = self.repo / name
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_text("keep")
        self.check('(work / "link").symlink_to(work.parents[3] / ".data")')
        self.assertTrue(copied.exists())
        self.assertTrue((run / ".imgen-check").is_symlink())
        self.assertTrue((self.pool / ("1" * 32)).is_symlink())
        self.assertEqual(sum(p.read_text() == "keep" for p in self.repo.rglob("*") if p.is_file()), 8)

    def test_replaced_work_and_ancestors(self):
        result = self.check('work.rename(work.parent / "moved"); work.symlink_to(work.parents[3])', 1)
        self.assertIn(b"cannot verify", result.stderr)
        run, = self.pool.iterdir()
        (run / "moved").rename(self.repo / "outside")
        self.expire(run)
        self.check()
        self.assertTrue((run / "work").is_symlink())
        self.check('dist = work.parents[2]; dist.rename(dist.with_name("old")); dist.symlink_to(work.parents[3])')
        self.assertTrue(self.dist.is_symlink())
        self.assertEqual(len(list((self.repo / "old/checks-v1").iterdir())), 1)
        self.check(code=1)
        self.assertFalse((self.repo / "checks-v1").exists())
        self.dist.unlink()
        self.dist.mkdir()
        self.pool.symlink_to(self.repo)
        self.check(code=1)
        self.assertEqual(list(self.dist.iterdir()), [self.pool])


if __name__ == "__main__":
    unittest.main()
