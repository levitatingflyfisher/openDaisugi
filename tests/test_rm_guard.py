"""scripts/lib/rm_guard.sh is the one way openDaisugi's shell scripts remove a tree:
a path a variable got wrong stops at the guard instead of reaching rm.

Paths that must never be removed are checked with _rm_guard_check alone, which
never calls rm, so a broken guard cannot remove them during the test."""

from __future__ import annotations

import re
import subprocess
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parent.parent
LIB = ROOT / "scripts" / "lib" / "rm_guard.sh"


def _bash(script: str, home: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["bash", "-c", f'. "{LIB}"\n{script}', "guard", *args],
        capture_output=True,
        text=True,
        env={"HOME": str(home), "PATH": "/usr/bin:/bin"},
        check=False,
    )


def _check(home: Path, path: str, base: str = "", checkout_ok: str = "", owned: str = "") -> int:
    return _bash(
        '_rm_guard_check "$1" "$2" "$3" "$4"', home, base, checkout_ok, owned, path
    ).returncode


@pytest.fixture
def home(tmp_path: Path) -> Path:
    h = tmp_path / "box" / "home"
    h.mkdir(parents=True)
    return h


@pytest.mark.parametrize(
    "path",
    ["", "rel/dir", "./x", "/", "//", "/usr", "/usr/", "/a/../b", "/a/./b", "/a/b/.."],
)
def test_a_path_that_is_not_safe_is_refused(home: Path, path: str) -> None:
    assert _check(home, path) == 2


def test_home_and_its_parents_are_refused(home: Path) -> None:
    for p in (home, home.parent, home.parent.parent, f"{home}/", f"{home}//"):
        assert _check(home, str(p)) == 2, p


def test_a_git_checkout_is_refused_unless_the_caller_made_it(home: Path) -> None:
    wt = home / "code" / "worktree"
    wt.mkdir(parents=True)
    (wt / ".git").write_text("gitdir: /elsewhere\n")  # a worktree's .git is a file
    assert _check(home, str(wt)) == 2
    assert _check(home, str(wt), checkout_ok="1") == 0


def test_under_holds_each_path_strictly_inside_its_base(home: Path) -> None:
    base = home / "scratch"
    assert _check(home, str(base / "runs"), base=str(base)) == 0
    assert _check(home, str(base), base=str(base)) == 2
    assert _check(home, str(home / "scratchy"), base=str(base)) == 2
    assert _check(home, str(base / "runs"), base="rel") == 2


def test_doubled_slashes_read_as_one(home: Path) -> None:
    assert _check(home, f"{home}//scratch//runs") == 0


def test_it_removes_safe_trees_and_nothing_when_one_path_is_refused(home: Path) -> None:
    a, b = home / "scratch" / "a", home / "scratch" / "b"
    for d in (a, b):
        (d / "deep").mkdir(parents=True)
    keep = home / "code" / "repo"
    keep.mkdir(parents=True)
    (keep / ".git").mkdir()
    r = _bash('guarded_rm_rf "$@"', home, str(a), str(keep))
    assert r.returncode == 2 and "a git checkout" in r.stderr
    assert a.exists() and keep.exists(), "a refusal must remove nothing"
    r = _bash('guarded_rm_rf --under "$1" "$2" "$3"', home, str(home / "scratch"), str(a), str(b))
    assert r.returncode == 0, r.stderr
    assert not a.exists() and not b.exists()


def test_a_folder_of_checkouts_is_refused(home: Path) -> None:
    """The code folder: no .git of its own, but checkouts inside it."""
    code = home / "code"
    (code / "venture" / ".git").mkdir(parents=True)
    (code / "worktrees" / "lead-x").mkdir(parents=True)
    (code / "worktrees" / "lead-x" / ".git").write_text("gitdir: /elsewhere\n")
    assert _check(home, str(code)) == 2
    assert _check(home, str(code / "worktrees")) == 2
    assert _check(home, str(code), checkout_ok="1") == 0


def test_a_symlink_to_home_is_refused_once_resolved(home: Path, tmp_path: Path) -> None:
    link = tmp_path / "scratchlink"
    link.symlink_to(home)
    assert _check(home, str(link)) == 2


def test_owned_takes_only_a_new_empty_or_claimed_folder(home: Path) -> None:
    shared = home / "scratch"  # the floor's shared scratch: files, no marker
    (shared / "reports").mkdir(parents=True)
    (shared / "notes.md").write_text("x")
    assert _check(home, str(shared)) == 0, "the plain checks cannot tell"
    assert _check(home, str(shared), owned="1") == 2
    assert _check(home, "/usr/lib", owned="1") == 2
    assert _check(home, str(home / "new-folder"), owned="1") == 0
    (home / "empty").mkdir()
    assert _check(home, str(home / "empty"), owned="1") == 0
    made = home / "made"
    assert _bash('guard_claim "$1"', home, str(made)).returncode == 0
    (made / "out.txt").write_text("run output")
    assert _check(home, str(made), owned="1") == 0
    assert _bash('guard_owned "$1"', home, str(made)).returncode == 0
    assert _bash('guard_owned "$1"', home, str(shared)).returncode == 2


def test_an_owned_run_removes_and_remakes_its_own_folder(home: Path) -> None:
    d = home / "cache" / "smoke"
    script = 'guarded_rm_rf --owned "$1" && guard_claim "$1" && touch "$1/run"'
    for _ in range(2):
        r = _bash(script, home, str(d))
        assert r.returncode == 0, r.stderr
    assert sorted(p.name for p in d.iterdir()) == [".rm-guard-owner", "run"]


def test_no_option_or_no_path_is_refused(home: Path) -> None:
    assert _bash("guarded_rm_rf", home).returncode == 2
    assert _bash("guarded_rm_rf --under", home).returncode == 2


# rm at command position (line start, or after ; & | ( {) with a variable on the line.
_CMD_RM = re.compile(r"(^\s*|[;&|({]\s*)rm\s+-[A-Za-z]*r")
# boxcmp.sh is copied to the GPU box and runs alone, so it guards inline.
_INLINE_GUARD = {"scripts/boxcmp.sh"}


def test_every_tracked_shell_script_removes_trees_through_the_guard() -> None:
    files = subprocess.run(
        ["git", "-C", str(ROOT), "ls-files", "*.sh"], capture_output=True, text=True, check=True
    ).stdout.split()
    bare = []
    for rel in files:
        if rel == "scripts/lib/rm_guard.sh" or rel in _INLINE_GUARD:
            continue
        for n, line in enumerate((ROOT / rel).read_text(encoding="utf-8").splitlines(), 1):
            if "$" in line and _CMD_RM.search(line):
                bare.append(f"{rel}:{n}: {line.strip()}")
    assert bare == [], "use guarded_rm_rf from scripts/lib/rm_guard.sh:\n" + "\n".join(bare)
