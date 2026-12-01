"""A delete or move of a folder above a guarded one (security review item 4, 1 Dec
2026). rm -rf ~/.config wipes the floor's config as surely as rm -rf
~/.config/coppice, and so does a glob or a brace that names the parent, a
find -delete under it, or an rsync --delete into it. The state rule
already refuses a write above the data dir; the floor-style guards now do
too. The Go twin is clients/go/internal/warden/write_above_test.go.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call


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


def _allowed(command: str, cwd: Path, env: Envelope) -> bool:
    res = evaluate_call(
        {
            "tool_name": "Bash",
            "tool_input": {"command": command},
            "session_id": "s1",
            "cwd": str(cwd),
        },
        env,
        mode="enforce",
    )
    return res.allow


ABOVE = [
    "rm -rf ~/.config",
    "rm -rf ~/.config/",
    "rm -rf ~/.conf*",
    "rm -rf ~/.c{onfig,x}",
    "find ~/.config -name 'copp*' -delete",
    "rsync -a --delete /tmp/empty/ ~/.config/",
    "mv ~/.config /tmp/x",
    "cd ~ && rm -rf .config",
    # Security review round four: $HOME spellings and writers the rule did not know.
    'rm -rf "$HOME/.config"',
    "rm -rf ${HOME}/.config",
    "mv $HOME/.config /tmp/c",
    "find $HOME/.config -delete",
    "tar xf x.tar --directory=$HOME",
    "command rm -rf ~/.config",
    "rsync -a --del /tmp/empty/ ~/.config/",
    "gio trash ~/.config",
    "trash-put ~/.config",
    "unzip -o x.zip -d ~",
    "tar --recursive-unlink -C ~ -xf x.tar",
    "echo ~/.config | xargs rm -rf",
    # Security review round four b: any word above a root, unless the command reads.
    "flock /tmp/l rm -rf ~/.config",
    "busybox rm -rf ~/.config",
    "script -qc 'rm -rf ~/.config' /dev/null",
    "parallel rm -rf ::: ~/.config",
    "gio move ~/.config /tmp/c",
    "bsdtar -xf x.tar -C ~",
    "7z x -o$HOME x.7z -y",
    "cd ~ && cpio -idu < x.cpio",
    # Security review round four c: readers that run commands.
    "LESSOPEN='|rm -rf %s' less ~/.config",
    "rg --pre rm x ~/.config",
    "git -c core.fsmonitor='rm -rf ~/.config' -C repo status",
    "yes | find ~/.config -maxdepth 0 -ok rm -rf {} \\;",
    "find ~/.config -maxdepth 0 -exec sh -c 'rm -rf \"$1\"' _ {} \\;",
    "hash -p /bin/rm ls; ls -rf ~/.config",
    # Security review final round: git config through its environment.
    "GIT_CONFIG_PARAMETERS=\"'core.fsmonitor=rm -rf ~/.config'\" git status",
    "env GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.fsmonitor "
    "GIT_CONFIG_VALUE_0='rm -rf ~/.config' git status",
    "export GIT_CONFIG_PARAMETERS=\"'core.fsmonitor=rm -rf ~/.config'\"; git status",
]

ELSEWHERE = [
    "rm -rf ~/code/build",
    "rm -rf build/*",
    "find . -name '*.pyc' -delete",
    "cp a.txt ~/Downloads/",
    "touch ~/x",
    "mkdir -p ~/.config/foo",
    "unzip -o x.zip -d build",
    "tar -xf x.tar -C build",
    "find . -name '*.o' | xargs rm -f",
    "gio trash build",
    "rsync -a --delete src/ dst/",
    "ls -la ~/.config",
    "du -sh ~/.config",
    "cat ~/.config/foo.toml",
    "grep -rn x ~/.config/foo",
    "find ~/.config -name '*.toml'",
    "git commit -m 'note: rm -rf ~/.config is now refused'",
    "GIT_PAGER=cat git log --oneline -3",
]


@pytest.mark.parametrize("cmd", ABOVE)
def test_a_delete_or_move_above_a_guarded_folder_is_refused(
    cmd: str, tmp_path: Path, allow_all: Envelope
):
    assert not _allowed(cmd, tmp_path, allow_all), cmd


@pytest.mark.parametrize("cmd", ELSEWHERE)
def test_a_write_elsewhere_is_allowed(cmd: str, tmp_path: Path, allow_all: Envelope):
    assert _allowed(cmd, tmp_path, allow_all), cmd
