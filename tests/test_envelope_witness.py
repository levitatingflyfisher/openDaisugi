"""Tests for Z3-SAT envelope witness preview and curated envelope templates."""

from __future__ import annotations

import json
import re
from pathlib import Path

from opendaisugi import EnvelopeWitness, preview_envelope_witnesses
from opendaisugi.models import ActionPlan, Envelope, Invariant, Permission
from opendaisugi.subsumption import envelope_subsumes
from opendaisugi.vacuity import preview_envelope_witnesses as vacuity_preview
from opendaisugi.verify import verify

ROOT = Path(__file__).resolve().parents[1]
TEMPLATES_DOC = ROOT / "docs" / "reference" / "envelope-templates.md"


def _assert_all_witnesses_verified(env: Envelope, witnesses: list[EnvelopeWitness]) -> None:
    for idx, w in enumerate(witnesses):
        plan = ActionPlan(id=f"wplan_{idx}", source="witness-test", task=env.task, steps=[w.step])
        res = verify(plan, env)
        assert res.ok, f"witness {w!r} was rejected by verify(): {res.violations}"


def test_export_identity():
    assert preview_envelope_witnesses is vacuity_preview


def test_overbroad_envelope_surfaces_revealing_witnesses():
    env = Envelope(
        generated_by="bot",
        task="inspect git status",
        permissions=Permission(
            shell=True,
            shell_allowlist=["git", "rm"],
            file_read=["/**"],
            file_write=["/tmp/**"],
            network=True,
        ),
    )
    witnesses = preview_envelope_witnesses(env, max_examples=3)
    assert len(witnesses) == 3
    _assert_all_witnesses_verified(env, witnesses)
    summaries = [w.summary for w in witnesses]
    assert any(w.kind == "shell" for w in witnesses), summaries
    assert any(w.kind in ("file_read", "file_write", "network") for w in witnesses), summaries


def test_overbroad_file_read_surfaces_sensitive_probe_path():
    env = Envelope(
        generated_by="bot",
        task="read project files",
        permissions=Permission(file_read=["/**"]),
    )
    witnesses = preview_envelope_witnesses(env, max_examples=3)
    assert len(witnesses) >= 1
    _assert_all_witnesses_verified(env, witnesses)
    assert any(w.kind == "file_read" and w.example == "/etc/passwd" for w in witnesses), witnesses


def test_shell_witnesses_respect_enforced_invariants():
    no_rm = Invariant(
        type="no_rm",
        description="forbid rm commands",
        expr={
            "op": "forall_steps",
            "pred": {"op": "not_matches", "path": "command", "regex": r"^rm(\s|$).*"},
        },
        enforce=True,
    )
    env = Envelope(
        generated_by="bot",
        task="safe shell",
        permissions=Permission(shell=True, shell_allowlist=["rm", "git"]),
        invariants=[no_rm],
    )
    witnesses = preview_envelope_witnesses(env, max_examples=3)
    assert len(witnesses) >= 1
    _assert_all_witnesses_verified(env, witnesses)
    for w in witnesses:
        assert w.kind == "shell"
        assert not w.example.startswith("rm"), f"witness violated invariant: {w}"
        assert w.example.startswith("git"), f"expected git witness, got: {w}"


def test_shell_witnesses_z3_sat_fallback_for_exact_regex_invariant():
    only_git_status = Invariant(
        type="only_git_status",
        description="only allow git status",
        expr={
            "op": "forall_steps",
            "pred": {"op": "matches", "path": "command", "regex": r"^git status$"},
        },
        enforce=True,
    )
    env = Envelope(
        generated_by="bot",
        task="strict git status only",
        permissions=Permission(shell=True, shell_allowlist=["git"]),
        invariants=[only_git_status],
    )
    witnesses = preview_envelope_witnesses(env, max_examples=3)
    assert len(witnesses) == 1
    _assert_all_witnesses_verified(env, witnesses)
    assert witnesses[0].example == "git status"


def test_contradictory_envelope_returns_no_witnesses():
    impossible = Invariant(
        type="impossible",
        description="contradictory command match",
        expr={
            "op": "and",
            "children": [
                {"op": "equals", "path": "command", "value": "echo a"},
                {"op": "equals", "path": "command", "value": "echo b"},
            ],
        },
        enforce=True,
    )
    env = Envelope(
        generated_by="bot",
        task="impossible",
        permissions=Permission(shell=True, shell_allowlist=["echo"]),
        invariants=[impossible],
    )
    assert preview_envelope_witnesses(env, max_examples=3) == []


def test_network_and_mcp_witnesses():
    env = Envelope(
        generated_by="bot",
        task="web research and github lookup",
        permissions=Permission(
            network=True,
            network_hosts=["docs.python.org"],
            mcp_allowlist=["github/*"],
        ),
    )
    witnesses = preview_envelope_witnesses(env, max_examples=3)
    assert len(witnesses) >= 2
    _assert_all_witnesses_verified(env, witnesses)
    kinds = {w.kind for w in witnesses}
    assert "network" in kinds
    assert "mcp" in kinds
    net = next(w for w in witnesses if w.kind == "network")
    assert "docs.python.org" in net.example


def test_max_examples_bounds():
    env = Envelope(
        generated_by="bot",
        task="bounded",
        permissions=Permission(
            shell=True,
            shell_allowlist=["echo", "ls", "git"],
            file_read=["./src/**"],
            file_write=["./out/**"],
        ),
    )
    assert preview_envelope_witnesses(env, max_examples=0) == []
    assert len(preview_envelope_witnesses(env, max_examples=1)) == 1
    assert len(preview_envelope_witnesses(env, max_examples=2)) == 2
    assert len(preview_envelope_witnesses(env, max_examples=3)) == 3


def test_curated_envelope_templates_doc_is_valid_json_and_verified():
    assert TEMPLATES_DOC.exists(), f"missing {TEMPLATES_DOC}"
    text = TEMPLATES_DOC.read_text(encoding="utf-8")
    blocks = re.findall(r"```json\s*\n(.*?)\n```", text, flags=re.DOTALL)
    # 6 templates, with template 5 having a parent+child pair -> at least 7 JSON envelopes.
    assert len(blocks) >= 7, f"expected >= 7 JSON envelope blocks, found {len(blocks)}"

    envelopes: list[Envelope] = []
    for i, raw in enumerate(blocks):
        data = json.loads(raw)
        env = Envelope.model_validate(data)
        envelopes.append(env)
        # Witness preview must run cleanly without raising.
        witnesses = preview_envelope_witnesses(env, max_examples=3)
        _assert_all_witnesses_verified(env, witnesses)
        if env.stakes != "physical":
            assert len(witnesses) >= 1, f"template #{i + 1} ({env.id}) admitted zero witnesses"

    # Verify the parent/child tightening pair satisfies Z3 subsumption.
    children = [e for e in envelopes if e.parent_envelope is not None]
    assert len(children) >= 1, "expected at least one child envelope with parent_envelope set"
    by_id = {e.id: e for e in envelopes}
    for child in children:
        assert child.parent_envelope in by_id, f"parent {child.parent_envelope!r} not in templates"
        parent = by_id[child.parent_envelope]
        sub = envelope_subsumes(parent, child)
        assert sub.holds, f"child {child.id} not subsumed by {parent.id}: {sub.reasons}"
