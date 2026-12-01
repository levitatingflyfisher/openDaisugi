"""scripts/pre-push-guard.sh: a push to master, or of a tag, is the steward's.

The hook is run as git runs it (remote name and address as arguments, one
line per ref on stdin), and once through a real `git push` to a local bare
repository, so the refusal is seen to stop the push.
"""

from __future__ import annotations

import os
import subprocess
from pathlib import Path

import pytest

REPO = Path(__file__).resolve().parent.parent
HOOK = REPO / "scripts" / "pre-push-guard.sh"
SCRUB = REPO / "scripts" / "scrub_public_check.py"
ZERO = "0" * 40
SHA = "1" * 40


def _hook(lines: list[str], **env: str) -> subprocess.CompletedProcess[str]:
    base = {"PATH": "/usr/bin:/bin"}
    base.update(env)
    return subprocess.run(  # noqa: S603 - the script under test
        ["/bin/bash", str(HOOK), "origin", "https://example.invalid/repo.git"],
        input="".join(line + "\n" for line in lines),
        env=base,
        capture_output=True,
        text=True,
        timeout=30,
        check=False,
    )


def test_a_branch_of_ones_own_pushes():
    r = _hook([f"refs/heads/fix {SHA} refs/heads/fix {ZERO}"])
    assert (r.returncode, r.stderr) == (0, "")


def test_master_is_refused_without_the_steward_line():
    r = _hook([f"refs/heads/master {SHA} refs/heads/master {ZERO}"])
    assert r.returncode == 1
    assert "master is pushed by the steward" in r.stderr
    # The refusal does not name the variable that lets a push through.
    assert "OPENDAISUGI_STEWARD_PUSH" not in r.stderr + r.stdout


def test_any_local_branch_pushed_to_master_is_refused():
    r = _hook([f"refs/heads/fix {SHA} refs/heads/master {SHA}"])
    assert r.returncode == 1


def test_deleting_master_or_pushing_a_tag_is_refused():
    assert _hook([f"(delete) {ZERO} refs/heads/master {SHA}"]).returncode == 1
    r = _hook([f"refs/tags/v1.0.0 {SHA} refs/tags/v1.0.0 {ZERO}"])
    assert r.returncode == 1 and "v1.0.0" in r.stderr


def test_one_refused_ref_stops_the_whole_push():
    r = _hook(
        [
            f"refs/heads/fix {SHA} refs/heads/fix {ZERO}",
            f"refs/heads/master {SHA} refs/heads/master {ZERO}",
        ]
    )
    assert r.returncode == 1


def test_only_the_exact_steward_value_counts():
    lines = [f"refs/heads/master {SHA} refs/heads/master {ZERO}"]
    for value in ("", "0", "yes", "true"):
        r = _hook(lines, OPENDAISUGI_STEWARD_PUSH=value)
        assert r.returncode == 1 and "pushed by the steward" in r.stderr, value


def test_the_steward_may_delete_a_tag_with_nothing_to_check():
    r = _hook([f"(delete) {ZERO} refs/tags/v1.0.0 {SHA}"], OPENDAISUGI_STEWARD_PUSH="1")
    assert r.returncode == 0, r.stderr


@pytest.fixture
def scratch(tmp_path):
    """A clone that holds the leak check, its bare remote, and a terms file."""
    env = {
        "PATH": os.environ["PATH"],
        "HOME": str(tmp_path / "home"),
        "GIT_CONFIG_NOSYSTEM": "1",
        "GIT_AUTHOR_NAME": "t",
        "GIT_AUTHOR_EMAIL": "t@example.invalid",
        "GIT_COMMITTER_NAME": "t",
        "GIT_COMMITTER_EMAIL": "t@example.invalid",
    }
    terms = tmp_path / "terms.txt"
    terms.write_text("[word]\nzorblequist\n")

    def git(*args: str, extra: dict[str, str] | None = None, cwd: Path | None = None):
        return subprocess.run(  # noqa: S603 - git on scratch repositories
            ["git", *args],
            cwd=cwd or work,
            env={**env, **(extra or {})},
            capture_output=True,
            text=True,
            check=False,
        )

    remote, work = tmp_path / "remote.git", tmp_path / "work"
    git("init", "-q", "--bare", str(remote), cwd=tmp_path)
    git("init", "-q", "-b", "master", str(work), cwd=tmp_path)
    (work / "scripts").mkdir()
    (work / "scripts" / "scrub_public_check.py").write_text(SCRUB.read_text())
    (work / "a").write_text("a\n")
    git("add", "-A")
    git("commit", "-q", "-m", "a")
    hooks = work / ".git" / "hooks"
    hooks.mkdir(exist_ok=True)
    (hooks / "pre-push").symlink_to(HOOK)
    steward = {"OPENDAISUGI_STEWARD_PUSH": "1", "OPENDAISUGI_FIREWALL_TERMS": str(terms)}
    return git, remote, work, steward


def _on_remote(git, remote, ref="master"):
    return git("rev-parse", "--verify", "-q", ref, cwd=remote).returncode == 0


def test_a_real_push_is_stopped(scratch):
    git, remote, _, steward = scratch
    r = git("push", "-q", str(remote), "master")
    assert r.returncode != 0 and "pushed by the steward" in r.stderr
    assert not _on_remote(git, remote)

    assert git("push", "-q", str(remote), "master:fix").returncode == 0
    r = git("push", "-q", str(remote), "master", extra=steward)
    assert r.returncode == 0, r.stderr
    assert _on_remote(git, remote)


def test_the_steward_push_stops_on_a_leak(scratch):
    git, remote, work, steward = scratch
    (work / "a").write_text("by Zorblequist\n")
    git("commit", "-q", "-am", "leak")
    r = git("push", "-q", str(remote), "master", extra=steward)
    assert r.returncode != 0 and "leak check did not pass" in r.stderr
    assert not _on_remote(git, remote)


def test_the_steward_push_stops_with_no_terms(scratch):
    git, remote, work, steward = scratch
    no_terms = {**steward, "OPENDAISUGI_FIREWALL_TERMS": str(work / "missing.txt")}
    r = git("push", "-q", str(remote), "master", extra=no_terms)
    assert r.returncode != 0 and "nothing was checked" in r.stderr
    assert not _on_remote(git, remote)


def test_the_steward_push_checks_the_commit_it_pushes(scratch):
    git, remote, work, steward = scratch
    (work / "a").write_text("b\n")
    git("commit", "-q", "-am", "b")
    r = git("push", "-q", str(remote), "HEAD~1:refs/heads/master", extra=steward)
    assert r.returncode != 0 and "check out the commit you push" in r.stderr
    (work / "a").write_text("changed\n")
    r = git("push", "-q", str(remote), "master", extra=steward)
    assert r.returncode != 0 and "a tracked file has changes" in r.stderr
    assert not _on_remote(git, remote)
