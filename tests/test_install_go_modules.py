"""install.sh builds three Go modules: harness/coppice, harness/sprig and
clients/go. `go build` refuses to touch a go.mod, so a module whose go.mod
lags a dependency of another (coppice uses clients/go through a replace)
fails the install while every `go test` in clients/go passes. That happened
on 19 Nov (golang.org/x/text bumped in clients/go only). This resolves each
build's packages read-only, the way the build does, with no compile.
"""

from __future__ import annotations

import os
import shutil
import subprocess
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]
BUILDS = [
    ("harness/coppice", "./cmd/coppice"),
    ("harness/sprig", "./cmd/sprig"),
    ("clients/go", "./cmd/daisugi"),
]


@pytest.mark.skipif(shutil.which("go") is None, reason="needs go")
@pytest.mark.parametrize("folder,pkg", BUILDS, ids=[b[0] for b in BUILDS])
def test_each_install_build_resolves_without_touching_go_mod(folder, pkg):
    env = {**os.environ, "GOFLAGS": "-mod=readonly", "GOWORK": "off"}
    p = subprocess.run(
        ["go", "list", "-deps", "-e", "-f", "{{if .Error}}{{.ImportPath}}: {{.Error}}{{end}}", pkg],
        cwd=ROOT / folder,
        env=env,
        capture_output=True,
        text=True,
        timeout=600,
    )
    out = (p.stdout + p.stderr).strip()
    assert p.returncode == 0 and "updates to go.mod needed" not in out and not p.stdout.strip(), out
