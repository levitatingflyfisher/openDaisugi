"""Journal: two-layer trace store.

YAML files under ``<data_dir>/journal/traces/`` are the source of truth —
each holds the FULL serialized envelope+plan+result for a single run, so
that ``Journal.replay()`` can re-verify the trace against current code.
SQLite (``<data_dir>/journal/index.db``) is a queryable metadata index,
rebuildable from the YAML files.

The journal is append-only. Nothing in v0.0.1 deletes or mutates traces.
"""

from __future__ import annotations

import json
import re
import sqlite3
import time
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path
from typing import TYPE_CHECKING
from uuid import uuid4

import yaml
from pydantic import BaseModel

from opendaisugi.models import ActionPlan, Envelope, VerificationResult
from opendaisugi.verify import verify

if TYPE_CHECKING:
    from opendaisugi.models import Receipt, Trace  # noqa: F401
    from opendaisugi.refinement import RefinementLog, RefinementRecord  # noqa: F401
    from opendaisugi.run_session import RunSession  # noqa: F401


@dataclass(frozen=True)
class TraceRecord:
    """In-memory view of a loaded YAML trace — the full replayable body.

    This is distinct from ``opendaisugi.models.Trace``, which is the
    lightweight metadata row that lives in the SQLite index.
    """

    id: str
    created_at: str
    task: str
    envelope: Envelope
    plan: ActionPlan
    result: VerificationResult
    # Who caused the trace, when it was not this box's own unfenced work:
    # {"fenced": true, "pane": "<id>"} for a run the resident service made
    # for a fenced pane (security condition 3). None on every other trace.
    origin: dict | None = None
    # The run's context (workspace, lead, venture, lead_memory_dir, home,
    # date) for a converted capture whose session recorded one: paths and a
    # label, kept in this local journal only (context_params). None on
    # every other trace.
    context: dict | None = None


def is_fenced_origin(origin: object) -> bool:
    """Whether a trace's origin marks it as fenced work. Fail closed: any
    origin that does not say ``"fenced": false`` counts as fenced."""
    if origin is None:
        return False
    return not (isinstance(origin, dict) and origin.get("fenced") is False)


def _context_of(raw: object) -> dict | None:
    """A trace body's context, its string values only; None for any other
    shape (lifting then leaves the trace as it is)."""
    if not isinstance(raw, dict):
        return None
    return {k: v for k, v in raw.items() if isinstance(k, str) and isinstance(v, str)} or None


class DistillableTrace(BaseModel):
    """Lightweight trace summary for v0.3.0 distillation.

    Avoids loading YAML bodies — the Distiller only needs task text and
    IDs for clustering. Full TraceRecord comes from load_trace() per-cluster.
    """

    trace_id: str
    task: str
    envelope_id: str
    plan_id: str
    run_id: str | None
    run_status: str | None
    created_at: str
    # v0.24+: canonical step-type sequence; None on traces from v0.23 stores
    # that haven't been re-stamped. Distiller falls back to task-only
    # clustering for traces missing this.
    structure_signature: str | None = None


@dataclass(frozen=True)
class JournalStats:
    total: int
    passed: int
    failed: int
    avg_duration_ms: float


@dataclass(frozen=True)
class ReplayResult:
    """Result of re-running verify() on a stored trace.

    ``drift`` is True iff the current verify() disagrees with the
    originally stored result on ``ok`` — a signal that verification
    code has changed behavior relative to when the trace was logged.
    """

    trace_id: str
    original_ok: bool
    replayed_ok: bool
    drift: bool
    original_result: VerificationResult
    replayed_result: VerificationResult


_TRACE_ID_RE = re.compile(r"^[a-zA-Z0-9._-]+$")


@dataclass(frozen=True)
class ProvenanceRecord:
    """Lightweight provenance record for alias registration and vacuity events (v0.27.0)."""

    detail: dict


_SCHEMA = """
CREATE TABLE IF NOT EXISTS traces (
    id TEXT PRIMARY KEY,
    created_at TEXT NOT NULL,
    task TEXT NOT NULL,
    plan_id TEXT NOT NULL,
    envelope_id TEXT NOT NULL,
    ok INTEGER NOT NULL,
    duration_ms REAL NOT NULL,
    violations_json TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS refinement_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL,
    record_json TEXT NOT NULL,
    inserted_at REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_refinement_session ON refinement_log(session_id);
CREATE TABLE IF NOT EXISTS receipts (
    run_id TEXT NOT NULL,
    step_id TEXT NOT NULL,
    timestamp REAL NOT NULL,
    evidence_hash TEXT NOT NULL,
    verify_result INTEGER NOT NULL,
    verify_details TEXT NOT NULL DEFAULT '',
    evidence_json TEXT NOT NULL DEFAULT '{}',
    model_id TEXT,
    PRIMARY KEY (run_id, step_id)
);
CREATE INDEX IF NOT EXISTS idx_receipts_run ON receipts(run_id);
CREATE TABLE IF NOT EXISTS hook_conversions (
    session_id TEXT PRIMARY KEY,
    trace_id TEXT NOT NULL,
    converted_at REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS provenance_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    detail_json TEXT NOT NULL,
    inserted_at REAL NOT NULL
);
"""

_V2_MIGRATION_COLUMNS = (
    ("run_id", "TEXT"),
    ("run_status", "TEXT"),
    ("failed_step_id", "TEXT"),
    ("total_duration_ms", "REAL"),
)

_V3_REFINEMENT_COLUMNS = (("cache_key", "TEXT"),)


def _stats_of(con: sqlite3.Connection) -> JournalStats:
    cur = con.execute(
        "SELECT COUNT(*), "
        "SUM(CASE WHEN ok=1 THEN 1 ELSE 0 END), "
        "SUM(CASE WHEN ok=0 THEN 1 ELSE 0 END), "
        "AVG(duration_ms) "
        "FROM traces"
    )
    total, passed, failed, avg = cur.fetchone()
    return JournalStats(
        total=total or 0,
        passed=passed or 0,
        failed=failed or 0,
        avg_duration_ms=float(avg) if avg is not None else 0.0,
    )


def read_stats(data_dir: Path) -> JournalStats | None:
    """The journal's stats, read without making or migrating anything.

    ``None`` when there is no index. The index is opened read-only, so a
    reader such as ``daisugi status`` or ``daisugi modules`` never makes
    the journal or runs a migration. An index with no traces table reads
    as empty, as it would once migrated. Raises what sqlite3 raises on an
    index it cannot read.
    """
    db = Path(data_dir) / "journal" / "index.db"
    if not db.exists():
        return None
    con = sqlite3.connect(db.absolute().as_uri() + "?mode=ro", uri=True)
    try:
        has_traces = con.execute(
            "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'traces'"
        ).fetchone()
        if has_traces is None:
            return JournalStats(total=0, passed=0, failed=0, avg_duration_ms=0.0)
        return _stats_of(con)
    finally:
        con.close()


def word_would_deny(data_dir: Path) -> int:
    """The plans in the journal that a word of the system dialect would deny:
    traces whose verification result holds a warning that starts with
    ``dialect.AUDIT_PREFIX``.

    Read-only, and it never raises: a missing journal counts 0, and a trace
    file it cannot read, that is not UTF-8, that YAML cannot load, or whose
    ``result.warnings`` is not a list is skipped. A trace whose text does
    not hold the word ``dialect`` is not loaded at all.
    """
    from opendaisugi.dialect import AUDIT_PREFIX

    traces = Path(data_dir) / "journal" / "traces"
    if not traces.is_dir():
        return 0
    count = 0
    for f in sorted(traces.glob("*.yaml")):
        try:
            text = f.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError):
            continue
        if "dialect" not in text:
            continue
        try:
            raw = yaml.safe_load(text)
        except (yaml.YAMLError, RecursionError):
            continue
        result = raw.get("result") if isinstance(raw, dict) else None
        warnings = result.get("warnings") if isinstance(result, dict) else None
        if not isinstance(warnings, list):
            continue
        if any(isinstance(w, str) and w.startswith(AUDIT_PREFIX) for w in warnings):
            count += 1
    return count


class Journal:
    """Append-only trace store backed by YAML files + a SQLite index.

    Instances hold a long-lived SQLite connection (``self._con``) for hot-path
    writes (append_receipt, log, log_run) so per-call connection setup
    (~0.4ms each) doesn't dominate supervised-run cost. The connection is
    opened once at __init__, reused by all methods, and closed by ``close()``
    or garbage collection. ``check_same_thread=False`` allows the journal to
    be used from async contexts; access is serialized by Python's GIL since
    all journal calls are sync. ``isolation_level=None`` puts the connection
    in autocommit mode — each ``con.execute`` that mutates commits
    immediately, matching the previous per-call ``with sqlite3.connect``
    behavior. Pre-v0.22 a fresh connection was opened per method call.
    """

    def __init__(self, *, data_dir: Path, z3_timeout_ms: int = 500) -> None:
        self.data_dir = Path(data_dir)
        self.z3_timeout_ms = z3_timeout_ms
        self._journal_dir = self.data_dir / "journal"
        self._traces_dir = self._journal_dir / "traces"
        self._db_path = self._journal_dir / "index.db"

        from opendaisugi.datahome import make_private_dirs

        # The data folder, when made here, is 0700; the folders inside it
        # keep the default mode.
        make_private_dirs(self.data_dir)
        self._traces_dir.mkdir(parents=True, exist_ok=True)
        self._con = sqlite3.connect(
            self._db_path,
            check_same_thread=False,
            isolation_level=None,
        )
        con = self._con
        con.executescript(_SCHEMA)
        version = con.execute("PRAGMA user_version").fetchone()[0]
        if version < 2:
            for name, sql_type in _V2_MIGRATION_COLUMNS:
                try:
                    con.execute(f"ALTER TABLE traces ADD COLUMN {name} {sql_type}")
                except sqlite3.OperationalError:
                    pass  # column already exists — idempotent
            con.execute("PRAGMA user_version = 2")
        if version < 3:
            for name, sql_type in _V3_REFINEMENT_COLUMNS:
                try:
                    con.execute(f"ALTER TABLE refinement_log ADD COLUMN {name} {sql_type}")
                except sqlite3.OperationalError:
                    pass  # column already exists — idempotent
            con.execute(
                "CREATE INDEX IF NOT EXISTS idx_refinement_cache_key ON refinement_log(cache_key)"
            )
            con.execute("PRAGMA user_version = 3")
        if version < 4:
            # v0.19: receipts gain model_id column. ALTER TABLE adds it
            # if missing (idempotent across upgrades from v0.18).
            try:
                con.execute("ALTER TABLE receipts ADD COLUMN model_id TEXT")
            except sqlite3.OperationalError:
                pass  # column already exists
            con.execute("PRAGMA user_version = 4")
        if version < 5:
            # v0.24: traces gain structure_signature column. Stamped at
            # log_run / log time so the Distiller can cluster by plan
            # structure without loading YAML bodies. NULL on v0.23 rows
            # (handled by the Distiller's fallback path).
            try:
                con.execute("ALTER TABLE traces ADD COLUMN structure_signature TEXT")
            except sqlite3.OperationalError:
                pass  # column already exists
            con.execute(
                "CREATE INDEX IF NOT EXISTS idx_traces_structure ON traces(structure_signature)"
            )
            con.execute("PRAGMA user_version = 5")
        if version < 6:
            # v0.27: provenance_log for alias registration + vacuity events.
            try:
                con.execute(
                    "CREATE TABLE IF NOT EXISTS provenance_log ("
                    "id INTEGER PRIMARY KEY AUTOINCREMENT, "
                    "detail_json TEXT NOT NULL, "
                    "inserted_at REAL NOT NULL"
                    ")"
                )
            except sqlite3.OperationalError:
                pass  # table already exists (created by _SCHEMA on fresh db)
            con.execute("PRAGMA user_version = 6")
        if version < 7:
            # v0.41 (Stage 8, the deed ledger): receipts gain the effect class,
            # the reversibility verdict, and the reversal handle. ALTER adds each
            # if missing (idempotent across fresh and upgraded DBs), mirroring the
            # v0.19 model_id migration.
            for col in ("effect_class TEXT", "reversibility TEXT", "reversal_json TEXT"):
                try:
                    con.execute(f"ALTER TABLE receipts ADD COLUMN {col}")
                except sqlite3.OperationalError:
                    pass  # column already exists
            con.execute("PRAGMA user_version = 7")

    def is_session_converted(self, session_id: str) -> bool:
        """v0.22+: has this captured session already been converted to a
        journal trace via the hook-conversion path?"""
        row = self._con.execute(
            "SELECT 1 FROM hook_conversions WHERE session_id = ? LIMIT 1",
            (session_id,),
        ).fetchone()
        return row is not None

    def converted_task(self, session_id: str) -> str | None:
        """The task of the trace a captured session was last converted to,
        or None when it was not converted (or that trace is gone)."""
        row = self._con.execute(
            "SELECT t.task FROM hook_conversions c JOIN traces t ON t.id = c.trace_id "
            "WHERE c.session_id = ? LIMIT 1",
            (session_id,),
        ).fetchone()
        return row[0] if row is not None else None

    def mark_session_converted(
        self,
        session_id: str,
        trace_id: str,
        *,
        converted_at: float | None = None,
    ) -> None:
        """v0.22+: record that a hook-captured session was converted to a
        journal trace, so subsequent auto-tend runs skip it."""
        if converted_at is None:
            converted_at = time.time()
        self._con.execute(
            "INSERT OR REPLACE INTO hook_conversions "
            "(session_id, trace_id, converted_at) VALUES (?, ?, ?)",
            (session_id, trace_id, converted_at),
        )

    def close(self) -> None:
        """Close the underlying SQLite connection. Safe to call repeatedly."""
        if getattr(self, "_con", None) is not None:
            try:
                self._con.close()
            except Exception:
                pass
            self._con = None

    def __del__(self):  # pragma: no cover - GC path
        self.close()

    def log(
        self,
        *,
        task: str,
        envelope: Envelope,
        plan: ActionPlan,
        result: VerificationResult,
        trace_id: str | None = None,
        created_at: str | None = None,
        origin: dict | None = None,
        context: dict | None = None,
    ) -> str:
        """Append a trace. Returns the trace id. ``context`` is written only
        when given (see TraceRecord.context).

        ``trace_id`` and ``created_at`` are optional injection points for
        deterministic testing — callers normally omit them and let the
        journal generate them.

        The YAML file is the source of truth and MUST contain the full
        serialized envelope+plan+result so the trace is replayable.
        """
        if created_at is None:
            created_at = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        if trace_id is None:
            date_prefix = created_at[:10]
            trace_id = f"{date_prefix}-{uuid4().hex[:8]}"

        if not _TRACE_ID_RE.match(trace_id):
            raise ValueError(
                f"Invalid trace_id {trace_id!r}: must contain only "
                f"alphanumeric characters, hyphens, underscores, and dots"
            )

        payload = {
            "id": trace_id,
            "created_at": created_at,
            "task": task,
            "envelope": envelope.model_dump(mode="json"),
            "plan": plan.model_dump(mode="json"),
            "result": result.model_dump(mode="json"),
        }
        if origin is not None:
            # Only a marked trace carries the key: every other body is as before.
            payload["origin"] = origin
        if context is not None:
            # Only a trace with a recorded context carries the key: every
            # other body is as before.
            payload["context"] = context

        yaml_path = self._traces_dir / f"{trace_id}.yaml"

        # Write YAML *before* the SQLite INSERT so a crash between them
        # cannot leave an orphaned index row pointing at a missing body.
        # An orphaned YAML file is harmless; an orphaned index row breaks
        # load_trace / replay permanently for that id.
        yaml_path.write_text(yaml.safe_dump(payload, sort_keys=False))
        try:
            from opendaisugi.distiller import plan_structure_signature

            structure_signature = plan_structure_signature(plan)
        except Exception:
            structure_signature = None
        try:
            con = self._con
            con.execute(
                "INSERT INTO traces "
                "(id, created_at, task, plan_id, envelope_id, ok, duration_ms, "
                " violations_json, structure_signature) "
                "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
                (
                    trace_id,
                    created_at,
                    task,
                    plan.id,
                    envelope.id,
                    1 if result.ok else 0,
                    result.duration_ms,
                    json.dumps([v.model_dump(mode="json") for v in result.violations]),
                    structure_signature,
                ),
            )
        except Exception:
            # SQLite write failed after YAML landed. Remove the orphan YAML
            # so a retry can use the same trace_id without a uniqueness
            # collision.
            try:
                yaml_path.unlink()
            except OSError:
                pass
            raise

        return trace_id

    def list_recent(self, *, limit: int = 20) -> list["Trace"]:
        """Return recent trace metadata rows, newest first.

        This reads from the SQLite index only — it does not load the
        YAML bodies. Use ``load_trace(id)`` to get the full envelope+plan.
        """
        from opendaisugi.models import Trace, Violation

        con = self._con
        cur = con.execute(
            "SELECT id, created_at, task, plan_id, envelope_id, ok, "
            "duration_ms, violations_json "
            "FROM traces ORDER BY created_at DESC LIMIT ?",
            (limit,),
        )
        rows = cur.fetchall()

        traces: list[Trace] = []
        for row in rows:
            violations = [Violation(**v) for v in json.loads(row[7])]
            traces.append(
                Trace(
                    id=row[0],
                    created_at=row[1],
                    task=row[2],
                    plan_id=row[3],
                    envelope_id=row[4],
                    ok=bool(row[5]),
                    duration_ms=row[6],
                    violations=violations,
                )
            )
        return traces

    def list_successful_traces(self, *, since: float | None = None) -> list[DistillableTrace]:
        """Return traces representing trustworthy completed work, newest first.

        Two kinds qualify, and they are stored differently:

        * a **succeeded run** — executed by the orchestrator/supervisor via
          ``log_run``, which sets ``run_status='succeeded'``; and
        * a **verified import or capture** — written by ``log`` (the onboard
          ingest path and the pre-tool-call hook), which never executes the
          plan and so leaves ``run_status`` NULL. Its trust signal is the
          verification verdict ``ok=1``.

        Both must reach the distiller. Filtering on ``run_status='succeeded'``
        alone silently severed *every* imported/captured trace from ``tend`` —
        the entire "learn from your agent's real work" path produced nothing.
        A **failed run** (``run_status='failed'``) is excluded even when its
        plan verified: the outcome wasn't successful, so we don't learn it.
        Refusals (imports with ``ok=0``) are excluded here; reuse re-verifies
        against the caller's envelope regardless, so this warden is about learning
        quality, not safety.

        Reads the SQLite index only — does not load YAML bodies.
        ``since`` is a Unix timestamp; only traces with created_at >= since
        are returned. Passing None returns all successful traces.
        """
        sql = (
            "SELECT id, task, envelope_id, plan_id, run_id, run_status, "
            "created_at, structure_signature "
            "FROM traces "
            # Parenthesized: the ``since`` clause below appends ` AND …`, and
            # AND binds tighter than OR — without these parens the date filter
            # would attach only to the second branch.
            "WHERE (run_status = 'succeeded' OR (run_status IS NULL AND ok = 1))"
        )
        params: tuple = ()
        if since is not None:
            # created_at is stored as ISO-8601 text; convert since to ISO for lexicographic compare.
            iso = datetime.fromtimestamp(since, tz=timezone.utc).isoformat().replace("+00:00", "Z")
            sql += " AND created_at >= ?"
            params = (iso,)
        # rowid breaks a tie: created_at has one-second steps, and the later
        # insert is the newer trace.
        sql += " ORDER BY created_at DESC, rowid DESC"

        con = self._con
        rows = con.execute(sql, params).fetchall()

        return [
            DistillableTrace(
                trace_id=r[0],
                task=r[1],
                envelope_id=r[2],
                plan_id=r[3],
                run_id=r[4],
                run_status=r[5],
                created_at=r[6],
                structure_signature=r[7],
            )
            for r in rows
        ]

    def stats(self) -> JournalStats:
        """Aggregate stats from the SQLite index."""
        return _stats_of(self._con)

    def replay(self, trace_id: str) -> ReplayResult:
        """Re-run verify() on a stored trace and report drift."""
        record = self.load_trace(trace_id)
        replayed = verify(record.plan, record.envelope, z3_timeout_ms=self.z3_timeout_ms)
        return ReplayResult(
            trace_id=record.id,
            original_ok=record.result.ok,
            replayed_ok=replayed.ok,
            drift=(record.result.ok != replayed.ok),
            original_result=record.result,
            replayed_result=replayed,
        )

    def search(self, query: str, *, limit: int = 10) -> list:
        """Semantic search across trace tasks — requires the [search] extra.

        The heavy sentence-transformers import lives in ``opendaisugi._search``
        which is lazily imported here. When the extra is not installed the
        bare import raises and we re-raise with a user-visible install hint.
        """
        try:
            from opendaisugi._search import semantic_search
        except ImportError:
            raise ImportError(
                "Semantic search requires the [search] extra: uv add 'opendaisugi[search]'"
            ) from None
        return semantic_search(self, query, limit=limit)

    def load_trace(self, trace_id: str) -> TraceRecord:
        """Load a full trace (envelope + plan + result) by id.

        Raises ``FileNotFoundError`` if the YAML file does not exist.
        """
        yaml_path = self._traces_dir / f"{trace_id}.yaml"
        if not yaml_path.exists():
            raise FileNotFoundError(f"No trace with id {trace_id!r} at {yaml_path}")
        raw = yaml.safe_load(yaml_path.read_text())
        return TraceRecord(
            id=raw["id"],
            created_at=raw["created_at"],
            task=raw["task"],
            envelope=Envelope(**raw["envelope"]),
            plan=ActionPlan(**raw["plan"]),
            result=VerificationResult(**raw["result"]),
            origin=raw.get("origin"),
            context=_context_of(raw.get("context")),
        )

    def write_refinement(
        self,
        record: "RefinementRecord",
        *,
        session_id: str,
    ) -> None:
        """Best-effort write. Logs on failure, never raises.

        Since v0.2.1, ``record.cache_key`` is also persisted to the
        ``cache_key`` column (indexed) for fast lookup by envelope key.
        """
        import logging

        _log = logging.getLogger("opendaisugi.journal")
        try:
            con = self._con
            con.execute(
                "INSERT INTO refinement_log "
                "(session_id, record_json, inserted_at, cache_key) "
                "VALUES (?, ?, ?, ?)",
                (
                    session_id,
                    record.model_dump_json(),
                    time.time(),
                    record.cache_key,
                ),
            )
        except sqlite3.Error as exc:
            _log.warning("journal write_refinement failed: %s", exc)

    def get_refinements(self, session_id: str) -> "RefinementLog":
        """Return all refinement records for a session."""
        from opendaisugi.refinement import RefinementLog, RefinementRecord

        con = self._con
        rows = con.execute(
            "SELECT record_json FROM refinement_log WHERE session_id = ? ORDER BY inserted_at ASC",
            (session_id,),
        ).fetchall()
        records = [RefinementRecord.model_validate_json(row[0]) for row in rows]
        return RefinementLog(session_id=session_id, records=records)

    def write_provenance(self, detail: dict) -> None:
        """Best-effort write of an alias/vacuity provenance record. Logs on failure, never raises.

        v0.27.0: called by AliasRegistry.register() to record alias registration
        and vacuity verdict in the provenance_log table.
        """
        import logging

        _log = logging.getLogger("opendaisugi.journal")
        try:
            self._con.execute(
                "INSERT INTO provenance_log (detail_json, inserted_at) VALUES (?, ?)",
                (json.dumps(detail), time.time()),
            )
        except sqlite3.Error as exc:
            _log.warning("journal write_provenance failed: %s", exc)

    def get_provenance(self) -> "list[ProvenanceRecord]":
        """Return all provenance records, ordered by insertion time ascending.

        v0.27.0: returns alias registration and vacuity provenance events.
        """
        rows = self._con.execute(
            "SELECT detail_json FROM provenance_log ORDER BY inserted_at ASC"
        ).fetchall()
        return [ProvenanceRecord(detail=json.loads(row[0])) for row in rows]

    def get_refinements_by_key(self, cache_key: str) -> "list[RefinementRecord]":
        """Return all refinement records for a given envelope cache key.

        Records without a ``cache_key`` (pre-v0.2.1 rows or hand-built
        envelopes) are never returned — they cannot be associated back to a
        generation call. Ordered by ``inserted_at`` ascending.
        """
        from opendaisugi.refinement import RefinementRecord

        con = self._con
        rows = con.execute(
            "SELECT record_json FROM refinement_log WHERE cache_key = ? ORDER BY inserted_at ASC",
            (cache_key,),
        ).fetchall()
        return [RefinementRecord.model_validate_json(row[0]) for row in rows]

    def log_run(
        self,
        session: "RunSession",
        *,
        task: str,
        envelope: Envelope,
        plan: ActionPlan,
        trace_id: str | None = None,
        created_at: str | None = None,
        origin: dict | None = None,
    ) -> str:
        """Append a RunSession trace. Returns the trace id. ``origin`` is
        written only when given (see TraceRecord.origin)."""
        from dataclasses import asdict

        if created_at is None:
            created_at = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        if trace_id is None:
            date_prefix = created_at[:10]
            trace_id = f"{date_prefix}-{uuid4().hex[:8]}"

        if not _TRACE_ID_RE.match(trace_id):
            raise ValueError(
                f"Invalid trace_id {trace_id!r}: must contain only "
                f"alphanumeric characters, hyphens, underscores, and dots"
            )

        session_dict = asdict(session)
        session_dict["status"] = session.status.value
        session_dict["verification"] = session.verification.model_dump(mode="json")
        # StepOutcome.reversal is a Pydantic model; asdict leaves it opaque, so the
        # YAML dumper can't represent it. Convert to a plain dict (same handling as
        # verification above); load_run reconstructs it.
        for step_dict, outcome in zip(session_dict["steps"], session.steps, strict=True):
            if outcome.reversal is not None:
                step_dict["reversal"] = outcome.reversal.model_dump(mode="json")

        payload = {
            "id": trace_id,
            "created_at": created_at,
            "task": task,
            "envelope": envelope.model_dump(mode="json"),
            "plan": plan.model_dump(mode="json"),
            "result": session.verification.model_dump(mode="json"),
            "run": session_dict,
        }
        if origin is not None:
            payload["origin"] = origin

        failed_step_id = next(
            (s.step_id for s in session.steps if s.status == "failed"),
            None,
        )
        total_duration_ms = sum(s.duration_ms for s in session.steps)

        yaml_path = self._traces_dir / f"{trace_id}.yaml"

        # Write YAML before SQLite — see Journal.log() for the rationale.
        yaml_path.write_text(yaml.safe_dump(payload, sort_keys=False))
        try:
            from opendaisugi.distiller import plan_structure_signature

            structure_signature = plan_structure_signature(plan)
        except Exception:
            structure_signature = None
        try:
            con = self._con
            con.execute(
                "INSERT INTO traces "
                "(id, created_at, task, plan_id, envelope_id, ok, duration_ms, "
                " violations_json, run_id, run_status, failed_step_id, "
                " total_duration_ms, structure_signature) "
                "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
                (
                    trace_id,
                    created_at,
                    task,
                    plan.id,
                    envelope.id,
                    1 if session.verification.ok else 0,
                    session.verification.duration_ms,
                    json.dumps(
                        [v.model_dump(mode="json") for v in session.verification.violations]
                    ),
                    session.id,
                    session.status.value,
                    failed_step_id,
                    total_duration_ms,
                    structure_signature,
                ),
            )
        except Exception:
            try:
                yaml_path.unlink()
            except OSError:
                pass
            raise

        return trace_id

    def log_job(
        self,
        *,
        job: str,
        run: dict,
        envelope: Envelope,
        plan: ActionPlan,
        result: VerificationResult,
        origin: dict,
        trace_id: str | None = None,
        created_at: str | None = None,
    ) -> str:
        """Write the one trace of a job's run. Returns the trace id.

        ``run`` is the run's record: its id, date and status, and one entry
        per step with hashes, never text. The body carries ``job`` (the
        job's name), ``job_run`` and ``origin``. A run that waited for an
        answer and went on is written again under the same ``trace_id``, so
        a run has one trace.

        The index row's ``run_status`` is ``job``. The distiller takes rows
        whose status is ``succeeded`` or empty, so it leaves a job's trace
        alone: a job's runs belong together by the job's name, not by the
        shape of their steps.
        """
        if created_at is None:
            created_at = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        if trace_id is None:
            trace_id = f"{created_at[:10]}-{uuid4().hex[:8]}"
        if not _TRACE_ID_RE.match(trace_id):
            raise ValueError(
                f"Invalid trace_id {trace_id!r}: must contain only "
                f"alphanumeric characters, hyphens, underscores, and dots"
            )
        payload = {
            "id": trace_id,
            "created_at": created_at,
            "task": f"job {job}",
            "envelope": envelope.model_dump(mode="json"),
            "plan": plan.model_dump(mode="json"),
            "result": result.model_dump(mode="json"),
            "job": job,
            "job_run": run,
            "origin": origin,
        }
        steps = run.get("steps") or []
        failed = next((s.get("step") for s in steps if s.get("status") == "failed"), None)
        total_ms = sum(float(s.get("duration_ms") or 0.0) for s in steps)
        ok = result.ok and run.get("status") in ("succeeded", "waiting")
        # YAML before SQLite: see Journal.log() for the rationale.
        (self._traces_dir / f"{trace_id}.yaml").write_text(yaml.safe_dump(payload, sort_keys=False))
        self._con.execute(
            "INSERT OR REPLACE INTO traces "
            "(id, created_at, task, plan_id, envelope_id, ok, duration_ms, "
            " violations_json, run_id, run_status, failed_step_id, total_duration_ms) "
            "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
            (
                trace_id,
                created_at,
                f"job {job}",
                plan.id,
                envelope.id,
                1 if ok else 0,
                result.duration_ms,
                json.dumps([v.model_dump(mode="json") for v in result.violations]),
                f"{job}/{run.get('id')}",
                "job",
                failed,
                total_ms,
            ),
        )
        return trace_id

    def append_receipt(self, receipt: "Receipt") -> None:
        """Append a per-step Receipt for a run. Idempotent on (run_id, step_id).

        v0.18+: evidence-of-step-execution feeding the run-end integrity check
        and the Gardener's selection signal. Content-addressed hash lets
        downstream consumers verify evidence hasn't been tampered with.
        """
        con = self._con
        con.execute(
            "INSERT OR REPLACE INTO receipts "
            "(run_id, step_id, timestamp, evidence_hash, verify_result, "
            "verify_details, evidence_json, model_id, "
            "effect_class, reversibility, reversal_json) "
            "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
            (
                receipt.run_id,
                receipt.step_id,
                receipt.timestamp,
                receipt.evidence_hash,
                int(receipt.verify_result),
                receipt.verify_details,
                json.dumps(receipt.evidence, default=str),
                receipt.model_id,
                receipt.effect_class,
                receipt.reversibility,
                receipt.reversal.model_dump_json() if receipt.reversal is not None else None,
            ),
        )

    def receipts_for_run(self, run_id: str) -> "list[Receipt]":
        """Return all receipts for ``run_id``, ordered by timestamp ascending."""
        from opendaisugi.models import Receipt, ReversalHandle

        con = self._con
        rows = con.execute(
            "SELECT step_id, run_id, timestamp, evidence_json, evidence_hash, "
            "verify_result, verify_details, model_id, "
            "effect_class, reversibility, reversal_json FROM receipts WHERE run_id = ? "
            "ORDER BY timestamp ASC",
            (run_id,),
        ).fetchall()
        return [
            Receipt(
                step_id=r[0],
                run_id=r[1],
                timestamp=r[2],
                evidence=json.loads(r[3]),
                evidence_hash=r[4],
                verify_result=bool(r[5]),
                verify_details=r[6],
                model_id=r[7],
                effect_class=r[8],
                reversibility=r[9],
                reversal=ReversalHandle.model_validate_json(r[10]) if r[10] else None,
            )
            for r in rows
        ]

    def load_run(self, trace_id: str) -> "RunSession":
        """Reconstruct a RunSession from its stored YAML body."""
        from opendaisugi.run_session import RunSession, RunStatus, StepOutcome

        yaml_path = self._traces_dir / f"{trace_id}.yaml"
        if not yaml_path.exists():
            raise FileNotFoundError(f"No run trace with id {trace_id!r} at {yaml_path}")
        raw = yaml.safe_load(yaml_path.read_text())
        run_data = raw.get("run")
        if run_data is None:
            raise ValueError(
                f"Trace {trace_id!r} was not written by log_run() "
                f"(missing 'run' section — use load_trace() for legacy entries)"
            )
        verification = VerificationResult(**run_data["verification"])
        from opendaisugi.models import ReversalHandle

        steps = []
        for s in run_data["steps"]:
            s = dict(s)
            rev = s.get("reversal")
            if rev is not None and not isinstance(rev, ReversalHandle):
                s["reversal"] = ReversalHandle(**rev)
            steps.append(StepOutcome(**s))
        return RunSession(
            id=run_data["id"],
            envelope_id=run_data["envelope_id"],
            plan_id=run_data["plan_id"],
            status=RunStatus(run_data["status"]),
            verification=verification,
            steps=steps,
            started_at=run_data["started_at"],
            ended_at=run_data["ended_at"],
            trace_id=run_data["trace_id"],
        )
