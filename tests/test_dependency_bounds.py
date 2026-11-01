"""The declared dependency ranges admit only versions the code runs on.

A fresh `uv tool install .` or `pip install .` resolves the newest version
each range allows, not the version in uv.lock. typer 0.29 dropped the
`click_type` keyword of typer.Option, which cli.py uses for `--mode`; with
`typer>=0.12,<1` a clean install crashed at import with a TypeError before
any command ran.
"""

from __future__ import annotations

import tomllib
from pathlib import Path

from packaging.requirements import Requirement

ROOT = Path(__file__).resolve().parent.parent


def _requirement(name: str) -> Requirement:
    data = tomllib.loads((ROOT / "pyproject.toml").read_text())
    for line in data["project"]["dependencies"]:
        req = Requirement(line)
        if req.name == name:
            return req
    raise AssertionError(f"{name} is not a dependency")


def test_typer_range_stops_before_click_type_was_removed() -> None:
    spec = _requirement("typer").specifier
    assert spec.contains("0.27.2")
    assert not spec.contains("0.29.0"), "typer 0.29 has no click_type: daisugi cannot start"


def test_python_range_stops_where_the_compiled_dependencies_have_wheels() -> None:
    """uv picks the newest Python the range allows. On a clean machine with
    no C++ compiler, Python 3.15 made `uv tool install .` build google-re2
    from source (it has wheels up to cp314) and fail."""
    from packaging.specifiers import SpecifierSet

    data = tomllib.loads((ROOT / "pyproject.toml").read_text())
    spec = SpecifierSet(data["project"]["requires-python"])
    assert spec.contains("3.12") and spec.contains("3.14.2")
    assert not spec.contains("3.15.0")
