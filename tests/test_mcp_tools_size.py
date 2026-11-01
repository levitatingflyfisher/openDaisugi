"""The tools/list byte budget.

Every session that loads the MCP tool schemas pays for these bytes, on
every turn. The server keeps all twelve tools; their descriptions and
schemas stay small enough that the whole tools/list result fits in 6 KiB.
The Go port carries the same result (tools_gen.go) and the same check
(clients/go/internal/mcpwire/size_test.go).
"""

from __future__ import annotations

import asyncio
import json

import pytest

pytest.importorskip("mcp")

from mcp import types  # noqa: E402

from opendaisugi import Daisugi  # noqa: E402
from opendaisugi.mcp_server import build_server  # noqa: E402

TOOLS_LIST_BUDGET_BYTES = 6144

TOOLS = [
    "envelope_for",
    "find_pathway",
    "recall",
    "recall_answer",
    "verify_plan",
    "verify_completed_step",
    "list_pathways",
    "pathway_stats",
    "run_plan",
    "receipts_for_run",
    "recent_runs",
    "spawn",
]


def _listed(tmp_path, *, lean: bool = False) -> str:
    """The tools/list result as the server writes it (gen_tools.py's form)."""
    server = build_server(Daisugi(data_dir=tmp_path, cache=False), lean=lean)
    tools = asyncio.run(server.list_tools())
    return types.ListToolsResult(tools=tools).model_dump_json(by_alias=True, exclude_none=True)


def test_tools_list_fits_the_byte_budget(tmp_path):
    size = len(_listed(tmp_path).encode())
    assert size <= TOOLS_LIST_BUDGET_BYTES, (
        f"tools/list is {size} bytes, budget {TOOLS_LIST_BUDGET_BYTES}"
    )


def test_every_tool_is_kept_with_a_description(tmp_path):
    tools = json.loads(_listed(tmp_path))["tools"]
    assert [t["name"] for t in tools] == TOOLS
    for t in tools:
        assert t["description"].strip(), t["name"]
        assert t["inputSchema"]["type"] == "object", t["name"]
        assert t["outputSchema"]["type"] == "object", t["name"]


def test_mcp_lean_mode_shrinks_tools_list_and_preserves_all_tools(tmp_path, monkeypatch):
    monkeypatch.delenv("DAISUGI_MCP_LEAN", raising=False)
    std = _listed(tmp_path, lean=False)
    lean = _listed(tmp_path, lean=True)
    assert len(lean.encode()) < len(std.encode())
    tools = json.loads(lean)["tools"]
    assert [t["name"] for t in tools] == TOOLS
    for t in tools:
        assert t["description"].strip(), t["name"]
        assert t["inputSchema"]["type"] == "object", t["name"]
        assert t["outputSchema"]["type"] == "object", t["name"]
    monkeypatch.setenv("DAISUGI_MCP_LEAN", "1")
    env_lean = _listed(tmp_path, lean=False)
    assert env_lean == lean
