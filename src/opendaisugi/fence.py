"""The fence's rule list: what a harness may reach under Landlock.

``daisugi fence`` wraps any agent harness in a Landlock ruleset (FN-1). The
kernel half, which applies a ruleset and executes the harness, lives in the
Go and Rust clients only. This module is the oracle for the other half: a
pure function from the inputs to the list of rules. It reads no file and
asks the kernel nothing, so a golden case is the same on every box. The
Go and Rust clients must print the same list (``clients/fence_cases.py``).

A rule is a path and a mode. Mode ``ro`` is read and execute. Mode ``rw``
is every file-system right (read, write, execute, create, remove, rename,
truncate, device ioctl) except the right to connect to a unix socket.
Mode ``unix`` is only that right: connect to a socket under the path.
``sock`` is ``ro`` and ``unix``, and ``rw+unix`` is ``rw`` and ``unix``.
Landlock only grants: a path no rule covers is unreachable. So the work
here is to pick the grants, and to refuse or drop a grant that would also
open a path that must stay shut.

The grants (FN-3):

- the system: /usr /bin /sbin /lib* /etc /opt /proc /sys read and execute,
  /run/systemd/resolve read (a resolv.conf link points there), the null,
  zero, random, urandom, tty and ptmx devices and /dev/pts read and write;
- the workspace, each work dir and the fence's private temp dir, read and
  write (/tmp is not granted: FN-R-14);
- the harness's own paths from one table (``HARNESS``): read only, with
  read and write on the parts the harness writes (FN-R-13);
- each directory on PATH, as the entry itself, read and execute, and the
  directory of the harness's own binary and of this binary;
- the warden root and config.yaml of each data dir, read only (never its
  ``pando`` or ``foreman`` store: ``MEMORY``, shut like a secret). The warden
  root also takes ``unix``, so the fenced hook reaches the resident warden on
  ``<root>/warden.sock``; that server, outside the fence, makes every write
  (FN-R-12);
- the directory of the coppice socket, ``unix`` only;
- the envelope's file_read and file_write globs, each cut to its longest
  literal directory (the widening is FN-R-4);
- ``--allow PATH[:rw]``, read only unless it says ``:rw``.

A harness path of mode ``private`` (Claude's session-env) is never a rule:
it goes in the plan's ``private`` list, and only the sandbox gives the
pane one of its own (``sandbox_rules``).

Never reachable unless named by ``--allow`` (``SECRETS`` under each HOME,
the coppice directories, and the secret dirs of each data dir's coppice
dir, ``COPPICE_SECRET_DIRS``): an ``--allow`` that is the secret itself, or
inside it, names it and stands; one above it is refused. The workspace, a
work dir, the temp dir and a harness path that is, holds or is inside a
secret are refused: only an explicit ``--allow`` opens a secret (FN-R-11),
and one of them that lies inside a standing ``--allow`` stands with it.
An ambient grant (a PATH entry) or an envelope prefix that touches a secret
is dropped. A grant that would let the agent write the warden's state is
refused, named or not. The one exception is the fence's own temp dir: a
leaf directly under ``<data dir>/fence-tmp/`` or ``<coppice dir>/fence-tmp/``.

Paths come in absolute and are joined and normalized as text. The caller
resolves symlinks first: ``real`` maps a harness path or an envelope prefix
to its resolved spelling, and ``never_extra`` and ``state_extra`` carry
every extra spelling of a protected path.
"""

from __future__ import annotations

import posixpath
from typing import Any

from opendaisugi.shell_decompose import (
    DANGEROUS_ENV_VARS,
    is_dangerous_env_var,
)

# Minimal safe environment variables preserved when clear_env=True is requested.
SAFE_ENV_ALLOWLIST: tuple[str, ...] = (
    "PATH",
    "HOME",
    "LANG",
    "LC_ALL",
    "TERM",
    "TMPDIR",
    "USER",
    "TZ",
)

# Paths under HOME that hold keys and tokens. One list for the fence.
SECRETS = (
    ".ssh",
    ".gnupg",
    ".aws",
    ".azure",
    ".kube",
    ".docker",
    ".config/gh",
    ".config/gcloud",
    ".config/rclone",
    ".config/hub",
    ".config/doctl",
    ".config/op",
    ".config/Bitwarden",
    ".config/google-chrome",
    ".config/chromium",
    ".config/BraveSoftware",
    ".config/Code",
    ".config/git/credentials",
    ".config/sops",
    ".config/age",
    ".config/huggingface",
    ".config/tailscale",
    ".config/cloudflare",
    ".mozilla",
    ".thunderbird",
    ".age",
    ".pki",
    ".ollama",
    ".cache/huggingface/token",
    ".netrc",
    ".npmrc",
    ".pypirc",
    ".git-credentials",
    ".password-store",
    ".local/share/keyrings",
    ".cargo/credentials",
    ".cargo/credentials.toml",
    ".gem/credentials",
    ".vault-token",
    ".terraform.d/credentials.tfrc.json",
)

# What a harness keeps for itself under HOME: (path under HOME, mode). A
# harness's config, hooks, plugins and extensions stay read only, so the
# agent cannot plant code that runs later outside any fence (FN-R-13).
# ~/.claude.json (mcpServers, per-project settings) and OpenCode's config,
# binaries and plugin packages are read only too (FN-R-22); the harness may
# warn that it cannot save them, and --allow PATH:rw opens one. What stays
# read and write is data the harness writes as it runs: transcripts,
# todos, plans, logs, history, file history, IDE locks, the login token
# (refreshed in place), and the shell snapshots and session env that only
# that session sources. Mode ``private`` is a dir that is never granted:
# in the sandbox each pane has its own, an empty tmpfs at that path, read
# and write; without the sandbox the harness has none. Claude sources the
# env files in ~/.claude/session-env into every session's Bash commands,
# so a pane that wrote the shared one could run commands in sessions
# outside any fence (the sandbox trial, 15 Nov 2026). It goes in the
# plan's ``private`` list, never in its rules. OpenCode's snapshot repos
# are read only: OpenCode
# runs git on them later, outside any fence (FN-R-31). Claude's projects
# dir is not in the table: only this workspace's own project dir is read
# and write (plan, FN-R-31), so the agent cannot write the auto memory a
# later session in another project loads. ~/.claude itself is not granted
# either, only its entries one by one, because Landlock cannot shut a dir
# inside a granted one: so ~/.claude/projects, the transcripts of every
# other project, stays shut (Pando round 8b, fix 1: a fenced long-running
# agent must not read the owner's chats).
HARNESS: dict[str, tuple[tuple[str, str], ...]] = {
    "claude": (
        (".claude/settings.json", "ro"),
        (".claude/settings.local.json", "ro"),
        (".claude/CLAUDE.md", "ro"),
        (".claude/agents", "ro"),
        (".claude/commands", "ro"),
        (".claude/skills", "ro"),
        (".claude/hooks", "ro"),
        (".claude/output-styles", "ro"),
        (".claude/plugins", "ro"),
        (".claude/keybindings.json", "ro"),
        (".claude/local", "ro"),
        # A legacy cache current versions no longer write (security Low 4).
        (".claude/statsig", "ro"),
        (".claude/.credentials.json", "rw"),
        (".claude/session-env", "private"),
        (".claude.json", "ro"),
        (".config/claude", "ro"),
        # The native installer stages new binaries here, then copies them
        # to ~/.local/share/claude/versions, which every session runs: read
        # only, and the fence sets DISABLE_AUTOUPDATER (security Low 4).
        (".cache/claude", "ro"),
        # Lock files only (the installer's version locks): nothing in it is
        # run or sourced, and the running Claude locks its own version.
        (".local/state/claude", "rw"),
        (".local/share/claude", "ro"),
    ),
    "codex": (
        (".codex", "ro"),
        (".codex/sessions", "rw"),
        (".codex/log", "rw"),
        (".codex/history.jsonl", "rw"),
        (".codex/auth.json", "rw"),
    ),
    "pi": (
        (".pi", "ro"),
        (".pi/agent/sessions", "rw"),
    ),
    "opencode": (
        (".config/opencode", "ro"),
        (".local/share/opencode", "ro"),
        (".local/share/opencode/storage", "rw"),
        (".local/share/opencode/log", "rw"),
        (".local/share/opencode/project", "rw"),
        (".local/share/opencode/auth.json", "rw"),
        (".local/state/opencode", "rw"),
        (".cache/opencode", "ro"),
    ),
    "sprig": ((".local/share/sprig", "ro"),),
    # Hermes (Nous Research): config.yaml, .env, SOUL.md, skills/ and cron/
    # stay read only. It writes its sessions, logs, memories, OAuth file and
    # state db as it runs.
    "hermes": (
        (".hermes", "ro"),
        (".hermes/sessions", "rw"),
        (".hermes/logs", "rw"),
        (".hermes/memories", "rw"),
        (".hermes/auth.json", "rw"),
        (".hermes/state.db", "rw"),
        (".hermes/state.db-wal", "rw"),
        (".hermes/state.db-shm", "rw"),
    ),
    # Antigravity CLI (agy): config, hooks, plugins, skills, builtin/ and bin/
    # stay read only (FN-R-13), and ~/.gemini itself is never granted so
    # ~/.gemini/.env stays shut. ~/.cache/antigravity is never writable
    # (only bin/ and python/ are read only). Session/daemon/terminal/cache
    # state dirs under ~/.gemini/antigravity-cli are private (an empty tmpfs
    # per sandbox, never granted on the host); ~/.config/gcloud stays in SECRETS.
    "agy": (
        (".gemini/antigravity-cli/settings.json", "ro"),
        (".gemini/antigravity-cli/settings.local.json", "ro"),
        (".gemini/antigravity-cli/builtin", "ro"),
        (".gemini/antigravity-cli/bin", "ro"),
        (".gemini/antigravity-cli/config", "ro"),
        (".gemini/antigravity-cli/hooks", "ro"),
        (".gemini/antigravity-cli/mcp_config.json", "ro"),
        (".gemini/antigravity-cli/plugins", "ro"),
        (".gemini/antigravity-cli/projects", "ro"),
        (".gemini/antigravity-cli/skills", "ro"),
        (".gemini/antigravity-cli/workflows", "ro"),
        (".gemini/antigravity-cli/GEMINI.md", "ro"),
        (".gemini/antigravity-cli/AGENTS.md", "ro"),
        (".gemini/config", "ro"),
        (".cache/antigravity/bin", "ro"),
        (".cache/antigravity/python", "ro"),
        (".gemini/antigravity-cli/brain", "private"),
        (".gemini/antigravity-cli/daemon", "private"),
        (".gemini/antigravity-cli/persistent_terminals", "private"),
        (".gemini/antigravity-cli/cache", "private"),
    ),
}

# Claude Code shortens a project dir name past this length and adds a hash
# the fence cannot know.
CLAUDE_PROJECT_NAME_MAX = 200

# Claude Code's MCP server logs, under its cache dir: one dir per project,
# named like its projects/ dir. Only this workspace's own is read and write;
# the others hold other projects' tool traffic.
CLAUDE_MCP_LOGS = ".cache/claude-cli-nodejs"

# The dirs under a coppice data dir that hold its secrets: the web token,
# the CA and TLS keys, the voice token, the chat log and the journal of
# verdicts (pane_rule._SECRET_DIRS, but the data dir itself, whose socket a
# pane connects to). Shut like a secret under each data dir's coppice dir;
# a COPPICE_DATA_DIR is a secret as a whole already.
COPPICE_SECRET_DIRS = ("web", "web/ca", "web/tls", "voice", "chat", "journal")


def claude_project_name(workspace: str) -> str:
    """The name of Claude Code's dir for workspace under ~/.claude/projects:
    every character but an ASCII letter or digit becomes "-"."""
    return "".join(c if c.isascii() and c.isalnum() else "-" for c in workspace)


# The memory stores under each data dir: Pando R2's store and the steward's
# old directory. No fenced agent reads or writes them; only --allow opens one.
MEMORY = ("pando", "foreman")  # names-ok: the on-disk store name

SYSTEM_RO = (
    "/usr",
    "/bin",
    "/sbin",
    "/lib",
    "/lib32",
    "/lib64",
    "/libx32",
    "/etc",
    "/opt",
    "/proc",
    "/sys",
    "/run/systemd/resolve",
)

DEVICES = (
    "/dev/null",
    "/dev/zero",
    "/dev/full",
    "/dev/random",
    "/dev/urandom",
    "/dev/tty",
    "/dev/ptmx",
    "/dev/pts",
)

# A socket directory that is, or is above, one of these is too wide to
# take the connect right: the session bus, ssh-agent and tmux live there.
SOCKET_WIDE = ("/tmp", "/run", "/var/run", "/dev")

GLOB_CHARS = "*?[{"

# Each mode as its set of rights: r read, w write, u connect to a socket.
MODES: dict[str, frozenset[str]] = {
    "ro": frozenset("r"),
    "rw": frozenset("rw"),
    "unix": frozenset("u"),
    "sock": frozenset("ru"),
    "rw+unix": frozenset("rwu"),
}


def merge(a: str, b: str) -> str:
    """The mode that holds the rights of both."""
    want = MODES[a] | MODES[b]
    for name, rights in MODES.items():
        if rights == want:
            return name
    raise ValueError(want)  # pragma: no cover - MODES is closed under union


def norm(path: str) -> str:
    """posixpath.normpath with the POSIX double-slash rule removed."""
    n = posixpath.normpath(path)
    return "/" + n.lstrip("/") if n.startswith("//") else n


def expand(path: str, home: str, base: str) -> str:
    """``~`` and ``~/`` to home, a relative path joined to base, normalized."""
    if path == "~":
        path = home
    elif path.startswith("~/"):
        path = home + path[1:]
    if not path.startswith("/"):
        path = base + "/" + path
    return norm(path)


def covers(a: str, b: str) -> bool:
    """a is b or an ancestor of b."""
    return a == b or b.startswith(a if a.endswith("/") else a + "/")


def glob_prefix(pattern: str, home: str, base: str) -> str:
    """The longest literal directory of an envelope glob, as an absolute path."""
    p = pattern
    if p == "~":
        p = home
    elif p.startswith("~/"):
        p = home + p[1:]
    if not p.startswith("/"):
        p = base + "/" + p
    keep: list[str] = []
    for part in p.split("/"):
        if any(c in part for c in GLOB_CHARS):
            break
        keep.append(part)
    return norm("/".join(keep) or "/")


def _uniq(paths: list[str]) -> list[str]:
    seen: list[str] = []
    for p in paths:
        p = norm(p)
        if p not in seen:
            seen.append(p)
    return seen


def data_dirs(env: dict[str, str], home: str) -> list[str]:
    """datahome.guarded_data_dirs: every data dir the warden may use."""

    def usable(v: str | None) -> str | None:
        if not v:
            return None
        if v == "~":
            v = home
        elif v.startswith("~/"):
            v = home + v[1:]
        return v if v.startswith("/") else None

    out = [home + "/.opendaisugi"]
    d = usable(env.get("OPENDAISUGI_HOME"))
    if d is not None:
        out.append(d)
    x = usable(env.get("XDG_DATA_HOME"))
    if x is not None:
        out.append(x + "/opendaisugi")
    return _uniq(out)


def coppice_dirs(env: dict[str, str], home: str) -> list[str]:
    """The coppice config, state and data dirs: tokens and keys live there."""
    cfg = env.get("XDG_CONFIG_HOME") or home + "/.config"
    state = env.get("XDG_STATE_HOME") or home + "/.local/state"
    data = env.get("XDG_DATA_HOME") or home + "/.local/share"
    out = [cfg + "/coppice", state + "/coppice", data + "/coppice"]
    c = env.get("COPPICE_DATA_DIR")
    if c and c.startswith("/"):
        out.append(c)
    return _uniq(out)


def coppice_data_dirs(env: dict[str, str], homes: list[str], state_extra: list[str]) -> list[str]:
    """Each spelling of a coppice data dir: ``coppice`` under every data
    dir, as spelled and as resolved (state_extra), and COPPICE_DATA_DIR."""
    out = [d + "/coppice" for h in homes for d in data_dirs(env, h)]
    out.extend(norm(x) + "/coppice" for x in state_extra)
    c = env.get("COPPICE_DATA_DIR")
    if c and c.startswith("/"):
        out.append(norm(c))
    return _uniq(out)


def tmp_parents(env: dict[str, str], homes: list[str]) -> list[str]:
    """The directories whose ``fence-tmp/<leaf>`` the fence makes its temp dir in."""
    out: list[str] = []
    for h in homes:
        out.extend(data_dirs(env, h))
        out.extend(coppice_dirs(env, h))
        out.append((env.get("XDG_DATA_HOME") or h + "/.local/share") + "/opendaisugi")
    return [p + "/fence-tmp" for p in _uniq(out)]


def plan(inp: dict[str, Any]) -> dict[str, Any]:
    """The rule list for ``inp``.

    Input keys: harness, workspace, home (the HOME the harness sees),
    other_homes (the password entry's home when it differs: its secrets stay
    shut too), tmpdir (the fence's private temp dir, or ""), env (the XDG,
    data and coppice variables), path_dirs, exe_dirs, warden_root (or ""),
    envelope ({"file_read": [...], "file_write": [...]}), allow
    (["PATH[:rw]"]), workdirs (more dirs to read and write, checked like the
    workspace), sockets (the coppice socket path), real (a harness path or
    envelope prefix to its resolved spelling), never_extra (other spellings
    of a secret), state_extra (other spellings of the warden's state),
    git_dirs (a linked worktree's gitdir and the repo's common dir).

    Output: ``{"rules": [{"path", "mode"}], "notes": [...], "refusals": [...]}``.
    Any refusal means the harness must not start under this plan.
    """
    home = norm(inp["home"])
    homes = _uniq([home] + [h for h in inp.get("other_homes") or [] if h.startswith("/")])
    workspace = norm(inp["workspace"])
    env = inp.get("env") or {}
    real = inp.get("real") or {}
    notes: list[str] = []
    refusals: list[str] = []

    home_secrets = [norm(h + "/" + s) for h in homes for s in SECRETS]
    home_secrets.extend(norm(extra) for extra in inp.get("never_extra") or [])
    secrets = list(home_secrets)
    state_dirs: list[str] = []
    for h in homes:
        secrets.extend(coppice_dirs(env, h))
        state_dirs.extend(data_dirs(env, h))
    state_dirs = _uniq(state_dirs)
    # The memory stores (Pando R2 and the steward's old dir) hold every
    # conversation: shut like a secret, read and write (plan task 5).
    # A data dir that is a link has a second spelling (state_extra), and its
    # stores close under that one too. A store that is itself a link comes in
    # as a never_extra spelling.
    warden_root = inp.get("warden_root") or ""
    state = list(state_dirs) + ([norm(warden_root)] if warden_root else [])
    state.extend(norm(extra) for extra in inp.get("state_extra") or [])
    for d in _uniq(state_dirs + [norm(extra) for extra in inp.get("state_extra") or []]):
        secrets.extend(d + "/" + m for m in MEMORY)
    whole = set(secrets)
    for c in coppice_data_dirs(env, homes, inp.get("state_extra") or []):
        if c not in whole:
            secrets.extend(c + "/" + sub for sub in COPPICE_SECRET_DIRS)
    secrets = sorted(set(secrets))
    home_secrets = sorted(set(home_secrets))
    state = sorted(set(state))

    def resolved(p: str) -> str:
        return norm(real.get(p, p))

    grants: dict[str, str] = {}

    def put(path: str, mode: str) -> None:
        grants[path] = merge(grants[path], mode) if path in grants else mode

    def opens_unnamed(path: str) -> str | None:
        for s in secrets:
            if covers(path, s) and path != s:
                return s
        return None

    def secret_hit(path: str) -> str | None:
        for s in secrets:
            if covers(path, s) or covers(s, path):
                return s
        return None

    def state_hit(path: str) -> str | None:
        for s in state:
            if covers(path, s) or covers(s, path):
                return s
        return None

    allow_specs: list[tuple[str, str]] = []
    for spec in inp.get("allow") or []:
        a, m = spec, "ro"
        if spec.endswith(":rw"):
            a, m = spec[:-3], "rw"
        elif spec.endswith(":ro"):
            a = spec[:-3]
        allow_specs.append((expand(a, home, workspace), m))

    def under_allow(path: str, mode: str) -> bool:
        """path lies in an --allow of the same or wider mode that stands."""
        for a, m in allow_specs:
            if not covers(a, path) or not _dominates(m, mode) or opens_unnamed(a) is not None:
                continue
            if m == "rw" and state_hit(a) is not None:
                continue
            return True
        return False

    def strict(path: str, mode: str, who: str) -> None:
        """A grant the fence or coppice made: it may never open a secret,
        unless an explicit --allow already names that place."""
        if under_allow(path, mode):
            put(path, mode)
            return
        s = secret_hit(path)
        if s is not None:
            refusals.append(
                f"{who} {path} would reach the secret {s}. Only --allow opens a secret. "
                "Name another directory, or run with --no-fence."
            )
            return
        if mode != "ro":
            s = state_hit(path)
            if s is not None:
                refusals.append(
                    f"{who} {path} would let the agent write the warden's state under {s}. "
                    "Name another directory, or run with --no-fence."
                )
                return
        put(path, mode)

    def allowed(path: str, mode: str) -> None:
        """An --allow the operator typed: it may name a secret, not open one above it."""
        s = opens_unnamed(path)
        if s is not None:
            refusals.append(
                f"--allow {path} would also open {s}. Name a narrower directory, "
                "or run with --no-fence."
            )
            return
        if mode == "rw":
            s = state_hit(path)
            if s is not None:
                refusals.append(
                    f"--allow {path} would let the agent write the warden's state under {s}. "
                    "Name another directory, or run with --no-fence."
                )
                return
        put(path, mode)

    def ambient(path: str, mode: str) -> None:
        """A grant nobody typed (PATH, a binary's directory): dropped on a clash."""
        if secret_hit(path) or (mode == "rw" and state_hit(path)):
            return
        put(path, mode)

    for p in SYSTEM_RO:
        ambient(p, "ro")
    for p in DEVICES:
        put(p, "rw")

    strict(workspace, "rw", "the workspace")
    for d in inp.get("workdirs") or []:
        strict(expand(d, home, workspace), "rw", "the work dir")

    tmpdir = inp.get("tmpdir") or ""
    if tmpdir:
        tmpdir = norm(tmpdir)
        own = posixpath.dirname(tmpdir) in tmp_parents(env, homes)
        if own and opens_unnamed(tmpdir) is None:
            put(tmpdir, "rw")
        else:
            strict(tmpdir, "rw", "the temp dir")

    private: list[str] = []
    for rel, mode in HARNESS.get(inp.get("harness") or "", ()):
        if mode != "private":
            strict(resolved(norm(home + "/" + rel)), mode, "the harness path")
            continue
        # The path as the harness spells it: the sandbox mounts its own
        # there, whatever is on the host.
        p = norm(home + "/" + rel)
        s = secret_hit(p) or state_hit(p)
        if s is not None:
            refusals.append(
                f"the harness path {p} would reach {s}. Name another HOME, or run with --no-fence."
            )
            continue
        private.append(p)
        notes.append(
            f"{p}: private to each sandbox (an empty tmpfs); without --sandbox it is not granted."
        )
    if inp.get("harness") == "claude":
        projects = resolved(norm(home + "/.claude/projects"))
        if workspace.isascii() and len(workspace) <= CLAUDE_PROJECT_NAME_MAX:
            strict(projects + "/" + claude_project_name(workspace), "rw", "the harness path")
        elif under_allow(projects, "rw"):
            put(projects, "rw")
        else:
            # Granting all of projects/ would open every project's chats
            # (Pando fix 2, G7): refuse, unless --allow names it.
            refusals.append(
                "the fence cannot name Claude's project dir for this workspace (its path is not ASCII or is "
                "longer than 200 bytes), and granting ~/.claude/projects would open the chats of every project. "
                "Use a shorter ASCII path, --allow ~/.claude/projects:rw, or --no-fence."
            )
        if CLAUDE_MCP_LOGS:
            logs = resolved(norm(home + "/" + CLAUDE_MCP_LOGS))
            if workspace.isascii() and len(workspace) <= CLAUDE_PROJECT_NAME_MAX:
                strict(logs + "/" + claude_project_name(workspace), "rw", "the harness path")
            else:
                notes.append(
                    f"{logs}: the fence cannot name this workspace's MCP log dir; not granted."
                )

    # A linked git worktree keeps its index in a gitdir and its objects and
    # refs in the repo's common dir, both outside the workspace: git in the
    # worktree needs them read and write (Pando fix 2, G2). The caller reads
    # the gitfile; the plan checks them like a work dir.
    for d in inp.get("git_dirs") or []:
        if d.startswith("/"):
            strict(norm(d), "rw", "the git dir")

    for d in inp.get("path_dirs") or []:
        if d.startswith("/"):
            ambient(norm(d), "ro")
    for d in inp.get("exe_dirs") or []:
        if d.startswith("/"):
            ambient(norm(d), "ro")

    for d in state_dirs:
        put(d + "/warden", "sock")
        put(d + "/config.yaml", "ro")
    if warden_root:
        put(norm(warden_root), "sock")

    wide = list(SOCKET_WIDE) + homes
    rt = env.get("XDG_RUNTIME_DIR") or ""
    if rt.startswith("/"):
        wide.append(norm(rt))
    for sock in inp.get("sockets") or []:
        if not sock.startswith("/"):
            continue
        d = posixpath.dirname(norm(sock))
        if any(covers(d, w) for w in wide):
            notes.append(f"socket dir {d}: too wide for the fence; dropped.")
            continue
        if any(covers(d, s) or covers(s, d) for s in home_secrets):
            notes.append(f"socket dir {d}: would reach a secret directory; dropped.")
            continue
        # The socket file only, never its dir: a coppice pane's plan.json
        # sits beside its socket, and the pane must not reach it.
        put(norm(sock), "unix")

    env_in = inp.get("envelope")
    for key, mode in (("file_read", "ro"), ("file_write", "rw")):
        for pat in _envelope_paths(env_in, key):
            pre = resolved(glob_prefix(pat, home, workspace))
            if covers(workspace, pre):
                continue
            if pre == "/" or any(covers(pre, h) for h in homes):
                notes.append(f"envelope {key} {pat}: too wide for the fence; dropped.")
                continue
            if secret_hit(pre) is not None:
                notes.append(f"envelope {key} {pat}: would reach a secret directory; dropped.")
                continue
            if mode == "rw" and state_hit(pre):
                notes.append(f"envelope {key} {pat}: would reach the warden's state; dropped.")
                continue
            put(pre, mode)

    for path, mode in allow_specs:
        allowed(path, mode)

    rules = [{"path": p, "mode": m} for p, m in sorted(grants.items())]
    rules = _prune(rules)
    out: dict[str, Any] = {"rules": rules, "notes": notes, "refusals": refusals}
    if private:
        out["private"] = private
    return out


def _dominates(o: str, r: str) -> bool:
    """Rights of mode o include the rights of mode r."""
    return MODES[o] >= MODES[r]


def _prune(rules: list[dict[str, str]]) -> list[dict[str, str]]:
    """Drop a rule an ancestor rule of the same or wider mode already gives."""
    out = []
    for r in rules:
        redundant = False
        for o in rules:
            if o is r or not covers(o["path"], r["path"]) or o["path"] == r["path"]:
                continue
            if _dominates(o["mode"], r["mode"]):
                redundant = True
                break
        if not redundant:
            out.append(r)
    return out


# The sandbox in front of the fence (the pane sandbox plan, 14 Nov 2026):
# bubblewrap gives the harness its own user, PID, IPC and UTS namespaces, a
# fresh /proc and /dev and an empty /tmp, and binds only the paths the plan
# grants. Landlock inside still applies each rule's exact mode; the binds
# make every other path not exist. Nested user namespaces are off, every
# capability is dropped, and the sandbox dies with the process that
# started it.
SANDBOX_HEAD = (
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
)

# Where the sandbox has its own: no rule under these is bound.
_SANDBOX_OWN = ("/proc", "/dev")


def session_socket_dirs(env: dict[str, str]) -> list[str]:
    """Claude Code's session sockets: a pane that reached one could prompt
    another session, the steward's among them (security O40 class). The
    sandbox never binds a path in them and hides them under an empty tmpfs
    when a wider bind covers them."""
    dirs = ["/tmp/cc-socks"]
    run = env.get("XDG_RUNTIME_DIR", "")
    if run.startswith("/"):
        dirs.append(norm(run + "/cc-socks"))
    return dirs


def coppice_hidden(rules: list[dict[str, str]], inp: dict[str, Any]) -> list[str]:
    """The coppice secret dirs the sandbox hides under an empty tmpfs: each
    one a bound rule covers when no covering rule reads it. A connect-only
    rule over a coppice dir is bound read-only, and the sandbox then shows
    nothing under it that Landlock would not let the pane read. (A socket
    grant names the socket file alone, so it binds nothing else.) A rule that reads it (an --allow
    that names a COPPICE_DATA_DIR) hides nothing, and an --allow that names
    a secret dir is bound on top of the tmpfs. A dir under one already
    hidden is not hidden again."""
    env = inp.get("env") or {}
    homes = _uniq([inp["home"]] + [h for h in inp.get("other_homes") or [] if h.startswith("/")])
    out: list[str] = []
    for c in coppice_data_dirs(env, homes, inp.get("state_extra") or []):
        for sub in COPPICE_SECRET_DIRS:
            d = c + "/" + sub
            if any(covers(h, d) for h in out):
                continue
            cover = [r for r in rules if covers(r["path"], d)]
            if not cover or any(r["path"] == d or "r" in MODES[r["mode"]] for r in cover):
                continue
            out.append(d)
    return out


def sandbox_rules(plan_out: dict[str, Any]) -> list[dict[str, str]]:
    """The rules the fence inside the sandbox applies: the plan's, and read
    and write on each private dir. Landlock is applied inside bwrap, after
    the mounts, so that rule lands on the sandbox's own tmpfs."""
    return list(plan_out["rules"]) + [
        {"path": p, "mode": "rw"} for p in plan_out.get("private") or []
    ]


# The workspace's own harness config folders: a whole-tree rewrite in the
# read-write workspace (git checkout, tar, rsync) could bring in a settings
# file that turns the hooks off for the next session there, and the warden
# never sees that as a write. All harnesses' folders are guarded whatever
# the harness, since the next session in the folder may be another one.
WORKSPACE_CONFIG_DIRS = (".claude", ".codex", ".agents", ".agent", ".gemini")


def sandbox_read_only(rules: list[dict[str, str]], inp: dict[str, Any]) -> list[str]:
    """The workspace config folders the sandbox binds read-only: each one a
    read-write rule covers. The fence makes each that is missing before it
    starts bwrap, so the bind always has a mount point and a pane cannot
    make the folder itself."""
    ws = norm(inp["workspace"])
    out = []
    for name in WORKSPACE_CONFIG_DIRS:
        d = ws + "/" + name
        if any(r["mode"].startswith("rw") and covers(r["path"], d) for r in rules):
            out.append(d)
    return out


def _envelope_paths(env_obj: Any, key: str) -> list[str]:
    """Extract ``file_read`` or ``file_write`` patterns from an Envelope or dict."""
    if env_obj is None:
        return []
    perms = getattr(env_obj, "permissions", None)
    if perms is not None:
        return list(getattr(perms, key, None) or [])
    if isinstance(env_obj, dict):
        if key in env_obj:
            return list(env_obj.get(key) or [])
        perms_dict = env_obj.get("permissions")
        if isinstance(perms_dict, dict):
            return list(perms_dict.get(key) or [])
    return []


def _envelope_forbids_network(env_obj: Any) -> bool:
    """True only when an envelope explicitly sets network=False and no network_hosts.

    Legacy file-only fence dicts omit ``network`` and return False so existing
    harnesses and networked or loopback workloads never suffer false denials.
    """
    if env_obj is None:
        return False
    perms = getattr(env_obj, "permissions", None)
    if perms is not None:
        network = getattr(perms, "network", None)
        hosts = getattr(perms, "network_hosts", None) or []
        return network is False and not hosts
    if isinstance(env_obj, dict):
        perms_dict = env_obj.get("permissions")
        if isinstance(perms_dict, dict):
            network = perms_dict.get("network")
            hosts = perms_dict.get("network_hosts") or []
            return network is False and not hosts
        network = env_obj.get("network")
        hosts = env_obj.get("network_hosts") or []
        return network is False and not hosts
    return False


def _has_full_envelope(env_obj: Any) -> bool:
    """True when ``env_obj`` carries a real Envelope or full permissions dict."""
    if env_obj is None:
        return False
    if getattr(env_obj, "permissions", None) is not None:
        return True
    if isinstance(env_obj, dict):
        return "permissions" in env_obj or "network" in env_obj
    return False


def sandbox_env_args(
    env: dict[str, str] | None = None,
    *,
    clear_env: bool = False,
) -> list[str]:
    """Build bubblewrap environment-scrubbing arguments.

    With ``clear_env=False`` (default), emits ``--unsetenv VAR`` for every
    dangerous smuggling variable in ``DANGEROUS_ENV_VARS`` plus any key in
    ``env`` matching ``DANGEROUS_ENV_PREFIXES`` (such as ``GIT_CONFIG_KEY_*``,
    ``GIT_CONFIG_VALUE_*``, and ``BASH_FUNC_*``).

    With ``clear_env=True``, emits ``--clearenv`` followed by ``--setenv``
    for keys in ``SAFE_ENV_ALLOWLIST`` and any explicit non-dangerous keys
    present in ``env``.
    """
    src = env or {}
    if clear_env:
        out = ["--clearenv"]
        emitted: set[str] = set()
        for key in SAFE_ENV_ALLOWLIST:
            if key in src and not is_dangerous_env_var(key):
                out += ["--setenv", key, str(src[key])]
                emitted.add(key)
        for key in sorted(src):
            if key in emitted or is_dangerous_env_var(key):
                continue
            out += ["--setenv", key, str(src[key])]
        return out

    names = list(DANGEROUS_ENV_VARS)
    seen = set(names)
    for key in sorted(src):
        if is_dangerous_env_var(key) and key not in seen:
            names.append(key)
            seen.add(key)
    out: list[str] = []
    for name in names:
        out += ["--unsetenv", name]
    return out


def sandbox(
    plan_out: dict[str, Any],
    inp: dict[str, Any],
    *,
    envelope: Any = None,
    scrub_env: bool | None = None,
    clear_env: bool = False,
) -> list[str]:
    """bwrap's arguments for a plan, before the command: [] when the plan
    has a refusal (nothing starts). Rules are bound parents first (by
    depth, then path), each at its own path: ``rw`` modes read-write, every
    other mode read-only. In the same order go the coppice secret dirs
    hidden under an empty tmpfs (``coppice_hidden``) and each private dir,
    an empty tmpfs only the owner may enter; at the same path a tmpfs goes
    after the bind, on top of it. Last go the session socket tmpfs mounts
    and the workspace config folders, read-only (``sandbox_read_only``).

    When the effective envelope (``envelope`` argument or ``inp["envelope"]``)
    explicitly sets ``network=False`` and declares no ``network_hosts``,
    ``--unshare-net`` is added so the Linux kernel blocks network egress on
    pure offline envelopes without affecting networked or loopback workloads.

    Dangerous environment-smuggling variables are scrubbed via ``--unsetenv``
    (or ``--clearenv`` + allowlist when ``clear_env=True``) whenever a full
    envelope is supplied, ``scrub_env=True`` is requested, or ``inp["env"]``
    carries any dangerous variable."""
    if plan_out.get("refusals"):
        return []
    args = list(SANDBOX_HEAD)
    effective_env = envelope if envelope is not None else inp.get("envelope")
    if _envelope_forbids_network(effective_env):
        # Place --unshare-net alongside the other --unshare-* namespace flags.
        insert_at = args.index("--unshare-uts") + 1
        args.insert(insert_at, "--unshare-net")
    inp_env = inp.get("env") or {}
    if clear_env:
        args += sandbox_env_args(inp_env, clear_env=True)
    elif scrub_env is True or (
        scrub_env is None
        and (
            envelope is not None
            or _has_full_envelope(inp.get("envelope"))
            or any(is_dangerous_env_var(k) for k in inp_env)
        )
    ):
        args += sandbox_env_args(inp_env, clear_env=False)
    socks = session_socket_dirs(inp_env)
    rules = [
        r
        for r in plan_out["rules"]
        if not any(covers(own, r["path"]) for own in _SANDBOX_OWN)
        and not any(covers(d, r["path"]) for d in socks)
    ]
    ops: list[tuple[int, str, int, list[str]]] = []
    for r in rules:
        flag = "--bind-try" if r["mode"].startswith("rw") else "--ro-bind-try"
        ops.append((r["path"].count("/"), r["path"], 0, [flag, r["path"], r["path"]]))
    for d in coppice_hidden(rules, inp):
        ops.append((d.count("/"), d, 1, ["--tmpfs", d]))
    for p in plan_out.get("private") or []:
        ops.append((p.count("/"), p, 1, ["--perms", "0700", "--tmpfs", p]))
    for op in sorted(ops, key=lambda o: o[:3]):
        args += op[3]
    for d in socks:
        if any(covers(r["path"], d) for r in rules):
            args += ["--tmpfs", d]
    # Last, on top of every bind: --ro-bind, not -try, so a folder that is
    # gone at start stops bwrap instead of leaving the hole open.
    for d in sandbox_read_only(rules, inp):
        args += ["--ro-bind", d, d]
    args += ["--chdir", norm(inp["workspace"])]
    return args
