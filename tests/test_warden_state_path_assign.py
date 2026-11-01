"""A PATH assignment that names a folder under the data dir is judged as
any other mention of the data dir: there is no PATH exception (board,
14 Nov, after the security reviews of e64e08e0 and 2bb0b412). Once a value is
cut from what the rule reads, the line can still learn it without naming
it (env, /proc/self/environ, printenv with a built name, eval, export -p,
declare -n) and write there. The toolchain lives outside the data dir
instead. The Go twin is clients/go/internal/warden/statepath_test.go.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.warden_state_rule import warden_state_hit


@pytest.fixture
def data(tmp_path: Path, monkeypatch) -> Path:
    home = tmp_path / "home"
    d = tmp_path / "data"
    (d / "warden").mkdir(parents=True)
    (home / "w").mkdir(parents=True)
    monkeypatch.setenv("HOME", str(home))
    monkeypatch.setenv("XDG_DATA_HOME", str(tmp_path / "xdg"))
    return d


def hit(data: Path, line: str) -> str | None:
    payload = {"cwd": str(data.parent / "home" / "w")}
    return warden_state_hit(payload, {"step_type": "shell", "command": line}, root=data / "warden")


def test_a_path_assignment_naming_the_data_dir_is_judged_like_any_mention(data):
    z, w = f"{data}/zig-0.16.0", f"{data}/warden"
    for line in (
        f"PATH={z}:$PATH zig build",
        f"export PATH={z}:$PATH && zig build",
        f"cd /w && PATH={z}:$PATH go build ./...",
        f"PATH={w}; echo x > $PATH/f",
        f"export PATH={w}:$PATH && cp a ${{PATH%%:*}}/b",
        f"PATH={w}; cd $PATH && echo x > f",
        f"PATH={data}/x tee $PATH/f",
        # The security review of 2bb0b412: the value is learned without the word.
        f"PATH={w} env | grep -o '/[^:]*' | head -1 | xargs -I{{}} cp a {{}}/b",
        f"PATH={w} cat /proc/self/environ | tr '\\0' '\\n' | cut -d= -f2 | head -1 | xargs -I{{}} cp a {{}}/b",
        f"export PATH={w}; v=PA; printenv ${{v}}TH | xargs -I{{}} cp a {{}}/b",
        f'PATH={w}; v=PA; eval "cp a \\${{${{v}}TH}}/b"',
        f"export PATH={w}; export -p | grep -o '{data}[^\"]*' | xargs -I{{}} cp a {{}}/b",
        f'PATH={w}; declare -n r=PA""TH; cp a "$r/b"',
        # And through the zig folder: {}/../warden.
        f"PATH={z} env | grep -o '/[^:]*' | head -1 | xargs -I{{}} cp a {{}}/../warden/b",
    ):
        assert hit(data, line) is not None, line


def test_a_path_outside_the_data_dir_is_not_a_mention(data, tmp_path):
    tool = tmp_path / "cache" / "toolchain" / "zig-0.16.0"
    assert hit(data, f"PATH={tool}:$PATH zig build") is None
    assert hit(data, f"export PATH={tool}:$PATH && zig build") is None
