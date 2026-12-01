"""The daisugi command table: every subcommand has a mark, and the two
copies are one.

The table (``install_assets/warden/daisugi-verbs.json``) says whether each
use of daisugi's own CLI reads or writes. This test walks the Python CLI
(the typer tree, hidden commands included) and fails on any command or
subcommand the table does not mark. The Go twin
(clients/go/internal/cli/verbtable_test.go) walks the Go CLI's dispatch
the same way. The Go warden embeds a copy, which must be byte-equal.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi import daisugi_verbs
from opendaisugi.daisugi_verbs import candidates, is_read

REPO = Path(__file__).resolve().parent.parent
GO_COPY = REPO / "clients/go/internal/warden/assets/daisugi-verbs.json"


def _python_paths() -> set[str]:
    from typer.main import get_command

    from opendaisugi.cli import app

    out: set[str] = set()
    for name, cmd in get_command(app).commands.items():
        out.add(name)
        for sub in getattr(cmd, "commands", {}) or {}:
            out.add(f"{name} {sub}")
    return out


def _table_paths() -> set[str]:
    out: set[str] = set()
    for name, e in daisugi_verbs.commands().items():
        out.add(name)
        for sub in e.get("subs", {}):
            out.add(f"{name} {sub}")
    return out


def test_every_python_subcommand_has_a_mark():
    missing = sorted(_python_paths() - _table_paths())
    assert not missing, f"mark these in daisugi-verbs.json: {missing}"


def test_every_entry_is_marked_read_or_write():
    keys = {"mark", "reads_with", "writes_with", "read_when_bare", "files"}
    for name, e in daisugi_verbs.commands().items():
        entries = e["subs"].items() if "subs" in e else [("", e)]
        assert "subs" in e or "mark" in e, name
        for sub, x in entries:
            assert x["mark"] in ("read", "write"), (name, sub)
            assert set(x) <= keys, (name, sub)


def test_the_go_copy_is_the_same_table():
    assert GO_COPY.read_bytes() == daisugi_verbs.SHIPPED.read_bytes()


@pytest.mark.parametrize(
    ("args", "read"),
    [
        ([], True),
        (["--version"], True),
        (["status"], True),
        (["frobnicate"], False),
        (["pando"], True),
        (["calls"], True),
        (["calls", "--since", "24h", "--json"], True),
        (["improve", "calls"], True),
        (["improve", "calls", "--no-replay", "--json"], True),
        (["improve", "calls", "--propose"], False),
        (["improve", "calls", "--since", "7d", "--propose"], False),
        (["improve", "list"], True),
        (["improve", "list", "--json"], True),
        (["improve", "apply", "0123456789abcdef"], False),
        (["improve", "revert", "0123456789abcdef"], False),
        (["pando", "--store", "work"], False),
        (["pando", "--store", "work", "log"], True),
        (["pando", "--store", "log", "tend"], False),
        (["pando", "tend", "--dry-run"], True),
        (["pando", "tend", "-q", "--dry-run"], False),
        (["pando", "tend", "--profile", "x", "--show-profile"], True),
        (["pando", "import", "--dry-run", "--propose", "f"], False),
        (["pando", "profile"], True),
        (["pando", "profile", "inkling"], False),
        (["pando", "move", "--chat", "agy:*", "--to", "bench", "--dry-run"], True),
        (["pando", "move", "--chat", "agy:*", "--to", "bench"], False),
        (["pando", "move", "--dry-run", "--chat", "agy:*", "--to", "bench"], True),
        (["rank", "pivot", "c1"], True),
        (["rank", "pivot", "c1", "--apply"], False),
        (["recipe", "apply", "w"], True),
        (["recipe", "apply", "w", "-y"], False),
        (["tree", "run", "--help"], True),
        (["tree", "run", "--parent", "--help"], False),
        (["warden", "disarm", "-h"], True),
        (["agent-profiles", "list"], True),
        (["agent-profiles", "bundle"], False),
        (["dag", "export-json", "d.json"], True),
        (["dag", "export-json", "d.json", "--out", "x.json"], False),
        (["dag", "export-json", "d.json", "--out=x.json"], False),
        (["willow", "status", "sprint-1"], True),
        (["willow", "view", "sprint-1"], True),
        (["willow", "show", "sprint-1", "abcd1234"], True),
        (["willow", "invite", "sprint-1"], True),
        (["willow", "log", "sprint-1"], True),
        (["willow", "post", "sprint-1", "hi"], False),
        (["willow", "join", "willow://git/sprint-1?target=repo"], False),
        (["willow", "sync", "sprint-1"], False),
    ],
)
def test_a_use_is_read_as_the_table_says(args, read):
    assert is_read(args) is read


def test_a_trial_report_inside_a_data_home_is_a_write():
    args = ["pando", "tend", "--profile", "p", "--trial", "2", "--report"]
    assert is_read(args + ["/out/r.json"], ["/h/.opendaisugi"], "/w")
    assert not is_read(args + ["/h/.opendaisugi/r.json"], ["/h/.opendaisugi"], "/w")
    assert not is_read(args + ["r.json"], ["/w"], "/w")
    assert not is_read(args + ["/d/r.json", "--data-dir", "/d"], [], "/w")
    # With no data homes known, a file option counts as a write.
    assert not is_read(args + ["/out/r.json"])


def test_every_word_that_names_a_subcommand_is_a_candidate():
    assert candidates(["pando", "--store", "log", "tend"]) == [("pando", "log"), ("pando", "tend")]
    assert candidates(["--root", "/g", "warden", "register"]) == [("warden", "register")]
