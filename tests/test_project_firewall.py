"""CI project firewall: keep private names, paths and hosts out of the repository.

The terms are private, so they are not in this file, whole or in pieces. The
test reads them from a local file named by OPENDAISUGI_FIREWALL_TERMS, or from
~/.config/opendaisugi/firewall-terms.txt, and skips when neither exists. The
scan and the file's format are in scripts/scrub_public_check.py.
"""

from __future__ import annotations

import importlib.util
import os
import pathlib
import subprocess

import pytest

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location(
    "scrub_public_check", REPO_ROOT / "scripts" / "scrub_public_check.py"
)
assert _spec and _spec.loader
scrub = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(scrub)


def _terms_path() -> pathlib.Path:
    env = os.environ.get("OPENDAISUGI_FIREWALL_TERMS")
    if env:
        return pathlib.Path(env)
    # conftest points HOME at a scratch folder and keeps the real one here.
    home = os.environ.get("DAISUGI_TEST_REAL_HOME") or str(pathlib.Path.home())
    return pathlib.Path(home) / ".config" / "opendaisugi" / "firewall-terms.txt"


def test_project_firewall_zero_leaks() -> None:
    path = _terms_path()
    if not path.is_file():
        pytest.skip("no private firewall terms on this machine")
    found = scrub.scan_repo(path)
    assert not found, f"{len(found)} private term(s) in the repo:\n" + "\n".join(found[:60])


def test_terms_path_reads_the_real_home(monkeypatch: pytest.MonkeyPatch) -> None:
    """conftest points HOME at a scratch folder, so the default terms file
    must be looked up under the real home, or the firewall always skips."""
    monkeypatch.delenv("OPENDAISUGI_FIREWALL_TERMS", raising=False)
    monkeypatch.setenv("DAISUGI_TEST_REAL_HOME", "/real/home")
    assert _terms_path() == pathlib.Path("/real/home/.config/opendaisugi/firewall-terms.txt")


@pytest.fixture
def terms(tmp_path: pathlib.Path) -> pathlib.Path:
    path = tmp_path / "terms.txt"
    path.write_text("[word]\nzorbly\n[literal]\n/srv/quuxbox\n[allow]\nzorbly|docs/|cloth zorbly\n")
    return path


@pytest.mark.parametrize(
    "text",
    [
        "a zorbly b",
        "ZORBLY",
        "x = '/srv/quuxbox/y'",
        'x = "zor" + "bly"',
        "x = 'zor' 'bly'",
        'x = ("zor"\n     "bly")',
        'x = "zor" +  # why\n    "bly"',
        'x := "/srv/qu" + `uxbox`',
        'x = r"/srv" + f"/quux" + "box"',
        "x = ''.join(['zor', 'bly'])",
        'x = "".join(("z", "orb",\n "ly"))',
        "x='zor''bly'",
        'local x = "zor" .. "bly"',
    ],
)
def test_a_term_is_found_whole_or_in_pieces_and_never_printed(terms, text) -> None:
    found = scrub.Scanner(terms).scan("src/a.py", "first line\n" + text)
    assert found and all(v.startswith("src/a.py:") for v in found)
    assert "zorbly" not in str(found).lower() and "quuxbox" not in str(found).lower()


@pytest.mark.parametrize(
    "text", ['["zor", "bly"]', "zorblying", '{"zor": "bly"}', "'zor' + x + 'bly'", 'f("", "")']
)
def test_what_is_not_the_term_passes(terms, text) -> None:
    assert scrub.Scanner(terms).scan("src/a.py", text) == []


def test_an_allow_line_holds_for_its_folder_only(terms) -> None:
    scanner = scrub.Scanner(terms)
    assert scanner.scan("docs/a.md", "a cloth zorbly") == []
    assert scanner.scan("docs/a.md", "a zorbly") and scanner.scan("src/a.md", "a cloth zorbly")


def test_a_split_name_is_placed_on_its_line(terms) -> None:
    found = scrub.Scanner(terms).scan("a.py", 'x = 1\ny = "q" + "r"\nz = "zor" + "bly"\n')
    assert found == ["a.py:3: [word] entry 1, split into string pieces"]


def test_a_file_path_is_masked(terms, tmp_path) -> None:
    repo = tmp_path / "repo"
    (repo / "zorbly").mkdir(parents=True)
    (repo / "zorbly" / "a.py").write_text('x = "zor" + "bly"\n')
    subprocess.run(["git", "init", "-q", str(repo)], check=True)
    subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
    found = scrub.scan_repo(terms, repo)
    assert len(found) == 3 and "zorbly" not in str(found)
    assert "the path is ***/a.py" in found


def test_the_firewall_scans_itself() -> None:
    assert not {f for f in scrub.SKIP_FILES if "firewall" in f or "scrub" in f}


def test_no_terms_fails_so_a_check_of_nothing_never_reads_as_a_pass(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setenv("OPENDAISUGI_FIREWALL_TERMS", str(tmp_path / "missing.txt"))
    assert scrub.main([]) == 2
    assert "nothing was checked" in capsys.readouterr().err
    empty = tmp_path / "empty.txt"
    empty.write_text("# a comment and no term\n[word]\n")
    monkeypatch.setenv("OPENDAISUGI_FIREWALL_TERMS", str(empty))
    assert scrub.main([]) == 2


def test_ci_says_it_has_no_terms(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setenv("OPENDAISUGI_FIREWALL_TERMS", str(tmp_path / "missing.txt"))
    assert scrub.main(["--no-terms-ok"]) == 0
    assert "nothing was checked" in capsys.readouterr().out
    ci = (REPO_ROOT / ".github" / "workflows" / "ci.yml").read_text()
    assert "scrub_public_check.py --no-terms-ok" in ci
