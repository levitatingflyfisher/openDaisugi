"""Golden cases for the fence's rule list, from the Python oracle.

    uv run --no-sync python clients/fence_cases.py [--out clients/fixtures/fence]

Each case is the input of ``opendaisugi.fence.plan`` and what it answers.
The Go and Rust ``daisugi fence`` must print the same list for the same
input (``clients/fence_compare.py``; each port also reads this file in its
own tests). Every path is fake. The file is content-addressed like the
other case files: each ``id`` is the first 16 hex digits of the SHA-256 of
the case's canonical JSON without the id, lines are sorted by id, and a
manifest pins the file's bytes.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import sys
from pathlib import Path
from typing import Any

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "src"))

from opendaisugi.fence import plan, sandbox, sandbox_rules  # noqa: E402

FIXTURE_DIR = HERE / "fixtures" / "fence"

HOME = "/home/user"
WS = "/home/user/proj"
TMP = "/home/user/.local/share/opendaisugi/fence-tmp/4242"
COPPICE = HOME + "/.opendaisugi/coppice"


def base(**kw: Any) -> dict[str, Any]:
    inp: dict[str, Any] = {
        "harness": "claude",
        "workspace": WS,
        "home": HOME,
        "other_homes": [],
        "tmpdir": TMP,
        "env": {},
        "path_dirs": ["/usr/bin", "/home/user/.cargo/bin", "/home/user/.local/bin"],
        "exe_dirs": [],
        "warden_root": "",
        "envelope": {"file_read": [], "file_write": []},
        "allow": [],
        "workdirs": [],
        "sockets": [],
        "real": {},
        "never_extra": [],
        "state_extra": [],
    }
    inp.update(kw)
    return inp


CASES: list[tuple[str, dict[str, Any]]] = [
    ("claude default", base()),
    ("codex", base(harness="codex")),
    ("pi", base(harness="pi")),
    ("opencode", base(harness="opencode")),
    ("sprig", base(harness="sprig")),
    ("hermes", base(harness="hermes")),
    ("hermes in a project", base(harness="hermes", workspace=HOME + "/code/app")),
    ("agy", base(harness="agy")),
    ("agy in a project", base(harness="agy", workspace=HOME + "/code/app")),
    ("unknown harness", base(harness="")),
    ("tmpdir elsewhere", base(tmpdir="/srv/m/tera/.tt/tmp")),
    ("workspace is home", base(workspace=HOME)),
    ("workspace is ssh", base(workspace=HOME + "/.ssh")),
    ("workspace above home", base(workspace="/home")),
    ("workspace in warden state", base(workspace=HOME + "/.opendaisugi/warden/x")),
    ("workspace is root", base(workspace="/")),
    ("path dir is home", base(path_dirs=["/usr/bin", HOME])),
    ("path dir in ssh", base(path_dirs=[HOME + "/.ssh/bin", "/usr/bin"])),
    ("path dir relative ignored", base(path_dirs=["bin", "/usr/bin"])),
    ("exe dir", base(exe_dirs=[HOME + "/.local/share/claude/versions"])),
    ("claude json opened by allow", base(allow=["~/.claude.json:rw"])),
    ("opencode config opened by allow", base(harness="opencode", allow=["~/.config/opencode:rw"])),
    ("allow ro", base(allow=["/srv/m/data/ref"])),
    ("allow rw", base(allow=["/srv/m/data/out:rw"])),
    ("allow explicit ro", base(allow=["/srv/m/data/ref:ro"])),
    ("allow tilde", base(allow=["~/notes:rw"])),
    ("allow relative", base(allow=["../sibling"])),
    ("allow names ssh", base(allow=["~/.ssh"])),
    ("allow inside ssh", base(allow=["~/.ssh/config"])),
    ("allow home", base(allow=["~"])),
    ("allow warden state rw", base(allow=["~/.opendaisugi/warden:rw"])),
    ("allow warden state ro", base(allow=["~/.opendaisugi/warden"])),
    ("allow data dir rw", base(allow=["~/.opendaisugi:rw"])),
    ("allow coppice dir", base(allow=["~/.config/coppice"])),
    ("env data dirs", base(env={"OPENDAISUGI_HOME": "/srv/od", "XDG_DATA_HOME": "/home/user/xdg"})),
    ("env data dir tilde", base(env={"OPENDAISUGI_HOME": "~/od"})),
    ("env data dir relative", base(env={"OPENDAISUGI_HOME": "od"})),
    ("coppice data dir", base(env={"COPPICE_DATA_DIR": "/srv/m/c"}, allow=["/srv/m/c:rw"])),
    ("warden root", base(warden_root="/srv/warden")),
    ("workspace in warden root", base(warden_root="/srv/warden", workspace="/srv/warden/w")),
    (
        "envelope literal",
        base(
            envelope={"file_read": ["/srv/m/ref/**"], "file_write": ["out/**", "/srv/m/out/*.txt"]}
        ),
    ),
    (
        "envelope inside workspace",
        base(envelope={"file_read": ["src/**/*.py"], "file_write": ["./build/**", "**"]}),
    ),
    (
        "envelope too wide",
        base(envelope={"file_read": ["/**", "~/**", "/home/**", "~"], "file_write": ["/*"]}),
    ),
    (
        "envelope secret",
        base(
            envelope={"file_read": ["/home/user/.ssh/**", "~/.aws"], "file_write": ["~/.gnupg/*"]}
        ),
    ),
    (
        "envelope above secret",
        base(envelope={"file_read": ["/home/user/.config/**"], "file_write": []}),
    ),
    (
        "envelope warden state",
        base(
            envelope={
                "file_read": [],
                "file_write": ["~/.opendaisugi/**", "~/.opendaisugi/warden/x"],
            }
        ),
    ),
    (
        "envelope plain file and brace",
        base(
            envelope={"file_read": ["/etc/hosts", "/srv/m/{a,b}/x"], "file_write": ["/srv/m/w?/f"]}
        ),
    ),
    ("state extra", base(state_extra=["/srv/m/x/od"], workspace="/srv/m/x/od/w")),
    ("never extra", base(never_extra=["/srv/m/real/ssh"], allow=["/srv/m/real"])),
    ("home with slashes", base(home="/home/user/", workspace="/home/user//proj/./x/..")),
    ("tmp under home", base(tmpdir=HOME + "/tmp")),
    ("tmp is root", base(tmpdir="/")),
    ("claude dir as allow", base(allow=["~/.claude:rw"])),
    # FN-V-3: only --allow opens a secret.
    ("workspace inside ssh", base(workspace=HOME + "/.ssh/sub")),
    ("workspace is keyrings", base(workspace=HOME + "/.local/share/keyrings")),
    ("workspace is coppice data", base(workspace=HOME + "/.local/share/coppice")),
    ("tmpdir is ssh", base(tmpdir=HOME + "/.ssh")),
    ("tmpdir is tmp", base(tmpdir="/tmp")),
    ("tmpdir empty", base(tmpdir="")),
    ("tmpdir allow tmp rw", base(tmpdir="", allow=["/tmp:rw"])),
    ("tmpdir coppice pane", base(tmpdir=HOME + "/.local/share/coppice/fence-tmp/w1:p1")),
    (
        "tmpdir coppice data dir env",
        base(tmpdir="/srv/m/c/fence-tmp/p2", env={"COPPICE_DATA_DIR": "/srv/m/c"}),
    ),
    ("tmpdir fence-tmp too deep", base(tmpdir=HOME + "/.local/share/coppice/fence-tmp/a/b")),
    ("tmpdir fence-tmp itself", base(tmpdir=HOME + "/.opendaisugi/fence-tmp")),
    ("tmpdir xdg data", base(tmpdir="/x/d/opendaisugi/fence-tmp/9", env={"XDG_DATA_HOME": "/x/d"})),
    ("workspace symlink to ssh", base(workspace=HOME + "/.ssh", real={WS: HOME + "/.ssh"})),
    ("harness path links to ssh", base(real={HOME + "/.config/claude": HOME + "/.ssh"})),
    ("harness path links outside", base(real={HOME + "/.cache/claude": "/srv/m/cache/claude"})),
    (
        "envelope prefix links to ssh",
        base(
            envelope={"file_read": ["/srv/m/out/**"], "file_write": []},
            real={"/srv/m/out": HOME + "/.ssh"},
        ),
    ),
    (
        "envelope inside secret",
        base(envelope={"file_read": ["~/.ssh/**"], "file_write": ["~/.aws/x/*"]}),
    ),
    ("workdir ok", base(workdirs=["/srv/m/sess"])),
    ("workdir secret", base(workdirs=["~/.aws"])),
    ("workdir warden state", base(workdirs=["~/.opendaisugi/sessions"])),
    (
        "workspace inside allowed coppice dir",
        base(
            workspace=HOME + "/.local/share/coppice/steward/f1",
            allow=[HOME + "/.local/share/coppice/steward/f1:rw"],
        ),
    ),
    (
        "workspace inside ro allow stays refused",
        base(workspace=HOME + "/.local/share/coppice/f", allow=[HOME + "/.local/share/coppice/f"]),
    ),
    ("workdir inside allowed secret", base(workdirs=[HOME + "/.ssh/w"], allow=["~/.ssh:rw"])),
    ("workspace under refused allow", base(workspace=HOME + "/x", allow=[HOME + ":rw"])),
    # FN-V-11
    ("new secrets", base(path_dirs=[HOME + "/.mozilla/bin", HOME + "/.ollama", "/usr/bin"])),
    ("workspace above chrome", base(workspace=HOME + "/.config")),
    # FN-V-1: the password entry's home keeps its secrets.
    ("other home", base(home="/elsewhere", workspace="/elsewhere/w", other_homes=[HOME])),
    ("other home workspace", base(home="/elsewhere", workspace=HOME, other_homes=[HOME])),
    ("other home same", base(other_homes=[HOME, "rel"])),
    # FN-V-2: sockets.
    ("coppice socket", base(sockets=["/srv/m/c/run/server.sock"])),
    (
        "coppice socket runtime",
        base(
            sockets=["/run/user/1000/coppice/server.sock"],
            env={"XDG_RUNTIME_DIR": "/run/user/1000"},
        ),
    ),
    (
        "socket runtime dir",
        base(sockets=["/run/user/1000/bus"], env={"XDG_RUNTIME_DIR": "/run/user/1000"}),
    ),
    ("socket tmp", base(sockets=["/tmp/x.sock"])),
    ("socket home", base(sockets=[HOME + "/s.sock"])),
    ("socket ssh", base(sockets=[HOME + "/.ssh/cm-host"])),
    ("socket in coppice data", base(sockets=[HOME + "/.local/share/coppice/server.sock"])),
    ("socket in workspace", base(sockets=[WS + "/server.sock"])),
    ("socket relative", base(sockets=["server.sock"])),
    # FN-V-6: harness config read only.
    ("claude config read only", base(harness="claude", allow=["~/.claude/projects:rw"])),
    # FN-R-31: only this workspace's Claude project dir is writable; a name
    # the fence cannot know leaves the whole projects dir writable.
    (
        "claude memory allow",
        base(harness="claude", allow=["~/.claude/projects/-elsewhere/memory:rw"]),
    ),
    ("claude project name odd chars", base(harness="claude", workspace=HOME + "/a_b.c d")),
    ("claude project name too long", base(harness="claude", workspace="/w/" + "x" * 200)),
    ("claude project name not ascii", base(harness="claude", workspace="/w/caf\u00e9")),
    # Pando fix 2: a long workspace is refused unless --allow names projects/,
    # and a linked worktree gets its gitdir and the common dir read and write.
    (
        "claude project name too long allowed",
        base(harness="claude", workspace="/w/" + "x" * 200, allow=["~/.claude/projects:rw"]),
    ),
    (
        "git worktree dirs",
        base(
            workspace="/home/user/proj-worktrees/lead-trefoil",
            git_dirs=["/home/user/proj/.git/worktrees/lead-trefoil", "/home/user/proj/.git"],
        ),
    ),
    ("git dirs reach a secret", base(git_dirs=["/home/user/.ssh/repo.git"])),
    (
        "claude project dir resolved",
        base(harness="claude", real={HOME + "/.claude/projects": "/data/cp"}),
    ),
    (
        "opencode snapshot allow",
        base(harness="opencode", allow=["~/.local/share/opencode/snapshot:rw"]),
    ),
    # Plan task 5: the memory stores are shut like a secret, read and write.
    (
        "envelope data dir read",
        base(envelope={"file_read": ["~/.opendaisugi/**"], "file_write": []}),
    ),
    (
        "envelope pando store",
        base(
            envelope={
                "file_read": ["~/.opendaisugi/pando/**", "~/.opendaisugi/foreman/*.jsonl"],
                "file_write": ["~/.opendaisugi/pando/work/x"],
            }
        ),
    ),
    (
        "envelope xdg pando",
        base(
            env={"XDG_DATA_HOME": HOME + "/.local/share"},
            envelope={"file_read": [HOME + "/.local/share/opendaisugi/**"], "file_write": []},
        ),
    ),
    (
        "envelope opendaisugi home pando",
        base(
            env={"OPENDAISUGI_HOME": "/srv/od"},
            envelope={"file_read": ["/srv/od/pando/work/**"], "file_write": []},
        ),
    ),
    # Review F3: a data dir that is a link (state_extra, as the caller
    # resolved it) closes its stores under the resolved spelling; a store that
    # is a link comes in as a never_extra spelling.
    (
        "envelope linked data dir",
        base(
            real={HOME + "/.opendaisugi": "/r/ods", HOME + "/.opendaisugi/pando": "/r/ods/pando"},
            state_extra=["/r/ods"],
            envelope={
                "file_read": ["~/.opendaisugi/pando/**", "~/.opendaisugi/**", "/r/**"],
                "file_write": [],
            },
        ),
    ),
    (
        "envelope linked store",
        base(
            real={HOME + "/.opendaisugi/pando": "/elsewhere/p"},
            never_extra=["/elsewhere/p"],
            envelope={"file_read": ["~/.opendaisugi/pando/**", "/elsewhere/**"], "file_write": []},
        ),
    ),
    ("workspace in linked store", base(workspace="/r/ods/pando/work", state_extra=["/r/ods"])),
    ("allow data dir ro", base(allow=["~/.opendaisugi"])),
    ("allow pando named", base(allow=["~/.opendaisugi/pando"])),
    ("workspace in pando", base(workspace=HOME + "/.opendaisugi/pando/work")),
    ("workspace is data dir", base(workspace=HOME + "/.opendaisugi")),
    ("sandbox hides the session sockets under /tmp", base(allow=["/tmp:rw", "/tmp/cc-socks:rw"])),
    (
        "sandbox hides the runtime dir's session sockets",
        base(env={"XDG_RUNTIME_DIR": "/run/user/1000"}, allow=["/run/user/1000:rw"]),
    ),
    # The workspace's .claude and .codex are bound read-only, on top of
    # every bind, even one the operator names read-write.
    (
        "sandbox workspace config folders stay read-only",
        base(allow=[WS + "/.claude:rw", WS + "/.claude/sub:rw", WS + "/.codex/hooks.json:rw"]),
    ),
    ("sandbox workspace config folders, codex", base(harness="codex", workdirs=[HOME + "/w2"])),
    # The sandbox trial (15 Nov 2026): the coppice data dir's secret dirs,
    # a private session-env and this project's MCP log dir.
    (
        "trial coppice socket in the data dir",
        base(sockets=[COPPICE + "/server.sock"], env={"COPPICE_DATA_DIR": COPPICE}),
    ),
    ("trial coppice socket, no data dir env", base(sockets=[COPPICE + "/server.sock"])),
    (
        "trial coppice secret dir named by allow",
        base(sockets=[COPPICE + "/server.sock"], allow=[COPPICE + "/web/ca"]),
    ),
    (
        "trial coppice data dir named by allow",
        base(
            sockets=[COPPICE + "/server.sock"],
            env={"COPPICE_DATA_DIR": COPPICE},
            allow=[COPPICE],
        ),
    ),
    ("trial allow above coppice secrets", base(allow=["~/.opendaisugi/coppice"])),
    (
        "trial envelope reads coppice",
        base(envelope={"file_read": ["~/.opendaisugi/coppice/**", COPPICE + "/chat/*"]}),
    ),
    (
        "trial coppice under a linked data dir",
        base(
            state_extra=["/r/ods"],
            sockets=["/r/ods/coppice/server.sock"],
            envelope={"file_read": ["/r/ods/coppice/voice/*"]},
        ),
    ),
    ("trial codex coppice socket", base(harness="codex", sockets=[COPPICE + "/server.sock"])),
    ("trial codex runtime socket", base(harness="codex", sockets=["/srv/m/c/run/s.sock"])),
    ("trial session-env allowed", base(allow=["~/.claude/session-env:rw"])),
    ("trial session-env in a moved home", base(home="/srv/h", workspace="/srv/h/w")),
]


def _go_only(inp: dict[str, Any], want: dict[str, Any]) -> bool:
    """The Rust port is frozen (owner ruling, Pando round 8b fix 3): its
    Claude table still grants ~/.claude/backups, and it has none of the
    sandbox trial's changes (15 Nov 2026): no private session-env, no MCP
    log dir, no coppice secret dirs, and no agy harness entry. A case whose
    answer would differ with the Rust rules is the Go build's only, and the
    Rust runners skip it."""
    if inp.get("harness") == "agy":
        return True
    from opendaisugi import fence

    table = fence.HARNESS["claude"]
    logs, dirs = fence.CLAUDE_MCP_LOGS, fence.COPPICE_SECRET_DIRS
    fence.HARNESS["claude"] = (
        *(e for e in table if e[1] != "private"),
        (".claude/backups", "ro"),
    )
    fence.CLAUDE_MCP_LOGS, fence.COPPICE_SECRET_DIRS = "", ()
    try:
        return plan(inp) != want
    finally:
        fence.HARNESS["claude"] = table
        fence.CLAUDE_MCP_LOGS, fence.COPPICE_SECRET_DIRS = logs, dirs


def render() -> tuple[str, int]:
    rows = []
    for name, inp in CASES:
        want = plan(inp)
        body = {
            "name": name,
            "input": inp,
            "expect": want,
            "sandbox": sandbox(want, inp),
            "sandbox_rules": sandbox_rules(want),
        }
        if _go_only(inp, body["expect"]):
            body["go_only"] = True
        canon = json.dumps(body, sort_keys=True, separators=(",", ":"))
        rows.append({"id": hashlib.sha256(canon.encode()).hexdigest()[:16], **body})
    rows.sort(key=lambda r: r["id"])
    return "".join(json.dumps(r, sort_keys=True) + "\n" for r in rows), len(rows)


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--out", type=Path, default=FIXTURE_DIR)
    args = ap.parse_args()
    args.out.mkdir(parents=True, exist_ok=True)
    body, n = render()
    (args.out / "cases.jsonl").write_text(body, encoding="utf-8")
    manifest = {"cases.jsonl": hashlib.sha256(body.encode()).hexdigest(), "n": n}
    (args.out / "manifest.json").write_text(json.dumps(manifest, indent=1, sort_keys=True) + "\n")
    print(f"wrote {n} cases to {args.out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
