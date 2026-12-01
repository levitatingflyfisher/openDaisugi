"""scripts/pre-push-guard.sh: a push to master, or of a tag, is the steward's.

The hook is run as git runs it (remote name and address as arguments, one
line per ref on stdin), and once through a real `git push` to a local bare
repository, so the refusal is seen to stop the push.
"""

from __future__ import annotations

import os
import subprocess
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
HOOK = REPO / "scripts" / "pre-push-guard.sh"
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


def test_the_steward_line_pushes_master_and_tags():
    lines = [
        f"refs/heads/master {SHA} refs/heads/master {ZERO}",
        f"refs/tags/v1.0.0 {SHA} refs/tags/v1.0.0 {ZERO}",
    ]
    assert _hook(lines, OPENDAISUGI_STEWARD_PUSH="1").returncode == 0
    # Only the exact value counts.
    for value in ("", "0", "yes", "true"):
        assert _hook(lines, OPENDAISUGI_STEWARD_PUSH=value).returncode == 1, value


def test_a_real_push_is_stopped(tmp_path):
    env = {
        "PATH": os.environ["PATH"],
        "HOME": str(tmp_path),
        "GIT_CONFIG_NOSYSTEM": "1",
        "GIT_AUTHOR_NAME": "t",
        "GIT_AUTHOR_EMAIL": "t@example.invalid",
        "GIT_COMMITTER_NAME": "t",
        "GIT_COMMITTER_EMAIL": "t@example.invalid",
    }

    def git(*args: str, cwd: Path, extra: dict[str, str] | None = None):
        return subprocess.run(  # noqa: S603 - git on scratch repositories
            ["git", *args],
            cwd=cwd,
            env={**env, **(extra or {})},
            capture_output=True,
            text=True,
            check=False,
        )

    remote, work = tmp_path / "remote.git", tmp_path / "work"
    git("init", "-q", "--bare", str(remote), cwd=tmp_path)
    git("init", "-q", "-b", "master", str(work), cwd=tmp_path)
    (work / "a").write_text("a\n")
    git("add", "a", cwd=work)
    git("commit", "-q", "-m", "a", cwd=work)
    hooks = work / ".git" / "hooks"
    hooks.mkdir(exist_ok=True)
    (hooks / "pre-push").symlink_to(HOOK)

    r = git("push", "-q", str(remote), "master", cwd=work)
    assert r.returncode != 0 and "pushed by the steward" in r.stderr
    assert git("rev-parse", "--verify", "-q", "master", cwd=remote).returncode != 0

    assert git("push", "-q", str(remote), "master:fix", cwd=work).returncode == 0
    r = git("push", "-q", str(remote), "master", cwd=work, extra={"OPENDAISUGI_STEWARD_PUSH": "1"})
    assert r.returncode == 0, r.stderr
    assert git("rev-parse", "--verify", "-q", "master", cwd=remote).returncode == 0
