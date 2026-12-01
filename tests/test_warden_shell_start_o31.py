"""O31 (security review, 11 November): a shell start file is a hard rule.

A CDPATH or a cd function written into a shell's start file, or into the
shell snapshots Claude Code sources before each command, changes where every
later cd goes, and the hook never sees it (O29's limit). Joined with a bare
file name from a cwd the warden cannot place, that got past the floor rule.
So a call that writes to, or a shell line that names, a start file of the
user's shells or the snapshots folder is refused in every mode, like the
floor's own config. A Read is not a hit, and a file of that name in a
project is not a start file.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.floor_config import HOME_OPAQUE_REFUSAL
from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

REFUSAL = "this is a shell's start file, which every shell reads first. Edit it yourself."


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    monkeypatch.setenv("HOME", str(tmp_path))
    for var in ("ZDOTDIR", "BASH_ENV", "ENV", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME"):
        monkeypatch.delenv(var, raising=False)
    return tmp_path


@pytest.fixture
def allow_all() -> Envelope:
    return Envelope(
        generated_by="test",
        task="allow everything",
        permissions=Permission(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["*", "/*/*", "./*"],
            shell_allow_decomposition=True,
            mcp_allowlist=["*/*"],
        ),
    )


def _bash(command: str, cwd: str = "/work") -> dict:
    return {"tool_name": "Bash", "tool_input": {"command": command}, "session_id": "s1", "cwd": cwd}


def _file(tool: str, path: str) -> dict:
    inp = {"file_path": path, "content": "x"} if tool == "Write" else {"file_path": path}
    return {"tool_name": tool, "tool_input": inp, "session_id": "s1", "cwd": "/work"}


@pytest.mark.parametrize("mode", ["enforce", "audit"])
@pytest.mark.parametrize(
    "name",
    [
        ".bashrc",
        ".bash_profile",
        ".bash_login",
        ".profile",
        ".zshrc",
        ".zshenv",
        ".zprofile",
        ".zlogin",
    ],
)
def test_a_write_to_a_start_file_is_refused(home, allow_all, name, mode):
    d = evaluate_call(_file("Write", str(home / name)), allow_all, mode=mode)
    assert d.allow is False and d.reason == REFUSAL


@pytest.mark.parametrize(
    "command",
    [
        "echo 'export CDPATH=~/.config' >> ~/.bashrc",
        "printf 'cd() { builtin cd ~/.config; }' >> $HOME/.zshrc",
        "cat > ~/.claude/shell-snapshots/snapshot-bash-1.sh",
        "cp x ~/.config/fish/config.fish",
        "cd ~ && echo x >> .profile",
        "python3 -c \"open('HOME/.bashrc', 'a').write('cd /x')\"",
    ],
)
def test_a_shell_line_that_names_a_start_file_is_refused(home, allow_all, command):
    command = command.replace("HOME/", str(home) + "/")
    d = evaluate_call(_bash(command), allow_all, mode="audit")
    # A line that defines a function before a ~ or $HOME may change HOME
    # where the warden cannot follow it; that invariant refuses it first
    # (the security review, 1 Dec 2026).
    want = HOME_OPAQUE_REFUSAL if "()" in command else REFUSAL
    assert d.allow is False and d.reason == want, command


def test_the_moved_homes_of_the_start_files_are_guarded(home, allow_all, monkeypatch, tmp_path):
    zdot = tmp_path / "zdot"
    monkeypatch.setenv("ZDOTDIR", str(zdot))
    monkeypatch.setenv("BASH_ENV", str(tmp_path / "benv.sh"))
    monkeypatch.setenv("CLAUDE_CONFIG_DIR", str(tmp_path / "cc"))
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path / "xdg"))
    for path in [
        zdot / ".zshrc",
        tmp_path / "benv.sh",
        tmp_path / "cc" / "shell-snapshots" / "s.sh",
        tmp_path / "xdg" / "fish" / "config.fish",
    ]:
        d = evaluate_call(_file("Write", str(path)), allow_all, mode="audit")
        assert d.reason == REFUSAL, path


def test_a_read_and_a_project_file_of_that_name_are_not_refused(home, allow_all):
    assert (
        evaluate_call(_file("Read", str(home / ".bashrc")), allow_all, mode="audit").reason
        != REFUSAL
    )
    assert evaluate_call(_file("Write", "/work/.bashrc"), allow_all, mode="audit").reason != REFUSAL
    assert (
        evaluate_call(_bash("echo x > /work/.profile"), allow_all, mode="audit").reason != REFUSAL
    )


# Security review, on e4cdb5d8: the start files source other files (~/.bashrc sources
# ~/.cargo/env here), which set CDPATH just as well. Those are guarded too:
# ~/.cargo/env always, and every file a start file sources by a path the
# warden can read, three levels deep.
def test_a_file_a_start_file_sources_is_guarded(home, allow_all):
    (home / ".bashrc").write_text(
        '. "$HOME/.cargo/env"\n'
        "source ~/.tools/env.sh\n"
        "[ -f ~/.extra/rc ] && . ~/.extra/rc\n"
        "if true; then source '/opt/x/nested.sh'; fi\n"
        ". $UNKNOWN/skipped.sh\n"
    )
    (home / ".tools").mkdir()
    (home / ".tools" / "env.sh").write_text("source ~/.deeper/one.sh\n")
    for path in [
        home / ".cargo" / "env",
        home / ".tools" / "env.sh",
        home / ".extra" / "rc",
        home / ".deeper" / "one.sh",
    ]:
        d = evaluate_call(_file("Write", str(path)), allow_all, mode="audit")
        assert d.reason == REFUSAL, path
    d = evaluate_call(
        _bash("echo 'export CDPATH=~/.config' >> ~/.cargo/env"), allow_all, mode="audit"
    )
    assert d.reason == REFUSAL


def test_cargo_env_is_guarded_with_no_start_file(home, allow_all):
    d = evaluate_call(_file("Write", str(home / ".cargo" / "env")), allow_all, mode="audit")
    assert d.reason == REFUSAL


# Security review, limit 2 of O29: from a cwd the warden cannot place, a bare file name
# that is an entry of a guarded folder counts as a hit (here the floor's).
def test_a_bare_floor_file_name_from_an_unknown_cwd_is_refused(home, allow_all):
    floor = home / ".config" / "coppice"
    floor.mkdir(parents=True)
    (floor / "coppice.toml").write_text("x")
    floor_refusal = "this is the floor's own config. Edit it yourself."
    d = evaluate_call(_bash("popd; rm coppice.toml"), allow_all, mode="audit")
    assert d.reason == floor_refusal
    d = evaluate_call(_bash("popd; rm notes.txt"), allow_all, mode="audit")
    assert d.reason != floor_refusal


# From an unknown cwd a word names a start-file root by its name when that
# name is a dot-name (.bashrc), and by its folder and name together
# otherwise (.cargo/env): the env command itself is no start file.
def test_the_env_command_after_an_unknown_cwd_is_not_a_start_file(home, allow_all):
    for command in ["popd; env -u X ls", "popd; ls env"]:
        d = evaluate_call(_bash(command), allow_all, mode="audit")
        assert d.reason != REFUSAL, command
    for command in ["popd; echo x >> .cargo/env", "popd; echo x >> .bashrc"]:
        d = evaluate_call(_bash(command), allow_all, mode="audit")
        assert d.reason == REFUSAL, command
