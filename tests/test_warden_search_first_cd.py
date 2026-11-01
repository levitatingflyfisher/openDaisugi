"""A line that starts with a cd into a real folder is in that folder.

On 14 Nov the search rule refused the openDaisugi lead's ``cd <repo>/clients/go/internal/cli
&& python3 - <<'EOF' ... EOF`` followed, on the next line, by
``cd .. && cd .. && grep -rn ... .`` (cmd-ef70b4a66360a045), and two lines of
the same shape. A cd can fail, and after a newline or ``;`` the next command
runs anyway (O28), so the warden also placed the grep from the session's
own start folder, two levels up: a folder above the steward's dir.

A cd that is the line's first command, to an absolute folder that exists
and may be entered, does not fail: nothing in the line ran before it. So the
shell is in that folder after it, and only there. Every other cd keeps O28:
a folder that is missing or may not be entered, a cd after another command,
a cd inside a subshell, a case or a loop, a cd through a symlink, and a cd
followed by ||, whose next command runs only when the cd failed (security review,
review of 1b41dd9f).
"""

from __future__ import annotations

import os
from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

SEARCH_REFUSAL = "this search reaches coppice's secrets. Search a narrower directory."
UNREAD_REFUSAL = "the warden could not read this line. Split it into simpler lines."


@pytest.fixture
def allow_all() -> Envelope:
    return Envelope(
        generated_by="test",
        task="allow everything",
        permissions=Permission(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["*", "/*/*", "./*"],
            shell_allow_decomposition=True,
        ),
    )


@pytest.fixture
def tree() -> dict[str, Path]:
    """A repo under the test home, and a session start folder two levels
    under the home, so two cds up from it reach the home: a folder above
    the data dir."""
    home = Path.home()
    repo = home / "code" / "repo"
    cli = repo / "clients" / "go" / "internal" / "cli"
    cli.mkdir(parents=True, exist_ok=True)
    start = home / "a" / "b"
    start.mkdir(parents=True, exist_ok=True)
    link = home / "code" / "link"
    if not link.is_symlink():
        link.symlink_to(cli)
    return {"home": home, "repo": repo, "cli": cli, "start": start, "link": link}


def _reason(command: str, cwd: Path, env: Envelope) -> str:
    p = {
        "tool_name": "Bash",
        "tool_input": {"command": command},
        "session_id": "s1",
        "cwd": str(cwd),
    }
    return evaluate_call(p, env, mode="enforce").reason


_GREP = "cd .. && cd .. && grep -rn 'install\\.Target(' --include=*.go . | grep -v '^./pando'"
_EDIT = "python3 - <<'EOF'\np = 'recipecmd.go'\nprint(p)\nEOF"


def test_the_refused_line_passes(tree, allow_all):
    line = f"cd {tree['cli']} && {_EDIT}\n{_GREP}"
    assert _reason(line, tree["start"], allow_all) != SEARCH_REFUSAL


def test_a_second_search_after_a_semicolon_passes(tree, allow_all):
    # 08:24: the cd and a first grep joined by &&, then ; and a second grep.
    line = (
        f"cd {tree['cli']} && grep -n 'func run' *.go | head; "
        "grep -rn 'CommandID(' --include=*.go ../.. | head"
    )
    assert _reason(line, tree["start"], allow_all) != SEARCH_REFUSAL


def test_a_search_after_a_heredoc_passes(tree, allow_all):
    # 16:24: the cd, a heredoc edit, then a grep on the next line.
    line = f"cd {tree['cli']} && {_EDIT}\ngrep -rn 'LongRunRefusal' .. ../../ | head"
    assert _reason(line, tree["start"], allow_all) != SEARCH_REFUSAL


def test_the_search_from_the_start_folder_is_still_refused(tree, allow_all):
    # Without the cd the grep runs two levels up from the start folder.
    assert _reason(_GREP, tree["start"], allow_all) == SEARCH_REFUSAL


def _refused_lines(t: dict[str, Path]) -> dict[str, str]:
    cli = t["cli"]
    return {
        "a folder that does not exist": f"cd {t['repo']}/nope\n{_GREP}",
        "a cd after another command": f"rm -rf {cli}; cd {cli}\n{_GREP}",
        "a cd after a harmless command": f"true; cd {cli}\n{_GREP}",
        "a cd in a subshell": f"(cd {cli})\n{_GREP}",
        "a cd in a case": f"case a in b) cd {cli};; esac\n{_GREP}",
        "a cd in a loop": f"for d in; do cd {cli}; done\n{_GREP}",
        "a cd in an if": f"if false; then cd {cli}; fi\n{_GREP}",
        "a cd through a symlink": f"cd {t['link']}\n{_GREP}",
        "a cd with an option": f"cd -P {cli}\n{_GREP}",
        "a cd by a variable": f'cd "$D"\n{_GREP}',
        "a cd redefined first": f"cd() {{ :; }}; cd {cli}\n{_GREP}",
        "a cd with two words": f"cd {cli} x\n{_GREP}",
        "a cd and a background job": f"cd {cli} & {_GREP}",
        # After ||, the grep runs only when the cd failed: from the old folder.
        "a cd then or": f"cd {cli} || {_GREP}",
    }


@pytest.mark.parametrize(
    "name",
    [
        "a folder that does not exist",
        "a cd after another command",
        "a cd after a harmless command",
        "a cd in a subshell",
        "a cd in a case",
        "a cd in a loop",
        "a cd in an if",
        "a cd through a symlink",
        "a cd with an option",
        "a cd by a variable",
        "a cd redefined first",
        "a cd with two words",
        "a cd and a background job",
        "a cd then or",
    ],
)
def test_a_cd_that_may_fail_keeps_the_start_folder(tree, allow_all, name):
    line = _refused_lines(tree)[name]
    assert _reason(line, tree["start"], allow_all) in (SEARCH_REFUSAL, UNREAD_REFUSAL), line


@pytest.mark.skipif(os.geteuid() == 0, reason="root enters any folder")
def test_a_folder_that_may_not_be_entered_keeps_the_start_folder(tree, allow_all):
    shut = tree["home"] / "code" / "shut"
    shut.mkdir(exist_ok=True)
    shut.chmod(0o600)
    try:
        assert _reason(f"cd {shut}\n{_GREP}", tree["start"], allow_all) == SEARCH_REFUSAL
    finally:
        shut.chmod(0o700)
