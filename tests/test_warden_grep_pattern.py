"""A grep for the phone's answer route is a search, not an allow
(cmd-2cee24265d08179f, 15 Nov). The pane rule's web door matched the
route's name inside the grep pattern. The standing rules now read the
line with the pattern cut out (shell_decompose.dataless); a line that
sends a request to the route is still refused. The Go twin is
clients/go/internal/warden/grep_pattern_test.go.
"""

from __future__ import annotations

import pytest

from opendaisugi.pane_rule import pane_rule_hit
from opendaisugi.shell_decompose import dataless, parser_available

pytestmark = pytest.mark.skipif(not parser_available(), reason="no bash parser")

ROUTE = "/api/ask/" + "answer"
CWD = "/home/u/code/lead"

# The refused line.
REFUSED = (
    "cd /home/u/code/openDaisugi && grep -rn "
    '"tap on the phone\\|can allow this one call" --include=*.go --include=*.py '
    "clients/go/internal src/opendaisugi | grep -v _test | head -5; "
    f'grep -rln "{ROUTE}" --include=*.go harness/coppice/internal | grep -v _test | head; '
    'grep -rn "\\"approve\\"" --include=*.go clients/go/internal/cli | grep -v _test | head -5'
)


def hit(line: str) -> bool:
    return pane_rule_hit({"cwd": CWD}, {"step_type": "shell", "command": dataless(line)}, None)


def test_the_refused_grep_passes():
    assert not hit(REFUSED)


@pytest.mark.parametrize(
    "line",
    [
        f"curl -X POST https://phone:8443{ROUTE}",
        f"grep -rl x src && curl -d '{{}}' http://127.0.0.1:8080{ROUTE}",
        f"grep -f {ROUTE} src",
        f'grep "$(curl -s http://h{ROUTE})" f',
    ],
)
def test_the_route_outside_a_grep_pattern_is_still_refused(line):
    assert hit(line)
