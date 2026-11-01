"""The Codex rules file that ``daisugi install`` writes for the warden layer.

Codex reads ``prefix_rule`` lines from ``~/.codex/rules/*.rules``. A rule
whose decision is ``prompt`` makes Codex ask in its own approval prompt; a
``forbidden`` one blocks the command without a prompt. Codex's PreToolUse
hook cannot ask (it reads an ask as an allow), so this file is how the
warden's asks reach the person in a Codex pane. The file is generated from
the warden's own tables in one place, ``opendaisugi.codex_rules``.
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
from pathlib import Path

import pytest

from opendaisugi import codex_rules, owner_rule
from opendaisugi.install import DEFAULT_LAYERS, CodexRuntime, Layer, install, uninstall

REPO = Path(__file__).resolve().parents[1]
GO_ASSET = REPO / "clients/go/internal/install/assets/codex/opendaisugi.rules"
WARDEN_LAYERS = (DEFAULT_LAYERS - {Layer.PANDO}) | {Layer.WARDEN}


def test_the_go_asset_is_the_oracle_render():
    # The Go binary embeds this file. Regenerate it with
    # `uv run python -m opendaisugi.codex_rules > <the asset>`.
    assert GO_ASSET.read_text() == codex_rules.render()


def test_every_enforcement_verb_is_forbidden_for_the_daisugi_head():
    verbs = owner_rule.ENFORCEMENT_VERBS
    covered = set()
    for r in codex_rules.RULES:
        if r.decision != "forbidden" or r.pattern[0] != codex_rules.DAISUGI_HEADS:
            continue
        cmd, subs = r.pattern[1], r.pattern[2:]
        cmds = cmd if isinstance(cmd, tuple) else (cmd,)
        for c in cmds:
            if not subs:
                covered.add((c,))
            else:
                sub = subs[0]
                for s in sub if isinstance(sub, tuple) else (sub,):
                    covered.add((c, s))
    assert covered == set(verbs)


def test_no_rule_allows():
    # An allow rule runs the command outside Codex's sandbox. The warden
    # never widens what Codex lets through.
    # Only the enforcement verbs are in the file, so every rule is forbidden.
    assert {r.decision for r in codex_rules.RULES} == {"forbidden"}


def test_pivot_and_pando_are_left_to_the_warden():
    # Both depend on words after the prefix (--apply, --help, --dry-run),
    # which a prefix rule cannot read.
    flat = codex_rules.render()
    assert '"pivot"' not in flat
    assert '"pando"' not in flat


def _forbids(*words):
    """True when some forbidden rule's pattern is a prefix of words."""
    for r in codex_rules.RULES:
        if r.decision != "forbidden" or len(r.pattern) > len(words):
            continue
        if all(
            w in (p if isinstance(p, tuple) else (p,))
            for p, w in zip(r.pattern, words, strict=False)
        ):
            return True
    return False


def test_only_the_enforcement_verbs_are_forbidden():
    """The file holds the enforcement verbs and nothing else: no push, no
    publish, no prompt rule (the board's ruling, 19 Nov)."""
    assert _forbids("daisugi", "warden", "disarm")
    assert _forbids("daisugi", "warden", "register")
    assert _forbids("daisugi", "recipe", "apply")
    assert not _forbids("git", "push")
    assert not _forbids("npm", "publish")
    assert not _forbids("daisugi", "rank", "record")
    assert not _forbids("daisugi", "warden", "status")
    assert not _forbids(*PANE_ANSWER)


def test_render_is_stable_and_headed():
    text = codex_rules.render()
    assert text == codex_rules.render()
    assert text.startswith("# Written by `daisugi install`")
    assert text.count("prefix_rule(") == len(codex_rules.RULES)
    assert text.endswith(")\n")


def test_install_writes_the_rules_file_in_the_warden_layer(tmp_path):
    (tmp_path / ".codex").mkdir()
    steps = CodexRuntime().plan(tmp_path, WARDEN_LAYERS)
    rule_steps = [s for s in steps if s.target == codex_rules.rules_path(tmp_path)]
    assert len(rule_steps) == 1 and rule_steps[0].layer is Layer.WARDEN
    assert "forbidden" in rule_steps[0].description

    modified = CodexRuntime().apply(tmp_path, WARDEN_LAYERS)
    path = tmp_path / ".codex/rules/opendaisugi.rules"
    assert path in modified
    assert path.read_text() == codex_rules.render()


def test_reinstall_rewrites_the_file_and_leaves_other_rules(tmp_path):
    rules = tmp_path / ".codex/rules"
    rules.mkdir(parents=True)
    other = rules / "default.rules"
    other.write_text('prefix_rule(pattern = ["ls"], decision = "allow")\n')
    path = rules / "opendaisugi.rules"
    path.write_text("# an older, hand-edited copy\n")

    modified = CodexRuntime().apply(tmp_path, WARDEN_LAYERS)
    assert path in modified
    assert path.read_text() == codex_rules.render()
    # Again: nothing changes, nothing is listed.
    assert path not in CodexRuntime().apply(tmp_path, WARDEN_LAYERS)
    assert not list(rules.glob("opendaisugi.rules.bak*"))

    CodexRuntime().reverse(tmp_path)
    assert not path.exists()
    assert other.read_text() == 'prefix_rule(pattern = ["ls"], decision = "allow")\n'


def test_uninstall_removes_the_rules_file(tmp_path):
    (tmp_path / ".codex").mkdir()
    install(home=tmp_path, yes=True, runtimes=[CodexRuntime()], layers=WARDEN_LAYERS)
    assert codex_rules.rules_path(tmp_path).exists()
    uninstall(home=tmp_path, runtimes=[CodexRuntime()])
    assert not codex_rules.rules_path(tmp_path).exists()


def test_install_sets_no_approval_policy(tmp_path):
    # A `prompt` rule asks only when Codex may ask. Install never writes
    # approval_policy, so Codex's own choice (or the owner's) stands.
    (tmp_path / ".codex").mkdir()
    install(home=tmp_path, yes=True, runtimes=[CodexRuntime()], layers=WARDEN_LAYERS)
    configs = list((tmp_path / ".codex").rglob("*.toml"))
    assert configs
    for f in configs:
        assert "approval_policy" not in f.read_text(), f


# --- Codex's own parser ------------------------------------------------------
#
# `codex execpolicy check` loads a rules file and answers for one command. It
# calls no model and needs no login. It runs with a scratch CODEX_HOME, so it
# never reads the person's ~/.codex. HOME stays the real one only so a version
# manager's shim (mise) can find its own config; Codex reads CODEX_HOME.


def _codex_env(codex_home: Path) -> dict[str, str] | None:
    exe = shutil.which("codex")
    if exe is None:
        return None
    env = dict(os.environ, CODEX_HOME=str(codex_home))
    real = os.environ.get("DAISUGI_TEST_REAL_HOME")
    if real:
        env["HOME"] = real
    try:
        p = subprocess.run([exe, "--version"], capture_output=True, text=True, env=env, timeout=30)
    except (OSError, subprocess.TimeoutExpired):
        return None
    return env if p.returncode == 0 else None


# The pane's answer verb: the warden's pane rule denies it, not this file.
PANE_ANSWER = ("coppice", "agent", "allow")

CHECKS = [
    (["daisugi", "warden", "disarm"], "forbidden"),
    (["daisugi", "install", "--enforce"], "forbidden"),
    (["python3", "-m", "opendaisugi.cli", "warden", "register", "x"], "forbidden"),
    (["python3", "-m", "opendaisugi.cli", "rank", "record", "x"], None),
    ([*PANE_ANSWER, "p1", "cmd-1"], None),
    (["git", "push", "origin", "main"], None),
    (["npm", "publish"], None),
    (["gh", "pr", "view", "3"], None),
    (["go", "test", "./..."], None),
    (["grep", "-rn", "x", "."], None),
    (["git", "status"], None),
    (["daisugi", "warden", "status"], None),
]


@pytest.mark.parametrize(("argv", "want"), CHECKS)
def test_codex_execpolicy_reads_the_file(tmp_path, argv, want):
    env = _codex_env(tmp_path / "codex-home")
    if env is None:
        pytest.skip("codex is not on PATH")
    (tmp_path / "codex-home").mkdir(exist_ok=True)
    rules = tmp_path / "opendaisugi.rules"
    rules.write_text(codex_rules.render())
    p = subprocess.run(
        ["codex", "execpolicy", "check", "--rules", str(rules), "--", *argv],
        capture_output=True,
        text=True,
        env=env,
        timeout=60,
    )
    assert p.returncode == 0, p.stderr
    out = json.loads(p.stdout)
    assert out.get("decision") == want, out
