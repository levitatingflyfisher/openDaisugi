"""docs/reference/binaries.md (linked from AGENTS.md) says which commands each binary carries. The dispatch lists in
the Go and Rust sources are the truth; this test fails when the table drifts."""

import re
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]
TABLE = REPO / "docs" / "reference" / "binaries.md"
OLD_VERB = "gate"  # names-ok: the old verb that refuses
RETIRED = {"help", OLD_VERB}  # the help verb, and the old name
# Commands only the Go binary carries, each by a ruling. allotment: the GPU
# lease ledger is Go only (ADR-0031, owner ruling 2026-11-06). The Python
# oracle has no such command either, so the Rust binary agrees with it.
# job: the job unit is in the Python oracle and the Go binary; Rust is frozen
# and lists it as a known limitation (clients/rust/README.md).
# steward: the pure steward is Go only by the openDaisugi lead's ruling of 18 Nov 2026
# (Python and Rust ports wait until the design proves itself).
# calls and improve: they read the call record that only the Go allotment
# doors write (ADR-0036).
# dag: the unified Action-DAG compiler CLI (ADR-0039) is in the Python oracle
# and the Go binary; Rust is frozen and carries the library module only.
GO_ONLY = {"allotment", "calls", "dag", "improve", "job", "persona", "steward"}


def go_commands() -> set[str]:
    src = (REPO / "clients/go/internal/cli/cli.go").read_text()
    start = src.index("\tswitch args[0] {")
    end = src.index("\n\t}\n", start)
    # A case may name several commands: case "willow", "room":
    found: set[str] = set()
    for names in re.findall(
        r'^\s*case ("[a-z][a-z-]*"(?:, "[a-z][a-z-]*")*):', src[start:end], re.M
    ):
        found |= set(re.findall(r'"([a-z][a-z-]*)"', names))
    return found - RETIRED


def rust_commands() -> set[str]:
    src = (REPO / "clients/rust/src/cli/mod.rs").read_text()
    # An arm may name several commands: "willow" | "room" => return self.room_cmd(..)
    found: set[str] = set()
    for names in re.findall(
        r'^\s*("[a-z][a-z-]*"(?: \| "[a-z][a-z-]*")*) => return self\.', src, re.M
    ):
        found |= set(re.findall(r'"([a-z][a-z-]*)"', names))
    return found - RETIRED


def row(prefix: str) -> set[str]:
    text = TABLE.read_text()
    line = next(ln for ln in text.splitlines() if ln.startswith(prefix))
    return set(re.findall(r"`([a-z][a-z-]*)`", line.split("|")[3])) - {"daisugi", "warden audit"}


def test_the_go_row_matches_the_dispatch_list():
    row_cmds = row("| `daisugi` (Go) |")
    # The row also names verbs inside commands (`dashboard`, `pathways`); those are
    # top-level commands too, so equality holds when no other word is quoted.
    assert go_commands() <= row_cmds
    assert row_cmds - go_commands() <= {"audit", "replay", "import"}, row_cmds - go_commands()


def test_the_rust_row_matches_the_dispatch_list():
    row_cmds = row("| `daisugi` (Rust) |")
    assert rust_commands() <= row_cmds
    assert row_cmds - rust_commands() <= {"audit"}, row_cmds - rust_commands()


def test_both_binaries_dispatch_the_same_commands():
    assert go_commands() - GO_ONLY == rust_commands()
    # A name in GO_ONLY that the Go binary does not dispatch is stale.
    assert GO_ONLY <= go_commands()
    # The Rust row must not claim a Go-only command.
    assert not GO_ONLY & row("| `daisugi` (Rust) |")


def test_the_table_no_longer_says_only_python_has_them():
    assert "Only the Python package has" not in " ".join(TABLE.read_text().split())


def test_agents_md_links_the_table_and_stays_small():
    agents = (REPO / "AGENTS.md").read_text()
    assert "docs/reference/binaries.md" in agents
    # Loaded into every agent session in the repo: 8 KiB at most.
    assert len(agents.encode()) <= 8192
