"""The pathway compare reads opendaisugi_version as a shape, whatever the build's
version is, quoted or not."""

from __future__ import annotations

import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "clients"))

from pathway_cases import norm_version  # noqa: E402


@pytest.mark.parametrize(
    "line",
    [
        "  opendaisugi_version: 0.9.0\n",
        "  opendaisugi_version: 2990686a\n",
        # YAML quotes an all-digit short hash: CI on 29906868 wrote this.
        "  opendaisugi_version: '2990686'\n",
    ],
)
def test_a_yaml_version_reads_as_its_shape(line: str) -> None:
    assert norm_version(line) == "  opendaisugi_version: {VERSION}\n"


def test_a_json_version_keeps_its_double_quotes() -> None:
    assert (
        norm_version('{"opendaisugi_version": "2990686"}') == '{"opendaisugi_version": "{VERSION}"}'
    )
