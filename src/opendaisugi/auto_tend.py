"""Auto-tend, as the default install sets it up.

The promise: captures become journal traces, and the traces are distilled
into pathways, with no step for the person beyond one question at install.

* **Which model.** A local model only: the one ``auto_tend_model`` names,
  else the one ``daisugi tiers setup`` qualified, else a recorded self-hosted
  host. Paid Claude (Claude Code or the API) only after the person's explicit
  yes (``auto_tend_paid``). A local run pins its own backend, so a ``claude``
  binary on PATH is never picked up by auto-detection.
* **Staged.** Captures become traces first, which needs no model. A dry pass
  then embeds and groups the traces and counts the groups a tend would
  distil, still with no model. Only when it finds one does the tend run.
* **A stop.** A run that kept nothing records how many traces it saw; the
  next runs skip the tend until new traces arrive.
* **When.** The Go install sets up the nightly timer (install is built in Go
  only, INS-5); this command is what it runs.
"""

from __future__ import annotations

import contextlib
import json
import os
import time
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from opendaisugi.config import Config

# The model a paid run uses, the distiller's own default.
PAID_MODEL = "anthropic/claude-sonnet-4-20250514"

STATE_FILE = ".auto-tend-state.json"


@dataclass(frozen=True)
class TendModel:
    """The model a background tend runs on, and where that choice came from."""

    model: str
    base_url: str | None
    local: bool
    source: str


@dataclass(frozen=True)
class Outcome:
    created: int
    updated: int
    skipped: int


def _is_local(model: str, base_url: str | None, data_dir: Path) -> bool:
    """Whether the model's requests stay local: on the HTTP backend the tend
    pins (model_env), its wire goes to exactly an endpoint `daisugi tiers
    setup` recorded in ``data_dir`` (model_locality, the one allow-list)."""
    from opendaisugi.model_locality import model_is_local

    env = {**os.environ, "OPENDAISUGI_LLM_BACKEND": "api"}
    return model_is_local(model, base_url=base_url, env=env, data_dir=data_dir)


def _tier1(data_dir: Path) -> tuple[str, str | None] | None:
    from opendaisugi.local_setup import tier1_config_path

    path = tier1_config_path(data_dir)
    try:
        raw = json.loads(path.read_text())
    except (OSError, ValueError):
        return None
    model = raw.get("model") if isinstance(raw, dict) else None
    if not isinstance(model, str) or not model.strip():
        return None
    base = raw.get("base_url")
    return model.strip(), base if isinstance(base, str) and base else None


def tend_model(cfg: Config, data_dir: Path) -> TendModel | None:
    """The model the background tend may use, or None: then it waits."""
    candidates: list[tuple[str, str | None, str]] = []
    if cfg.auto_tend_model and cfg.auto_tend_model.strip():
        candidates.append((cfg.auto_tend_model.strip(), cfg.llm_base_url, "auto_tend_model"))
    t1 = _tier1(Path(data_dir))
    if t1 is not None:
        candidates.append((t1[0], t1[1], "tiers setup"))
    if cfg.llm_host_model and cfg.llm_host_kind in ("ollama", "openai"):
        candidates.append(
            (f"{cfg.llm_host_kind}/{cfg.llm_host_model}", cfg.llm_base_url, "llm host")
        )
    for model, base, source in candidates:
        local = _is_local(model, base, Path(data_dir))
        if local or cfg.auto_tend_paid:
            return TendModel(model, base, local, source)
    if cfg.auto_tend_paid:
        return TendModel(PAID_MODEL, None, False, "paid")
    return None


def model_env(choice: TendModel) -> dict[str, str]:
    """The environment a run on ``choice`` sets for itself: a local model pins
    the HTTP backend, and its host, so nothing auto-detects Claude Code."""
    if not choice.local:
        return {}
    env = {"OPENDAISUGI_LLM_BACKEND": "api"}
    if choice.base_url:
        key = "OPENAI_API_BASE" if choice.model.startswith("openai/") else "OLLAMA_API_BASE"
        env[key] = choice.base_url
        if key == "OPENAI_API_BASE":
            # The address is the config's, so the environment's own key, which
            # nobody named for it, does not go along.
            env["OPENAI_API_KEY"] = ""
    return env


@contextlib.contextmanager
def pinned(env: dict[str, str]) -> Iterator[None]:
    before = {k: os.environ.get(k) for k in env}
    os.environ.update(env)
    try:
        yield
    finally:
        for k, v in before.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v


def trace_count(data_dir: Path, lookback_days: int = 30) -> int:
    from opendaisugi.journal import Journal

    since = time.time() - lookback_days * 86400
    return len(Journal(data_dir=data_dir).list_successful_traces(since=since))


def dry_pass(data_dir: Path, choice: TendModel) -> int:
    """How many groups a tend would distil now. Calls no model, stores nothing."""
    from opendaisugi.distiller import Distiller
    from opendaisugi.journal import Journal
    from opendaisugi.pathway_store import PathwayStore

    store_path = Path(data_dir) / "pathways.db"
    store = PathwayStore(store_path) if store_path.exists() else PathwayStore(":memory:")
    d = Distiller(journal=Journal(data_dir=data_dir), pathway_store=store, model=choice.model)
    return d.count_candidates()


def full_pass(data_dir: Path, choice: TendModel) -> Outcome:
    """The tend. The caller pins the model's environment (``pinned``)."""
    import asyncio

    from opendaisugi import Daisugi

    report = asyncio.run(Daisugi(data_dir=data_dir, model=choice.model).tend())
    return Outcome(report.created, report.updated, report.skipped)


def _pathway_count(data_dir: Path) -> int:
    from opendaisugi.pathway_store import PathwayStore

    return len(PathwayStore(Path(data_dir) / "pathways.db").list_all())


def _read_state(data_dir: Path) -> dict:
    try:
        raw = json.loads((Path(data_dir) / STATE_FILE).read_text())
    except (OSError, ValueError):
        return {}
    return raw if isinstance(raw, dict) else {}


def kept_nothing_at(data_dir: Path) -> int | None:
    """The trace count a run that kept nothing saw, or None."""
    v = _read_state(data_dir).get("kept_nothing_at")
    return v if isinstance(v, int) and not isinstance(v, bool) else None


def record_outcome(data_dir: Path, traces: int, kept: int) -> None:
    state = {"kept_nothing_at": traces} if kept == 0 else {}
    Path(data_dir).mkdir(parents=True, exist_ok=True)
    (Path(data_dir) / STATE_FILE).write_text(json.dumps(state) + "\n")
