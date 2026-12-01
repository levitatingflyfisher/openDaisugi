"""A read of daisugi is never refused; the tree refuses escalation only.

The rules that guard daisugi's own verbs used to match command words, so
the warden denied reads to agents: ``agent-profiles list``, ``tree run
--help``, ``pando log``, ``pando tend --show-profile``. Each rule now asks
the command table (``daisugi_verbs``): a read passes, a write keeps its
rule. Any agent may start children inside its own envelope; the tree rule
refuses only a line that could widen a node. A write to the owner's
conversation memory asks where the host can ask, and denies elsewhere.

The Go twin is clients/go/internal/warden/readverbs_test.go; the golden
cases are clients/warden_cases.py's "read verbs" block.
"""

from __future__ import annotations

import json

import pytest

from opendaisugi import tree_rule
from opendaisugi.models import Envelope, Permission
from opendaisugi.pane_rule import PANDO_REFUSAL
from opendaisugi.warden import register_envelope, warden_and_contract

SID = "s1"

# Each was refused to an agent on 21 Nov 2026 (the owner's report and the
# keeper queue), and only reads.
READS = [
    "daisugi agent-profiles list",
    "daisugi agent-profiles list --json",
    "daisugi agent-profiles list --help",
    "daisugi tree run --help",
    "daisugi tree run -h",
    "daisugi pando tend --profile inkling --show-profile",
    "daisugi pando pending",
    "daisugi pando branches",
    "daisugi pando --store work log",
    "daisugi pando log",
    "daisugi pando view",
    "daisugi pando recall word -k 3",
    "daisugi pando zoom 0 1",
    "daisugi pando date 7",
    "daisugi pando profile",
    "daisugi pando tend --dry-run",
    "daisugi pando move --chat 'agy:*' --to bench --dry-run",
    "daisugi pando tend --profile p --trial 3 --report /w/out/report.json",
    "daisugi install --help",
    "daisugi warden disarm --help",
    "daisugi rank record --help",
    "daisugi recipe apply warden",
    "daisugi tree status",
    "daisugi tree check p.json c.json",
    "daisugi calls",
    "daisugi calls --since 24h --json",
    "daisugi improve calls",
    "daisugi improve calls --no-replay --json",
    "daisugi improve list",
    "daisugi improve list --json",
]

# The write twin of each read: the rule it meets.
WRITES = {
    "daisugi agent-profiles bundle --fd 3": tree_rule.KEY_REFUSAL,
    "daisugi pando profile inkling": PANDO_REFUSAL,
    "daisugi pando tend --profile inkling": PANDO_REFUSAL,
    "daisugi pando append hi": PANDO_REFUSAL,
    "daisugi pando move --chat 'agy:*' --to bench": PANDO_REFUSAL,
    "daisugi pando --store work tend": PANDO_REFUSAL,
    "daisugi pando --store log tend": PANDO_REFUSAL,
    "daisugi pando --data-dir HOME/w/d tend --profile p --trial 3 --report HOME/w/d/r.json": (
        PANDO_REFUSAL
    ),
    "daisugi pando tend --profile p --trial 3 --report r.json --data-dir .": PANDO_REFUSAL,
    "daisugi pando import --dry-run --propose f.json": PANDO_REFUSAL,
    "daisugi tree end s2": tree_rule.END_REFUSAL,
    "daisugi tree answer a1 allow": tree_rule.ANSWER_REFUSAL,
    "daisugi tree root e.json --session s9": tree_rule.REGISTER_REFUSAL,
    "daisugi warden register e.json --session s1": tree_rule.REGISTER_REFUSAL,
    "daisugi tree run --parent top --profile default -": tree_rule.PARENT_REFUSAL,
    "daisugi tree run --profile default -": tree_rule.PARENT_REFUSAL,
    "daisugi tree spawn c.json --parent top --session s2": tree_rule.PARENT_REFUSAL,
    "daisugi tree run --parent s1 --root /tmp/w --profile default -": tree_rule.ELSEWHERE_REFUSAL,
    "daisugi tree run --parent s1 --data-dir /tmp/d --profile default -": (
        tree_rule.ELSEWHERE_REFUSAL
    ),
    "OPENDAISUGI_HOME=/tmp/d daisugi tree run --parent s1 --profile default -": (
        tree_rule.ELSEWHERE_REFUSAL
    ),
    "env -u DAISUGI_SPRIG_FENCE daisugi tree run --parent s1 --profile default -": (
        tree_rule.ELSEWHERE_REFUSAL
    ),
}

# A child the caller starts under itself: allowed, with no ask. The command
# proves the edge and the budget.
STARTS = [
    "daisugi tree run --parent s1 --profile default -",
    "daisugi tree run --parent=s1 --profile inkling --tokens 1000 -",
    "daisugi tree spawn c.json --parent s1 --session s1-c1",
    "daisugi tree adopt b1",
    "daisugi tree prune-branches",
]


@pytest.fixture
def home(tmp_path, monkeypatch):
    h = tmp_path / "home"
    (h / "w").mkdir(parents=True)
    monkeypatch.setenv("HOME", str(h))
    for k in ("CLAUDE_PROJECT_DIR", "COPPICE_SOCK", "COPPICE_PANE", "OPENDAISUGI_HOME"):
        monkeypatch.delenv(k, raising=False)
    return h


def _root(home):
    root = home / ".opendaisugi" / "warden"
    (root / "envelopes").mkdir(parents=True)
    register_envelope(
        Envelope(
            generated_by="test",
            task="read verbs",
            permissions=Permission(
                file_read=["**"],
                file_write=[str(home / "w") + "/**"],
                shell=True,
                shell_allowlist=["daisugi", "env", "ls"],
            ),
        ),
        root=root,
    )
    return root


def _run(home, cmd, *, claude_ask=False):
    cmd = cmd.replace("HOME/", str(home) + "/")
    payload = {
        "tool_name": "Bash",
        "tool_input": {"command": cmd},
        "session_id": SID,
        "tool_use_id": "tu1",
        "cwd": str(home / "w"),
        "hook_event_name": "PreToolUse",
        "permission_mode": "default",
    }
    return warden_and_contract(
        json.dumps(payload).encode(),
        root=_root(home),
        fmt="claude",
        mode="enforce",
        claude_ask=claude_ask,
    )


@pytest.mark.parametrize("cmd", READS)
def test_a_read_of_daisugi_is_never_refused(home, cmd):
    out = _run(home, cmd)
    assert out.decision.allow, (cmd, out.decision.reason)


@pytest.mark.parametrize("cmd", sorted(WRITES))
def test_each_write_twin_keeps_its_rule(home, cmd):
    out = _run(home, cmd)
    d = out.decision
    assert not d.allow and d.pane_rule, (cmd, d.reason)
    assert d.reason.startswith(WRITES[cmd]), (cmd, d.reason)


@pytest.mark.parametrize("cmd", STARTS)
def test_a_child_under_the_callers_own_node_is_allowed(home, cmd):
    out = _run(home, cmd, claude_ask=True)
    assert out.decision.allow, (cmd, out.decision.reason)


def test_a_pando_write_asks_where_the_host_can_ask(home):
    out = _run(home, "daisugi pando profile inkling", claude_ask=True)
    body = json.loads(out.stdout)
    assert body["hookSpecificOutput"]["permissionDecision"] == "ask"
    assert PANDO_REFUSAL in body["hookSpecificOutput"]["permissionDecisionReason"]


@pytest.mark.parametrize(
    "cmd",
    [
        "daisugi tree end s2",
        "daisugi agent-profiles bundle --fd 3",
        "daisugi tree run --parent top --profile default -",
        "daisugi warden disarm",
    ],
)
def test_an_escalation_never_asks(home, cmd):
    out = _run(home, cmd, claude_ask=True)
    assert out.exit_code == 2 and not out.decision.allow, (cmd, out.stdout)


def test_a_pando_write_ask_never_lifts_a_deny(home):
    # The pando ask runs after every deny: a line that also disarms denies.
    out = _run(home, "daisugi pando append hi; daisugi warden disarm", claude_ask=True)
    assert out.exit_code == 2 and not out.decision.allow


# --- no escalation: the command's own proof is the check --------------------


def _tree_env(id_: str = "env_00000001", **perm) -> Envelope:
    p = {"file_read": ["/w/**"], "shell": True, "shell_allowlist": ["git", "ls"]}
    p.update(perm)
    return Envelope(id=id_, generated_by="t", task="t", permissions=p)


def _tree_root(tmp_path, **budget):
    from opendaisugi import tree

    d, g = tmp_path / "d", tmp_path / "d" / "warden"
    budget.setdefault("tokens", None)
    budget.setdefault("turns", None)
    tree.make_root(d, g, _tree_env("env_root"), SID, **budget)
    return d, g


def test_a_child_asking_for_a_tool_its_parent_lacks_is_refused(tmp_path):
    from opendaisugi import tree

    d, g = _tree_root(tmp_path)
    wider = _tree_env(shell_allowlist=["git", "ls", "curl"])
    res = tree.spawn(d, g, wider, parent=SID, session="c1", tokens=None, turns=None)
    assert res.status == "refused" and res.reasons


def test_a_child_asking_for_a_budget_over_the_parents_is_refused(tmp_path):
    from opendaisugi import tree

    d, g = _tree_root(tmp_path, tokens=100, turns=None)
    res = tree.spawn(d, g, _tree_env(), parent=SID, session="c1", tokens=101, turns=None)
    assert res.status == "refused"
    assert res.reasons == ["tokens: the child asks for 101; the parent has 100 left"]


def test_a_child_asking_for_a_key_its_parent_lacks_is_refused(tmp_path, monkeypatch):
    from typer.testing import CliRunner

    from opendaisugi.cli import app

    d, g = _tree_root(tmp_path)
    monkeypatch.chdir(tmp_path)
    req = {"task": "t", "envelope": _tree_env().model_dump(mode="json"), "tools": ["Read"]}
    res = CliRunner().invoke(
        app,
        ["tree", "run", "--parent", SID, "--profile", "desk"]
        + ["--data-dir", str(d), "--root", str(g), "-"],
        input=json.dumps(req),
    )
    assert res.exit_code == 1
    assert "no agent profile named 'desk'" in res.stdout


def test_a_key_its_parent_lacks_cannot_be_fetched_from_the_shell(home):
    out = _run(home, "daisugi agent-profiles bundle --fd 3", claude_ask=True)
    assert not out.decision.allow
    assert out.decision.reason.startswith(tree_rule.KEY_REFUSAL)
