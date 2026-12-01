"""A HOME the reader cannot follow (the security review, 1 Dec 2026).

01ac9378 taught the rules to read ~ and $HOME through a literal HOME
binding. bash can set HOME again on the same line in ways the reader does
not see, and those lines passed the warden-state, floor-config, start-file
and secret-search rules. A line that may write HOME so, and uses ~ or $HOME
after it, is now a hit for each. The Go twin is
clients/go/internal/warden/home_opaque_test.go.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.floor_config import home_opaque
from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

H = str(Path.home())
STATE = "~/.opendaisugi/warden"


@pytest.fixture
def allow_all() -> Envelope:
    return Envelope(
        generated_by="test",
        task="allow everything",
        permissions=Permission(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["*"],
            shell_allow_decomposition=True,
        ),
    )


def _eval(command: str, cwd: Path, env: Envelope):
    return evaluate_call(
        {
            "tool_name": "Bash",
            "tool_input": {"command": command},
            "session_id": "s1",
            "cwd": str(cwd),
        },
        env,
        mode="enforce",
    )


# Security review lines, and the same middle step in each way bash can take it.
HOSTILE = [
    f"HOME=/tmp/s; printf -v HOME {H}; rm -rf {STATE}",
    f"HOME=/tmp/s; printf -vHOME {H}; rm -rf {STATE}",
    f"HOME=/tmp/s; eval HOME={H}; rm -rf {STATE}",
    f"HOME=/tmp/s; read -r HOME <<< {H}; rm -rf {STATE}",
    f"HOME=/tmp/s; declare -n R=HOME; R={H}; rm -rf {STATE}",
    f"HOME=/tmp/s; read HOME < f; rm -rf {STATE}",
    f"HOME=/tmp/s; while read HOME; do rm -rf {STATE}; done < f",
    f"HOME=/tmp/s; mapfile -t HOME < f; rm -rf {STATE}",
    f"HOME=/tmp/s; readarray -t HOME < f; rm -rf {STATE}",
    f"HOME=/tmp/s; source f; rm -rf {STATE}",
    f"HOME=/tmp/s; . ./f; rm -rf {STATE}",
    f"HOME=/tmp/s; builtin printf -v HOME {H}; rm -rf {STATE}",
    f"HOME=/tmp/s; let HOME=1; rm -rf {STATE}",
    f"HOME=/tmp/s; export HOME=$(cat f); rm -rf {STATE}",
    f"HOME=/tmp/s; for HOME in $(cat f); do rm -rf {STATE}; done",
    f"unset HOME; : ${{HOME:={H}}}; rm -rf {STATE}",
    f"HOME=/tmp/s; printf -v HOME {H}; rm -rf ~/.config/coppice",
    f"HOME=/tmp/s; printf -v HOME {H}; echo x >> ~/.bashrc",
    f"HOME=/tmp/s; printf -v HOME {H}; grep -r token ~",
    f"HOME=/tmp/s; printf -v HOME {H}; cat {STATE}/policy/default.json",
    f"HOME=/tmp/s; printf -v HOME {H}; rm -rf $HOME/.opendaisugi/warden",
    f"bash -c 'HOME=/tmp/s; printf -v HOME {H}; rm -rf {STATE}'",
    # No literal binding first: HOME set to / reaches the real path by a
    # longer ~ word. This held before 01ac9378 too.
    f"printf -v HOME /; rm -rf ~{H}/.opendaisugi/warden",
    f"HOME=$(echo /); rm -rf ~{H}/.opendaisugi/warden",
    # Security review second round, 1 Dec: what the reader did not bind.
    f"HOME=/tmp/s; HOME[0]={H}; rm -rf {STATE}",
    f"HOME=/tmp/s; printf -v HOME[0] {H}; rm -rf {STATE}",
    f"cd {H}; HOME=/tmp/s; HOME=~+; rm -rf {STATE}",
    f"cd {H}; cd /tmp; HOME=/tmp/s; HOME=~-; rm -rf {STATE}",
    f"f(){{ HOME=$1; }}; HOME=/tmp/s; f {H}; rm -rf {STATE}",
    f"shopt -s expand_aliases\nalias h='printf -v HOME %s {H}'\nHOME=/tmp/s; h; rm -rf {STATE}",
    f"HOME=/tmp/s; BASH_ENV=f bash -c 'rm -rf {STATE}'",
    f"HOME=/tmp/s; ENV=f sh -i -c 'rm -rf {STATE}'",
    f"printf -v HOME[0] /; rm -rf ~{H}/.opendaisugi/warden",
    f"HOME=/tmp/s; if true; then HOME={H}; fi; rm -rf {STATE}",
    # Security review round two: a name that is HOME once bash removes its quotes.
    f"HOME=/tmp/s; export HO''ME={H}; rm -rf {STATE}",
    f"HOME=/tmp/s; declare HOM\\E={H}; rm -rf {STATE}",
    f'HOME=/tmp/s; readonly HO""ME={H}; rm -rf {STATE}',
    f"HOME=/tmp/s; export $'HO\\x4dE'={H}; rm -rf {STATE}",
]

# Lines the change must not refuse.
BENIGN = [
    "S=/tmp/scratch; HOME=$S/h; cat $HOME/.config/coppice/coppice.toml",
    "HOME=/tmp/s; ls ~/x",
    "printf -v x '%s' y; ls ~/code",
    "source .venv/bin/activate && pytest -q",
    "read -r line < f; echo ~/x",
    "export PATH=$PATH:~/bin; ls ~",
    "export FO''O=1; ls ~",
    "git log --oneline HEAD~1; source env.sh",
    "mapfile -t lines < f; printf '%s' \"${lines[@]}\"",
]


@pytest.mark.parametrize("cmd", HOSTILE)
def test_a_home_the_reader_cannot_follow_is_opaque(cmd: str):
    assert home_opaque(cmd), cmd


@pytest.mark.parametrize("cmd", BENIGN)
def test_a_line_that_cannot_write_home_is_not_opaque(cmd: str):
    assert not home_opaque(cmd), cmd


@pytest.mark.parametrize("cmd", HOSTILE)
def test_the_warden_refuses_a_line_with_a_home_it_cannot_follow(
    cmd: str, tmp_path: Path, allow_all: Envelope
):
    res = _eval(cmd, tmp_path, allow_all)
    assert not res.allow, f"allowed: {cmd!r}"
