"""Golden cases for the public view of a pathway, from the Python oracle.

    uv run --no-sync python clients/pathway_public_cases.py

Each case is a pathway (its model_dump), the HOME it is viewed under, and
what opendaisugi.pathway_public.public_view answers: the view's model_dump,
or null when it refuses. The Go client must answer the same
(clients/go/internal/pathways/public_test.go reads this file).
"""

from __future__ import annotations

import hashlib
import json
import sys
from pathlib import Path
from typing import Any

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "src"))

from opendaisugi.pathway import CompiledPathway  # noqa: E402
from opendaisugi.pathway_public import public_view  # noqa: E402

OUT = HERE / "fixtures" / "pathway_public"
HOME = "/home/user"  # the synthetic home the fixture leak rule allows
CANARY = "zebra-quokka-7731"


def pathway(steps: list[dict[str, Any]], **kw: Any) -> dict[str, Any]:
    env = {
        "id": "env_00000001",
        "generated_by": f"distilled {CANARY}",
        "task": CANARY,
        "summary": CANARY,
        "cache_key": CANARY,
        "permissions": {
            "shell": True,
            "shell_allowlist": ["git", HOME + "/bin/tool"],
            "file_read": [HOME + "/code/**", "/srv/**"],
            "file_write": [HOME + "/code/out/*"],
            "network": True,
            "network_hosts": ["example.com"],
            "mcp_allowlist": ["pando/recall"],
            "mcp_rules": [
                {
                    "tool": "pando/recall",
                    "args": [{"op": "equals", "path": "query", "value": CANARY}],
                }
            ],
        },
        "invariants": [{"type": "no_side_effects", "description": CANARY}],
        "postconditions": [{"type": "file_exists", "path": HOME + "/x", "description": CANARY}],
    }
    body = {
        "id": "pw_1",
        "task_description": CANARY,
        "task_embedding": [0.5, 0.25],
        "embedding_model": "lexical-hash-v1",
        "embedding_model_version": "3",
        "envelope": env,
        "plan_template": {
            "id": "plan_00000001",
            "source": "hook-capture",
            "task": CANARY,
            "steps": steps,
        },
        "source_trace_ids": ["2026-11-14-abcd1234", f"bad {CANARY}"],
        "distilled_at": 1000.0,
        "hit_count": 3,
        "structure_signature": f"shell {CANARY}",
        "parameters": [
            {
                "name": "p",
                "step_index": 0,
                "step_id": "s1",
                "field": "command",
                "head": "git",
                "observed": [CANARY],
            }
        ],
    }
    body.update(kw)
    return body


SHELL = {
    "id": "s1",
    "type": "shell",
    "command": f"GIT_X=1 git commit -m '{CANARY}'",
    "metadata": {"n": CANARY},
}
CASES: list[tuple[str, dict[str, Any]]] = [
    (
        "every kind of step",
        pathway(
            [
                SHELL,
                {
                    "id": "s2",
                    "type": "file_read",
                    "path": HOME + "/code/proj/notes.txt",
                    "depends_on": ["s1"],
                },
                {"id": "s3", "type": "file_write", "path": "/srv/out/x.txt", "content": CANARY},
                {
                    "id": "s4",
                    "type": "network",
                    "url": f"https://user:pw@Example.COM:8443/s?q={CANARY}",
                    "headers": {"X": CANARY},
                },
                {"id": "s5", "type": "network", "url": f"{CANARY} budget"},
                {
                    "id": "s6",
                    "type": "mcp",
                    "server": "pando",
                    "tool": "recall",
                    "arguments": {"query": CANARY},
                },
                {"id": "s7", "type": "shell", "command": HOME + "/bin/tool " + CANARY},
                {"id": "s8", "type": "file_read", "path": HOME + "/code/proj/"},
                {"id": "s9", "type": "file_read", "path": "notes.txt"},
            ]
        ),
    ),
    (
        "robot steps keep their numbers",
        pathway(
            [
                {
                    "id": "r1",
                    "type": "joint_move",
                    "joint_targets": {"shoulder": 0.5},
                    "duration_s": 2.0,
                },
                {"id": "r2", "type": "gripper", "action": "close"},
                {"id": "r3", "type": "sim_reset", "seed": 7},
            ]
        ),
    ),
    ("a task step is refused", pathway([{"id": "s1", "type": "task", "prompt": CANARY}])),
    (
        "a salvaged agentic step is refused",
        pathway(
            [{"id": "s1", "type": "agentic", "prompt": CANARY, "workspace": "/w"}],
            plan_template={
                "id": "plan_00000001",
                "source": "distiller-salvage",
                "task": CANARY,
                "steps": [{"id": "s1", "type": "agentic", "prompt": CANARY, "workspace": "/w"}],
            },
        ),
    ),
    (
        "a shell line with no program is refused",
        pathway([{"id": "s1", "type": "shell", "command": "# a note"}]),
    ),
    ("an id that is not a plain id is refused", pathway([dict(SHELL, id=f"s {CANARY}")])),
    (
        "an mcp server that is not a plain name is refused",
        pathway([{"id": "s1", "type": "mcp", "server": f"x {CANARY}", "tool": "t"}]),
    ),
    ("a pathway id that is not a plain id is refused", pathway([SHELL], id=f"pw {CANARY}")),
    (
        "an embedding model name with text is cleared",
        pathway([SHELL], embedding_model=f"m {CANARY}"),
    ),
    ("no steps", pathway([])),
    # A bool, not text: the view keeps the fenced-origin mark (security condition 3).
    ("the fenced-origin mark is kept", pathway([SHELL], fenced_only=True)),
    ("an explicit false mark is not dumped", pathway([SHELL], fenced_only=False)),
]


def render() -> tuple[str, int]:
    # The view takes its home as a parameter, so a case is the same on every
    # machine: the synthetic HOME, never the password database's.
    rows = []
    for name, body in CASES:
        p = CompiledPathway.model_validate(body)
        v = public_view(p, home=HOME)
        case = {
            "name": name,
            "home": HOME,
            "input": p.model_dump(mode="json"),
            "view": v.model_dump(mode="json") if v is not None else None,
        }
        canon = json.dumps(case, sort_keys=True, separators=(",", ":"))
        rows.append({"id": hashlib.sha256(canon.encode()).hexdigest()[:16], **case})
    rows.sort(key=lambda r: r["id"])
    return "".join(json.dumps(r, sort_keys=True) + "\n" for r in rows), len(rows)


def main() -> int:
    OUT.mkdir(parents=True, exist_ok=True)
    body, n = render()
    (OUT / "cases.jsonl").write_text(body, encoding="utf-8")
    print(f"wrote {n} cases to {OUT}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
