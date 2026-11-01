"""The warden's policy layers: the default envelope, the user pack and the
project layer (warden_policy).

Every standing rule that is not an invariant is a rule in data. A person
reads it in policy/default.json, changes or drops it in policy/user.json,
and a project may only narrow. The Go twin is
clients/go/internal/warden/policy_test.go.
"""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from opendaisugi import warden_policy as wp
from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import register_envelope, warden_and_contract

REPO = Path(__file__).resolve().parents[1]
GO_ASSET = REPO / "clients/go/internal/warden/assets/default-policy.json"
HEADS = ["grep", "daisugi", "cat", "ls", "echo"]


@pytest.fixture
def home(tmp_path, monkeypatch):
    h = tmp_path / "home"
    (h / "code/app").mkdir(parents=True)
    monkeypatch.setenv("HOME", str(h))
    for var in ("CLAUDE_PROJECT_DIR", "CLAUDE_CONFIG_DIR", "COPPICE_SOCK", "COPPICE_PANE"):
        monkeypatch.delenv(var, raising=False)
    root = h / ".opendaisugi/warden"
    (root / "envelopes").mkdir(parents=True)
    for d in (h / ".opendaisugi", root, root / "envelopes"):
        d.chmod(0o700)
    register_envelope(
        Envelope(
            generated_by="test",
            task="policy",
            permissions=Permission(
                file_read=["/**"],
                file_write=["/**"],
                shell=True,
                shell_allowlist=HEADS,
                shell_allow_decomposition=True,
            ),
        ),
        root=root,
    )
    return h


def _root(home):
    return home / ".opendaisugi/warden"


def _layer(path: Path, doc) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(doc if isinstance(doc, str) else json.dumps(doc))


def _bash(home, command, *, claude_ask=False):
    payload = {
        "tool_name": "Bash",
        "tool_input": {"command": command},
        "session_id": "s1",
        "tool_use_id": "tu1",
        "cwd": str(home / "code/app"),
        "hook_event_name": "PreToolUse",
        "permission_mode": "default",
    }
    return warden_and_contract(
        json.dumps(payload).encode(),
        mode="enforce",
        root=_root(home),
        fmt="claude",
        verify_timeout_s=10,
        claude_ask=claude_ask,
    )


def _audit(home) -> list[dict]:
    lines = (_root(home) / "audit/s1.jsonl").read_text().splitlines()
    return [json.loads(x) for x in lines]


HOME_GREP = "grep -rn x ~"
RANK = "daisugi rank record a b"


# --- the shipped default ----------------------------------------------------


def test_the_shipped_default_holds_todays_rules_in_their_order():
    rules, drop = wp.parse_layer(wp.shipped_text(), "default")
    assert drop == []
    assert [r.match for r in rules] == [
        "private_chat",
        "floor_config",
        "shell_start_files",
        "search_root_above",
        "pack_verbs",
        "secret_path",
        "warden_folder_read",
    ]
    assert {r.decision for r in rules} == {"deny"}


def test_the_shipped_reasons_are_the_rule_modules_own():
    from opendaisugi.floor_config import REFUSAL, SHELL_START_REFUSAL
    from opendaisugi.owner_rule import PACK_REFUSAL
    from opendaisugi.pane_rule import CHAT_REFUSAL
    from opendaisugi.search_rule import SEARCH_REFUSAL
    from opendaisugi.secret_rule import SECRET_REFUSAL
    from opendaisugi.warden_state_rule import WARDEN_READ_REFUSAL

    rules, _ = wp.parse_layer(wp.shipped_text(), "default")
    assert [r.reason for r in rules] == [
        CHAT_REFUSAL,
        REFUSAL,
        SHELL_START_REFUSAL,
        SEARCH_REFUSAL,
        PACK_REFUSAL,
        SECRET_REFUSAL,
        WARDEN_READ_REFUSAL,
    ]


def test_the_go_asset_is_the_shipped_default():
    assert GO_ASSET.read_text() == wp.shipped_text()


def test_rank_votes_and_labels_are_not_in_the_shipped_default(home):
    d = _bash(home, RANK).decision
    assert "ranking vote" not in d.reason


# --- the user pack ------------------------------------------------------------


def test_the_search_rule_denies_a_home_wide_grep_by_default(home):
    d = _bash(home, HOME_GREP).decision
    assert not d.allow and d.reason.startswith("this search reaches")


def test_dropping_a_rule_in_the_user_pack_drops_it(home):
    _layer(_root(home) / "policy/user.json", {"version": 1, "drop": ["search-root"]})
    d = _bash(home, HOME_GREP).decision
    assert d.allow, d.reason


def test_removing_a_rule_from_the_default_file_drops_it(home):
    doc = json.loads(wp.shipped_text())
    doc["rules"] = [r for r in doc["rules"] if r["id"] != "search-root"]
    _layer(_root(home) / "policy/default.json", doc)
    assert _bash(home, HOME_GREP).decision.allow
    assert _audit(home)[-1]["layers"] == ["default"]


def test_the_user_pack_adds_a_rule(home):
    _layer(
        _root(home) / "policy/user.json",
        {
            "version": 1,
            "rules": [
                {"id": "rank-vote", "match": "rank_vote", "decision": "deny", "reason": "ours."}
            ],
        },
    )
    d = _bash(home, RANK).decision
    assert not d.allow and d.reason.startswith("ours.")
    assert _audit(home)[-1]["layers"] == ["default:shipped", "user"]


def test_the_user_pack_changes_a_rule_to_ask(home):
    _layer(
        _root(home) / "policy/user.json",
        {
            "version": 1,
            "rules": [
                {
                    "id": "search-root",
                    "match": "search_root_above",
                    "decision": "ask",
                    "reason": "this search reaches the data folder.",
                }
            ],
        },
    )
    out = _bash(home, HOME_GREP, claude_ask=True)
    assert out.decision.host_ask
    body = json.loads(out.stdout)["hookSpecificOutput"]
    assert body["permissionDecision"] == "ask"
    assert body["permissionDecisionReason"].startswith("this search reaches the data folder.")
    # A host that cannot ask still sees a deny.
    assert not _bash(home, HOME_GREP).decision.allow


def test_no_layer_lifts_an_invariant(home):
    _layer(_root(home) / "policy/default.json", {"version": 1, "rules": []})
    _layer(_root(home) / "policy/user.json", {"version": 1, "drop": ["search-root"]})
    assert not _bash(home, "daisugi warden disarm").decision.allow


# --- the project layer: narrow only ------------------------------------------


@pytest.fixture
def project(home, monkeypatch):
    monkeypatch.setenv("CLAUDE_PROJECT_DIR", str(home / "code/app"))
    return home / "code/app" / wp.PROJECT_FILE


def test_a_project_layer_may_add_a_deny(home, project):
    _layer(
        project,
        {
            "version": 1,
            "rules": [
                {"id": "no-rank", "match": "rank_vote", "decision": "deny", "reason": "not here."}
            ],
        },
    )
    d = _bash(home, RANK).decision
    assert not d.allow and d.reason.startswith("not here.")
    assert _audit(home)[-1]["layers"] == ["default:shipped", "project"]


@pytest.mark.parametrize(
    "doc",
    [
        {"version": 1, "drop": ["search-root"]},
        {
            "version": 1,
            "rules": [
                {
                    "id": "search-root",
                    "match": "search_root_above",
                    "decision": "ask",
                    "reason": "x",
                }
            ],
        },
        {
            "version": 1,
            "rules": [{"id": "a", "match": "rank_vote", "decision": "allow", "reason": "x"}],
        },
        {
            "version": 1,
            "rules": [{"id": "a", "match": "no_such", "decision": "deny", "reason": "x"}],
        },
        '{"version": 1, "rules": [',
    ],
)
def test_a_project_layer_that_widens_or_breaks_is_strict(home, project, doc):
    _layer(project, doc)
    d = _bash(home, "ls").decision
    assert not d.allow and "cannot read its project policy" in d.reason, d.reason
    assert _audit(home)[-1]["layers"] == ["default:shipped", "project:strict"]


# --- unreadable layers and the setting ---------------------------------------


def test_an_unreadable_user_pack_is_present_and_strict(home):
    _layer(_root(home) / "policy/user.json", "{not json")
    d = _bash(home, "ls").decision
    assert not d.allow and "cannot read its user policy" in d.reason
    assert "it is not JSON" in d.reason


def test_the_setting_names_the_layers_that_load(home):
    (home / ".opendaisugi/config.yaml").write_text("warden_policy_layers: [user, project]\n")
    assert _bash(home, HOME_GREP).decision.allow
    assert _audit(home)[-1]["layers"] == []


def test_a_bad_setting_is_strict(home):
    (home / ".opendaisugi/config.yaml").write_text("warden_policy_layers: everything\n")
    d = _bash(home, "ls").decision
    assert not d.allow and "warden_policy_layers" in d.reason


def test_every_audit_line_names_the_layers(home):
    _bash(home, "ls")
    assert _audit(home)[-1]["layers"] == ["default:shipped"]


# --- install writes the default into warden state --------------------------


def test_install_writes_the_shipped_default_into_warden_state(tmp_path, monkeypatch):
    from opendaisugi.install import ClaudeCodeRuntime, Layer, install

    for var in ("OPENDAISUGI_HOME", "XDG_DATA_HOME"):
        monkeypatch.delenv(var, raising=False)
    (tmp_path / ".claude").mkdir()
    (tmp_path / ".claude/settings.json").write_text("{}")
    target = tmp_path / ".opendaisugi/warden/policy/default.json"
    res = install(home=tmp_path, yes=True, runtimes=[ClaudeCodeRuntime()], layers={Layer.WARDEN})
    assert target in res.modified_files
    assert target.read_text() == wp.shipped_text()
    assert target.stat().st_mode & 0o777 == 0o600
    again = install(home=tmp_path, yes=True, runtimes=[ClaudeCodeRuntime()], layers={Layer.WARDEN})
    assert target not in again.modified_files
    # A layer without the warden hook writes no policy.
    target.unlink()
    install(home=tmp_path, yes=True, runtimes=[ClaudeCodeRuntime()], layers={Layer.SKILL})
    assert not target.exists()
