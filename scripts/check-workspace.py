"""Run a foreground offline check with private, disposable scratch space (POSIX)."""

import fcntl
import os
from pathlib import Path
import re
import secrets
import stat
import subprocess
import sys
import time
from contextlib import contextmanager

REPO = Path(__file__).resolve().parents[1]
POOL = ".dist/checks-v1"
TTL = 7 * 24 * 60 * 60
DIRECTORY = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW
OWNER = ".imgen-check"
FAILURE = "failure.json"


@contextmanager
def directory(parent, name, *, create=False):
    if create:
        try:
            os.mkdir(name, 0o700, dir_fd=parent)
        except FileExistsError:
            pass
    fd = os.open(name, DIRECTORY, dir_fd=parent)
    try:
        yield fd
    finally:
        os.close(fd)


def identity(fd):
    info = os.fstat(fd)
    return f"{info.st_dev}:{info.st_ino}"


def private(fd):
    info = os.fstat(fd)
    return info.st_uid == os.getuid() and stat.S_IMODE(info.st_mode) == 0o700


@contextmanager
def pool():
    with directory(None, REPO) as repo, directory(repo, ".dist", create=True) as dist, \
            directory(dist, "checks-v1", create=True) as root:
        if not private(root):
            raise PermissionError
        yield root


def write_new(parent, name, text):
    fd = os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=parent)
    with os.fdopen(fd, "w", encoding="ascii") as stream:
        stream.write(text)


def marker(run, name, work, started):
    return f"codex-imgen/v1 {name} {identity(run)} {work} {started}\n"


def read_record(run, name):
    info = os.stat(name, dir_fd=run, follow_symlinks=False)
    if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_nlink != 1:
        raise ValueError
    fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=run)
    with os.fdopen(fd, "rb") as stream:
        if not os.path.samestat(info, os.fstat(fd)):
            raise ValueError
        return stream.read(256).decode("ascii")


def empty(work):
    # Stay relative to open directories, including on Python 3.9 without rmtree(dir_fd=...).
    for item in os.listdir(work):
        info = os.stat(item, dir_fd=work, follow_symlinks=False)
        if stat.S_ISDIR(info.st_mode):
            with directory(work, item) as child:
                if not os.path.samestat(info, os.fstat(child)) or info.st_dev != os.fstat(work).st_dev:
                    raise ValueError
                empty(child)
            os.rmdir(item, dir_fd=work)
        else:
            os.unlink(item, dir_fd=work)  # Unlink the local entry, never a link target.


def unused(root, name, run):
    # The open run directory must show up as a positive control. On macOS
    # lsof may return 1 even when it reports matching open files under +D.
    with pool() as current, directory(current, name) as candidate:
        if identity(current) != identity(root) or identity(candidate) != identity(run):
            return False
        try:
            result = subprocess.run(
                ["lsof", "-nP", "-t", "+w", "+D", str(REPO / POOL / name)],
                capture_output=True, timeout=10,
            )
        except (OSError, subprocess.TimeoutExpired):
            return False
        return (result.returncode in (0, 1) and not result.stderr
                and result.stdout.splitlines() == [str(os.getpid()).encode()])


def lock_for_cleanup(run, wait):
    # A foreground command can exit slightly before its descendants close their copies.
    deadline = time.monotonic() + 5 if wait else None
    while True:
        try:
            fcntl.flock(run, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return
        except BlockingIOError:
            if deadline is None or time.monotonic() >= deadline:
                raise
            time.sleep(0.05)


def clean(root, name, *, finished=None):
    if not re.fullmatch("[0-9a-f]{32}", name):
        return
    with directory(root, name) as run:
        if not private(run):
            return
        # Reopen and lock independently. A surviving child may still own the original lock.
        lock_for_cleanup(run, wait=finished is not None)
        record = read_record(run, OWNER)
        _, _, _, work_id, raw_time = record.split()
        started = int(raw_time)
        if not re.fullmatch(r"-?[0-9]+:[0-9]+", work_id):
            return
        if record != marker(run, name, work_id, started) or started <= 0:
            return
        if finished is None:
            if time.time() - started < TTL or not unused(root, name, run):
                return
        elif record != finished[0]:
            return

        contents = set(os.listdir(run))
        if finished is not None and contents != {OWNER, "work"}:
            return
        if contents - {OWNER, "work", FAILURE}:
            return
        if FAILURE in contents:
            if "work" in contents or not re.fullmatch(r'\{"exit_code":[1-9][0-9]{0,2}\}\n', read_record(run, FAILURE)):
                return
        if "work" in contents:
            with directory(run, "work") as work:
                if not private(work) or identity(work) != work_id:
                    return
                empty(work)
            os.rmdir("work", dir_fd=run)
        if finished is not None and finished[1]:
            write_new(run, FAILURE, '{"exit_code":%d}\n' % finished[1])
            return True
        if FAILURE in contents:
            os.unlink(FAILURE, dir_fd=run)
        os.unlink(OWNER, dir_fd=run)
        os.rmdir(name, dir_fd=root)
        return True


def run_check(command):
    with pool() as root:
        for previous in os.listdir(root):
            try:
                clean(root, previous)
            except (OSError, ValueError, RecursionError):
                continue  # Active, incomplete or unverifiable. Never guess ownership.

        name = secrets.token_hex(16)
        os.mkdir(name, 0o700, dir_fd=root)
        with directory(root, name) as run:
            fcntl.flock(run, fcntl.LOCK_EX | fcntl.LOCK_NB)
            os.mkdir("work", 0o700, dir_fd=run)
            with directory(run, "work") as work:
                record = marker(run, name, identity(work), int(time.time()))
                write_new(run, OWNER, record)
                scratch = REPO / POOL / name / "work"
                # Keep Go test fixtures outside the checkout for repository-discovery tests.
                env = dict(os.environ, IMGEN_CHECK_DIR=str(scratch), PYTHONDONTWRITEBYTECODE="1")
                # Recheck the path before handing it to tools that require an absolute path.
                with pool() as current, directory(current, name) as active, directory(active, "work") as target:
                    if (identity(current), identity(active), identity(target)) != (identity(root), identity(run), identity(work)):
                        raise ValueError
                try:
                    result = subprocess.run(command, env=env, pass_fds=(run,))
                    code = result.returncode
                    if code < 0:
                        code = 128 - code
                except OSError:
                    print("check-workspace: could not start command", file=sys.stderr)
                    code = 127
        try:
            if clean(root, name, finished=(record, code)):
                return code
            print("check-workspace: cannot verify scratch ownership, cleanup skipped", file=sys.stderr)
        except BlockingIOError:
            print("check-workspace: scratch still in use after 5 seconds, cleanup deferred", file=sys.stderr)
        except (OSError, ValueError, RecursionError):
            print("check-workspace: cannot safely complete scratch cleanup", file=sys.stderr)
        return code or 1


if __name__ == "__main__":
    if len(sys.argv) < 3 or sys.argv[1] != "--":
        sys.exit("usage: python3 scripts/check-workspace.py -- COMMAND [ARG ...]")
    try:
        sys.exit(run_check(sys.argv[2:]))
    except (OSError, ValueError, RecursionError):
        sys.exit("check-workspace: cannot safely manage scratch directory")
