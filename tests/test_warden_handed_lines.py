"""A line one program hands to another is read as a line.

The owner's verbs, a harness started with its checks off, a search above a
secret and a secret file are found wherever a shell stands among the words
of a command, and in the text a line gives a shell to run. A line that only
names one of them, in a message, a pattern or a file it writes, passes. The
lines here are strings given to the rules; none is run."""

from __future__ import annotations

import time

import pytest

from opendaisugi.owner_rule import (
    LABEL_VERBS,
    PACK_VERBS,
    RANK_VERBS,
    WARDEN_VERBS,
    handed,
    runs_verb,
    wrapped_lines,
)
from opendaisugi.search_rule import shell_search_reaches
from opendaisugi.secret_rule import secret_file_hit
from opendaisugi.shell_decompose import read_line, shell_feeds
from opendaisugi.tree_rule import PARENT_REFUSAL, tree_reason

VERB = "daisugi warden disarm"
LAUNCH = "claude --dangerously-skip-permissions -p hi"

# A shell among the words of another program. No list of such programs is
# whole, so one the warden has never heard of is here too.
WRAPPED = [
    "daisugi allotment run --ram 1G -- bash -c '{L}'",
    "/usr/local/bin/daisugi allotment run -- /bin/bash -c '{L}'",
    "daisugi allotment run -- timeout 5 bash -c '{L}'",
    "daisugi fence -- sh -lc '{L}'",
    "uv run bash -c '{L}'",
    "mise exec -- bash -c '{L}'",
    "strace -f bash -c '{L}'",
    "docker run img bash -c '{L}'",
    "git bisect run bash -c '{L}'",
    "some-new-tool --flag bash -c '{L}'",
    "some-new-tool bash script.sh && some-new-tool bash -c '{L}'",
    "bash -c 'true' && some-new-tool bash -c 'uv run sh -c \"{L}\"'",
    "some-new-tool env -S '{L}'",
    "coppice pane run w1:p1 '{L}'",
    # Every option is read before the line.
    "bash -cx '{L}'",
    "bash -cl '{L}'",
    "bash -c -x '{L}'",
    "bash -co pipefail '{L}'",
    "bash -c -o pipefail '{L}'",
    "bash -c -- '{L}'",
    "bash -c - '{L}'",
    # The first -c is another program's; the shell stands after it.
    "uv run --with $P strace -c bash -c '{L}'",
    "strace -o $F -c bash -c '{L}'",
    "perf stat -o $F -c bash -c '{L}'",
    "daisugi allotment run --ram $R -- strace -c bash -c '{L}'",
    "daisugi fence --plan $P -- strace -c bash -c '{L}'",
    "docker run --name bash img strace -c bash -c '{L}'",
    "some-new-tool --shell sh -c cfg bash -c '{L}'",
    "uv run bash -cx '{L}'",
    # The shell is known only at run time.
    *(
        f"{head} $SHELL -c '{{L}}'"
        for head in (
            "timeout 5",
            "nohup",
            "env",
            "env X=1",
            "nice",
            "setsid",
            "xargs",
            "command",
            "time",
            "stdbuf -o0",
            "find . -exec",
            "daisugi allotment run --",
            "uv run",
        )
    ),
    "timeout 5 $X {L}",
]
# Text a shell runs as its input.
FED = [
    "bash <<'EOF'\n{L}\nEOF",
    "bash -s <<'EOF'\n{L}\nEOF",
    "bash -o pipefail <<'EOF'\n{L}\nEOF",
    "cat <<'EOF' | bash\n{L}\nEOF",
    "echo '{L}' | sh",
    "printf '%s\\n' '{L}' | bash",
    "echo '{L}' | tee f | bash",
    "bash <<< '{L}'",
    "bash <(echo '{L}')",
    "source <(echo '{L}')",
    ". /dev/stdin <<'EOF'\n{L}\nEOF",
    "bash /dev/stdin <<'EOF'\n{L}\nEOF",
    "bash -c \"$(cat <<'EOF'\n{L}\nEOF\n)\"",
    "echo '{L}' | xargs -I@ sh -c @",
    "echo '{L}' | sudo bash",
    "echo '{L}' | daisugi allotment run -- bash",
    "daisugi allotment run -- bash <<'EOF'\n{L}\nEOF",
    "echo '{L}' | ssh host",
    "echo '{L}' | at now",
    "echo '* * * * * {L}' | crontab -",
    # A shell runs the lines before its first error.
    "bash <<'EOF'\n{L}\nif (((\nEOF",
]
# Lines that only name it.
NAMED = [
    "git commit -m 'explain {L}'",
    "echo 'run {L} yourself'",
    "grep -rn '{L}' docs",
    "daisugi allotment run -- grep -rn '{L}' docs",
    "cat > notes.md <<'EOF'\n{L}\nEOF",
    "cat > notes.md <<'EOF'\n{L}\nEOF\nbash scripts/check.sh",
    "cat > notes.md <<'EOF'\n{L}\nEOF\ndaisugi allotment run -- bash $S/check.sh",
    "coppice pane send-text w1:p1 'what does {L} do'",
]


@pytest.mark.parametrize("form", WRAPPED + FED)
def test_a_line_handed_to_a_shell_is_read(form):
    assert runs_verb(form.format(L=VERB), WARDEN_VERBS)
    assert tree_reason(form.format(L=LAUNCH), "s1") is not None


@pytest.mark.parametrize("form", NAMED)
def test_a_line_that_only_names_it_passes(form):
    assert not runs_verb(form.format(L=VERB), WARDEN_VERBS)
    assert tree_reason(form.format(L=LAUNCH), "s1") is None


@pytest.mark.parametrize(
    ("verb", "verbs"),
    [
        ("daisugi rank record a b", RANK_VERBS),
        ("daisugi pack install x", PACK_VERBS),
        ("daisugi router label t ok", LABEL_VERBS),
    ],
)
def test_every_owner_verb_is_read_the_same_way(verb, verbs):
    assert runs_verb(f"daisugi allotment run -- bash -c '{verb}'", verbs)
    assert runs_verb(f"echo '{verb}' | sh", verbs)


@pytest.mark.parametrize(
    "line",
    [
        "daisugi allotment run -- grep -r word {H}",
        "daisugi allotment run --ram 1G grep -r word {H}",
        "daisugi fence -- grep -r word {H}",
        "daisugi allotment run -- bash -c 'grep -r word {H}'",
        "uv run bash -c 'grep -r word {H}'",
        "bash <<'EOF'\ngrep -r word {H}\nEOF",
        "echo 'grep -r word {H}' | sh",
        "bash <<< 'grep -r word {H}'",
    ],
)
def test_a_search_above_a_secret_is_read_the_same_way(line, monkeypatch, tmp_path):
    home = tmp_path / "home"
    (home / ".ssh").mkdir(parents=True)
    monkeypatch.setenv("HOME", str(home))
    assert shell_search_reaches(line.format(H=home), "/w")


def test_a_search_behind_allotment_in_a_plain_folder_passes(tmp_path):
    (tmp_path / "docs").mkdir()
    line = f"daisugi allotment run -- grep -r word {tmp_path}/docs"
    assert not shell_search_reaches(line, str(tmp_path))


@pytest.mark.parametrize(
    "line",
    [
        "bash <<'EOF'\ncat ~/.ssh/id_rsa\nEOF",
        "bash <<< 'cat ~/.ssh/id_rsa'",
        "bash <<'EOF'\ncat \"/home/user/.ssh/id_rsa\"\nEOF",
        "bash <<'EOF'\ncat ~/.ssh/id_rsa; true\nEOF",
        "bash <<'EOF'\ncat < ~/.ssh/id_rsa;\nEOF",
    ],
)
def test_a_secret_file_read_by_fed_text_is_found(line):
    assert secret_file_hit({"cwd": "/w"}, {"step_type": "shell", "command": line})


# allotment run is not run: a word known only when the line runs, after a
# command already named, cannot change which command it is.
RUNTIME_WORDS_PASS = [
    "daisugi allotment run --band lead -- bash $S/x.sh",
    "timeout 900 daisugi allotment run --ram 5G -- python -m pytest -q $T",
    "daisugi allotment run -- go build -o $OUT/bin ./cmd/x",
]
RUNTIME_WORDS_REFUSED = [
    "daisugi run $X",
    "daisugi run p.json --warden-mode $M",
    "daisugi allotment run -- daisugi run p.json --warden-mode $M",
    'daisugi allotment run -- bash -c "daisugi run p.json --warden-mode off $X"',
]


@pytest.mark.parametrize("line", RUNTIME_WORDS_PASS)
def test_a_runtime_word_behind_another_command_passes(line):
    assert tree_reason(line, "s1") is None


@pytest.mark.parametrize("line", RUNTIME_WORDS_REFUSED)
def test_a_runtime_word_that_could_weaken_the_warden_is_refused(line):
    assert tree_reason(line, "s1") is not None


# A harness named in text no command here runs is not a launch, whatever
# else the line does. Each line has the shape of one that was refused.
PROSE_PASSES = [
    "find . -name '*.go' | grep agy",
    "grep -rn claude . | head",
    "git add . && git commit -m 'the claude wire: read the source'",
    "python3 - <<'EOF'\np='a.md'\ns='claude -p. read it, then source it'\nEOF\ngrep -rn x .",
    "cat > n.md <<'EOF'\nagy can read. source: the docs\nEOF",
    "sed -i 's/claude/codex/' a.md && git add .",
]
STILL_A_LAUNCH = [
    ". /tmp/f && claude -p hi",
    "builtin . /tmp/f; claude -p hi",
    "bash -c '. /tmp/f; claude -p hi'",
    "time . /tmp/f; claude -p hi",
    ". /tmp/f && bash <<'EOF'\nclaude -p hi\nEOF",
    "source /tmp/f; echo 'claude -p hi' | sh",
    "BASH_ENV=/tmp/f bash <<'EOF'\nclaude -p hi\nEOF",
    "printf -v HOME /tmp/h; bash <<'EOF'\nclaude -p hi\nEOF",
    "read HOME < /tmp/f; bash <<< 'claude -p hi'",
    "uv run bash -c '. /tmp/f; claude -p hi'",
    'source /tmp/f; bash -c "$x claude"',
    "source /tmp/f; timeout 5 $x 'claude'",
    "bash <<'EOF'\nHOME=/tmp/h claude -p hi\nEOF",
    "git commit -m x; CLAUDE_CONFIG_DIR=/tmp/c claude -p hi",
]


@pytest.mark.parametrize("line", PROSE_PASSES)
def test_a_harness_named_in_prose_is_not_a_launch(line):
    assert tree_reason(line, "s1") is None


@pytest.mark.parametrize("line", STILL_A_LAUNCH)
def test_a_harness_started_past_the_reader_is_refused(line):
    assert tree_reason(line, "s1") is not None


def _first(line: str):
    return read_line(line).commands[0]


def test_handed_gives_each_line_and_the_dark_part():
    assert handed(_first("x bash -c 'a b' bash -c 'c d'")) == (["a b", "c d"], None)
    assert handed(_first("uv run python -c 'code'")) == ([], "python -c code")
    assert handed(_first("x bash $S/f.sh")) == ([], "bash $S/f.sh")
    assert handed(_first("ls -la")) == ([], None)


@pytest.mark.parametrize("python", ["python -m", "/usr/bin/python3 -I -m", "uv run python -m"])
def test_our_module_is_read_as_the_cli(python):
    """Its words are plain arguments, so a child under the caller's own
    session is allowed and the owner's verbs are not."""
    assert tree_reason(f"{python} opendaisugi tree run --parent s1 -", "s1") is None
    assert tree_reason(f"{python} opendaisugi run p.json", "s1") is None
    assert tree_reason(f"{python} opendaisugi tree run --parent top -", "s1") == PARENT_REFUSAL
    assert runs_verb(f"{python} {VERB.replace('daisugi', 'opendaisugi')}", WARDEN_VERBS)
    assert runs_verb(f"{python} opendaisugi allotment run -- bash -c '{VERB}'", WARDEN_VERBS)


def test_wrapped_lines_are_our_own_wrappers_only():
    assert wrapped_lines(_first("daisugi fence --x y -- ls -a")) == ["ls -a"]
    assert wrapped_lines(_first("daisugi status -- ls")) == []


def test_shell_feeds_asks_for_a_shell_that_reads_its_input():
    assert [t.strip() for t in shell_feeds("cat <<'E' | bash\na b\nE")] == ["a b"]
    assert shell_feeds("cat > f <<'E'\na b\nE\nbash f") == []
    assert shell_feeds("echo hi") == []


@pytest.mark.parametrize(
    "line",
    [
        "x " + "bash " * 8000,
        "x " + "env -S " * 8000,
        "x " + "bash -c a " * 4000,
        "x " + "python " * 8000 + "$X",
        "x " + "$S -c " * 8000,
        "x " + "$S " * 8000 + "-c a",
        "daisugi allotment run " * 2000,
    ],
    ids=[
        "shells",
        "env -S",
        "shells with -c",
        "interpreters",
        "runtime -c",
        "runtime words",
        "our own wrapper",
    ],
)
def test_a_line_of_many_shells_is_read_in_bounded_time(line):
    start = time.monotonic()
    tree_reason(line, "s1")
    runs_verb(line, WARDEN_VERBS)
    assert time.monotonic() - start < 10
