"""A pathway that leaves the box carries no prompt text (board ruling, 14 Nov
2026): traces now hold the owner's prompts as their tasks, and the model
writes a pathway's description from them. An exported pathway's
description is rewritten from its plan's step types only, every other text
drawn from the task is cleared, and the embedding is the new description's.
A pathway whose steps hold free text that cannot be rewritten is refused.
"""

from __future__ import annotations

import json
import subprocess
from pathlib import Path

import pytest
from typer.testing import CliRunner

from opendaisugi.models import (
    ActionPlan,
    AgenticStep,
    Envelope,
    FileReadStep,
    Invariant,
    Permission,
    Postcondition,
    ShellStep,
    TaskStep,
)
from opendaisugi.pathway import CompiledPathway
from opendaisugi.pathway_public import NotPublicError, is_public, public_copy, public_description

PROMPT = "move the Ledger budget rows for our family into the new sheet"
WORDS = ["Ledger", "budget", "family", "sheet"]


def _pathway(steps=None, source="hook-capture") -> CompiledPathway:
    env = Envelope(
        generated_by="distilled",
        task=PROMPT,
        summary=f"Lets the agent {PROMPT}",
        cache_key="k-" + PROMPT,
        permissions=Permission(shell=True, shell_allowlist=["ls", "cat"], file_read=["/work/**"]),
        invariants=[Invariant(type="no_side_effects", description=f"never touch the {PROMPT}")],
        postconditions=[
            Postcondition(type="file_exists", path="/work/out", description=f"the {PROMPT} is done")
        ],
    )
    plan = ActionPlan(
        source=source,
        task=PROMPT,
        steps=steps
        or [
            ShellStep(id="s1", command="ls /work"),
            FileReadStep(id="s2", path="/work/a.csv", depends_on=["s1"]),
            ShellStep(id="s3", command="cat /work/a.csv", depends_on=["s2"]),
        ],
    )
    return CompiledPathway(
        id="pathway_x",
        task_description=f"Move the {PROMPT}",
        task_embedding=[0.5] * 4,
        embedding_model="old",
        embedding_model_version="3",
        envelope=env,
        plan_template=plan,
        source_trace_ids=["t1", "t2", "t3"],
        distilled_at=1000.0,
        structure_signature="shell file_read shell",
    )


def _embed(text: str) -> list[float]:
    return [float(len(text)), 1.0, 0.0, 0.0]


def _no_prompt(p: CompiledPathway) -> None:
    text = p.model_dump_json()
    for w in WORDS:
        assert w not in text, w


def test_the_description_is_written_from_the_step_types():
    assert (
        public_description(_pathway().plan_template)
        == "A pathway of 3 steps: shell 2, file_read 1."
    )
    one = ActionPlan(source="t", task="x", steps=[ShellStep(id="a", command="ls")])
    assert public_description(one) == "A pathway of 1 step: shell 1."


def test_the_public_copy_carries_no_prompt_text():
    p = _pathway()
    pub = public_copy(p, embed=_embed, embedding_model="lexical-hash-v1")
    _no_prompt(pub)
    desc = "A pathway of 3 steps: shell 2, file_read 1."
    assert pub.task_description == desc
    assert pub.envelope.task == desc and pub.plan_template.task == desc
    assert pub.envelope.summary is None and pub.envelope.cache_key is None
    # The allow-list view: no invariants or postconditions, and of each
    # step only its program name or folder (tests/test_pathway_public_allowlist.py).
    assert pub.envelope.invariants == [] and pub.envelope.postconditions == []
    assert pub.task_embedding == _embed(desc) and pub.embedding_model == "lexical-hash-v1"
    assert [getattr(s, "command", None) or s.path for s in pub.plan_template.steps] == [
        "ls",
        "/work/",
        "cat",
    ]
    assert pub.envelope.permissions.shell_allowlist == p.envelope.permissions.shell_allowlist
    assert is_public(pub) and not is_public(p)
    # The local pathway is unchanged.
    assert p.task_description == f"Move the {PROMPT}"


@pytest.mark.parametrize(
    "step",
    [
        TaskStep(id="s1", prompt=f"think about the {PROMPT}"),
        AgenticStep(id="s1", prompt=PROMPT, workspace="/work"),
    ],
)
def test_a_step_with_free_text_is_refused(step):
    with pytest.raises(NotPublicError, match="s1"):
        public_copy(_pathway(steps=[step]), embed=_embed, embedding_model="m")


def test_a_salvaged_leaf_is_refused_too():
    """The salvage exemption is gone (the security review): plan.source is a plain
    field any written or imported pathway can set."""
    leaf = AgenticStep(
        id="s1",
        prompt="Perform this step of the task. In past successful runs it was one of: ls; pwd.",
        workspace="/work",
        tools=["Bash"],
    )
    with pytest.raises(NotPublicError, match="s1"):
        public_copy(
            _pathway(steps=[leaf], source="distiller-salvage"), embed=_embed, embedding_model="m"
        )


def test_no_embedder_is_refused():
    def broken(_text):
        raise RuntimeError("no model")

    with pytest.raises(NotPublicError, match="embed"):
        public_copy(_pathway(), embed=broken, embedding_model="m")


def _repo(tmp_path: Path) -> Path:
    repo = tmp_path / "repo"
    repo.mkdir()
    for args in (["init", "-q"], ["config", "user.email", "t@test"], ["config", "user.name", "t"]):
        subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True)
    (repo / "pathways").mkdir()
    (repo / "pathways" / ".gitkeep").write_text("")
    subprocess.run(["git", "-C", str(repo), "add", "."], check=True, capture_output=True)
    subprocess.run(
        ["git", "-C", str(repo), "commit", "-qm", "init"], check=True, capture_output=True
    )
    return repo


def test_publish_refuses_a_pathway_that_is_not_public(tmp_path):
    pytest.importorskip("cryptography")
    from opendaisugi.git_pathway_store import GitPathwayStore
    from opendaisugi.signing import generate_keypair

    priv, pub = generate_keypair()
    repo = _repo(tmp_path)
    store = GitPathwayStore(repo_path=repo, private_key_b64=priv, public_key_b64=pub, publisher="p")
    with pytest.raises(NotPublicError):
        store.publish(_pathway(), push=False)
    assert sorted(x.name for x in (repo / "pathways").iterdir()) == [".gitkeep"]
    h = store.publish(public_copy(_pathway(), embed=_embed, embedding_model="m"), push=False)
    text = (repo / "pathways" / f"{h}.yaml").read_text()
    for w in WORDS:
        assert w not in text


class _Model:
    def encode(self, texts, convert_to_numpy=True):
        import numpy as np

        return np.array([_embed(t) for t in texts])


def _store_with(tmp_path: Path, p: CompiledPathway) -> Path:
    from opendaisugi.pathway_store import PathwayStore

    dd = tmp_path / "data"
    dd.mkdir()
    PathwayStore(dd / "pathways.db").put(p)
    return dd


@pytest.mark.parametrize("fmt", ["json", "skill", "md", "mermaid", "smtlib"])
def test_pathways_export_writes_no_prompt_text(tmp_path, monkeypatch, fmt):
    from opendaisugi import _search
    from opendaisugi.cli import app

    monkeypatch.setattr(_search, "_get_model", lambda: _Model())
    dd = _store_with(tmp_path, _pathway())
    out = tmp_path / f"out.{fmt}"
    res = CliRunner().invoke(
        app, ["pathways", "export", "pathway_x", str(out), "--format", fmt, "--data-dir", str(dd)]
    )
    assert res.exit_code == 0, res.output
    text = out.read_text()
    for w in WORDS:
        assert w not in text, (fmt, w)
    if fmt == "json":
        assert (
            json.loads(text)["pathway"]["task_description"]
            == "A pathway of 3 steps: shell 2, file_read 1."
        )


def test_pathways_export_refuses_free_text_and_writes_nothing(tmp_path, monkeypatch):
    from opendaisugi import _search
    from opendaisugi.cli import app

    monkeypatch.setattr(_search, "_get_model", lambda: _Model())
    dd = _store_with(tmp_path, _pathway(steps=[TaskStep(id="s1", prompt=PROMPT)]))
    out = tmp_path / "out.json"
    res = CliRunner().invoke(
        app,
        ["pathways", "export", "pathway_x", str(out), "--format", "json", "--data-dir", str(dd)],
    )
    assert res.exit_code == 1
    assert "s1" in res.output and not out.exists()


def test_registry_publish_sends_the_public_copy(tmp_path, monkeypatch):
    pytest.importorskip("cryptography")
    from opendaisugi import _search
    from opendaisugi.cli import app
    from opendaisugi.signing import generate_keypair

    monkeypatch.setattr(_search, "_get_model", lambda: _Model())
    priv, pub = generate_keypair()
    (tmp_path / "k").write_text(priv)
    (tmp_path / "k.pub").write_text(pub)
    dd = _store_with(tmp_path, _pathway())
    repo = _repo(tmp_path)
    res = CliRunner().invoke(
        app,
        [
            "registry",
            "publish",
            "pathway_x",
            "--repo-path",
            str(repo),
            "--private-key",
            str(tmp_path / "k"),
            "--public-key",
            str(tmp_path / "k.pub"),
            "--no-push",
            "--data-dir",
            str(dd),
        ],
    )
    assert res.exit_code == 0, res.output
    (bundle,) = [x for x in (repo / "pathways").iterdir() if x.suffix == ".yaml"]
    text = bundle.read_text()
    for w in WORDS:
        assert w not in text
