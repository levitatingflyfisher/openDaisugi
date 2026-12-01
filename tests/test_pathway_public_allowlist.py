"""The public view is an allow-list (the security review, 14 Nov 2026).

What a pathway shows a remote model or an export keeps, per step, only its
id, type and dependencies, and: a shell step's program name; a file step's
folder, with the home written ~; a network step's scheme and host; an MCP
step's server and tool; and the numbers of a robot step. Everything else
is dropped or refused. A step type not on the list is refused, a free-text
step with it, whatever the plan's source says.
"""

from __future__ import annotations

import pytest

from opendaisugi.models import (
    ActionPlan,
    AgenticStep,
    Envelope,
    FileReadStep,
    FileWriteStep,
    Invariant,
    JointMoveStep,
    MCPStep,
    NetworkStep,
    Permission,
    Postcondition,
    ShellStep,
    TaskStep,
)
from opendaisugi.pathway import CompiledPathway, PathwayParameter
from opendaisugi.pathway_public import NotPublicError, public_view, require_public

CANARY = "zebra-quokka-7731"


@pytest.fixture(autouse=True)
def _home(monkeypatch):
    monkeypatch.setenv("HOME", "/home/u")
    # The transcript check and the view take the home from the password database.
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: "/home/u")


def _pathway(steps, *, source="hook-capture", **env_extra) -> CompiledPathway:
    env = Envelope(
        generated_by=f"distilled {CANARY}",
        task=CANARY,
        summary=CANARY,
        cache_key=CANARY,
        permissions=Permission(
            shell=True,
            shell_allowlist=["git", "/home/u/bin/tool"],
            file_read=["/home/u/code/**"],
            file_write=["/home/u/code/out/*"],
            mcp_allowlist=["pando/recall"],
            mcp_rules=[
                {
                    "tool": "pando/recall",
                    "args": [{"op": "equals", "path": "query", "value": CANARY}],
                }
            ],
        ),
        invariants=[Invariant(type="no_side_effects", description=CANARY)],
        postconditions=[Postcondition(type="file_exists", path="/home/u/x", description=CANARY)],
        **env_extra,
    )
    return CompiledPathway(
        id="pw",
        task_description=CANARY,
        task_embedding=[0.5, 0.5],
        envelope=env,
        plan_template=ActionPlan(source=source, task=CANARY, steps=steps),
        source_trace_ids=["t1"],
        distilled_at=1.0,
        parameters=[
            PathwayParameter(
                name="p", step_index=0, step_id="s1", field="command", head="git", observed=[CANARY]
            )
        ]
        if steps and steps[0].type == "shell"
        else [],
    )


STEPS = [
    ShellStep(
        id="s1",
        command=f"GIT_X=1 git commit -m '{CANARY}'",
        metadata={"note": CANARY},
        postcondition=Postcondition(type="exit_code", expected=0, description=CANARY),
    ),
    FileReadStep(id="s2", path="/home/u/code/proj/notes.txt", depends_on=["s1"]),
    FileWriteStep(id="s3", path="/srv/out/x.txt", content=CANARY),
    NetworkStep(
        id="s4", url=f"https://user:pw@Example.COM:8443/search?q={CANARY}", headers={"X": CANARY}
    ),
    NetworkStep(id="s5", url=f"{CANARY} budget"),
    MCPStep(id="s6", server="pando", tool="recall", arguments={"query": CANARY}),
    ShellStep(id="s7", command=f"/home/u/bin/tool {CANARY}"),
]


def test_only_the_allowed_fields_are_left():
    v = public_view(_pathway(STEPS))
    assert v is not None
    text = v.model_dump_json()
    assert CANARY not in text
    s = {st.id: st for st in v.plan_template.steps}
    assert s["s1"].command == "git" and s["s1"].metadata == {} and s["s1"].postcondition is None
    assert s["s2"].path == "~/code/proj/" and s["s2"].depends_on == ["s1"]
    assert s["s3"].path == "/srv/out/" and s["s3"].content == ""
    assert s["s4"].url == "https://example.com:8443/" and s["s4"].headers == {}
    assert s["s5"].url == ""
    assert (s["s6"].server, s["s6"].tool, s["s6"].arguments) == ("pando", "recall", {})
    assert s["s7"].command == "tool"
    p = v.envelope.permissions
    assert p.file_read == ["~/code/**"] and p.file_write == ["~/code/out/*"]
    assert (
        p.shell_allowlist == ["git", "tool"]
        and p.mcp_rules == []
        and p.mcp_allowlist == ["pando/recall"]
    )
    assert v.envelope.invariants == [] and v.envelope.postconditions == []
    assert v.envelope.generated_by == "public" and v.plan_template.source == "public"
    assert v.parameters == []


def test_the_view_is_its_own_view_and_passes_the_check():
    v = public_view(_pathway(STEPS))
    assert public_view(v).model_dump() == v.model_dump()
    require_public(v)
    with pytest.raises(NotPublicError):
        require_public(_pathway(STEPS))
    bad = v.model_copy(deep=True)
    bad.plan_template.steps[0].metadata = {"note": CANARY}
    with pytest.raises(NotPublicError):
        require_public(bad)


def test_robot_steps_keep_their_numbers():
    step = JointMoveStep(id="r1", joint_targets={"shoulder": 0.5}, duration_s=2.0)
    v = public_view(_pathway([step]))
    assert v.plan_template.steps[0].joint_targets == {"shoulder": 0.5}
    assert v.plan_template.steps[0].duration_s == 2.0


@pytest.mark.parametrize(
    ("step", "source"),
    [
        (TaskStep(id="s1", prompt=CANARY), "hook-capture"),
        (AgenticStep(id="s1", prompt=CANARY, workspace="/w"), "hook-capture"),
        # The salvage exemption is gone: a plain field anyone can set.
        (AgenticStep(id="s1", prompt=CANARY, workspace="/w"), "distiller-salvage"),
        (ShellStep(id="s1", command="# only a comment"), "hook-capture"),
    ],
)
def test_a_step_with_free_text_or_no_program_is_refused(step, source):
    assert public_view(_pathway([step], source=source)) is None
