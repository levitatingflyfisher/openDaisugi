"""scripts/install.sh: the port switches, read before anything is built.

install.sh builds Go only. COPPICE_PORT, SPRIG_PORT and DAISUGI_PORT set to
rust name the cargo command to build that one by hand, and stop. These
tests stop the script before preflight runs, so nothing is built or
installed.
"""

from __future__ import annotations

import subprocess
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
SCRIPT = REPO / "scripts" / "install.sh"


def _run(tmp_path: Path, **env: str) -> subprocess.CompletedProcess[str]:
    base = {"HOME": str(tmp_path), "PATH": "/usr/bin:/bin", "XDG_BIN_HOME": str(tmp_path / "bin")}
    base.update(env)
    return subprocess.run(  # noqa: S603 - the script under test
        ["/bin/bash", str(SCRIPT)],
        env=base,
        capture_output=True,
        text=True,
        timeout=30,
        check=False,
    )


def test_a_daisugi_port_other_than_go_is_refused(tmp_path):
    r = _run(tmp_path, DAISUGI_PORT="zig")
    assert r.returncode == 2
    assert "install.sh: DAISUGI_PORT must be go, not zig" in r.stderr
    assert not (tmp_path / "bin").exists()


def test_the_help_says_the_rust_daisugi_is_not_built():
    text = SCRIPT.read_text(encoding="utf-8")
    head = text.split("set -euo pipefail", 1)[0]
    assert "DAISUGI_PORT=rust" in head and "should not guard an" in head


# The owner's ruling (19 Nov): keep the Rust coppice and sprig, but install.sh
# no longer builds them. The board's ruling RX-1 does the same for the Rust
# daisugi. Asking for one names how to build it by hand.
def test_install_builds_no_rust_port(tmp_path):
    for var, folder in (
        ("COPPICE_PORT", "harness/coppice-rs"),
        ("SPRIG_PORT", "harness/sprig-rs"),
        ("DAISUGI_PORT", "clients/rust"),
    ):
        r = _run(tmp_path, **{var: "rust"})
        assert r.returncode == 2, (var, r.stderr)
        assert f"install.sh: {var}=rust is no longer built here" in r.stderr
        assert f"cargo build --release in {folder}" in r.stderr
        assert not (tmp_path / "bin").exists()
