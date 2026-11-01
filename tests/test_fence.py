"""The fence's rule list: properties of the oracle and its golden file."""

from __future__ import annotations

import hashlib
import json
import sys
from pathlib import Path

import pytest

from opendaisugi import fence
from opendaisugi.fence import SECRETS, covers, glob_prefix, plan

CLIENTS = Path(__file__).resolve().parent.parent / "clients"
sys.path.insert(0, str(CLIENTS))

import fence_cases  # noqa: E402

HOME = "/home/user"


def inp(**kw):
    return fence_cases.base(**kw)


def modes(out):
    return {r["path"]: r["mode"] for r in out["rules"]}


def reach(out, path, write=False):
    """Would the rule list let the agent read (or write) path?"""
    for r in out["rules"]:
        if not covers(r["path"], path):
            continue
        if write and r["mode"] in ("rw", "rw+unix"):
            return True
        if not write and r["mode"] != "unix":
            return True
    return False


def envelope_notes(out):
    """The notes on envelope globs (a claude plan also notes its private dir)."""
    return [n for n in out["notes"] if n.startswith("envelope ")]


def connect(out, path):
    """Would the rule list let the agent connect to the socket at path?"""
    return any(
        covers(r["path"], path) and r["mode"] in ("unix", "sock", "rw+unix") for r in out["rules"]
    )


def test_default_plan_shuts_every_secret_and_the_rest_of_home():
    out = plan(inp())
    assert out["refusals"] == []
    for s in SECRETS:
        assert not reach(out, f"{HOME}/{s}/key"), s
    assert not reach(out, HOME + "/Documents/a.txt")
    assert not reach(out, HOME + "/.bashrc")
    assert reach(out, HOME + "/proj/a.txt", write=True)
    assert reach(out, "/usr/bin/env")
    assert not reach(out, "/usr/bin/env", write=True)


def test_warden_state_is_never_writable_and_its_warden_dir_is_readable():
    out = plan(inp())
    assert reach(out, HOME + "/.opendaisugi/warden/envelopes/default.json")
    assert not reach(out, HOME + "/.opendaisugi/warden/DISARMED", write=True)
    assert not reach(out, HOME + "/.opendaisugi/journal")


def test_fn_v4_nothing_under_the_warden_state_is_writable_and_warden_sock_connects():
    out = plan(inp(warden_root="/srv/warden"))
    g = HOME + "/.opendaisugi"
    for sub in (
        "warden/audit/s.jsonl",
        "warden/asks/a.json",
        "warden/checkpoint-state/x",
        "warden/answers/a.json",
        "sessions/s.jsonl",
        "warden/DISARMED",
    ):
        assert not reach(out, f"{g}/{sub}", write=True), sub
    assert not reach(out, "/srv/warden/asks/a.json", write=True)
    assert connect(out, g + "/warden/warden.sock")
    assert connect(out, "/srv/warden/warden.sock")
    assert not connect(out, HOME + "/proj/agent.sock")


def test_a_workspace_above_a_secret_is_refused_with_the_way_out():
    out = plan(inp(workspace=HOME))
    assert len(out["refusals"]) == 1
    assert "--no-fence" in out["refusals"][0]


def test_fn_v3_a_secret_as_workspace_temp_dir_or_harness_path_is_refused():
    for kw in (
        {"workspace": HOME + "/.ssh"},
        {"workspace": HOME + "/.ssh/sub"},
        {"workspace": HOME + "/.local/share/keyrings"},
        {"tmpdir": HOME + "/.ssh"},
        {"workdirs": [HOME + "/.aws"]},
        {"real": {HOME + "/.config/claude": HOME + "/.ssh"}},
        {"workspace": HOME + "/.config/coppice"},
    ):
        out = plan(inp(**kw))
        assert out["refusals"], kw
        assert not reach(out, HOME + "/.ssh/id_ed25519"), kw


def test_fn_v3_an_envelope_prefix_inside_a_secret_is_dropped():
    out = plan(inp(envelope={"file_read": ["~/.ssh/**"], "file_write": ["~/.aws/x/*"]}))
    assert not reach(out, HOME + "/.ssh/id_ed25519")
    assert not reach(out, HOME + "/.aws/x/c")
    assert len(envelope_notes(out)) == 2


def test_fn_v8_a_harness_path_or_prefix_that_links_to_a_secret_is_caught():
    out = plan(inp(real={HOME + "/.cache/claude": HOME + "/.gnupg"}))
    assert out["refusals"]
    out = plan(
        inp(
            envelope={"file_read": ["/mnt/out/**"], "file_write": []},
            real={"/mnt/out": HOME + "/.ssh"},
        )
    )
    assert not reach(out, HOME + "/.ssh/k")


def test_fn_v11_browser_and_tool_token_stores_stay_shut():
    out = plan(inp(path_dirs=[HOME + "/.mozilla/bin", HOME + "/.ollama"]))
    for s in (
        ".mozilla",
        ".thunderbird",
        ".config/google-chrome",
        ".config/Code",
        ".config/git/credentials",
        ".pki",
        ".ollama",
        ".cache/huggingface/token",
        ".config/tailscale",
        ".age",
    ):
        assert s in SECRETS, s
        assert not reach(out, f"{HOME}/{s}/k"), s
    assert plan(inp(workspace=HOME + "/.config"))["refusals"]


def test_fn_v1_the_password_home_keeps_its_secrets_shut_when_home_moves():
    out = plan(inp(home="/elsewhere", workspace=HOME, other_homes=[HOME]))
    assert out["refusals"]
    out = plan(
        inp(
            home="/elsewhere",
            workspace="/elsewhere/w",
            other_homes=[HOME],
            allow=[HOME + "/.config"],
        )
    )
    assert out["refusals"]


def test_fn_v6_harness_config_stays_read_only():
    out = plan(inp(harness="claude"))
    for p in (
        ".claude/settings.json",
        ".claude/hooks/h.sh",
        ".claude/skills/s/SKILL.md",
        ".claude/agents/a.md",
        ".claude/plugins/p",
        ".claude/CLAUDE.md",
    ):
        assert reach(out, f"{HOME}/{p}"), p
        assert not reach(out, f"{HOME}/{p}", write=True), p
    for p in (
        ".claude/projects/" + fence.claude_project_name(fence_cases.WS) + "/x.jsonl",
        ".claude/.credentials.json",
    ):
        assert reach(out, f"{HOME}/{p}", write=True), p
    # N-2: ~/.claude.json holds mcpServers and per-project settings that a
    # later unfenced claude runs: read only, unless --allow opens it.
    assert reach(out, HOME + "/.claude.json")
    assert not reach(out, HOME + "/.claude.json", write=True)
    out = plan(inp(harness="claude", allow=["~/.claude.json:rw"]))
    assert out["refusals"] == []
    assert reach(out, HOME + "/.claude.json", write=True)
    out = plan(inp(harness="codex"))
    assert not reach(out, HOME + "/.codex/config.toml", write=True)
    assert not reach(out, HOME + "/.codex/hooks.json", write=True)
    assert reach(out, HOME + "/.codex/sessions/s", write=True)
    out = plan(inp(harness="pi"))
    assert not reach(out, HOME + "/.pi/agent/extensions/e.ts", write=True)
    assert reach(out, HOME + "/.pi/agent/sessions/s", write=True)
    out = plan(inp(harness="sprig"))
    assert not reach(out, HOME + "/.local/share/sprig/config", write=True)
    # N-2: OpenCode's config (plugins, MCP servers, the warden plugin), its
    # downloaded binaries and its plugin packages run later outside any
    # fence: read only. Its sessions, logs and state stay writable.
    out = plan(inp(harness="opencode"))
    for p in (
        ".config/opencode/opencode.json",
        ".config/opencode/plugins/daisugi-warden.ts",
        ".local/share/opencode/bin/lsp",
        ".cache/opencode/node_modules/x/index.js",
    ):
        assert reach(out, f"{HOME}/{p}"), p
        assert not reach(out, f"{HOME}/{p}", write=True), p
    for p in (
        ".local/share/opencode/storage/s.json",
        ".local/share/opencode/log/l",
        ".local/share/opencode/project/x",
        ".local/share/opencode/auth.json",
        ".local/state/opencode/kv.json",
    ):
        assert reach(out, f"{HOME}/{p}", write=True), p


def test_fn_v9_tmp_is_not_granted_and_the_private_temp_dir_is():
    out = plan(inp(tmpdir=""))
    assert not reach(out, "/tmp/claude-1000/x")
    own = HOME + "/.local/share/opendaisugi/fence-tmp/4242"
    out = plan(inp(tmpdir=own))
    assert out["refusals"] == []
    assert reach(out, own + "/f", write=True)
    assert not reach(out, "/tmp/x")
    pane = HOME + "/.local/share/coppice/fence-tmp/w1:p1"
    out = plan(inp(tmpdir=pane))
    assert out["refusals"] == [] and reach(out, pane + "/f", write=True)
    assert not reach(out, HOME + "/.local/share/coppice/token")
    deep = HOME + "/.local/share/coppice/fence-tmp/a/b"
    assert plan(inp(tmpdir=deep))["refusals"]
    assert reach(plan(inp(tmpdir="", allow=["/tmp:rw"])), "/tmp/x", write=True)


def test_fn_v2_only_the_coppice_socket_dir_and_warden_root_connect():
    out = plan(inp(sockets=["/mnt/c/run/server.sock"]))
    assert connect(out, "/mnt/c/run/server.sock")
    assert not reach(out, "/mnt/c/run/token")
    assert not connect(out, "/run/user/1000/bus")
    assert not connect(out, "/tmp/tmux-1000/default")
    for sock in ("/run/user/1000/bus", "/tmp/x.sock", HOME + "/s.sock", HOME + "/.ssh/cm-host"):
        out = plan(inp(sockets=[sock], env={"XDG_RUNTIME_DIR": "/run/user/1000"}))
        assert not connect(out, sock), sock
        assert out["notes"], sock
    out = plan(
        inp(
            sockets=["/run/user/1000/coppice/server.sock"],
            env={"XDG_RUNTIME_DIR": "/run/user/1000"},
        )
    )
    assert connect(out, "/run/user/1000/coppice/server.sock")
    assert not connect(out, "/run/user/1000/bus")


def test_the_coppice_socket_grant_is_the_socket_file_only():
    # The per-pane socket sits beside the pane's plan.json: the pane may
    # connect to the socket and reach nothing else in its folder.
    rt = "/run/user/1000"
    d = rt + "/coppice/p/0123456789ab"
    out = plan(inp(sockets=[d + "/agent.sock"], env={"XDG_RUNTIME_DIR": rt}))
    assert {"path": d + "/agent.sock", "mode": "unix"} in out["rules"]
    assert [r for r in out["rules"] if covers(r["path"], d)] == []
    assert [r["path"] for r in out["rules"] if covers(d, r["path"])] == [d + "/agent.sock"]
    assert connect(out, d + "/agent.sock")
    assert not connect(out, d + "/other.sock")
    assert not reach(out, d + "/plan.json")
    assert not reach(out, d + "/plan.json", write=True)
    # The resident service's socket is never granted.
    assert not connect(out, rt + "/opendaisugi/mcp.sock")


def test_a_secret_named_exactly_is_granted():
    out = plan(inp(allow=["~/.ssh"]))
    assert out["refusals"] == []
    assert modes(out)[HOME + "/.ssh"] == "ro"


def test_a_writable_grant_on_warden_state_is_refused_even_when_named():
    for spec in ("~/.opendaisugi/warden:rw", "~/.opendaisugi:rw", "~/.opendaisugi/warden/x:rw"):
        assert plan(inp(allow=[spec]))["refusals"], spec


def test_a_path_entry_above_or_inside_a_secret_is_dropped_not_refused():
    out = plan(inp(path_dirs=[HOME, HOME + "/.ssh/bin"]))
    assert out["refusals"] == []
    assert HOME not in modes(out)
    assert HOME + "/.ssh/bin" not in modes(out)


def test_envelope_globs_are_cut_to_their_literal_directory():
    assert glob_prefix("/mnt/ref/**", HOME, "/w") == "/mnt/ref"
    assert glob_prefix("out/*.txt", HOME, "/w") == "/w/out"
    assert glob_prefix("/etc/hosts", HOME, "/w") == "/etc/hosts"
    assert glob_prefix("**", HOME, "/w") == "/w"
    assert glob_prefix("/**", HOME, "/w") == "/"
    assert glob_prefix("../x/[ab]", HOME, "/w/p") == "/w/x"


def test_envelope_cannot_widen_past_home_or_into_warden_state():
    out = plan(
        inp(
            envelope={
                "file_read": ["/**", "~/**", "/home/user/.config/**"],
                "file_write": ["~/.opendaisugi/**"],
            }
        )
    )
    assert len(envelope_notes(out)) == 4
    assert not reach(out, HOME + "/Documents")
    assert not reach(out, HOME + "/.opendaisugi/warden/DISARMED", write=True)


def test_plan_is_pure_and_deterministic():
    a = inp(allow=["/b:rw", "/a"], path_dirs=["/usr/bin", "/usr/bin"])
    assert plan(a) == plan(json.loads(json.dumps(a)))


def test_golden_file_matches_the_oracle():
    body, n = fence_cases.render()
    on_disk = (CLIENTS / "fixtures" / "fence" / "cases.jsonl").read_text()
    assert on_disk == body
    manifest = json.loads((CLIENTS / "fixtures" / "fence" / "manifest.json").read_text())
    assert manifest == {"cases.jsonl": hashlib.sha256(body.encode()).hexdigest(), "n": n}


@pytest.mark.parametrize("name,case", fence_cases.CASES)
def test_every_case_is_stable(name, case):
    assert plan(case) == plan(json.loads(json.dumps(case)))


def test_r2_3_harness_data_that_steers_a_later_run_is_read_only():
    # OpenCode runs git on its snapshot repos later, outside any fence.
    out = plan(inp(harness="opencode"))
    assert reach(out, HOME + "/.local/share/opencode/snapshot/p/config")
    assert not reach(out, HOME + "/.local/share/opencode/snapshot/p/config", write=True)
    out = plan(inp(harness="opencode", allow=["~/.local/share/opencode/snapshot:rw"]))
    assert reach(out, HOME + "/.local/share/opencode/snapshot/p/config", write=True)
    # Claude's memory of another project is loaded by a later session there:
    # only this workspace's project dir is writable. Landlock cannot cut
    # memory/ out of that one dir, so it stays writable, like the
    # workspace's own CLAUDE.md (FN-R-31).
    own = HOME + "/.claude/projects/" + fence.claude_project_name(fence_cases.WS)
    out = plan(inp(harness="claude"))
    assert reach(out, own + "/s.jsonl", write=True)
    assert reach(out, own + "/s/subagents/a.jsonl", write=True)
    # Another project's transcripts and memory are not reachable at all:
    # ~/.claude is granted entry by entry, never whole (Pando fix 1).
    for p in ("-elsewhere/memory/MEMORY.md", "-elsewhere/s.jsonl"):
        assert not reach(out, HOME + "/.claude/projects/" + p), p
    assert not reach(out, HOME + "/.claude/projects")
    assert reach(out, HOME + "/.claude/settings.json")
    assert not reach(out, HOME + "/.claude/settings.json", write=True)
    assert not reach(out, HOME + "/.claude/todos/t.json")
    out = plan(inp(harness="claude", allow=["~/.claude/projects/-elsewhere/memory:rw"]))
    assert out["refusals"] == []
    assert reach(out, HOME + "/.claude/projects/-elsewhere/memory/MEMORY.md", write=True)


def test_r2_3_claude_project_name_is_claudes_own():
    assert fence.claude_project_name("/mnt/out/a_b/c.d") == "-mnt-out-a-b-c-d"
    # A name Claude would shorten, or a path with other than ASCII, cannot
    # be named: the whole projects dir stays writable, and a note says so.
    # Pando fix 2 (G7): granting all of projects/ would open every
    # project's chats, so the plan refuses unless --allow names it.
    for ws in ("/w/" + "x" * 200, "/w/caf\u00e9"):
        out = plan(inp(harness="claude", workspace=ws))
        assert not reach(out, HOME + "/.claude/projects/-elsewhere/memory/M.md"), ws
        assert any("cannot name" in r for r in out["refusals"]), ws
        out = plan(inp(harness="claude", workspace=ws, allow=["~/.claude/projects:rw"]))
        assert out["refusals"] == [] and reach(
            out, HOME + "/.claude/projects/x.jsonl", write=True
        ), ws


def test_pando_fix2_owner_data_in_dot_claude_stays_shut():
    out = plan(inp(harness="claude"))
    for p in (
        "history.jsonl",
        "backups/.claude.json.backup.1",
        "sessions/1.key",
        "file-history/s/a",
        "todos/t.json",
        "plans/p.md",
        "debug/d.txt",
        "shell-snapshots/s.sh",
        "session-env/e",
        "ide/1.lock",
    ):
        assert not reach(out, HOME + "/.claude/" + p), p
    # statsig is read only since security Low 4; credentials stay writable.
    assert reach(out, HOME + "/.claude/statsig/x")
    assert reach(out, HOME + "/.claude/.credentials.json", write=True)


def test_pando_fix2_a_linked_worktree_gets_its_git_dirs():
    ws = "/home/user/proj-worktrees/lead-t"
    gd, cd = "/home/user/proj/.git/worktrees/lead-t", "/home/user/proj/.git"
    out = plan(inp(workspace=ws, git_dirs=[gd, cd]))
    assert out["refusals"] == []
    assert reach(out, gd + "/index", write=True) and reach(out, cd + "/objects/ab/cd", write=True)
    out = plan(inp(git_dirs=[HOME + "/.ssh/x.git"]))
    assert any("the git dir" in r for r in out["refusals"])


# Plan task 5: the memory stores are shut like a secret, read and write.
def test_memory_stores_are_never_granted_by_the_envelope() -> None:
    from opendaisugi.fence import plan as _plan

    home = "/home/u"
    out = _plan(
        {
            "harness": "claude",
            "workspace": home + "/proj",
            "home": home,
            "env": {"XDG_DATA_HOME": home + "/.local/share"},
            "envelope": {
                "file_read": [
                    home + "/.opendaisugi/**",
                    home + "/.local/share/opendaisugi/pando/**",
                ],
                "file_write": [home + "/.opendaisugi/foreman/x"],
            },
        }
    )
    for r in out["rules"]:
        for d in (home + "/.opendaisugi", home + "/.local/share/opendaisugi"):
            for m in ("pando", "foreman"):
                store = d + "/" + m
                assert not (store == r["path"] or store.startswith(r["path"] + "/")), r
    assert len(envelope_notes(out)) == 3 and out["refusals"] == []


def test_a_workspace_in_the_pando_store_is_refused() -> None:
    from opendaisugi.fence import plan as _plan

    out = _plan({"workspace": "/home/u/.opendaisugi/pando/work", "home": "/home/u"})
    assert out["refusals"] and "pando" in out["refusals"][0]


# Review F3: the memory stores stay shut when the data dir, or a store, is a
# link. The caller resolves links and passes state_extra (the data dir as it
# resolves) and never_extra (the store as it resolves).
def _reaches(out: dict, path: str) -> bool:
    return any(r["path"] == path or path.startswith(r["path"] + "/") for r in out["rules"])


def test_memory_stays_shut_under_a_linked_data_dir() -> None:
    from opendaisugi.fence import plan as _plan

    home = "/home/u"
    out = _plan(
        {
            "harness": "claude",
            "workspace": home + "/proj",
            "home": home,
            "real": {
                home + "/.opendaisugi/pando": "/r/ods/pando",
                home + "/.opendaisugi": "/r/ods",
            },
            "state_extra": ["/r/ods"],
            "envelope": {
                "file_read": [home + "/.opendaisugi/pando/**", home + "/.opendaisugi/**", "/r/**"],
                "file_write": [],
            },
        }
    )
    assert not _reaches(out, "/r/ods/pando/x"), out["rules"]
    assert not _reaches(out, "/r/ods/foreman/x"), out["rules"]
    assert out["refusals"] == []


def test_memory_stays_shut_when_the_store_is_a_link() -> None:
    from opendaisugi.fence import plan as _plan

    home = "/home/u"
    out = _plan(
        {
            "harness": "claude",
            "workspace": home + "/proj",
            "home": home,
            "real": {home + "/.opendaisugi/pando": "/elsewhere/p"},
            "never_extra": ["/elsewhere/p"],
            "envelope": {
                "file_read": [home + "/.opendaisugi/pando/**", "/elsewhere/**"],
                "file_write": [],
            },
        }
    )
    assert not _reaches(out, "/elsewhere/p/x"), out["rules"]


def test_a_workspace_in_a_linked_store_is_refused() -> None:
    from opendaisugi.fence import plan as _plan

    out = _plan({"workspace": "/r/ods/pando/work", "home": "/home/u", "state_extra": ["/r/ods"]})
    assert out["refusals"] and "pando" in out["refusals"][0]


# The sandbox trial of 15 Nov 2026 (pane w1:p281). The coppice data dir's
# secret dirs (pane_rule._SECRET_DIRS) are shut like a secret in the rule
# list too, so no envelope prefix, work dir or --allow above one opens them.
COPPICE = HOME + "/.opendaisugi/coppice"
COPPICE_SECRET_DIRS = ("web", "web/ca", "web/tls", "voice", "chat", "journal")


def test_trial_coppice_secret_dirs_are_never_readable_under_landlock():
    # The pane's own case: its coppice socket in the coppice data dir. The
    # socket file takes the connect right only, and the dir gets no rule.
    out = plan(inp(sockets=[COPPICE + "/server.sock"], env={"COPPICE_DATA_DIR": COPPICE}))
    assert out["refusals"] == []
    assert modes(out)[COPPICE + "/server.sock"] == "unix"
    assert COPPICE not in modes(out)
    assert connect(out, COPPICE + "/server.sock")
    for sub in COPPICE_SECRET_DIRS:
        assert not reach(out, COPPICE + "/" + sub + "/x"), sub
    # The same without COPPICE_DATA_DIR (a fence run by hand): the data
    # dir's coppice dir is no secret, but its secret dirs are.
    out = plan(inp(envelope={"file_read": ["~/.opendaisugi/coppice/**", COPPICE + "/chat/*"]}))
    for sub in COPPICE_SECRET_DIRS:
        assert not reach(out, COPPICE + "/" + sub + "/x"), sub
    assert len([n for n in out["notes"] if "would reach a secret directory" in n]) == 2


def test_trial_an_allow_above_a_coppice_secret_dir_is_refused_and_one_naming_it_stands():
    out = plan(inp(allow=["~/.opendaisugi/coppice"]))
    assert any("would also open " + COPPICE + "/chat" in r for r in out["refusals"])
    out = plan(inp(allow=["~/.opendaisugi/coppice/chat"]))
    assert out["refusals"] == [] and reach(out, COPPICE + "/chat/2026-11-15.jsonl")
    # A COPPICE_DATA_DIR is a secret as a whole: naming it opens it, as before.
    out = plan(inp(env={"COPPICE_DATA_DIR": "/srv/m/c"}, allow=["/srv/m/c:rw"]))
    assert out["refusals"] == [] and reach(out, "/srv/m/c/web/token")
    # Under a data dir that is a link, the resolved spelling is shut too.
    out = plan(inp(state_extra=["/r/ods"], envelope={"file_read": ["/r/ods/coppice/voice/*"]}))
    assert not reach(out, "/r/ods/coppice/voice/token")


def test_trial_session_env_is_never_granted_to_the_landlock_fence():
    # Claude sources ~/.claude/session-env into every session's Bash: a pane
    # that wrote the shared one could run commands in unfenced sessions.
    env_dir = HOME + "/.claude/session-env"
    out = plan(inp(harness="claude"))
    assert not reach(out, env_dir + "/s/hook-1.sh")
    assert out["private"] == [env_dir]
    assert any(n.startswith(env_dir + ": private to each sandbox") for n in out["notes"])
    assert "private" not in plan(inp(harness="codex"))


def test_trial_claude_mcp_logs_only_this_projects_dir():
    logs = HOME + "/.cache/claude-cli-nodejs"
    own = logs + "/" + fence.claude_project_name(fence_cases.WS)
    out = plan(inp(harness="claude"))
    assert modes(out)[own] == "rw"
    assert reach(out, own + "/mcp-logs-opendaisugi/2026-11-15.jsonl", write=True)
    assert not reach(out, logs + "/-elsewhere/mcp-logs-x/a.jsonl")
    assert not reach(out, logs)
    # A workspace Claude would name with a hash: no grant, and a note.
    out = plan(inp(harness="claude", workspace="/w/" + "x" * 200, allow=["~/.claude/projects:rw"]))
    assert not reach(out, logs + "/x")
    assert any(n.startswith(logs + ": the fence cannot name") for n in out["notes"])


# Security Low 4 (the sandbox trial): no harness path an unfenced process
# later runs stays writable. ~/.cache/claude holds the native installer's
# staging dir, whose binary is copied to where every session runs it;
# ~/.claude/statsig is a legacy cache current versions no longer write.
def test_low4_claude_cache_and_statsig_are_read_only():
    out = plan(inp(harness="claude"))
    assert modes(out)[HOME + "/.cache/claude"] == "ro"
    assert not reach(out, HOME + "/.cache/claude/staging/2.1.0/claude", write=True)
    assert modes(out)[HOME + "/.claude/statsig"] == "ro"
    assert not reach(out, HOME + "/.claude/statsig/statsig.cached.evaluations.x", write=True)
    # Lock files only: the running Claude locks its own version there.
    assert modes(out)[HOME + "/.local/state/claude"] == "rw"


def test_low4_no_rw_rule_under_the_installers_dirs():
    out = plan(inp(harness="claude"))
    for top in (".cache/claude", ".claude/statsig", ".local/share/claude"):
        rw = [
            r
            for r in out["rules"]
            if covers(HOME + "/" + top, r["path"]) and r["mode"] in ("rw", "rw+unix")
        ]
        assert rw == [], top


def test_agy_harness_grants_only_minimal_ro_and_private_paths():
    out = plan(
        inp(harness="agy", exe_dirs=[HOME + "/.local/share/mise/installs/antigravity-cli/1.5.14"])
    )
    assert out["refusals"] == []
    # Binary dir and minimal read-only config/builtin dirs are readable, never writable.
    for p in (
        ".local/share/mise/installs/antigravity-cli/1.5.14/agy",
        ".gemini/antigravity-cli/settings.json",
        ".gemini/antigravity-cli/builtin/skills/x",
        ".gemini/antigravity-cli/bin/agentapi",
        ".gemini/antigravity-cli/hooks/h.sh",
        ".gemini/config/skills/s",
        ".cache/antigravity/bin/rg_embedded",
        ".cache/antigravity/python/bin/python3",
    ):
        assert reach(out, f"{HOME}/{p}"), p
        assert not reach(out, f"{HOME}/{p}", write=True), p
    # Host secrets, .env, gcloud, and other harnesses stay completely shut.
    for shut in (
        ".env",
        ".gemini/.env",
        ".gemini/oauth_creds.json",
        ".config/gcloud/credentials.db",
        ".ssh/id_ed25519",
        ".claude/settings.json",
        ".codex/auth.json",
        ".hermes/auth.json",
        ".pi/agent/sessions/s",
        ".config/opencode/opencode.json",
        ".cache/antigravity/other",
    ):
        assert not reach(out, f"{HOME}/{shut}"), shut
        assert not reach(out, f"{HOME}/{shut}", write=True), shut
    # Runtime state dirs are private (isolated empty tmpfs in sandbox, never granted on host).
    want_private = [
        f"{HOME}/.gemini/antigravity-cli/brain",
        f"{HOME}/.gemini/antigravity-cli/daemon",
        f"{HOME}/.gemini/antigravity-cli/persistent_terminals",
        f"{HOME}/.gemini/antigravity-cli/cache",
    ]
    assert out["private"] == want_private
    for priv in want_private:
        assert not reach(out, priv + "/x"), priv
    # Workspace config dirs (.claude, .codex, .agents, .agent, .gemini) are read-only in sandbox.
    ro = fence.sandbox_read_only(out["rules"], inp(harness="agy"))
    for d in (".claude", ".codex", ".agents", ".agent", ".gemini"):
        assert f"{fence_cases.WS}/{d}" in ro, d
