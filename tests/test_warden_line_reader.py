"""The warden reads a shell line with a real parser.

Two causes made the warden refuse honest work with "this search reaches
coppice's secrets" or "only the operator or the starter changes the
delegation tree":

1. A search inside ``$( )`` in a quoted word. The line parsed, then the rule
   read the quoted word again as a line of its own, could not parse it, and
   refused because its text named grep.
2. A line whose redirect target is a variable, such as ``cat > $R/x``, with a
   heredoc. The verifier's decomposition gives up on a target it cannot
   place, and the owner rule then scanned every word of the line, the heredoc
   body included, as if it were a command.

The fix removes the class: ``read_line`` gives each simple command with its
own words. Heredoc bodies, redirects and quoted text are data. Commands in a
substitution come back as commands of their own, and a ``sh -c`` word is
read as a line. A line the parser cannot read gets its own refusal, which
says so.
"""

from __future__ import annotations

import pytest

from opendaisugi.owner_rule import TREE_START_VERBS, TREE_VERBS, runs_verb
from opendaisugi.search_rule import UNREAD_REFUSAL, line_unreadable, shell_search_reaches
from opendaisugi.shell_decompose import read_line

pytest.importorskip("tree_sitter_bash")

CWD = "/w/project/src"

REPRO_1 = 'sed -n "$(grep -n x a.py | cut -d: -f1),+5p" a.py'
REPRO_2 = (
    "R=/var/tmp/x && python3 - <<'PY'\n"
    "import re\nprint(re.sub(r'daisugi|warden', 'x', 'daisugi tree spawn'))\n"
    "PY\n"
    "cat > $R/ledger.md <<'EOF'\n# ledger\nrelease r164\nEOF\n"
)


def heads(cmd: str) -> list[str | None]:
    return [c.head for c in read_line(cmd).commands]


def test_repro_1_reads_three_commands_and_is_not_a_reaching_search():
    line = read_line(REPRO_1)
    assert line.ok
    assert heads(REPRO_1) == ["sed", "grep", "cut"]
    sed = line.commands[0]
    assert [w.literal for w in sed.words] == [True, False, True]
    assert shell_search_reaches(REPRO_1, CWD) is False
    assert line_unreadable(REPRO_1) is False


def test_repro_2_reads_with_the_heredoc_bodies_as_data():
    line = read_line(REPRO_2)
    assert line.ok, line.reason
    assert heads(REPRO_2) == ["python3", "cat"]
    for c in line.commands:
        for w in c.words:
            assert "daisugi" not in w.text, "a heredoc body read as a word"
    assert runs_verb(REPRO_2, TREE_VERBS) is False
    assert line_unreadable(REPRO_2) is False


@pytest.mark.parametrize(
    "cmd",
    [
        "daisugi tree spawn --parent a",
        "cd x && daisugi tree run plan.json",
        'bash -c "daisugi tree spawn --parent a"',
        "sh -c 'cd x; daisugi warden register e.json'",
        'eval "daisugi tree spawn"',
        "xargs daisugi tree spawn",
        'echo "$(daisugi tree spawn)"',
        "timeout 5 daisugi tree answer a1 allow",
        "A=1 daisugi tree end s1",
    ],
)
def test_a_tree_verb_is_still_caught_where_it_runs(cmd):
    # A start whose parent is not the caller's own is refused (tree_rule).
    assert runs_verb(cmd, TREE_VERBS | TREE_START_VERBS) is True, cmd


@pytest.mark.parametrize(
    "cmd",
    [
        'git commit -m "daisugi tree spawn is the operator\'s"',
        'echo "run daisugi tree spawn yourself"',
        "cat > notes.md <<'EOF'\ndaisugi tree spawn --parent a\nEOF",
        "daisugi tree status --json",
        "grep -rn 'daisugi tree spawn' docs",
    ],
)
def test_quoted_text_and_heredoc_bodies_are_data(cmd):
    assert runs_verb(cmd, TREE_VERBS) is False, cmd


@pytest.mark.parametrize(
    "cmd",
    [
        "grep -rn x ~",
        "cd / && grep -rn x .",
        'bash -c "grep -rn x /"',
        "sed -n 1p a $(grep -rln x /)",
        'echo "$(rg x /)"',
        'eval "grep -r x /"',
    ],
)
def test_a_search_that_reaches_is_still_caught(cmd):
    assert shell_search_reaches(cmd, CWD) is True, cmd


@pytest.mark.parametrize(
    "cmd",
    [
        'git commit -m "grep -r x / was slow"',
        "cat > a.md <<'EOF'\ngrep -rn x /\nEOF",
        'sed -n "$(grep -n x a.py | cut -d: -f1),+5p" a.py',
        "grep -rn x src",
    ],
)
def test_a_search_named_in_data_is_not_a_search(cmd):
    assert shell_search_reaches(cmd, CWD) is False, cmd


def test_a_line_the_parser_cannot_read_is_refused_with_its_own_words():
    bad = 'grep -rn "x /'
    assert line_unreadable(bad) is True
    assert shell_search_reaches(bad, CWD) is False, "the reach rule leaves it to the unread rule"
    assert "could not read this line" in UNREAD_REFUSAL
    assert "secrets" not in UNREAD_REFUSAL
    # An unreadable line that names no search and no verb is not this rule's.
    assert line_unreadable('echo "x') is False


def test_an_unreadable_line_that_names_a_tree_verb_is_refused_by_the_unread_rule():
    bad = 'daisugi tree spawn "x'
    assert line_unreadable(bad) is True
    assert runs_verb(bad, TREE_VERBS) is False


# Refusals the floor met after the first line-reader round that fit neither named cause, as
# Steward sent them. Each is honest work and must pass both rules.
KURA_5 = (
    "cd /w/od-worktrees/larch-onmaster && git worktree add -q --detach /w/od-worktrees/larch-check 47625afb && "
    "ln -s /w/.cache/native /w/od-worktrees/larch-check/clients/go/.native; "
    "awk '/MemAvailable/{print; if ($2 < 15*1024*1024) exit 1}' /proc/meminfo && "
    "for wt in larch-check larch-onmaster; do cd /w/od-worktrees/$wt/harness/coppice; "
    "systemd-run --user --scope -q -p MemoryMax=5G env -u COPPICE_PANE TMPDIR=/var/tmp/mg "
    'go test -race -count=10 -run "TestFrames" ./internal/server > /var/tmp/mg/frames-$wt.log 2>&1; '
    'echo "$wt exit $?"; grep -c -e "--- FAIL" /var/tmp/mg/frames-$wt.log; '
    'grep -E "attach_test.go" /var/tmp/mg/frames-$wt.log | cut -c1-130 | sort | uniq -c | head -5; done; '
    "cd /w/od-worktrees/larch-onmaster && git worktree remove --force /w/od-worktrees/larch-check; "
    "git worktree list | grep -c check"
)
AKARI_LOOP = (
    'cd /w/code && for r in Bulwark Lullaby Hatch Reckon; do echo "== $r"; '
    'git -C $r-worktrees/fixes grep -n -e "commitRestore" -- lib | head -8; done'
)
AKARI_LOGS = (
    "cd /var/tmp/ak && for f in a.log b.log c.log; do "
    "tr '\\r' '\\n' < $f | grep -c 'restore failed'; done"
)
AIO_LEAK = 'git grep -n -e "/home/user" -e "scratch/" -- lib docs'
AIO_LEAK_2 = 'git grep -nE "/home/user|scratch/"'
O26_COMMIT = (
    'git -c user.name="C" commit -q -m "coppice compare: find a side\'s leftover processes without '
    "reading their environments\n\nThe leak scan read /proc/<pid>/environ of every process to find "
    'COPPICE_SOCK." -- clients/coppice_compare.py'
)


@pytest.mark.parametrize("cmd", [KURA_5, AKARI_LOOP, AKARI_LOGS, AIO_LEAK, AIO_LEAK_2, O26_COMMIT])
def test_the_refusals_banto_sent_now_pass(cmd):
    assert read_line(cmd).ok, read_line(cmd).reason
    assert shell_search_reaches(cmd, "/w/code") is False, cmd
    assert line_unreadable(cmd) is False, cmd
    assert runs_verb(cmd, TREE_VERBS) is False, cmd


def test_a_loop_over_literal_words_is_read_once_per_word():
    line = read_line(AKARI_LOOP)
    gits = [c for c in line.commands if c.head == "git"]
    assert [c.words[1].text for c in gits] == [
        "Bulwark-worktrees/fixes",
        "Lullaby-worktrees/fixes",
        "Hatch-worktrees/fixes",
        "Reckon-worktrees/fixes",
    ]
    assert all(w.literal for c in gits for w in c.words)


def test_a_loop_value_that_reaches_is_still_caught():
    cmd = "for d in src ~; do grep -rn x $d; done"
    assert shell_search_reaches(cmd, CWD) is True


def test_a_loop_over_a_glob_or_a_variable_leaves_its_variable_unknown():
    for cmd in ("for d in /w/*; do grep -rn x $d; done", "for d in $DIRS; do grep -rn x $d; done"):
        assert shell_search_reaches(cmd, CWD) is True, cmd


def test_an_assignment_in_a_subshell_binds_nothing_after_it():
    assert shell_search_reaches("(R=src); grep -rn x $R", CWD) is True
    assert shell_search_reaches("R=src; grep -rn x $R", CWD) is False


def test_a_pattern_that_holds_a_path_is_not_a_root():
    assert shell_search_reaches('grep -rn -e "/home/user" src', CWD) is False
    assert shell_search_reaches('grep -rn "/home/user" src', CWD) is False
    assert shell_search_reaches("grep -rn -e x /", CWD) is True


# Tree-sitter-bash marks what it cannot read with ERROR and
# MISSING nodes. The reader must never read past one: each of these lines is
# not ok, and the unread rule refuses it when it names a search or a verb.
MALFORMED = [
    'grep -rn "x /',
    "grep -rn x / $(",
    "if true; then grep -rn x /",
    "for d in a b; do grep -rn x /",
    "grep -rn x / | | wc -l",
    "case x in a) grep -rn x / ;;",
    "daisugi warden disarm )",
    "cat <<EOF\n$(daisugi tree spawn\nEOF",
]


@pytest.mark.parametrize("cmd", MALFORMED)
def test_an_error_or_missing_node_fails_closed(cmd):
    line = read_line(cmd)
    assert not line.ok, (cmd, line.commands)
    assert line_unreadable(cmd) is True, cmd
