"""The sandbox in front of the fence: bubblewrap's arguments, from the same
rule list (board-approved plan, 14 Nov 2026).

``fence.sandbox`` is pure, like ``fence.plan``: it turns a plan into the
arguments bwrap takes before the command. Only the paths the plan grants
exist inside; a ``rw`` rule is a read-write bind, every other rule a
read-only one (Landlock inside still gives each its exact mode). /proc and
/dev are the sandbox's own, so no rule under them is bound.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "clients"))

from fence_cases import base  # noqa: E402

from opendaisugi.fence import (  # noqa: E402
    coppice_hidden,
    plan,
    sandbox,
    sandbox_read_only,
    sandbox_rules,
)

HEAD = [
    "--unshare-user",
    "--unshare-pid",
    "--unshare-ipc",
    "--unshare-uts",
    "--unshare-cgroup-try",
    "--disable-userns",
    "--die-with-parent",
    "--cap-drop",
    "ALL",
    "--proc",
    "/proc",
    "--dev",
    "/dev",
    "--tmpfs",
    "/tmp",
]


def _binds(args: list[str]) -> list[tuple[str, str]]:
    out = []
    i = len(HEAD)
    while i < len(args):
        if args[i] in ("--bind-try", "--ro-bind-try"):
            assert args[i + 1] == args[i + 2]
            out.append((args[i], args[i + 1]))
            i += 3
        else:
            i += 2
    return out


def test_the_default_claude_sandbox():
    inp = base()
    args = sandbox(plan(inp), inp)
    assert args[: len(HEAD)] == HEAD
    assert args[-2:] == ["--chdir", "/home/user/proj"]
    binds = _binds(args)
    rw = {p for f, p in binds if f == "--bind-try"}
    ro = {p for f, p in binds if f == "--ro-bind-try"}
    assert "/home/user/proj" in rw and "/home/user/.claude/.credentials.json" in rw
    assert "/home/user/.local/share/opendaisugi/fence-tmp/4242" in rw
    assert {
        "/usr",
        "/etc",
        "/home/user/.claude/settings.json",
        "/home/user/.opendaisugi/warden",
    } <= ro
    # The sandbox's own /proc and /dev: nothing under them is bound.
    assert not [
        p for _, p in binds if p == "/proc" or p.startswith(("/proc/", "/dev/")) or p == "/dev"
    ]
    # Nothing else of HOME is there: no ssh, no hermes, no other worktree.
    for p in rw | ro:
        assert not p.startswith(
            ("/home/user/.ssh", "/home/user/.hermes", "/home/user/.config/coppice")
        )


def test_a_parent_is_bound_before_its_child():
    inp = base(allow=["/srv/m/data", "/srv/m/data/out:rw"])
    paths = [p for _, p in _binds(sandbox(plan(inp), inp))]
    assert paths.index("/srv/m/data") < paths.index("/srv/m/data/out")
    depths = [p.count("/") for p in paths]
    assert depths == sorted(depths)


def test_a_refused_plan_has_no_sandbox():
    inp = base(workspace="/home/user/.ssh")
    p = plan(inp)
    assert p["refusals"]
    assert sandbox(p, inp) == []


# Claude Code's session sockets: a pane that reached one could prompt the
# steward's session (security O40 class). The sandbox never binds a path in
# them, and hides them under an empty tmpfs when a wider bind covers them.
def _hidden(args: list[str]) -> list[str]:
    return [args[i + 1] for i in range(len(args) - 1) if args[i] == "--tmpfs"]


def test_a_session_socket_folder_is_never_bound():
    inp = base(allow=["/tmp/cc-socks:rw", "/tmp/cc-socks/x.sock"], sockets=["/tmp/cc-socks/y.sock"])
    args = sandbox(plan(inp), inp)
    assert not [
        p for _, p in _binds(args) if p == "/tmp/cc-socks" or p.startswith("/tmp/cc-socks/")
    ]


def test_a_wider_bind_gets_the_session_sockets_hidden():
    inp = base(allow=["/tmp:rw"])
    args = sandbox(plan(inp), inp)
    assert ("--bind-try", "/tmp") in _binds(args)
    hidden = _hidden(args)
    assert "/tmp/cc-socks" in hidden
    # Hidden after the bind that covers it, so the tmpfs lies on top.
    assert args.index("/tmp/cc-socks") > args.index("/tmp", len(HEAD))


def test_the_runtime_dirs_session_sockets_are_hidden_too():
    inp = base(env={"XDG_RUNTIME_DIR": "/run/user/1000"}, allow=["/run/user/1000:rw"])
    args = sandbox(plan(inp), inp)
    assert "/run/user/1000/cc-socks" in _hidden(args)
    inp = base(env={"XDG_RUNTIME_DIR": "/run/user/1000"})
    assert "/run/user/1000/cc-socks" not in _hidden(sandbox(plan(inp), inp))


# The sandbox trial of 15 Nov 2026 (pane w1:p281).
COPPICE = "/home/user/.opendaisugi/coppice"


def test_trial_the_socket_grant_binds_the_socket_file_alone():
    # Only the socket file is bound, read-only, so it exists inside; the
    # coppice dir and its secret dirs are not bound at all.
    inp = base(sockets=[COPPICE + "/server.sock"], env={"COPPICE_DATA_DIR": COPPICE})
    args = sandbox(plan(inp), inp)
    assert ("--ro-bind-try", COPPICE + "/server.sock") in _binds(args)
    assert [q for _, q in _binds(args) if q.startswith(COPPICE)] == [COPPICE + "/server.sock"]
    assert not [d for d in _hidden(args) if d.startswith(COPPICE)]


def test_trial_a_connect_only_rule_over_the_coppice_dir_hides_its_secret_dirs():
    # A connect-only rule over a coppice dir is bound read-only: its secret
    # dirs go under an empty tmpfs.
    inp = base(env={"COPPICE_DATA_DIR": COPPICE})
    rules = [{"path": COPPICE, "mode": "unix"}]
    hidden = coppice_hidden(rules, inp)
    for sub in ("web", "voice", "chat", "journal"):
        assert COPPICE + "/" + sub in hidden, sub
    # web hides web/ca and web/tls with it.
    assert COPPICE + "/web/ca" not in hidden and COPPICE + "/web/tls" not in hidden
    # A rule that reads the whole coppice dir hides nothing: Landlock reads it too.
    assert coppice_hidden([{"path": COPPICE, "mode": "ro"}], inp) == []


def test_trial_a_coppice_secret_dir_the_operator_names_is_bound_alone():
    inp = base(sockets=[COPPICE + "/server.sock"], allow=[COPPICE + "/web/ca"])
    args = sandbox(plan(inp), inp)
    assert ("--ro-bind-try", COPPICE + "/web/ca") in _binds(args)
    assert COPPICE + "/web" not in [q for _, q in _binds(args)]
    inp = base(env={"COPPICE_DATA_DIR": COPPICE}, sockets=[COPPICE + "/s"], allow=[COPPICE])
    assert not [d for d in _hidden(sandbox(plan(inp), inp)) if d.startswith(COPPICE)]


def test_trial_each_sandbox_has_its_own_empty_session_env():
    env_dir = "/home/user/.claude/session-env"
    inp = base(harness="claude")
    p = plan(inp)
    args = sandbox(p, inp)
    i = args.index(env_dir)
    assert args[i - 3 : i] == ["--perms", "0700", "--tmpfs"]
    assert env_dir not in [q for _, q in _binds(args)]
    # The fence inside the sandbox gets the rw rule; it lands on the tmpfs.
    assert sandbox_rules(p) == p["rules"] + [{"path": env_dir, "mode": "rw"}]
    # Even under an --allow of all of ~/.claude, the sandbox's own is on top.
    inp = base(harness="claude", allow=["~/.claude:rw"])
    args = sandbox(plan(inp), inp)
    assert args.index(env_dir) > args.index("/home/user/.claude")
    assert sandbox_rules(plan(base(harness="codex"))) == plan(base(harness="codex"))["rules"]


# The workspace's own harness config folders (security review, 19 Nov 2026):
# a whole-tree rewrite in the read-write workspace (git checkout, tar, rsync)
# could bring in a .claude/settings.local.json that turns the hooks off for
# the next session there. The sandbox binds each one read-only, last, on top
# of every bind that would make it writable.
def test_the_workspace_config_folders_are_read_only():
    inp = base()
    args = sandbox(plan(inp), inp)
    tail = [
        "--ro-bind",
        "/home/user/proj/.claude",
        "/home/user/proj/.claude",
        "--ro-bind",
        "/home/user/proj/.codex",
        "/home/user/proj/.codex",
        "--ro-bind",
        "/home/user/proj/.agents",
        "/home/user/proj/.agents",
        "--ro-bind",
        "/home/user/proj/.agent",
        "/home/user/proj/.agent",
        "--ro-bind",
        "/home/user/proj/.gemini",
        "/home/user/proj/.gemini",
        "--chdir",
        "/home/user/proj",
    ]
    assert args[-len(tail) :] == tail
    assert sandbox_read_only(plan(inp)["rules"], inp) == [
        "/home/user/proj/.claude",
        "/home/user/proj/.codex",
        "/home/user/proj/.agents",
        "/home/user/proj/.agent",
        "/home/user/proj/.gemini",
    ]


def test_an_allow_inside_the_config_folder_does_not_make_it_writable():
    d = "/home/user/proj/.claude"
    inp = base(allow=[d + ":rw", d + "/sub:rw"])
    args = sandbox(plan(inp), inp)
    # The read-only bind is the last mount at that path or under it.
    last = max(i for i, a in enumerate(args) if a == d or a.startswith(d + "/"))
    assert args[last - 2 : last + 1] == ["--ro-bind", d, d]


def test_a_workspace_that_is_not_writable_binds_no_config_folder():
    # Only a read-write bind needs the read-only one on top.
    inp = base()
    assert sandbox_read_only([{"path": "/home/user/proj", "mode": "ro"}], inp) == []
    assert sandbox_read_only([{"path": "/home/user/proj/.claude/x", "mode": "rw"}], inp) == []
