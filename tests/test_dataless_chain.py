"""The data a line writes is cut out before the standing rules read it
. A heredoc at the end of an && chain was missed: the bash
grammar puts the redirect on the whole list, while bash binds it to the
last command (the 13 Nov false refusals). The Go twin is
clients/go/internal/shell/dataless_chain_test.go.
"""

from __future__ import annotations

import pytest

from opendaisugi.shell_decompose import dataless, parser_available

pytestmark = pytest.mark.skipif(not parser_available(), reason="no bash parser")

Q = "'"
BODY = "MARKER\n"


def hd(head: str, tail: str = "") -> str:
    return f"{head} <<{Q}EOF{Q}\n{BODY}EOF" + tail


CUT = {
    "alone": hd("cat > t.txt"),
    "end of a chain": hd("cd /w && cat > t.txt"),
    "end of a longer chain": hd("cd /w && grep -n x a.go && cat > t.txt"),
    "end of a chain, more lines after": hd("cd /w && cat > t.txt", "\ncd .. && go test ./w"),
    "tee at the end of a chain": hd("cd /w && tee t.txt > /dev/null"),
}

KEPT = {
    "a shell reads it": hd("cd /w && bash"),
    "a shell reads it, alone": hd("sh"),
    "piped to a shell": hd("cd /w && cat", " | sh"),
    "the heredoc is not on the last command": "cd /w && cat > t.txt <<EOF && ls\nMARKER\nEOF",
    "an || chain": hd("cd /w || cat > t.txt"),
    "code in an open heredoc": "cd /w && cat > t.txt <<EOF\n$(MARKER)\nEOF",
}


@pytest.mark.parametrize("line", CUT.values(), ids=CUT.keys())
def test_the_body_is_cut(line):
    assert "MARKER" not in dataless(line)


@pytest.mark.parametrize("line", KEPT.values(), ids=KEPT.keys())
def test_the_body_is_kept(line):
    assert "MARKER" in dataless(line)


# A sed script made only of s commands with plain flags writes data: the
# replacement text is never run. Any other script (e, w, r, a double-quoted
# script, a script file) keeps the line whole.
SED_CUT = {
    "in place": "sed -i 's/a/MARKER/g' f",
    "with -e and another delimiter": "sed -i -e 's|a|MARKER|' f",
    "two s commands, at the end of a chain": "cd /w && sed -i 's/x/MARKER/; s/y/z/2' f",
    "an escaped delimiter": "sed -i 's/a\\/b/MARKER/I' f",
}

SED_KEPT = {
    "the e flag runs the result": "sed -i 's/a/MARKER/e' f",
    "the w flag writes a file": "sed -i 's/a/MARKER/w out' f",
    "an e command": "sed 'e MARKER' f",
    "piped to a shell": "sed 's/a/MARKER/' f | sh",
    "a double-quoted script": 'sed -i "s/a/MARKER/" f',
    "a script file": "sed -f MARKER.sed f",
    "not an s command": "sed -i '1i MARKER' f",
}


@pytest.mark.parametrize("line", SED_CUT.values(), ids=SED_CUT.keys())
def test_a_plain_sed_script_is_cut(line):
    assert "MARKER" not in dataless(line)


@pytest.mark.parametrize("line", SED_KEPT.values(), ids=SED_KEPT.keys())
def test_any_other_sed_script_is_kept(line):
    assert "MARKER" in dataless(line)


def test_a_sed_delimiter_outside_ascii_keeps_the_script():
    # Go reads bytes: both ports keep a script with a non-ASCII delimiter.
    assert "MARKER" in dataless("sed -i 's§a§MARKER§' f")


# The security review of 7994ceec: bash evaluates arithmetic, and arithmetic expands
# a variable's value, so with x='a[$(cmd)]' each form below runs cmd. In
# data that bash expands (an unquoted heredoc body, a double-quoted echo
# word) only a plain $x or ${x} stays data.
SET = "x='a[$(MARKER)]' && "
EXPANDS = {
    "arithmetic": "$((x))",
    "old arithmetic": "$[x]",
    "a subscript": "${a[x]}",
    "a substring offset": "${s:x}",
    "a substring length": "${s:0:x}",
    "an array slice": "${a[@]:x}",
    "indirection": "${!x}",
}


@pytest.mark.parametrize("form", EXPANDS.values(), ids=EXPANDS.keys())
def test_an_expansion_that_can_run_code_keeps_a_heredoc_body(form):
    line = SET + f"cat > t.txt <<EOF\n{form} MARKER\nEOF"
    assert dataless(line).count("MARKER") == 2


@pytest.mark.parametrize("form", EXPANDS.values(), ids=EXPANDS.keys())
def test_an_expansion_that_can_run_code_keeps_an_echo_word(form):
    assert dataless(SET + f'echo "{form} MARKER" > t.txt').count("MARKER") == 2


@pytest.mark.parametrize("form", ["$x", "${x}"])
def test_a_plain_expansion_stays_data(form):
    assert dataless(f"cat > t.txt <<EOF\n{form} MARKER\nEOF").count("MARKER") == 0
    assert dataless(f'echo "{form} MARKER" > t.txt').count("MARKER") == 0


# Security review: cut only sed's script, never a file operand spelled like one.
SED_ONLY_SCRIPT = {
    "a file operand like a script": ("sed -i 's/a/b/' 's.x.MARKER.'", 1),
    "the script after -e, a file after it": ("sed -i -e 's/a/MARKER/' 's.x.y.MARKER.'", 1),
    "two -e scripts": ("sed -e 's/a/MARKER/' -e 's/c/MARKER/' f", 0),
    "-l takes a number before the script": ("sed -n -l 5 's/a/MARKER/' f", 0),
    "after --, the first operand is the script": ("sed -- 's/a/MARKER/' 's.x.MARKER.'", 1),
}


@pytest.mark.parametrize("line,left", SED_ONLY_SCRIPT.values(), ids=SED_ONLY_SCRIPT.keys())
def test_only_the_sed_script_is_cut(line, left):
    assert dataless(line).count("MARKER") == left


# A grep pattern is matched, never run and never stored: it is data. Each
# -e or --regexp operand is a pattern, or with neither (and no -f) the
# first operand that is not an option. A pattern file (-f) and every file
# operand stay (cmd-2cee24265d08179f, a grep for a route's name).
GREP_CUT = {
    "the first operand": ("grep -rn MARKER src", 0),
    "a quoted pattern, piped on": ("grep -rln 'MARKER' --include=*.go src | head", 0),
    "after options with values": ("grep -m 5 -A 2 --include '*.go' MARKER src", 0),
    "options after the pattern": ("grep MARKER src -rn", 0),
    "-e and --regexp": ("grep -e MARKER --regexp MARKER src", 0),
    "an -e in a cluster": ("grep -rne MARKER src", 0),
    "egrep": ("egrep 'a|MARKER' f", 0),
    "a context count": ("grep -5 MARKER f", 0),
    "after --": ("grep -- MARKER f", 0),
}

GREP_KEPT = {
    "a file operand after -e": ("grep -e x MARKER", 1),
    "a pattern file": ("grep -f MARKER f", 1),
    "a pattern file in a cluster": ("grep -rf MARKER f", 1),
    "--file": ("grep --file MARKER f", 1),
    "a file operand after the pattern": ("grep x MARKER", 1),
    "a pattern attached to -e": ("grep -eMARKER f", 1),
    "--regexp= attached": ("grep --regexp=MARKER f", 1),
    "code in the pattern": ('grep "$(MARKER)" f', 1),
    "an unknown short option": ("grep -J MARKER f", 1),
    "an unknown long option": ("grep --frobnicate MARKER f", 1),
    "a quoted option": ("grep '-f' MARKER f", 1),
    "POSIXLY_CORRECT stops option permutation": ("POSIXLY_CORRECT=1 grep x -e MARKER f", 1),
    "rg is not grep": ("rg MARKER src", 1),
    # bash may change these words before grep sees them, so which word is
    # the pattern is not known: $o may be -f, a brace or a glob may become
    # several words, \-f is -f.
    "an unquoted expansion may be an option": ("grep $o -e x MARKER", 1),
    "an unquoted expansion as the pattern": ("grep -e $p MARKER", 1),
    "a brace": ("grep {-f,MARKER} f", 1),
    "a backslash before an option": ("grep \\-f MARKER f", 1),
    "a pattern a glob may split": ("grep -e MARKER* f", 1),
    # grep prints lines that hold the pattern's text, so the text is cut
    # only when grep's output reaches nothing that acts on it: the
    # terminal, through plain filters.
    "piped into xargs": ("grep -rho MARKER src | head -1 | xargs rm", 1),
    "piped into sort": ("grep -rn MARKER src | sort", 1),
    "into a file": ("grep -rn MARKER src > out.txt", 1),
    "into a file through a filter": ("grep -rn MARKER src | head > out.txt", 1),
    "in a substitution": ('rm "$(grep -o MARKER f)"', 1),
    "stderr into a file": ("grep -rn MARKER src 2> err.txt", 1),
}

GREP_PRINTS = {
    "stderr dropped, filtered": ("grep -rn MARKER src 2>/dev/null | grep -v _test | head -5", 0),
    "stderr joined": ("grep -rn MARKER src 2>&1 | tail -3", 0),
    "a count": ("grep -c MARKER f | wc -l", 0),
}


@pytest.mark.parametrize("line,left", GREP_PRINTS.values(), ids=GREP_PRINTS.keys())
def test_a_grep_pattern_printed_through_filters_is_cut(line, left):
    assert dataless(line).count("MARKER") == left


@pytest.mark.parametrize("line,left", GREP_CUT.values(), ids=GREP_CUT.keys())
def test_a_grep_pattern_is_cut(line, left):
    assert dataless(line).count("MARKER") == left


@pytest.mark.parametrize("line,left", GREP_KEPT.values(), ids=GREP_KEPT.keys())
def test_a_grep_file_operand_is_kept(line, left):
    assert dataless(line).count("MARKER") == left
