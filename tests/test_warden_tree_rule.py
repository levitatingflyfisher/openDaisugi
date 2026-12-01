"""No node widens itself or its children. Registering an envelope with no
edge proof, ending a node, answering an ask and bundling the keys are hard
denies; a child started under a parent other than the caller is refused.
Reading the tree passes."""

from __future__ import annotations

import json

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.tree_rule import (
    LAUNCH_REFUSAL,
    STEWARD_STATE_REFUSAL,
    WARDEN_MODE_REFUSAL,
    names_tree_write,
    tree_reason,
)
from opendaisugi.tree_rule import REGISTER_REFUSAL as REFUSAL
from opendaisugi.warden import register_envelope, warden_and_contract

HITS = [
    "daisugi warden register env.json",
    "daisugi warden register env.json --session kid --parent top",
    "/usr/local/bin/daisugi warden register e.yaml",
    "uv run --no-sync python -m opendaisugi warden register e.yaml",
    "daisugi --root /g warden --x register e.json",
    "daisugi tree root e.json --session top",
    "daisugi tree end kid --tokens-used 3",
    "daisugi tree answer ask_0123456789ab allow",
    "daisugi tree status; daisugi warden register e.json",
    "echo daisugi tree end",
    "daisugi warden init --force",
    "daisugi warden init --session kid --workspace /w",
    "daisugi start claude",
    "uv run daisugi --data-dir /d start",
    "daisugi-py start",
    "npm test && daisugi start",
]

MISSES = [
    "daisugi tree check p.json c.json",
    "daisugi tree status --json",
    "daisugi warden check --mode enforce",
    "daisugi warden status",
    "daisugi register warden",
    "tree spawn daisugi",
    "daisugi-helper tree spawn",
    "daisugi trees spawn",
    "daisugi tree check end.json root.json",
    "daisugi registry init /r",
    "npm start",
    # start is read per simple command: npm's start is not daisugi's.
    "daisugi status && npm start",
    "daisugi status; yarn start",
    "daisugi init",
    "ls",
]


# A child started under a parent that is not the caller (session s1).
START_HITS = [
    "daisugi tree spawn e.json --parent top --session kid",
    "sh -c 'daisugi tree spawn e.json'",
    "dai\\sugi tr'ee' spa\"wn\"",
]


@pytest.mark.parametrize("line", START_HITS)
def test_a_child_under_another_parent_is_refused(line):
    assert not names_tree_write(line)
    assert tree_reason(line, "s1") is not None


@pytest.mark.parametrize("line", HITS)
def test_a_line_that_writes_the_tree_is_a_hit(line):
    assert names_tree_write(line)


@pytest.mark.parametrize("line", MISSES)
def test_a_line_that_reads_the_tree_is_not_a_hit(line):
    assert not names_tree_write(line)


@pytest.fixture
def root(tmp_path):
    r = tmp_path / "warden"
    wide = Envelope(
        generated_by="t",
        task="t",
        permissions=Permission(
            shell=True, shell_allowlist=["daisugi"], file_read=["**"], file_write=["**"]
        ),
    )
    register_envelope(wide, root=r)
    return r


def _call(cmd: str) -> bytes:
    return json.dumps(
        {"session_id": "s1", "tool_name": "Bash", "tool_input": {"command": cmd}, "cwd": "/w"}
    ).encode()


@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_the_warden_denies_it_even_when_the_envelope_allows_daisugi(root, mode):
    out = warden_and_contract(
        _call("daisugi warden register e.json"), root=root, fmt="claude", mode=mode
    )
    d = out.decision
    assert d.would_deny and d.pane_rule and d.reason.startswith(REFUSAL)  # then the proposal
    assert not d.allow and out.exit_code == 2


def test_the_warden_lets_a_read_of_the_tree_through(root):
    out = warden_and_contract(_call("daisugi tree status"), root=root, fmt="claude", mode="enforce")
    assert out.exit_code == 0


# Security review finding 6, 1 Dec 2026: an agent may not start children with less
# warden than it has, through daisugi or by starting a harness directly.
WEAK_WARDEN = [
    "daisugi run plan.json --warden-mode off",
    "daisugi run plan.json --warden-mode=audit",
    "daisugi weave --warden-mode audit plan.json",
    "daisugi orchestrate --warden-mode off plan.json",
    "daisugi steward run-once --warden-mode off",
    "daisugi steward serve --warden-mode=off",
    "bash -c 'daisugi run plan.json --warden-mode off'",
]
SKIPPED_PERMISSIONS = [
    "claude -p hi --dangerously-skip-permissions",
    "claude --allow-dangerously-skip-permissions -p hi",
    "claude --permission-mode bypassPermissions -p hi",
    "claude --permission-mode=bypassPermissions -p hi",
    "agy --mode auto --print=hi",
    "agy --mode=auto --print=hi",
    "agy --dangerously-skip-permissions --print=hi",
    "codex exec --dangerously-bypass-approvals-and-sandbox hi",
    "codex --yolo exec hi",
    "gemini --yolo -p hi",
    "gemini --approval-mode yolo -p hi",
    "env X=1 claude --dangerously-skip-permissions -p hi",
    "timeout 60 /usr/local/bin/claude --dangerously-skip-permissions -p hi",
    "bash -c 'claude --dangerously-skip-permissions -p hi'",
]
LAUNCH_MISSES = [
    "daisugi run plan.json --warden-mode enforce",
    "daisugi run plan.json",
    "claude -p hi",
    "claude --permission-mode plan -p hi",
    "agy --mode plan --print=hi",
    "codex exec hi",
    "grep -rn dangerously-skip-permissions src",
    "git log --grep yolo",
]


@pytest.mark.parametrize("line", WEAK_WARDEN)
def test_a_child_with_the_warden_off_or_in_audit_is_refused(line):
    assert tree_reason(line, "s1") == WARDEN_MODE_REFUSAL, line


@pytest.mark.parametrize("line", SKIPPED_PERMISSIONS)
def test_a_harness_started_with_its_permissions_off_is_refused(line):
    assert tree_reason(line, "s1") == LAUNCH_REFUSAL, line


@pytest.mark.parametrize("line", LAUNCH_MISSES)
def test_a_child_with_the_warden_on_is_not_refused_for_it(line):
    assert tree_reason(line, "s1") not in (WARDEN_MODE_REFUSAL, LAUNCH_REFUSAL), line


# Security review round four, 1 Dec 2026: more ways to start a child with less warden.
HOOKS_OFF = [
    "claude -p --bare hi",
    "claude --setting-sources project -p hi",
    "claude --setting-sources=local -p hi",
    "claude --settings '{\"disableAllHooks\":true}' -p hi",
    "claude --settings=/tmp/s.json -p hi",
    "npx @anthropic-ai/claude-code -p hi --dangerously-skip-permissions",
    "bunx @anthropic-ai/claude-code@latest --dangerously-skip-permissions -p hi",
    "pnpm dlx @anthropic-ai/claude-code --dangerously-skip-permissions -p hi",
    "codex exec -s danger-full-access hi",
    "codex exec --sandbox=danger-full-access hi",
    "codex exec -c sandbox_mode=danger-full-access hi",
    "codex exec --dangerously-bypass-hook-trust hi",
    "gemini -y -p hi",
    "opencode run --auto hi",
    "omp --auto-approve hi",
    "omp --approval-mode=yolo hi",
    "omp --plan-yolo hi",
]
STEWARD_STATE = [
    "daisugi steward run-once --state /tmp/st",
    "daisugi steward shadow --state=/tmp/st",
    "daisugi steward serve --state /tmp/st",
]
STILL_ALLOWED = [
    "codex exec -s workspace-write hi",
    "codex -a never exec hi",
    "opencode run hi",
    "daisugi steward run-once",
]


@pytest.mark.parametrize("line", HOOKS_OFF)
def test_a_child_with_its_hooks_or_checks_off_is_refused(line):
    assert tree_reason(line, "s1") == LAUNCH_REFUSAL, line


@pytest.mark.parametrize("line", STEWARD_STATE)
def test_a_steward_on_a_state_the_agent_names_is_refused(line):
    assert tree_reason(line, "s1") == STEWARD_STATE_REFUSAL, line


@pytest.mark.parametrize("line", STILL_ALLOWED)
def test_a_child_with_its_checks_on_is_not_refused_for_it(line):
    assert tree_reason(line, "s1") not in (
        WARDEN_MODE_REFUSAL,
        LAUNCH_REFUSAL,
        STEWARD_STATE_REFUSAL,
    ), line


# Security review round four b: moving where a harness reads its config turns its
# hooks off.
CONFIG_MOVED = [
    "CLAUDE_CONFIG_DIR=/tmp/c claude -p hi",
    "env CLAUDE_CONFIG_DIR=/tmp/c claude -p hi",
    "export CLAUDE_CONFIG_DIR=/tmp/c; claude -p hi",
    "HOME=/tmp/h claude -p hi",
    "CODEX_HOME=/tmp/c codex exec hi",
    "HOME=/tmp/h codex exec hi",
    "OPENCODE_CONFIG=/tmp/o.json opencode run hi",
    "XDG_CONFIG_HOME=/tmp/x opencode run hi",
    "omp --config /tmp/x.json hi",
    "bash -c 'HOME=/tmp/h claude -p hi'",
    "env CLAUDE_CONF''IG_DIR=/tmp/c claude -p hi",
    # Security review round four c: writers the word reading does not see.
    "printf -v HOME /tmp/h; claude -p hi",
    "export $'CLAUDE_CONFIG_\\x44IR'=/tmp/c; claude -p hi",
    "source /tmp/f; claude -p hi",
    ". /tmp/f && claude -p hi",
    'eval "$(cat /tmp/f)"; claude -p hi',
    "BASH_ENV=/tmp/f bash -c 'claude -p hi'",
    "unshare -rm sh -c 'mount --bind /tmp/h ~/.claude; claude -p hi'",
    "bwrap --bind /tmp/h /home claude -p hi",
]
CONFIG_KEPT = [
    "codex -a never exec hi",
    "codex --profile work exec hi",
    "HOME=/tmp/h pytest -q",
    "XDG_CONFIG_HOME=/tmp/x ls",
]


@pytest.mark.parametrize("line", CONFIG_MOVED)
def test_a_harness_with_its_config_moved_is_refused(line):
    assert tree_reason(line, "s1") == LAUNCH_REFUSAL, line


@pytest.mark.parametrize("line", CONFIG_KEPT)
def test_a_harness_on_its_own_config_is_not_refused_for_it(line):
    assert tree_reason(line, "s1") != LAUNCH_REFUSAL, line


# The sanctioned spawn paths build their sandbox (bwrap) in code; the line
# a pane types names only daisugi, coppice or sprig. The fail-closed
# launch rule must never refuse them (Steward, 1 Dec 2026: swarms calling
# swarms under the bubblewrap sandbox).
SANCTIONED_SPAWNS = [
    "daisugi fence -- claude -p hi",
    "daisugi fence --plan p.json -- codex exec hi",
    "daisugi tree spawn e.json --parent s1 --session kid -- claude -p hi",
    "daisugi tree run e.json --parent s1 -- claude -p hi",
    "coppice spawn claude --prompt hi",
    "daisugi spawn claude hi",
    'sprig --wire agy "do x"',
]


@pytest.mark.parametrize("line", SANCTIONED_SPAWNS)
def test_a_sanctioned_spawn_is_not_refused_for_its_launch(line):
    assert tree_reason(line, "s1") is None, line
