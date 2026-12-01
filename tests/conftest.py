"""Shared pytest fixtures for opendaisugi tests."""

import atexit
import os
import shutil
import sys

# typer reads these once, when it is first imported, and then forces colour
# and a terminal width on every help screen, even into a pipe. GitHub Actions
# sets GITHUB_ACTIONS. The tests check what a plain pipe gets, so the
# variables go before anything imports typer.
for _name in ("GITHUB_ACTIONS", "FORCE_COLOR", "PY_COLORS", "TTY_COMPATIBLE"):
    os.environ.pop(_name, None)


def _isolate_home() -> tuple[str, str]:
    """Point HOME at a new scratch directory before anything imports
    opendaisugi, so no test reads or writes the operator's own config, warden
    root, data dirs, ~/.claude or ~/.codex. The XDG homes and the data dir
    variables go, so their defaults fall under the scratch home too. The
    tool caches stay where they are (Go, Cargo, rustup, uv, Hugging Face),
    so a test that builds or loads a model does not fetch it again.
    Returns the real home and the scratch home."""
    import tempfile

    real = os.path.expanduser("~")
    for var, default in (
        ("GOPATH", os.path.join(real, "go")),
        ("GOCACHE", os.path.join(real, ".cache", "go-build")),
        ("GOMODCACHE", os.path.join(real, "go", "pkg", "mod")),
        ("CARGO_HOME", os.path.join(real, ".cargo")),
        ("RUSTUP_HOME", os.path.join(real, ".rustup")),
        ("UV_CACHE_DIR", os.path.join(real, ".cache", "uv")),
        ("HF_HOME", os.path.join(real, ".cache", "huggingface")),
        # mise's shims (node, for pi's extension tests) need its installs
        # and its trust records; under the scratch home mise refuses the
        # config as untrusted, or starts installing the tool again.
        ("MISE_DATA_DIR", os.path.join(real, ".local", "share", "mise")),
        ("MISE_STATE_DIR", os.path.join(real, ".local", "state", "mise")),
    ):
        os.environ.setdefault(var, default)
    # The name ends in a letter: tests build bash ranges such as {h..h} from
    # its last character, and bash expands a range only over letters or digits.
    home = tempfile.mkdtemp(prefix="daisugi-test-home-", suffix="h")
    # Remove it when the session ends, on a failing run too. Tests clean up
    # their own files; this catches what a test did not.
    atexit.register(shutil.rmtree, home, ignore_errors=True)
    os.environ["HOME"] = home
    os.environ["DAISUGI_TEST_REAL_HOME"] = real
    for var in (
        "XDG_CONFIG_HOME",
        "XDG_DATA_HOME",
        "XDG_STATE_HOME",
        "XDG_CACHE_HOME",
        "XDG_RUNTIME_DIR",
        "OPENDAISUGI_HOME",
        "COPPICE_DATA_DIR",
    ):
        os.environ.pop(var, None)
    return real, home


REAL_HOME, TEST_HOME = _isolate_home()


def _real_node_first() -> None:
    """Put the folder of the node that `node` runs first on PATH. A version
    manager's shim (mise) reads its own state from the environment; the
    tests that start node give it only PATH, and the shim then refuses its
    config. The real binary needs nothing."""
    import subprocess

    node = shutil.which("node")
    if node is None:
        return
    try:
        out = subprocess.run(
            [node, "-e", "process.stdout.write(process.execPath)"],
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
    except (OSError, subprocess.SubprocessError):
        return
    real = out.stdout.strip()
    if out.returncode == 0 and os.path.isabs(real):
        os.environ["PATH"] = os.path.dirname(real) + os.pathsep + os.environ.get("PATH", "")


_real_node_first()

from pathlib import Path  # noqa: E402 - after the home moves
from typing import Any

import pytest

from opendaisugi.models import (
    ActionPlan,
    Envelope,
    Permission,
    Postcondition,
    ShellStep,
)

MJCF_TWO_JOINT_ARM = Path(__file__).parent / "fixtures" / "mjcf" / "two_joint_arm.xml"


def pytest_collection_modifyitems(config, items):
    """Skip every voice_live test unless DAISUGI_VOICE_LIVE=1 is set.

    A voice_live test transcribes with a real speech-to-text engine. It
    must never run by accident, from any test path, in a normal test pass.
    This lives at the root so the skip applies no matter which directory
    pytest is pointed at, not only inside tests/voice.
    """
    if os.environ.get("DAISUGI_VOICE_LIVE") == "1":
        return
    skip_live = pytest.mark.skip(reason="set DAISUGI_VOICE_LIVE=1 to run voice_live tests")
    for item in items:
        if "voice_live" in item.keywords:
            item.add_marker(skip_live)


@pytest.fixture
def minilm_matcher(sentence_transformers_installed):
    """Name MiniLM in the isolated config.yaml, for a test whose rows or
    threshold are MiniLM's. The default matcher is lexical (DS-3)."""
    import opendaisugi
    from opendaisugi.config import Config, save_config

    save_config(
        Config(matcher_model="all-MiniLM-L6-v2"), opendaisugi.DEFAULT_DATA_DIR / "config.yaml"
    )


@pytest.fixture
def sentence_transformers_installed(monkeypatch):
    """Make sentence-transformers look installed, without importing it.

    [dev] leaves out [search], which pulls torch. A test that uses this only
    reads which matcher is in effect (MiniLM when a config names it) and
    stubs every vector, so no model is loaded or downloaded.
    """
    import importlib.machinery
    import importlib.util

    real = importlib.util.find_spec

    def find_spec(name, *args, **kwargs):
        if name == "sentence_transformers":
            return importlib.machinery.ModuleSpec(name, None)
        return real(name, *args, **kwargs)

    monkeypatch.setattr(importlib.util, "find_spec", find_spec)


@pytest.fixture(autouse=True)
def fake_daisugi_exe(tmp_path_factory, monkeypatch):
    """The installed entry point is a fake executable in a temp dir, so no test
    writes (or checks) the real machine's path. Returns the path."""
    d = tmp_path_factory.mktemp("daisugi_bin")
    exe = d / "daisugi"
    exe.write_text("#!/bin/sh\nexit 0\n")
    exe.chmod(0o755)
    monkeypatch.setattr(sys, "argv", [str(exe)] + sys.argv[1:])
    return str(exe)


@pytest.fixture(autouse=True)
def _isolate_default_data_dir(tmp_path_factory, monkeypatch):
    """Redirect the default data dir to a per-test tmp dir for every test.

    A bare ``Daisugi()`` defaults its ``data_dir`` to ``DEFAULT_DATA_DIR`` at
    construction time; without this, such a test writes ``envelope_cache.db`` and
    real journal traces into the user's actual ``~/.opendaisugi`` (the source of
    the ``task: t`` smoke-test pollution). ``Daisugi.__init__`` reads the module
    attribute at call time, so patching it here isolates every test at once.
    """
    d = tmp_path_factory.mktemp("daisugi_home")
    import opendaisugi

    monkeypatch.setattr(opendaisugi, "DEFAULT_DATA_DIR", d)


@pytest.fixture(autouse=True)
def _isolate_llm_backend_env():
    """Snapshot+restore OPENDAISUGI_LLM_BACKEND around every test.

    The CLI's ``--llm`` handling sets this env var via a direct ``os.environ[...]``
    write (not through monkeypatch), so an in-process CliRunner invoke with
    ``--llm claude-code`` would otherwise LEAK the var into every later test —
    flipping the global backend and making HTTP-client-mocking tests fire real
    ``claude -p`` subprocesses. Restore it unconditionally so tests stay isolated.
    """
    sentinel = object()
    before = os.environ.get("OPENDAISUGI_LLM_BACKEND", sentinel)
    if before is sentinel:
        # resolve_backend now auto-detects (claude-code when a `claude` CLI is on PATH
        # and no key is set), so a test that doesn't pin a backend would otherwise fire
        # real `claude -p` subprocesses instead of hitting its model-client mock. Pin the
        # API backend; tests that want another backend set it explicitly.
        os.environ["OPENDAISUGI_LLM_BACKEND"] = "api"
    try:
        yield
    finally:
        if before is sentinel:
            os.environ.pop("OPENDAISUGI_LLM_BACKEND", None)
        else:
            os.environ["OPENDAISUGI_LLM_BACKEND"] = before


@pytest.fixture(autouse=True)
def _clear_floor_pane_env(monkeypatch):
    """Whole-branch review, minor 4: opendaisugi._state_report.report_state
    defaults its ``env`` parameter to ``os.environ`` — if this very
    session is itself running inside a coppice pane or a Herdr pane, these
    four vars would already be set in the real environment, and any test
    exercising the default-env path would silently reach a real socket or
    binary instead of the test's own fixtures. Cleared before every test.
    """
    for var in ("COPPICE_SOCK", "COPPICE_PANE", "HERDR_PANE_ID", "HERDR_PANE"):
        monkeypatch.delenv(var, raising=False)


@pytest.fixture(autouse=True)
def _clear_data_home_env(monkeypatch):
    """OPENDAISUGI_HOME and XDG_DATA_HOME pick the data directory
    (opendaisugi.datahome). A test that points HOME at a tmp dir with no
    ~/.opendaisugi would otherwise follow either one into a real directory.
    A test that needs them sets them itself."""
    for var in ("OPENDAISUGI_HOME", "XDG_DATA_HOME"):
        monkeypatch.delenv(var, raising=False)


@pytest.fixture
def two_joint_arm_mjcf() -> str:
    """Absolute path to the two-DOF planar arm + gripper + block fixture."""
    return str(MJCF_TWO_JOINT_ARM)


@pytest.fixture
def sample_envelope() -> Envelope:
    """A hand-crafted envelope for a known task — no LLM call required."""
    return Envelope(
        generated_by="test",
        task="Delete .tmp files in /var/log",
        permissions=Permission(
            shell=True,
            shell_allowlist=["find"],
            file_read=["/var/log/**"],
            file_write=["/var/log/**"],
        ),
        postconditions=[Postcondition(type="exit_code", expected=0)],
    )


@pytest.fixture
def sample_plan() -> ActionPlan:
    """A minimal single-step plan that satisfies sample_envelope."""
    return ActionPlan(
        source="vanilla-llm",
        task="Delete .tmp files in /var/log",
        steps=[
            ShellStep(
                id="s1",
                command="find /var/log -name '*.tmp' -mtime +7 -delete",
            ),
        ],
    )


class _FakeCompletions:
    """Returned by mock_llm_client.chat.completions.

    The ``create`` coroutine ignores every argument except capturing them on
    ``last_call`` so individual tests can make assertions about what was
    passed (e.g. max_retries, message content).

    Tests that need to return a different envelope for the next call can use
    the ``set_next_envelope`` helper (reset after one use). Call count is
    tracked on ``.call_count``.
    """

    def __init__(self, envelope):
        self._envelope = envelope
        self._next_envelope: Any = None
        self.last_call: dict[str, Any] = {}
        self.call_count: int = 0

    def set_next_envelope(self, envelope) -> None:
        """Override the envelope returned by the next ``create()`` call."""
        self._next_envelope = envelope

    async def create(self, **kwargs) -> Any:
        self.last_call = kwargs
        self.call_count += 1
        if self._next_envelope is not None:
            env = self._next_envelope
            self._next_envelope = None
            return env
        return self._envelope


class _FakeChat:
    def __init__(self, envelope):
        self.completions = _FakeCompletions(envelope)


class _FakeInstructorClient:
    """Minimal stand-in for the llm_client.ModelClient shape.

    Exposes ``set_next_envelope`` and ``call_count`` as pass-throughs to the
    underlying ``_FakeCompletions`` for ergonomic test usage.
    """

    def __init__(self, envelope):
        self.chat = _FakeChat(envelope)

    def set_next_envelope(self, envelope) -> None:
        self.chat.completions.set_next_envelope(envelope)

    @property
    def call_count(self) -> int:
        return self.chat.completions.call_count


@pytest.fixture
def mock_llm_client(monkeypatch, sample_envelope):
    """Patch opendaisugi.llm.get_model_client to return a fake client.

    The fake client's ``chat.completions.create`` always returns
    ``sample_envelope``, and captures all kwargs on ``.last_call`` so tests
    can assert on what generate_envelope passed through.
    """
    fake = _FakeInstructorClient(sample_envelope)

    from opendaisugi import llm

    monkeypatch.setattr(llm, "get_model_client", lambda model: fake)
    return fake
