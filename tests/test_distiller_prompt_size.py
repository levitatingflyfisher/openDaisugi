"""The tend's model call fits a 4,096-token local model.

The clean-home run on qwen3:4b-instruct failed with "request (12342 tokens)
exceeds the available context size (4096 tokens)": the call asked for a whole
ActionPlan, so the plan schema rode in every prompt. The model now writes
only the task description; the template is the representative plan
(ADR-0008: parameters come from the cluster diff, never from the model).
"""

from __future__ import annotations

import asyncio

from opendaisugi import distiller
from opendaisugi.llm_client import with_schema
from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep


class _Client:
    def __init__(self):
        self.calls = []
        self.chat = self
        self.completions = self

    async def create(self, *, model, response_model, messages, max_retries):
        self.calls.append((response_model, with_schema(messages, response_model)))
        return response_model(task_description="list the files in a folder")


def _plan() -> ActionPlan:
    return ActionPlan(
        source="hook-capture",
        task="captured session s0",
        steps=[
            ShellStep(id="s0", command="ls"),
            ShellStep(id="s1", command="pwd", depends_on=["s0"]),
        ],
    )


def test_the_request_fits_a_4096_token_model_and_the_template_is_the_plan(monkeypatch):
    client = _Client()
    monkeypatch.setattr(distiller, "get_model_client", lambda model: client)
    env = Envelope(
        generated_by="t",
        task="t",
        permissions=Permission(shell=True, shell_allowlist=["ls", "pwd"]),
    )
    plan = _plan()
    out = asyncio.run(
        distiller._generalize_template(
            plan=plan, envelope=env, pitfalls=["[dag] a pitfall"], model="ollama/q"
        )
    )
    assert out.task_description == "list the files in a folder"
    assert out.plan_template is plan
    response_model, messages = client.calls[0]
    assert response_model is distiller.GeneralizedDescription
    chars = sum(len(m["content"]) for m in messages)
    # About four characters to a token: under 2,000 tokens leaves the
    # model room to answer within 4,096.
    assert chars < 8000, chars


def test_the_step_lines_are_type_and_main_field():
    assert distiller._plan_brief(_plan()) == "- shell: ls\n- shell: pwd"
