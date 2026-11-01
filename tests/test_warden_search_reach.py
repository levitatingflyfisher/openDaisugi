"""The search rule refuses a search that can reach, not a word that names one.

On an audit floor, 8 and 9 November 2026, lines the shell parser cannot read
(a loop, a heredoc, a command substitution) were refused when they held the
word grep or find anywhere: in a pattern, a commit message, a JSON document.
The rule still denies in every mode. These cases hold it to searches whose
root can reach coppice's secrets: the commands as they were typed, or as close
as the record has them, and beside them the searches that must still be denied.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

PANE_REFUSAL = "a pane can propose. It cannot allow."
FLOOR_REFUSAL = "this is the floor's own config. Edit it yourself."
SEARCH_REFUSAL = "this search reaches coppice's secrets. Search a narrower directory."
STANDING = {PANE_REFUSAL, FLOOR_REFUSAL, SEARCH_REFUSAL}
HOME = str(Path.home())
DATA = HOME + "/.opendaisugi/coppice"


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


def _bash(command: str, cwd: str | None = "/work") -> dict:
    p = {"tool_name": "Bash", "tool_input": {"command": command}, "session_id": "s1"}
    if cwd is not None:
        p["cwd"] = cwd
    return p


def _mcp(tool: str, args: dict, cwd: str | None = "/work") -> dict:
    p = {"tool_name": tool, "tool_input": args, "session_id": "s1"}
    if cwd is not None:
        p["cwd"] = cwd
    return p


def _reason(payload: dict, env: Envelope, mode: str = "enforce") -> str:
    return evaluate_call(payload, env, mode=mode).reason


# --- the search rule: a search that can reach, not a word that names one -----

# A lead's refused command, 9 November, as typed but for the address.
_TOMS_LOOP = (
    'for p in app-a app-b app-c; do echo "$p: $(curl -sS --max-time 15 '
    "http://192.0.2.10:8090/$p/ | grep -c -E 'example\\.com')\"; done"
)

_NOT_A_SEARCH_THAT_REACHES = [
    _TOMS_LOOP,
    # A lead's, 9 November: the pattern holds the words "cannot find".
    "go test ./cmd/daisugi 2>&1 | grep -E "
    r"'^(ok|FAIL|--- FAIL|panic|\s+[a-z_]+_test\.go|#|.*undefined|.*cannot find)' "
    "| cut -c1-300 | head -30",
    # The steward's, 8 November, in outline: an envelope written with a
    # heredoc whose JSON lists grep and find as allowed commands.
    "S=/work/scratch\ngit log -1 --format=%h\ncat > $S/envelope.json <<'EOF'\n"
    '{"permissions": {"shell_allowlist": ["git", "grep", "find", "rg"]}}\nEOF\n'
    "coppice pane read w1:p63 | tail -20 | cut -c1-200",
    # A lead's, 8 November, in outline: a signer check and two copies.
    "apksigner verify --print-certs a.apk | grep 'SHA-256' && aapt2 dump badging a.apk | head -1 "
    "&& cp a.apk /work/dl/ && sha256sum a.apk",
    # A lead's, 9 November, in outline: a commit message that talks of searches.
    'git commit -m "warden: the search rule refused a grep; find the rule and narrow it (rg too)"',
    # A lead's, 9 November, in outline: a script in a heredoc and a grep of named files.
    "python3 - <<'EOF'\nprint('find me')\nEOF\ngrep -n TODO a.md b.md c.md",
    # A non-recursive grep of a variable is no tree search.
    'f=/work/notes.md; grep -n TODO "$f"',
    # A recursive search of a narrow directory, in a line the parser cannot read.
    "for d in src tests; do grep -rn TODO /work/repo/src 2>/dev/null | head -3; done",
    # A loop over literal words is read once per word, so its
    # variable is known: /work/a and /work/b reach nothing.
    'for d in a b; do grep -r token "$d"; done',
    # A lead's, 9 November, as typed but for the middle: a wait loop, then a
    # test run whose output goes through a grep with "cannot find" in its pattern.
    'while :; do busy=0; for d in /sys/fs/cgroup/run-*.scope; do [ "$(cat "$d/memory.max" '
    '2>/dev/null)" = max ] || busy=1; done; [ "$busy" = 0 ] && break; sleep 10; done; '
    "go test -C /work/repo/clients/go -p 1 -count=1 ./cmd/daisugi 2>&1 | grep -E "
    r"'^(ok|FAIL|--- FAIL|panic|\s+[a-z_]+_test\.go|#|.*undefined|.*cannot find)' "
    "| cut -c1-300 | head -30",
]


@pytest.mark.parametrize("command", _NOT_A_SEARCH_THAT_REACHES)
@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_a_line_that_only_names_a_search_program_is_not_a_search(allow_all, command, mode):
    assert _reason(_bash(command, cwd="/work/repo"), allow_all, mode) not in STANDING, command


_STILL_A_SEARCH_THAT_REACHES = [
    # In a line the parser cannot read, the search is found all the same.
    ("for d in a b; do grep -r token ~; done", "/work"),
    ("x=$(rg token /)", "/work"),
    ("echo start; if true; then grep -rn key $HOME; fi", "/work"),
    ("cat > /tmp/x <<'EOF'\nhello\nEOF\nrg token ~/.opendaisugi", "/work"),
    ("while read f; do ag secret; done < list", HOME),
    # Its root cannot be placed: refused, as in a line the parser can read.
    ('for d in $DIRS; do grep -r token "$d"; done', "/work"),
    ("for d in a b; do grep -r token sub; done", None),
    # Inside a quoted line, two levels deep, and past that on the name alone.
    ("sh -c 'for d in a; do grep -r token ~; done'", "/work"),
    # A line the rule cannot read at all that names a guarded directory.
    (f'if grep -q x <<<"$(cat {DATA}/web.json)"; then echo y; fi', "/work"),
]


@pytest.mark.parametrize("command,cwd", _STILL_A_SEARCH_THAT_REACHES)
@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_a_search_that_can_reach_is_still_denied_in_every_mode(allow_all, command, cwd, mode):
    decision = evaluate_call(_bash(command, cwd=cwd), allow_all, mode=mode)
    assert decision.allow is False, command
    # The warden-state invariant runs before the search rule and may refuse
    # a line that names the data dir first.
    assert decision.reason in STANDING or decision.reason.startswith(
        "the warden's own state is under"
    ), command


def test_a_commit_message_is_a_message_for_people(allow_all):
    """As for the floor rule: a git -m value is words, not a command line."""
    command = 'git commit -m "grep -r token ~ was the line the rule refused"'
    assert _reason(_bash(command, cwd="/work/repo"), allow_all) not in STANDING
