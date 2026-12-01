"""The civic-watchdog example envelope keeps its own promise.

It says nothing goes out without the owner's eyes, and its shell rule refuses
mailers and raw HTTP tools by name. An interpreter on the shell allowlist with
network on would send anything past that rule (the 7 Dec security review, low 6).
"""

from __future__ import annotations

import pathlib

import yaml

ENVELOPE = (
    pathlib.Path(__file__).resolve().parents[1]
    / "examples"
    / "civic-watchdog"
    / "warden-civic-envelope.yaml"
)
INTERPRETERS = {"python", "python3", "node", "perl", "ruby", "bash", "sh", "zsh", "deno", "bun"}


def test_no_interpreter_on_the_shell_allowlist_while_network_is_on() -> None:
    perms = yaml.safe_load(ENVELOPE.read_text(encoding="utf-8"))["permissions"]
    if not (perms.get("shell") and perms.get("network")):
        return
    found = INTERPRETERS & {str(c) for c in perms.get("shell_allowlist") or []}
    assert not found, f"interpreters on the shell allowlist: {sorted(found)}"
