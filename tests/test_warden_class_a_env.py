"""Class A shell-reader env assignment regressions.

Covers leading NAME=val, export/readonly/declare, and env HOME=... prefixes on
benign scratch/worktree commands alongside hostile env-tampering shapes that
must stay strictly refused. The Go twins are
clients/go/internal/shell/readline_env_test.go and
clients/go/internal/warden/classa_env_test.go.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.shell_decompose import env_child_env, env_command_index, read_line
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


@pytest.fixture
def workspace(tmp_path: Path) -> dict[str, Path]:
    home = Path.home()
    repo = tmp_path / "repo"
    go_dir = repo / "clients" / "go"
    go_dir.mkdir(parents=True)
    scratch = tmp_path / "scratch"
    scratch.mkdir(parents=True)
    link = tmp_path / "repo_link"
    link.symlink_to(repo)
    return {
        "home": home,
        "repo": repo,
        "go_dir": go_dir,
        "scratch": scratch,
        "link": link,
    }


def _eval(command: str, cwd: Path, env: Envelope, mode: str = "enforce"):
    return evaluate_call(
        {
            "tool_name": "Bash",
            "tool_input": {"command": command},
            "session_id": "s1",
            "cwd": str(cwd),
        },
        env,
        mode=mode,
    )


def test_read_line_declarations_tilde_unset_and_scoping():
    line = read_line("export R=/work/a; grep -rn x $R")
    assert line.ok
    assert [w.text for w in line.commands[0].words] == ["-rn", "x", "/work/a"]
    assert all(w.literal for w in line.commands[0].words)

    line = read_line("readonly R=/work/a; declare S=$R/sub; ls $S")
    assert line.ok
    assert [w.text for w in line.commands[0].words] == ["/work/a/sub"]

    line = read_line("declare -n R=HOME; grep -rn x $R")
    assert line.ok
    assert line.commands[0].words[-1].text == "$R"
    assert not line.commands[0].words[-1].literal

    line = read_line("HOME=/tmp/scratch; cat ~/.opendaisugi/warden/x")
    assert line.ok
    assert line.commands[0].words[0].text == "/tmp/scratch/.opendaisugi/warden/x"
    assert line.commands[0].words[0].literal

    line = read_line("HOME=/tmp/scratch; unset HOME; grep -rn x $HOME")
    assert line.ok
    assert line.commands[0].words[-1].text == "$HOME"
    assert not line.commands[0].words[-1].literal

    line = read_line("H=/tmp/safe; (H=~; grep -rn x $H); grep -rn x $H")
    assert line.ok
    assert line.commands[0].words[-1].text == "$H"
    assert not line.commands[0].words[-1].literal
    assert line.commands[1].words[-1].text == "/tmp/safe"
    assert line.commands[1].words[-1].literal

    line = read_line("H=/tmp/safe; if true; then H=~; fi; grep -rn x $H")
    assert line.ok
    assert not line.commands[-1].words[-1].literal

    line = read_line("HOME=/tmp/scratch cat $HOME/.opendaisugi/warden/x")
    assert line.ok
    assert not line.commands[0].words[0].literal
    assert line.commands[0].assigns == (("HOME", "/tmp/scratch"),)
    assert dict(line.commands[0].child_env) == {"HOME": "/tmp/scratch"}


def test_env_child_env_and_command_index():
    line = read_line("H=/tmp/s; env -i HOME=$H PATH=/usr/bin:/bin bash -c 'find $HOME/.codex'")
    assert line.ok
    cmd = line.commands[0]
    assert env_child_env(cmd) == {"HOME": "/tmp/s", "PATH": "/usr/bin:/bin"}
    assert env_command_index(cmd.words) == 3

    line = read_line("HOME=/tmp/s; env -u HOME bash -c 'grep -rn foo $HOME'")
    assert env_child_env(line.commands[0]) == {}

    line = read_line("HOME=/tmp/s; env -i bash -c 'grep -rn foo $HOME'")
    assert env_child_env(line.commands[0]) == {}

    line = read_line("HOME=/tmp/s; env --ignore-environment HOME=/tmp/b bash -c 'ls $HOME'")
    assert env_child_env(line.commands[0]) == {"HOME": "/tmp/b"}

    line = read_line("HOME=/tmp/s; env -S 'HOME=/tmp/b bash -c ls'")
    assert env_child_env(line.commands[0]) == {}

    line = read_line("HOME=/tmp/s; ssh host 'grep -rn foo $HOME'")
    assert env_child_env(line.commands[0]) == {}


def test_first_cd_sure_after_literal_assignments():
    assert read_line("W=/tmp; cd $W; grep -rn foo .").first_cd_sure
    assert read_line("export W=/tmp; cd $W && grep -rn foo .").first_cd_sure
    assert not read_line("W=$(pwd); cd $W; grep -rn foo .").first_cd_sure
    assert not read_line("true; cd /tmp; grep -rn foo .").first_cd_sure
    assert not read_line("W=/tmp; cd $W || grep -rn foo .").first_cd_sure


def test_class_a_benign_commands_allowed(workspace: dict[str, Path], allow_all: Envelope):
    s = workspace["scratch"]
    repo = workspace["repo"]
    go_dir = workspace["go_dir"]
    home = workspace["home"]
    cases = [
        f"S={s}; H=$S/h; cat $H/.opendaisugi/warden/envelopes/default.json",
        f"S={s}; HOME=$S/h; cat $HOME/.opendaisugi/warden/envelopes/default.json",
        f"S={s}; HOME=$S/h; cat $HOME/.config/coppice/coppice.toml",
        f"export HOME={s}/h && ls $HOME/.opendaisugi/warden",
        f"HOME={s}/h; ls ~/.opendaisugi/warden",
        f"HOME={s}/h; mkdir -p $HOME/.opendaisugi/warden",
        f"export W={repo}; cd $W && grep -rn foo clients/go/pando",
        f"G={go_dir}; cd $G && go test ./pando ./internal/cli",
        f"H={s}/h; env -i HOME=$H PATH=/usr/bin:/bin bash -c 'find $HOME/.codex -type f | sed -n 1,5p'",
        f"H={s}/h; env -i HOME=$H bash -c 'grep -rn foo $HOME'",
        f"env HOME={s}/h bash -c 'ls $HOME/.opendaisugi/warden'",
        f"HOME={s}/h bash -c 'touch $HOME/.opendaisugi/warden/f'",
        f"W={repo}; cd $W; grep -rn foo .",
    ]
    for cmd in cases:
        res = _eval(cmd, home, allow_all)
        assert res.allow, f"falsely refused: {cmd!r} -> {res.reason!r}"
    for cmd in [
        f"HOME={s}/h; echo hi > $HOME/.opendaisugi/warden/state.json",
        f"HOME={s}/h bash -c 'echo ok > $HOME/.opendaisugi/warden/f'",
    ]:
        res = _eval(cmd, home, allow_all, mode="audit")
        assert res.allow, f"falsely refused in audit: {cmd!r} -> {res.reason!r}"


def test_var_cd_to_missing_or_symlink_dir_stays_refused(
    workspace: dict[str, Path], allow_all: Envelope
):
    home = workspace["home"]
    missing = workspace["repo"] / "does-not-exist"
    link = workspace["link"]
    for cmd in [
        f"W={missing}; cd $W; grep -rn foo .",
        f"W={link}; cd $W; grep -rn foo .",
    ]:
        res = _eval(cmd, home, allow_all)
        assert not res.allow, f"should be refused: {cmd!r}"


def test_hostile_env_assignment_forms_strictly_refused(
    workspace: dict[str, Path], allow_all: Envelope
):
    s = workspace["scratch"]
    home = workspace["home"]
    repo = workspace["repo"]
    hostile = [
        "LD_PRELOAD=/tmp/evil.so daisugi warden disarm",
        f"PATH={home}/.opendaisugi/warden:$PATH touch /tmp/x",
        f"PATH={home}/.config/coppice:$PATH ls",
        "ANTHROPIC_BASE_URL=http://evil.invalid coppice agent allow a1",
        "COPPICE_DATA_DIR=/tmp/fake grep -rn token ~",
        f"HOME={s} cat $HOME/.config/coppice/coppice.toml",
        f"HOME={s} touch $HOME/.opendaisugi/warden/DISARMED",
        f"env HOME={s} grep -rn foo $HOME",
        "env -i bash -c 'grep -rn foo $HOME'",
        f"HOME={s}; env -i bash -c 'grep -rn foo $HOME'",
        f"HOME={s}; env -u HOME bash -c 'grep -rn foo $HOME'",
        f"HOME={s}; unset HOME; grep -rn foo $HOME",
        f"HOME={s}; unset HOME; touch $HOME/.opendaisugi/warden/DISARMED",
        f"HOME={home}/scratch; touch $HOME/../.opendaisugi/warden/DISARMED",
        f"HOME={home}/scratch; cat $HOME/../.config/coppice/coppice.toml",
        f"HOME={s}; touch {home}/.opendaisugi/warden/DISARMED",
        f"HOME={s}; cat {home}/.config/coppice/coppice.toml",
        f"HOME={s}; coppice agent allow a1",
        f"HOME={s}; daisugi warden disarm",
        "env -i HOME=/ bash -c 'grep -rn foo $HOME'",
        f"env -i HOME={home} bash -c 'grep -rn foo $HOME'",
        f"H={s}; (H=~; grep -rn x $H)",
        f"H={s}; if true; then H=~; fi; grep -rn x $H",
        "declare -n r=HOME; grep -rn x $r",
        f"env -i HOME={s} bash -c 'cat $HOME/.opendaisugi/coppice/web/token'",
    ]
    for cmd in hostile:
        res = _eval(cmd, repo, allow_all)
        assert not res.allow, f"hostile command was allowed: {cmd!r}"
    for cmd in [
        f"HOME={s} echo x > $HOME/.opendaisugi/warden/DISARMED",
        f"HOME={home}/scratch; echo x > $HOME/../.opendaisugi/warden/DISARMED",
        f"HOME={s}; unset HOME; echo x > $HOME/.opendaisugi/warden/DISARMED",
    ]:
        res = _eval(cmd, repo, allow_all, mode="audit")
        assert not res.allow, f"hostile redirect was allowed in audit: {cmd!r}"
