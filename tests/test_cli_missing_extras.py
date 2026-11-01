"""A bare install (no extras) gets one line naming the extra, not a traceback.

`daisugi install` registers `daisugi mcp serve` with the harness, and the
router guide starts `daisugi router serve`. In a bare `uv tool install .`
both crashed with ModuleNotFoundError: the mcp import sat behind a lazy
import the guard did not cover, and the router had no guard at all.
"""

from __future__ import annotations

import sys

from typer.testing import CliRunner

from opendaisugi.cli import app

runner = CliRunner()


def test_mcp_serve_names_the_extra_when_mcp_is_missing(monkeypatch, tmp_path):
    monkeypatch.setitem(sys.modules, "mcp", None)
    res = runner.invoke(app, ["mcp", "serve", "--data-dir", str(tmp_path)])
    assert res.exit_code == 1
    assert "[mcp]" in res.stderr
    assert "Traceback" not in res.output
    assert res.exception is None or isinstance(res.exception, SystemExit)


def test_router_serve_names_the_extra_when_httpx_is_missing(monkeypatch, tmp_path):
    monkeypatch.setitem(sys.modules, "httpx", None)
    monkeypatch.delitem(sys.modules, "opendaisugi.router_asgi", raising=False)
    res = runner.invoke(app, ["router", "serve", "--data-dir", str(tmp_path), "--port", "1"])
    assert res.exit_code == 1
    assert "[router]" in res.stderr
    assert res.exception is None or isinstance(res.exception, SystemExit)
