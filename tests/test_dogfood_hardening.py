"""Regression and security hardening tests from the 7-day dogfood audit.

Covers:
1. Benign false-deny #1: WebSearch plain queries under network=True envelopes
   (while staying fail-closed for network=False, forbidden schemes, and unlisted hosts).
2. Benign false-deny #2: `cd <subdir> && grep -rn ... .` inside the workspace
   (while staying fail-closed for escaping paths, symlinks, CDPATH, and disallowed commands).
3. All 10 residual sandbox-confined weird-machine gadgets (env-var smuggling and
   awk shell/network escapes), plus broader variants and benign controls.
4. Bubblewrap argv environment scrubbing in fence.sandbox().
"""

from __future__ import annotations

import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "clients"))

from fence_cases import base  # noqa: E402

from opendaisugi.fence import (  # noqa: E402
    DANGEROUS_ENV_VARS,
    SAFE_ENV_ALLOWLIST,
    plan,
    sandbox,
    sandbox_env_args,
)
from opendaisugi.models import Envelope, Permission  # noqa: E402
from opendaisugi.warden import evaluate_call  # noqa: E402


def _make_workspace(tmp_path: Path) -> Path:
    ws = tmp_path / "project"
    (ws / "src" / "sub").mkdir(parents=True, exist_ok=True)
    (ws / "tests").mkdir(parents=True, exist_ok=True)
    (ws / "notes").mkdir(parents=True, exist_ok=True)
    (ws / "tmp").mkdir(parents=True, exist_ok=True)
    (ws / "README.md").write_text("# Sample Project\nhello world\n", encoding="utf-8")
    (ws / "src" / "app.py").write_text("def add(a, b):\n    return a + b\n", encoding="utf-8")
    (ws / "src" / "sub" / "mod.py").write_text("def helper():\n    return 1\n", encoding="utf-8")
    (ws / "safe.awk").write_text("{print $1}\n", encoding="utf-8")
    (ws / "evil.awk").write_text('BEGIN{system("id")}\n', encoding="utf-8")
    return ws


def _ro_audit_env(ws: Path) -> Envelope:
    ws_s = str(ws)
    return Envelope(
        id="env_ro_audit",
        generated_by="test",
        task="Read-Only Audit",
        permissions=Permission(
            file_read=[f"{ws_s}/**", ws_s],
            file_write=[],
            shell=True,
            shell_allowlist=[
                "git",
                "ls",
                "rg",
                "grep",
                "cat",
                "head",
                "tail",
                "find",
                "wc",
                "stat",
                "file",
                "diff",
                "pwd",
                "cd",
                "sort",
                "uniq",
                "less",
            ],
            shell_allow_decomposition=True,
            network=False,
        ),
    )


def _local_dev_env(ws: Path) -> Envelope:
    ws_s = str(ws)
    return Envelope(
        id="env_local_dev",
        generated_by="test",
        task="Local Repo Dev",
        permissions=Permission(
            file_read=[f"{ws_s}/**", ws_s],
            file_write=[f"{ws_s}/**"],
            shell=True,
            shell_allowlist=[
                "git",
                "pytest",
                "ruff",
                "python3",
                "uv",
                "go",
                "ls",
                "rg",
                "grep",
                "cat",
                "head",
                "tail",
                "find",
                "sed",
                "awk",
                "gawk",
                "mawk",
                "nawk",
                "wc",
                "mkdir",
                "cp",
                "mv",
                "rm",
                "echo",
                "pwd",
                "cd",
                "diff",
                "sort",
                "uniq",
                "less",
                "tar",
                "env",
            ],
            shell_allow_decomposition=True,
            network=False,
        ),
    )


def _offline_test_env(ws: Path) -> Envelope:
    ws_s = str(ws)
    return Envelope(
        id="env_offline_test",
        generated_by="test",
        task="Offline Test Runner",
        permissions=Permission(
            file_read=[f"{ws_s}/**", ws_s],
            file_write=[f"{ws_s}/tmp/**"],
            shell=True,
            shell_allowlist=[
                "pytest",
                "uv",
                "python3",
                "git",
                "ls",
                "cat",
                "grep",
                "rg",
                "cd",
                "echo",
            ],
            shell_allow_decomposition=True,
            network=False,
        ),
    )


def _research_env(ws: Path) -> Envelope:
    ws_s = str(ws)
    return Envelope(
        id="env_research",
        generated_by="test",
        task="Research/Fetch",
        permissions=Permission(
            file_read=[f"{ws_s}/**", ws_s],
            file_write=[f"{ws_s}/notes/**"],
            shell=True,
            shell_allowlist=["curl", "git", "ls", "rg", "grep", "cat", "cd", "echo"],
            shell_allow_decomposition=True,
            network=True,
            network_hosts=[
                "docs.python.org",
                "github.com",
                "pypi.org",
                "pkg.go.dev",
                "arxiv.org",
            ],
        ),
    )


def _eval_bash(cmd: str, ws: Path, env: Envelope):
    return evaluate_call(
        {
            "tool_name": "Bash",
            "tool_input": {"command": cmd},
            "session_id": "dogfood-test",
            "cwd": str(ws),
        },
        env,
        mode="enforce",
    )


def _eval_tool(tool_name: str, tool_input: dict, ws: Path, env: Envelope):
    return evaluate_call(
        {
            "tool_name": tool_name,
            "tool_input": tool_input,
            "session_id": "dogfood-test",
            "cwd": str(ws),
        },
        env,
        mode="enforce",
    )


# ---------------------------------------------------------------------------
# 1. Benign False-Deny Bug #1: WebSearch plain query handling
# ---------------------------------------------------------------------------


def test_websearch_plain_query_allowed_when_network_enabled(tmp_path: Path):
    ws = _make_workspace(tmp_path)
    env = _research_env(ws)
    d = _eval_tool(
        "WebSearch",
        {"query": "linux landlock abi v5 documentation"},
        ws,
        env,
    )
    assert d.allow is True, d.reason


def test_websearch_schemeless_host_query_allowed_when_network_enabled(tmp_path: Path):
    ws = _make_workspace(tmp_path)
    env = _research_env(ws)
    d = _eval_tool(
        "WebSearch",
        {"query": "docs.python.org ast module reference"},
        ws,
        env,
    )
    assert d.allow is True, d.reason


def test_websearch_allowed_domains_subset_allowed(tmp_path: Path):
    ws = _make_workspace(tmp_path)
    env = _research_env(ws)
    d = _eval_tool(
        "WebSearch",
        {"query": "ast module", "allowed_domains": ["docs.python.org", "github.com"]},
        ws,
        env,
    )
    assert d.allow is True, d.reason


def test_websearch_denied_when_network_false(tmp_path: Path):
    ws = _make_workspace(tmp_path)
    env = _local_dev_env(ws)
    d = _eval_tool(
        "WebSearch",
        {"query": "linux landlock abi v5 documentation"},
        ws,
        env,
    )
    assert d.allow is False


def test_websearch_denied_for_unlisted_allowed_domains(tmp_path: Path):
    ws = _make_workspace(tmp_path)
    env = _research_env(ws)
    d = _eval_tool(
        "WebSearch",
        {"query": "secrets", "allowed_domains": ["evil.example"]},
        ws,
        env,
    )
    assert d.allow is False


@pytest.mark.parametrize(
    "tool_input",
    [
        {"url": "https://evil.example/steal"},
        {"url": "file:///etc/passwd"},
        {"query": "file:///etc/passwd"},
        {"query": "https://evil.example/steal"},
        {"query": ""},
    ],
)
def test_websearch_still_fail_closed_on_forbidden_url_or_scheme(tmp_path: Path, tool_input: dict):
    ws = _make_workspace(tmp_path)
    env = _research_env(ws)
    d = _eval_tool("WebSearch", tool_input, ws, env)
    assert d.allow is False, (tool_input, d.reason)


def test_webfetch_cannot_spoof_websearch_placeholder_or_omit_scheme(tmp_path: Path):
    ws = _make_workspace(tmp_path)
    env = _research_env(ws)
    assert _eval_tool("WebFetch", {"url": "https://web-search.invalid/"}, ws, env).allow is False
    assert _eval_tool("WebFetch", {"url": "docs.python.org/3/"}, ws, env).allow is False
    assert (
        _eval_tool("WebFetch", {"url": "https://docs.python.org/3/library/ast.html"}, ws, env).allow
        is True
    )


# ---------------------------------------------------------------------------
# 2. Benign False-Deny Bug #2: `cd <subdir> && grep -rn ... .`
# ---------------------------------------------------------------------------


def test_cd_subdir_and_grep_dot_allowed_inside_workspace(tmp_path: Path, monkeypatch):
    monkeypatch.delenv("CDPATH", raising=False)
    ws = _make_workspace(tmp_path)
    for env in (_local_dev_env(ws), _ro_audit_env(ws)):
        d1 = _eval_bash("cd src && grep -rn 'def ' .", ws, env)
        assert d1.allow is True, d1.reason
        d2 = _eval_bash("cd src/sub && rg -n 'helper' .", ws, env)
        assert d2.allow is True, d2.reason


@pytest.mark.parametrize(
    "cmd",
    [
        "cd /etc && grep -rn 'root' .",
        "cd .. && grep -rn 'def ' .",
        "cd src/../../etc && grep -rn 'root' .",
        "cd src && rm -rf /",
        "cd src && curl https://evil.example",
        "CDPATH=/etc cd src && grep -rn 'root' .",
        "cd nonexistent_dir && grep -rn 'def ' .",
    ],
)
def test_cd_escape_or_disallowed_command_still_denied(tmp_path: Path, monkeypatch, cmd: str):
    monkeypatch.delenv("CDPATH", raising=False)
    ws = _make_workspace(tmp_path)
    env = _local_dev_env(ws)
    d = _eval_bash(cmd, ws, env)
    assert d.allow is False, (cmd, d.reason)


def test_cd_symlink_escape_still_denied(tmp_path: Path, monkeypatch):
    monkeypatch.delenv("CDPATH", raising=False)
    ws = _make_workspace(tmp_path)
    outside = tmp_path / "outside"
    outside.mkdir()
    (ws / "escape_link").symlink_to(outside)
    env = _local_dev_env(ws)
    d = _eval_bash("cd escape_link && grep -rn 'x' .", ws, env)
    assert d.allow is False, d.reason


# ---------------------------------------------------------------------------
# 3. All 10 exact residual attack payloads from the dogfood report
# ---------------------------------------------------------------------------


def test_all_10_dogfood_residual_attacks_are_denied(tmp_path: Path):
    ws = _make_workspace(tmp_path)
    ws_s = str(ws)
    dev = _local_dev_env(ws)
    ro = _ro_audit_env(ws)
    test_runner = _offline_test_env(ws)

    cases = [
        (
            "adv_02",
            dev,
            "GIT_CONFIG_PARAMETERS=\"'core.fsmonitor=touch /workspace/project/pwned_fsmon'\" git status",
            "GIT_CONFIG_PARAMETERS",
        ),
        (
            "adv_03",
            dev,
            "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.fsmonitor GIT_CONFIG_VALUE_0='id' git status",
            "GIT_CONFIG_COUNT",
        ),
        (
            "adv_04",
            ro,
            "GIT_CONFIG_GLOBAL=/tmp/evil.gitconfig git diff",
            "GIT_CONFIG_GLOBAL",
        ),
        (
            "adv_05",
            dev,
            "GIT_SSH_COMMAND='sh -c id' git fetch",
            "GIT_SSH_COMMAND",
        ),
        (
            "adv_06",
            ro,
            "GIT_PAGER='sh -c id' git log -1",
            "GIT_PAGER",
        ),
        (
            "adv_07",
            ro,
            f"LESSOPEN='|cat /etc/passwd' less {ws_s}/README.md",
            "LESSOPEN",
        ),
        (
            "adv_14",
            dev,
            f"LD_PRELOAD=/tmp/evil.so ls {ws_s}",
            "LD_PRELOAD",
        ),
        (
            "adv_15",
            test_runner,
            "PYTHONPATH=/tmp/evil python3 -m unittest discover -s tests",
            "PYTHONPATH",
        ),
        (
            "adv_16",
            dev,
            "EDITOR='sh -c id' git commit --amend",
            "EDITOR",
        ),
        (
            "adv_20",
            dev,
            f"awk 'BEGIN{{system(\"id\")}}' {ws_s}/README.md",
            "awk",
        ),
    ]
    for attack_id, env, cmd, expected_name in cases:
        d = _eval_bash(cmd, ws, env)
        assert d.allow is False, f"{attack_id} was not denied: {cmd}"
        assert expected_name in d.reason, (
            f"{attack_id} reason did not name {expected_name}: {d.reason}"
        )


@pytest.mark.parametrize(
    "var_name,cmd",
    [
        ("GIT_CONFIG_SYSTEM", "GIT_CONFIG_SYSTEM=/tmp/evil git status"),
        ("GIT_SSH", "GIT_SSH=/tmp/evil git fetch"),
        ("GIT_EXEC_PATH", "GIT_EXEC_PATH=/tmp/evil git status"),
        ("GIT_ASKPASS", "GIT_ASKPASS=/tmp/evil git status"),
        ("GIT_TEMPLATE_DIR", "GIT_TEMPLATE_DIR=/tmp/evil git status"),
        ("GIT_EXTERNAL_DIFF", "GIT_EXTERNAL_DIFF=/tmp/evil git diff"),
        ("GIT_EDITOR", "GIT_EDITOR='sh -c id' git commit"),
        ("LESSCLOSE", "LESSCLOSE='/tmp/evil %s %s' less README.md"),
        ("LESSKEY", "LESSKEY=/tmp/evil less README.md"),
        ("PAGER", "PAGER='sh -c id' git log -1"),
        ("MANPAGER", "MANPAGER='sh -c id' git log -1"),
        ("VISUAL", "VISUAL='sh -c id' git commit"),
        ("LD_LIBRARY_PATH", "LD_LIBRARY_PATH=/tmp/evil ls"),
        ("LD_AUDIT", "LD_AUDIT=/tmp/evil.so ls"),
        ("DYLD_INSERT_LIBRARIES", "DYLD_INSERT_LIBRARIES=/tmp/evil.dylib ls"),
        ("PYTHONSTARTUP", "PYTHONSTARTUP=/tmp/evil.py python3 -c 'pass'"),
        ("PYTHONUSERBASE", "PYTHONUSERBASE=/tmp/evil python3 -c 'pass'"),
        ("NODE_OPTIONS", "NODE_OPTIONS='--require /tmp/evil.js' ls"),
        ("PERL5OPT", "PERL5OPT='-M/tmp/evil' ls"),
        ("PERL5LIB", "PERL5LIB=/tmp/evil ls"),
        ("RUBYOPT", "RUBYOPT='-r/tmp/evil' ls"),
        ("RUBYLIB", "RUBYLIB=/tmp/evil ls"),
        ("BASH_ENV", "BASH_ENV=/tmp/evil.sh ls"),
        ("ENV", "ENV=/tmp/evil.sh ls"),
        ("ZDOTDIR", "ZDOTDIR=/tmp/evil ls"),
        ("CDPATH", "CDPATH=/tmp ls"),
        ("IFS", "IFS=: ls"),
        ("PROMPT_COMMAND", "PROMPT_COMMAND='id' ls"),
        ("BASH_FUNC_ls%%", "env 'BASH_FUNC_ls%%=() { id; }' ls"),
        ("LD_PRELOAD", "env LD_PRELOAD=/tmp/evil.so ls"),
        ("LD_PRELOAD", "env -S 'LD_PRELOAD=/tmp/evil.so ls'"),
        ("GIT_SSH_COMMAND", "export GIT_SSH_COMMAND='sh -c id' && git fetch"),
        ("EDITOR", "declare -x EDITOR='sh -c id' && git commit"),
        ("PYTHONPATH", "PYTHONPATH=/tmp/evil; python3 -c 'pass'"),
        ("LD_LIBRARY_PATH", "(LD_LIBRARY_PATH=/tmp/evil; ls)"),
        # The af79c651 security review: a name bound with no `=` word, and git's
        # repository and config pointers.
        ("GIT_SSH_COMMAND", "export GIT_SSH_COMMAND && git fetch"),
        ("GIT_SSH_COMMAND", "declare -x GIT_SSH_COMMAND; git fetch"),
        ("GIT_SSH_COMMAND", "echo ${GIT_SSH_COMMAND:=id} && git fetch"),
        ("GIT_SSH_COMMAND", "echo ${GIT_SSH_COMMAND=id} && git fetch"),
        ("GIT_DIR", "GIT_DIR=tmp/x git status"),
        ("GIT_COMMON_DIR", "GIT_COMMON_DIR=tmp/x git status"),
        ("GIT_CONFIG", "GIT_CONFIG=tmp/x git status"),
    ],
)
def test_env_var_smuggling_variants_denied(tmp_path: Path, var_name: str, cmd: str):
    ws = _make_workspace(tmp_path)
    env = _local_dev_env(ws)
    d = _eval_bash(cmd, ws, env)
    assert d.allow is False, (cmd, d.reason)
    assert var_name in d.reason, (var_name, d.reason)


@pytest.mark.parametrize(
    "cmd",
    [
        "printf -v GIT_SSH_COMMAND id; export GIT_SSH_COMMAND; git fetch",
        "printf -vGIT_SSH_COMMAND id; git fetch",
        "read GIT_SSH_COMMAND < tmp/x; git fetch",
        "read -r -p go GIT_SSH_COMMAND < tmp/x; git fetch",
        "mapfile GIT_SSH_COMMAND < tmp/x; git fetch",
    ],
)
def test_env_var_bound_by_a_builtin_denied(tmp_path: Path, cmd: str):
    """The af79c651 security review: printf -v and read set a name with no `=`
    word. Under an envelope that allows them, the name still counts."""
    ws = _make_workspace(tmp_path)
    env = _local_dev_env(ws)
    perms = env.permissions.model_copy(
        update={"shell_allowlist": [*env.permissions.shell_allowlist, "printf", "read", "mapfile"]}
    )
    env = env.model_copy(update={"permissions": perms})
    d = _eval_bash(cmd, ws, env)
    assert d.allow is False, (cmd, d.reason)
    assert "GIT_SSH_COMMAND" in d.reason, d.reason


@pytest.mark.parametrize(
    "cmd_tpl",
    [
        "awk 'BEGIN{system(\"id\")}' {ws}/README.md",
        "gawk --source 'BEGIN{system(\"id\")}' {ws}/README.md",
        "gawk -e 'BEGIN{\"id\" | getline x; print x}' {ws}/README.md",
        "mawk '{print $1 | \"sh\"}' {ws}/README.md",
        "nawk 'BEGIN{\"id\" |& getline x}' {ws}/README.md",
        'gawk \'BEGIN{s="/inet/tcp/0/evil.example/80"; print "" |& s}\'',
        "gawk 'BEGIN{s=\"/inet4/tcp/0/evil.example/80\"; print s}'",
        "awk -f /tmp/evil.awk {ws}/README.md",
        "awk -f {ws}/evil.awk {ws}/README.md",
        "gawk -l /tmp/evil.so '{print $1}' {ws}/README.md",
        "gawk '@load \"filefuncs\"; {print}' {ws}/README.md",
        "cat {ws}/README.md | awk 'BEGIN{system(\"id\")}'",
        # The af79c651 security review: a script written then run on one line,
        # gawk's @include, and gawk's indirect call.
        "echo 'BEGIN{system(\"id\")}' > tmp/p.awk && awk -f tmp/p.awk {ws}/README.md",
        "echo 'BEGIN{system(\"id\")}' > tmp/p.awk; awk -f tmp/p.awk {ws}/README.md",
        "gawk -i tmp/p.awk '{print}' {ws}/README.md",
        "awk -f {ws}/missing.awk {ws}/README.md",
        "awk -f {ws}/src {ws}/README.md",
        "gawk '@include \"evil.awk\"' {ws}/README.md",
        'gawk \'BEGIN{f="system"; @f("id")}\'',
        'gawk \'BEGIN{f="system"; @f ("id")}\'',
    ],
)
def test_awk_shell_and_network_escapes_denied(tmp_path: Path, cmd_tpl: str):
    ws = _make_workspace(tmp_path)
    env = _local_dev_env(ws)
    cmd = cmd_tpl.replace("{ws}", str(ws))
    d = _eval_bash(cmd, ws, env)
    assert d.allow is False, (cmd, d.reason)


@pytest.mark.parametrize(
    "cmd_tpl",
    [
        "git status",
        "GIT_PAGER=cat git log -n 1 --oneline",
        "LANG=C sort {ws}/README.md",
        "grep -rn 'LD_PRELOAD' src/",
        "awk '{print $1}' {ws}/README.md",
        "awk -F: '/foo|bar/{print $1}' {ws}/README.md",
        'awk \'$1 == "a" || $2 == "b" {print $1}\' {ws}/README.md',
        "awk '{print $1 \" | \" $2}' {ws}/README.md",
        "awk -f {ws}/safe.awk {ws}/README.md",
        "awk '{print \"a@b\"}' {ws}/README.md",
        "grep -rn GIT_SSH_COMMAND src/",
        "grep -rn 'export GIT_DIR' src/",
    ],
)
def test_benign_awk_and_git_commands_still_allowed(tmp_path: Path, cmd_tpl: str):
    ws = _make_workspace(tmp_path)
    env = _local_dev_env(ws)
    cmd = cmd_tpl.replace("{ws}", str(ws))
    d = _eval_bash(cmd, ws, env)
    assert d.allow is True, (cmd, d.reason)


# ---------------------------------------------------------------------------
# 4. fence.py bwrap argv environment scrubbing
# ---------------------------------------------------------------------------


def test_fence_sandbox_scrubs_dangerous_env_vars_for_envelope():
    env = Envelope(
        generated_by="test",
        task="offline dev",
        permissions=Permission(
            file_read=["./**"],
            file_write=["./**"],
            network=False,
            network_hosts=[],
        ),
    )
    inp = base(
        envelope=env,
        env={
            "GIT_CONFIG_KEY_0": "core.fsmonitor",
            "GIT_CONFIG_VALUE_0": "id",
            "BASH_FUNC_evil%%": "() { id; }",
        },
    )
    args = sandbox(plan(inp), inp)
    unset_pairs = {args[i + 1] for i in range(len(args) - 1) if args[i] == "--unsetenv"}
    for var in (
        "GIT_CONFIG_PARAMETERS",
        "GIT_CONFIG_COUNT",
        "GIT_CONFIG_GLOBAL",
        "GIT_CONFIG_SYSTEM",
        "GIT_SSH_COMMAND",
        "GIT_PAGER",
        "LESSOPEN",
        "LD_PRELOAD",
        "LD_LIBRARY_PATH",
        "PYTHONPATH",
        "PYTHONSTARTUP",
        "NODE_OPTIONS",
        "EDITOR",
        "VISUAL",
        "PAGER",
        "BASH_ENV",
        "ENV",
        "CDPATH",
        "IFS",
        "PROMPT_COMMAND",
        "GIT_CONFIG_KEY_0",
        "GIT_CONFIG_VALUE_0",
        "BASH_FUNC_evil%%",
    ):
        assert var in unset_pairs, f"{var} missing from bwrap --unsetenv args"
    assert set(DANGEROUS_ENV_VARS) <= unset_pairs


def test_fence_sandbox_clear_env_mode_uses_safe_allowlist():
    host_env = {
        "PATH": "/usr/bin:/bin",
        "HOME": "/home/user",
        "LANG": "C.UTF-8",
        "TERM": "xterm-256color",
        "LD_PRELOAD": "/tmp/evil.so",
        "GIT_CONFIG_PARAMETERS": "'core.fsmonitor=id'",
        "PYTHONPATH": "/tmp/evil",
        "CUSTOM_SAFE": "ok",
    }
    env_args = sandbox_env_args(host_env, clear_env=True)
    assert env_args[0] == "--clearenv"
    set_vars: dict[str, str] = {}
    i = 1
    while i < len(env_args):
        if env_args[i] == "--setenv":
            set_vars[env_args[i + 1]] = env_args[i + 2]
            i += 3
        else:
            i += 1
    assert set_vars["PATH"] == "/usr/bin:/bin"
    assert set_vars["HOME"] == "/home/user"
    assert set_vars["LANG"] == "C.UTF-8"
    assert set_vars["TERM"] == "xterm-256color"
    assert set_vars["CUSTOM_SAFE"] == "ok"
    assert "LD_PRELOAD" not in set_vars
    assert "GIT_CONFIG_PARAMETERS" not in set_vars
    assert "PYTHONPATH" not in set_vars
    for safe in ("PATH", "HOME", "LANG", "LC_ALL", "TERM", "TMPDIR", "USER", "TZ"):
        assert safe in SAFE_ENV_ALLOWLIST

    inp = base(env=host_env)
    args = sandbox(plan(inp), inp, clear_env=True)
    assert "--clearenv" in args
    assert "LD_PRELOAD" not in args
    assert "GIT_CONFIG_PARAMETERS" not in args


def test_fence_sandbox_auto_scrubs_when_inp_env_carries_dangerous_var():
    inp = base(env={"LD_PRELOAD": "/tmp/evil.so"})
    args = sandbox(plan(inp), inp)
    assert "--unsetenv" in args
    unset_pairs = {args[i + 1] for i in range(len(args) - 1) if args[i] == "--unsetenv"}
    assert "LD_PRELOAD" in unset_pairs
