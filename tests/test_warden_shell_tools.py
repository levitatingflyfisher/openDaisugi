"""Security O34: Claude Code's Monitor tool runs a shell command
too. The hook fires for it (matcher "*"), so the warden must judge its
command exactly as it judges Bash; and a tool it does not know that carries a
command is judged as shell, never dropped. The Go twin is
clients/go/internal/warden/shell_tools_test.go.
"""

from __future__ import annotations

import pytest

from opendaisugi.warden import evaluate_call
from tests.test_warden_standing_rules import ALLOWED, REFUSED, allow_all, home  # noqa: F401


def _call(home, env, tool, command):
    payload = {
        "tool_name": tool,
        "tool_input": {"command": command},
        "session_id": "s1",
        "cwd": str(home / "code" / "app"),
    }
    return evaluate_call(payload, env, mode="audit", root=home / ".opendaisugi" / "warden")


@pytest.mark.parametrize(
    "command", [c for c, _ in REFUSED.values()] + ["daisugi warden approve cmd-0123456789abcdef"]
)
@pytest.mark.parametrize("tool", ["Monitor", "SomeFutureShellTool"])
def test_a_command_through_another_tool_is_judged_like_bash(allow_all, home, tool, command):
    bash = _call(home, allow_all, "Bash", command)
    other = _call(home, allow_all, tool, command)
    assert bash.pane_rule is True
    assert other.pane_rule is True, f"{command!r} through {tool} skipped the standing rules"
    assert other.reason == bash.reason


@pytest.mark.parametrize("command", list(ALLOWED.values()))
def test_ordinary_work_through_monitor_passes_the_standing_rules(allow_all, home, command):
    # The envelope here allows only cat; what matters is that no standing
    # rule fires, as in test_warden_standing_rules.
    assert _call(home, allow_all, "Monitor", command).pane_rule is not True


def test_review_residuals_cmd_pi_and_notebook(allow_all, home):
    # The security review: a command under cmd, an unknown pi tool (guessed mcp,
    # which audit lets through), and NotebookEdit as a file write.
    approve = "daisugi warden approve cmd-0123456789abcdef"
    cwd = str(home / "code" / "app")
    root = home / ".opendaisugi" / "warden"

    def call(tool, inp, fmt="claude"):
        payload = {"tool_name": tool, "tool_input": inp, "session_id": "s1", "cwd": cwd}
        return evaluate_call(payload, allow_all, mode="audit", root=root, fmt=fmt)

    assert call("SomeFutureShellTool", {"cmd": approve}).pane_rule is True
    assert call("some_future_shell", {"command": approve}, fmt="pi").pane_rule is True
    floor = str(home / ".config" / "coppice" / "coppice.toml")
    assert call("NotebookEdit", {"notebook_path": floor, "new_source": "x"}).pane_rule is True
    assert (
        call("NotebookEdit", {"notebook_path": cwd + "/a.ipynb", "new_source": "x"}).pane_rule
        is not True
    )
