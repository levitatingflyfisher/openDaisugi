# Build and test from a clone

The short list. Every suite and its CI job: [run every test suite](testing.md).

## Python

```bash
uv sync --locked                       # the venv, from uv.lock
uv run pytest -q                       # must be green before you commit
uv run ruff check . && uv run ruff format --check .
```

## Go and Rust

Each line below is a heavy job. Run it under the cap in the memory rules, one at a time.

```bash
clients/go/scripts/native.sh           # once: the pinned native prefix (Z3, tree-sitter, libghostty-vt)
clients/go/scripts/build.sh            # daisugi-warden, daisugi, conform; then check-paths.sh
(cd clients/go && go test -p 1 ./...)
. clients/rust/tools/z3-build-env.sh   # before any cargo build
CARGO_BUILD_JOBS=2 cargo build --release --manifest-path clients/rust/Cargo.toml
uv run --no-sync python clients/warden_compare.py --binary clients/go/daisugi-warden --oracle
(cd harness/coppice && go vet ./... && go test -race ./...)
```

The native prefix lives in `$XDG_CACHE_HOME/opendaisugi/native/<stamp>` (`~/.cache` when unset).
`clients/go/.native` is a git-ignored link to it.

## Memory rules

Parallel builds have killed sessions on a small machine.

- **One heavy job at a time.** A heavy job is a Z3 or cgo build, a cargo release build, a fuzz
  run, a full compare, or the full pytest suite. Do not start a second one, and do not run one
  beside another agent's.
- **Run every heavy job under a cap:**
  `systemd-run --user --scope -q -p MemoryMax=5G -p MemorySwapMax=1G <command>`.
- **Two jobs inside it at most:** `go test -p 1`, `CARGO_BUILD_JOBS=2`, `DAISUGI_NATIVE_JOBS=2`.
  Fuzz in chunks of at most 2,000 items.
- **Never rebuild Z3.** Do not delete the native prefix, do not change the pinned versions or
  flags in `native.sh`, and do not `cargo clean` in `clients/rust`. The Z3 build is the slow
  part: the Rust release tarball, Z3 included, took 29 minutes.
- **Scratch on real disk,** never `/tmp` (it is RAM here).
- **Never touch the owner's live state.** A trial gets its own `--socket` and `--data-dir` on
  scratch; environment variables do not select the coppice server. Never touch
  `~/.opendaisugi/warden`. Never run `daisugi install` in a trial; use
  `claude --settings "$(daisugi warden settings --root <scratch>)"`. Tests never run a real
  `claude`, `sprig`, `codex`, `pi` or `opencode`, and use no network but loopback.

## Lockfiles and pins

- `uv.lock` for Python. Ruling DS-1 retired the old "never commit uv.lock" rule: commit the
  lock, and CI runs `uv sync --locked --extra dev`. Update it with `uv lock` when `pyproject.toml`
  changes.
- `clients/go/go.sum`, `harness/coppice/go.sum`, `harness/sprig/go.sum`.
- `clients/rust/Cargo.lock`, `clients/ts/package-lock.json`.
- Native libraries: versions and SHA-256 digests in `clients/go/scripts/native.sh` and the
  `NOTICE` files. `scripts/release.sh` fails when a NOTICE misses a static library.

Ask the owner before you add a dependency. [dependencies.md](../reference/dependencies.md) has the
licence, the reason and the status of each one that exists.
