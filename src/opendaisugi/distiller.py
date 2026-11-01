"""Offline distillation pipeline (v0.3.0).

Reads successful traces from the journal, clusters them by task-embedding
similarity, intersects envelope permissions, picks a representative plan,
LLM-generalizes into a reusable template, validates against held-out
traces, and writes CompiledPathway rows to the PathwayStore.
"""

from __future__ import annotations

import logging
import secrets
import time
from dataclasses import dataclass
from typing import TYPE_CHECKING

from pydantic import BaseModel

from opendaisugi.llm import get_model_client, translate_llm_error
from opendaisugi.models import ActionPlan, Envelope
from opendaisugi.pathway_public import public_description
from opendaisugi.permissions import intersect_permissions as _intersect_permissions
from opendaisugi.verify import is_z3_timeout_violation, is_z3_timeout_warning
from opendaisugi.verify import verify as _verify

if TYPE_CHECKING:
    import numpy as np

    from opendaisugi.journal import Journal
    from opendaisugi.pathway import CompiledPathway, PathwayMatch
    from opendaisugi.pathway_store import PathwayStore

from opendaisugi._search import active_model_name, active_threshold, selected_matcher
from opendaisugi.exceptions import MatcherNotAvailable

_log = logging.getLogger("opendaisugi.distiller")

# Pitfalls grow with refinement churn. Cap prevents unbounded prompt growth
# inside _generalize_template while preserving the earliest (most common)
# violations, which tend to be the most actionable.
_MAX_PITFALLS = 20

# Bumped when the embedding algorithm changes in a way that makes new
# vectors incomparable with old ones, even under the same model name.
_EMBEDDING_MODEL_VERSION = "3"


def plan_structure_signature(plan: "ActionPlan") -> str:
    """Canonical structure-only signature of an ActionPlan (v0.24+).

    Returns the topologically-ordered step types joined by ``→``. Two
    plans with the same step-type sequence produce identical signatures
    regardless of task wording, step ids, or step field values. The
    Distiller embeds this alongside task text so structurally identical
    work clusters even when teammates phrase the task differently.

    Topological sort is deterministic for sequential plans (the common
    case); for plans with parallel branches the order within a level
    is by step id, matching ``opendaisugi.dag.topological_order``.
    """
    from opendaisugi.dag import topological_order

    return "→".join(s.type for s in topological_order(plan))


import re as _re

# Skill-invocation boilerplate that bleeds into task strings when a Claude
# Code session opens with "/skill …". The preamble swamps semantic content
# during clustering (every "/some-skill" invocation looks alike), so we
# strip these shapes before embedding. Original task strings are untouched.
_PREAMBLE_PATTERNS: tuple[_re.Pattern[str], ...] = (
    _re.compile(
        r"^[ \t]*Base directory for this skill:[^\n]*\n?",
        _re.MULTILINE,
    ),
    _re.compile(
        r"^[ \t]*###[ \t]+Skill:[^\n]*\n?",
        _re.MULTILINE,
    ),
    _re.compile(
        r"^[ \t]*Path:[ \t]+(?:plugin|bundled):[^\n]*\n?",
        _re.MULTILINE,
    ),
    _re.compile(
        r"<command-name>[^<]*</command-name>"
        r"|<command-message>[^<]*</command-message>"
        r"|<command-args>[^<]*</command-args>",
    ),
)


def _normalize_task_for_embedding(task: str) -> str:
    """Strip skill-invocation preamble from a task string for embedding.

    Returns the original string unchanged if stripping would leave it empty
    (a task that is *entirely* preamble is still better clustered against
    its literal text than against the empty string).
    """
    stripped = task
    for pat in _PREAMBLE_PATTERNS:
        stripped = pat.sub("", stripped)
    stripped = stripped.strip()
    return stripped or task


class TendReport(BaseModel):
    """Summary of a distillation run."""

    created: int
    updated: int
    skipped: int
    pathways: list[str]
    duration_s: float
    warnings: list[str]


def _cluster_with_centroids(
    indices: list[int],
    vecs: np.ndarray,
    *,
    threshold: float,
) -> list[tuple[list[int], np.ndarray]]:
    """Agglomerative clustering by cosine similarity.

    Assigns each index to an existing cluster if the similarity of its
    vector to the cluster centroid exceeds ``threshold``; otherwise opens
    a new cluster. Returns ``(cluster_indices, centroid_vector)`` pairs so
    callers can reuse the centroid without re-embedding members.
    """
    import numpy as np

    if len(indices) == 0:
        return []

    clusters: list[list[int]] = []
    centroids: list[np.ndarray] = []

    for i in indices:
        v = vecs[i]
        v_norm = np.linalg.norm(v) or 1e-9
        v_unit = v / v_norm

        best_cluster = -1
        best_sim = -1.0
        for ci, centroid in enumerate(centroids):
            c_norm = np.linalg.norm(centroid) or 1e-9
            sim = float(np.dot(v_unit, centroid / c_norm))
            if sim > best_sim:
                best_sim = sim
                best_cluster = ci

        if best_sim >= threshold:
            clusters[best_cluster].append(i)
            members = clusters[best_cluster]
            centroids[best_cluster] = vecs[members].mean(axis=0)
        else:
            clusters.append([i])
            centroids.append(v.copy())

    return list(zip(clusters, centroids, strict=True))


def _cluster_by_similarity(
    indices: list[int],
    vecs: np.ndarray,
    *,
    threshold: float,
) -> list[list[int]]:
    """Cluster indices by cosine similarity; return cluster membership only.

    Thin wrapper over :func:`_cluster_with_centroids` for callers that
    only need the grouping.
    """
    return [cluster for cluster, _ in _cluster_with_centroids(indices, vecs, threshold=threshold)]


class CosineRange(BaseModel):
    """min, median and max of the members' cosines to their centroid."""

    min: float
    median: float
    max: float


class PermissionCount(BaseModel):
    """How many permission entries survive the envelope intersection tend
    makes over the cluster's train traces: the list entries of the shell
    allowlist, file reads, file writes and network hosts. ``kept`` is None
    when no train trace loads. ``with_lifting`` is the same count once each
    run's context values are lifted (context_params)."""

    kept: int | None
    with_lifting: int | None = None


class ClusterStats(BaseModel):
    """One cluster in ``tend --explain-clusters``: numbers and project
    folder names only, never a prompt, a task text, a command or a path.
    ``projects`` is for information: the projects the members' transcripts
    are in, in the order of their first trace, ``None`` for a trace with no
    project. Clusters are not grouped by project (the owner, 15 Nov:
    pathways should generalise across leads)."""

    projects: list[str | None]
    size: int
    task: CosineRange
    shape: CosineRange | None
    permissions: PermissionCount


class MatcherComparison(BaseModel):
    """One matcher in ``--compare-matchers``: numbers only. The numbers
    are None when the matcher is not available, and ``reason`` says why."""

    matcher: str
    today: bool
    available: bool
    reason: str | None
    threshold: float | None
    clusters: int | None
    sizes: list[int] | None
    task_median: float | None
    shape_median: float | None
    distillable: int | None


class ClusterTotals(BaseModel):
    clusters: int
    traces: int
    projects: int
    distillable: int
    min_traces: int


class ClusterExplanation(BaseModel):
    clusters: list[ClusterStats]
    totals: ClusterTotals | None
    warnings: list[str]
    matchers: list[MatcherComparison] | None = None


# The Permission list fields intersect_permissions intersects.
_INTERSECTED_LISTS = ("shell_allowlist", "file_read", "file_write", "network_hosts")


@dataclass
class _Formed:
    """The traces as tend clusters them, and the vectors it used."""

    traces: list
    projects: list[str | None]
    task_vecs: np.ndarray
    struct_vecs: np.ndarray | None
    clusters: list[tuple[list[int], np.ndarray]]


def _cosine_range(vecs: np.ndarray, members: list[int]) -> CosineRange:
    """Each member's cosine to the members' mean vector, as the clustering
    measures it, rounded to 4 places."""
    cos = sorted(_cosines(vecs, members))
    median = _median(cos)
    return CosineRange(min=round(cos[0], 4), median=round(median, 4), max=round(cos[-1], 4))


def _median(xs: list[float]) -> float:
    xs = sorted(xs)
    n = len(xs)
    return xs[n // 2] if n % 2 else (xs[n // 2 - 1] + xs[n // 2]) / 2


def _cosines(vecs: np.ndarray, members: list[int]) -> list[float]:
    """Each member's cosine to the members' mean vector, in member order."""
    import numpy as np

    centroid = vecs[members].mean(axis=0)
    c_norm = np.linalg.norm(centroid) or 1e-9
    cos = []
    for i in members:
        v = vecs[i]
        v_norm = np.linalg.norm(v) or 1e-9
        cos.append(float(np.dot(v / v_norm, centroid / c_norm)))
    return cos


def _extract_pitfalls(records: list) -> list[str]:
    """Deduplicate violation messages from refinement records, preserving order."""
    seen: set[str] = set()
    out: list[str] = []
    for rec in records:
        for v in rec.violations:
            msg = f"[{v.stage}] {v.message}"
            if msg not in seen:
                seen.add(msg)
                out.append(msg)
    return out


class GeneralizedTemplate(BaseModel):
    """A distilled template: the description the model wrote, and the plan."""

    task_description: str
    plan_template: ActionPlan


class GeneralizedDescription(BaseModel):
    """What the model writes for a cluster: only the task description."""

    task_description: str


# The model writes only the description. The template is the
# cluster's representative plan, a real run that already verified; its
# parameters come from diffing the cluster, never from the model (ADR-0008).
# Asking the model for a whole ActionPlan put the plan schema (~12k tokens)
# in every prompt, more than a 4,096-token local model holds.
_GENERALIZE_SYSTEM = (
    "You name a task that several successful runs had in common.\n"
    "Write one task_description, broad enough for similar tasks and true of "
    "every run. Plain words, one sentence."
)


def _plan_brief(plan: ActionPlan) -> str:
    """The plan's steps, one short line each: the step type and its main
    field (a command, a path, a URL, or server/tool), cut at 200 characters.
    Every port writes the same words."""
    lines = []
    for step in plan.steps:
        kind = str(getattr(step, "type", "") or type(step).__name__)
        main = ""
        for field in ("command", "path", "url"):
            v = getattr(step, field, None)
            if isinstance(v, str) and v:
                main = v
                break
        else:
            server, tool = getattr(step, "server", None), getattr(step, "tool", None)
            if isinstance(server, str) and isinstance(tool, str):
                main = f"{server}/{tool}"
        lines.append(f"- {kind}: {main[:200]}" if main else f"- {kind}")
    return "\n".join(lines) if lines else "(no steps)"


async def _generalize_template(
    *,
    plan: ActionPlan,
    envelope: Envelope,
    pitfalls: list[str],
    model: str,
) -> GeneralizedTemplate:
    """Ask the model for the cluster's task description; the template is the
    representative plan. ``envelope`` is kept for the callers; the verify
    after this call holds the template to it."""
    client = get_model_client(model)
    pitfall_block = "\n".join(f"- {p}" for p in pitfalls) if pitfalls else "(none recorded)"
    user = (
        f"Task as first given: {plan.task}\n\n"
        f"Steps of a representative run:\n{_plan_brief(plan)}\n\n"
        f"Known pitfalls from past rejections:\n{pitfall_block}\n\n"
        "Produce: a generalized task_description."
    )
    described = await client.chat.completions.create(
        model=model,
        response_model=GeneralizedDescription,
        messages=[
            {"role": "system", "content": _GENERALIZE_SYSTEM},
            {"role": "user", "content": user},
        ],
        max_retries=2,
    )
    return GeneralizedTemplate(task_description=described.task_description, plan_template=plan)


# Why a pathway is not stored when a Z3 check did not finish.
_Z3_TIMEOUT_REASON = "verifier timed out; raise the Z3 timeout"


def _z3_timed_out(result) -> bool:
    """True when a Z3 check of ``result`` answered unknown.

    verify() keeps such a timeout as a warning (lenient mode) or as a
    violation (strict mode, physical stakes). Either way nothing proved the
    plan inside the envelope, so the distiller fails closed on it.
    """
    return any(is_z3_timeout_warning(w) for w in result.warnings) or any(
        is_z3_timeout_violation(v) for v in result.violations
    )


def _validate_envelope(
    envelope: "Envelope",
    test_plans: list["ActionPlan"],
) -> tuple[float, list["ActionPlan"]]:
    """Verify each test plan against ``envelope``. Return (score, failing_plans).

    ``score`` is the fraction of plans that pass verification (0.0 if empty).
    ``failing_plans`` is the list of plans that did NOT pass, for use in the
    improvement pass.
    """
    if not test_plans:
        return 0.0, []
    failing: list[ActionPlan] = []
    passed = 0
    for plan in test_plans:
        result = _verify(plan, envelope)
        if result.ok and not _z3_timed_out(result):
            passed += 1
        else:
            failing.append(plan)
    return passed / len(test_plans), failing


_IMPROVE_SYSTEM = (
    "You are tightening an envelope that was too restrictive for some valid plans.\n"
    "Widen ONLY the specific permissions that blocked the failing plans.\n"
    "Do not loosen anything else. Return a revised Envelope."
)


async def _improve_envelope(
    *,
    envelope: "Envelope",
    failing_plans: list["ActionPlan"],
    model: str,
) -> "Envelope":
    """Ask LLM to widen envelope permissions that blocked valid test plans."""
    client = get_model_client(model)
    failures_block = "\n\n".join(
        f"Plan {p.id}:\n{p.model_dump_json(indent=2)}" for p in failing_plans
    )
    user = (
        f"Current envelope (too tight):\n{envelope.model_dump_json(indent=2)}\n\n"
        f"Plans that should have passed but were rejected:\n{failures_block}\n\n"
        "Return a revised envelope that passes these plans while keeping\n"
        "all other permissions tight."
    )
    return await client.chat.completions.create(
        model=model,
        response_model=Envelope,
        messages=[
            {"role": "system", "content": _IMPROVE_SYSTEM},
            {"role": "user", "content": user},
        ],
        max_retries=2,
    )


class Distiller:
    """Batch distillation: journal traces → compiled pathways."""

    def __init__(
        self,
        *,
        journal: "Journal",
        pathway_store: "PathwayStore",
        model: str = "anthropic/claude-sonnet-4-20250514",
        min_traces: int = 3,
        similarity_threshold: float | None = None,
        lookback_days: int = 30,
        validation_split: float = 0.6,
        structure_weight: float = 0.5,
    ) -> None:
        self.journal = journal
        self.pathway_store = pathway_store
        self.model = model
        self.min_traces = min_traces
        # None resolves the active backend's clustering threshold (ADR-0018):
        # potion's higher baseline needs a tighter threshold than MiniLM's.
        self.similarity_threshold = (
            similarity_threshold if similarity_threshold is not None else active_threshold()
        )
        self.lookback_days = lookback_days
        self.validation_split = validation_split
        # v0.24+: 0.0 = pure task-text clustering (v0.23 behavior),
        # 1.0 = pure structural clustering, 0.5 = balanced. Per-domain
        # tuning happens in v0.25+ Gardener fitness.
        if not 0.0 <= structure_weight <= 1.0:
            raise ValueError(f"structure_weight must be in [0, 1], got {structure_weight}")
        self.structure_weight = structure_weight

    def _embed_tasks(self, tasks: list[str]) -> np.ndarray:
        """Embed task strings. Overridable in tests.

        Strips skill-invocation preamble before embedding so clusters reflect
        semantic task intent, not repeated boilerplate from ``/skill …`` opens.
        """
        from opendaisugi._search import _get_model

        normalized = [_normalize_task_for_embedding(t) for t in tasks]
        return _get_model().encode(normalized, convert_to_numpy=True)

    def _embed_plan_structures(self, signatures: list[str]) -> np.ndarray:
        """Embed plan-structure signatures (v0.24+). Overridable in tests.

        Each signature is a deterministic ``→``-joined step-type sequence
        produced by ``plan_structure_signature``. Fed through the same
        sentence-transformer model as task text — slightly out-of-
        distribution but stable enough for clustering at scale. None
        signatures (v0.23 traces missing the field) get the empty string,
        which keeps the embedding tensor shape consistent.
        """
        from opendaisugi._search import _get_model

        normalized = [s or "" for s in signatures]
        return _get_model().encode(normalized, convert_to_numpy=True)

    async def tend(self) -> TendReport:
        """Run the full distillation pipeline."""
        started = time.time()
        warnings: list[str] = []
        # Re-embed rows stamped with another identity before clustering. Without
        # this, switching embedder orphans the whole store: find excludes the old
        # rows and tend distils fresh pathways beside them for good. The
        # distiller's own embedder is used so the row and the query agree.
        reembedded = self.pathway_store.reembed_stale(embed=self._embed_tasks)
        if reembedded:
            warnings.append(f"re-embedded {reembedded} pathways under the current embedder.")
        chosen = self._choose_groups(started, warnings)
        if isinstance(chosen, TendReport):
            return chosen
        groups, skipped = chosen
        created = 0
        updated = 0
        pathway_ids: list[str] = []
        for cluster_traces, task_centroid, existing in groups:
            pathway = await self._distill_cluster(cluster_traces, task_centroid, warnings)
            if pathway is None:
                skipped += 1
                continue
            from opendaisugi.pathway_local import store_pathway

            refused = store_pathway(self.pathway_store, pathway)
            if refused is not None:
                warnings.append(f"pathway not stored: {refused}")
                skipped += 1
                continue
            pathway_ids.append(pathway.id)
            if existing is None:
                created += 1
            else:
                updated += 1

        return TendReport(
            created=created,
            updated=updated,
            skipped=skipped,
            pathways=pathway_ids,
            duration_s=time.time() - started,
            warnings=warnings,
        )

    def _data_dir(self):
        """The data directory whose recorded endpoints decide locality: the
        journal's (None for a journal with none: the data home)."""
        return getattr(self.journal, "data_dir", None)

    def count_candidates(self) -> int:
        """The dry pass: how many groups ``tend`` would distil
        now. It embeds and groups the traces as ``tend`` does, and calls no
        model and stores nothing."""
        chosen = self._choose_groups(time.time(), [])
        if isinstance(chosen, TendReport):
            return 0
        return len(chosen[0])

    def _choose_groups(self, started: float, warnings: list[str]):
        """The groups to distil, each (traces, task centroid, the pathway it
        would update or None), with the count skipped; or the TendReport that
        ends the run early."""
        formed = self._form_clusters(started, warnings)
        if isinstance(formed, TendReport):
            return formed
        skipped = 0
        groups: list = []
        traces, task_vecs = formed.traces, formed.task_vecs
        for cluster, _combined_centroid in formed.clusters:
            if len(cluster) < self.min_traces:
                skipped += 1
                continue

            cluster_traces = [traces[i] for i in cluster]
            # Staleness check: if an existing pathway already covers this cluster
            # and no cluster trace is newer than the pathway, skip.
            existing = self._find_existing_covering(cluster_traces)
            if existing is not None and not self._cluster_has_new_traces(existing, cluster_traces):
                skipped += 1
                continue

            # Use the task-only centroid for the pathway — PathwayStore.find
            # embeds incoming queries at task-text-only dimensionality, so the
            # stored centroid must match. The structure component shaped the
            # cluster boundary, but pathway lookup stays text-similarity.
            task_centroid = task_vecs[cluster].mean(axis=0)
            groups.append((cluster_traces, task_centroid, existing))
        return groups, skipped

    def explain_clusters(self) -> ClusterExplanation:
        """The dry run of ``tend --explain-clusters``: the clusters exactly as
        ``tend`` forms them, as numbers and project folder names only. It
        calls no model and touches no store."""
        warnings: list[str] = []
        formed = self._form_clusters(time.time(), warnings)
        if isinstance(formed, TendReport):
            return ClusterExplanation(clusters=[], totals=None, warnings=formed.warnings)
        out: list[ClusterStats] = []
        distillable = 0
        for cluster, _ in formed.clusters:
            shape = None
            if formed.struct_vecs is not None:
                shape = _cosine_range(formed.struct_vecs, cluster)
            out.append(
                ClusterStats(
                    projects=list(dict.fromkeys(formed.projects[i] for i in cluster)),
                    size=len(cluster),
                    task=_cosine_range(formed.task_vecs, cluster),
                    shape=shape,
                    permissions=self._kept_permissions([formed.traces[i] for i in cluster]),
                )
            )
            if len(cluster) >= self.min_traces:
                distillable += 1
        totals = ClusterTotals(
            clusters=len(out),
            traces=len(formed.traces),
            projects=len(set(formed.projects)),
            distillable=distillable,
            min_traces=self.min_traces,
        )
        return ClusterExplanation(clusters=out, totals=totals, warnings=warnings)

    def _kept_permissions(self, cluster_traces: list) -> PermissionCount:
        """How many list entries survive the intersection tend makes over
        the cluster's train traces (``_distill_cluster``), as the runs
        recorded them and with their context values lifted. A trace that
        does not load is skipped with no warning: its error may quote it."""
        from opendaisugi.context_params import lift_record

        split_idx = max(1, int(len(cluster_traces) * self.validation_split))
        records = []
        for t in cluster_traces[:split_idx]:
            try:
                records.append(self.journal.load_trace(t.trace_id))
            except Exception:  # noqa: BLE001 - counted as not loaded, as tend skips it
                continue
        if not records:
            return PermissionCount(kept=None, with_lifting=None)

        def _count(recs: list) -> int:
            kept = _intersect_permissions([r.envelope.permissions for r in recs])
            return sum(len(getattr(kept, f) or []) for f in _INTERSECTED_LISTS)

        return PermissionCount(
            kept=_count(records), with_lifting=_count([lift_record(r) for r in records])
        )

    def compare_matchers(self, keys: list[str]) -> list[MatcherComparison]:
        """``--compare-matchers``: the same traces clustered with each
        matcher in ``keys`` (today's first) that can run here with no
        download, as numbers only. A matcher that cannot is listed with its
        reason."""
        import copy

        from opendaisugi._search import local_embedder

        out: list[MatcherComparison] = []
        for key in keys:
            emb, threshold, reason = self._local_embedder(key, local_embedder)
            if emb is None:
                out.append(
                    MatcherComparison(
                        matcher=key,
                        today=not out,
                        available=False,
                        reason=reason,
                        threshold=threshold,
                        clusters=None,
                        sizes=None,
                        task_median=None,
                        shape_median=None,
                        distillable=None,
                    )
                )
                continue
            other = copy.copy(self)
            other.similarity_threshold = threshold

            def _tasks(tasks, emb=emb):
                return emb.encode([_normalize_task_for_embedding(t) for t in tasks])

            def _shapes(sigs, emb=emb):
                return emb.encode([s or "" for s in sigs])

            other._embed_tasks = _tasks
            other._embed_plan_structures = _shapes
            formed = other._form_clusters(time.time(), [])
            if isinstance(formed, TendReport):
                clusters: list = []
                task_cos: list[float] = []
                shape_cos: list[float] = []
            else:
                clusters = [c for c, _ in formed.clusters]
                task_cos = [x for c in clusters for x in _cosines(formed.task_vecs, c)]
                shape_cos = []
                if formed.struct_vecs is not None:
                    shape_cos = [x for c in clusters for x in _cosines(formed.struct_vecs, c)]
            out.append(
                MatcherComparison(
                    matcher=key,
                    today=not out,
                    available=True,
                    reason=None,
                    threshold=threshold,
                    clusters=len(clusters),
                    sizes=[len(c) for c in clusters],
                    task_median=round(_median(task_cos), 4) if task_cos else None,
                    shape_median=round(_median(shape_cos), 4) if shape_cos else None,
                    distillable=sum(1 for c in clusters if len(c) >= self.min_traces),
                )
            )
        return out

    def _local_embedder(self, key: str, local_embedder):
        """The embedder for ``key`` with no download. Overridable in tests."""
        return local_embedder(key)

    def _form_clusters(self, started: float, warnings: list[str]):
        """The traces, embedded and clustered, with each trace's project
        for the explain pass; or the TendReport that ends the run early."""
        since = time.time() - (self.lookback_days * 86400)
        traces = self.journal.list_successful_traces(since=since)
        # A session converted whole has the placeholder task: it names the
        # session, not the work, and would cluster by the id.
        from opendaisugi.hook import is_placeholder_task

        named = [t for t in traces if not is_placeholder_task(t.task)]
        if len(named) < len(traces):
            warnings.append(
                f"tend: left out {len(traces) - len(named)} captured-session trace(s) with no task text."
            )
        traces = named
        # Every task may hold the owner's words, whoever wrote it: a model
        # whose requests leave this machine and its network sees none
        # (the security review).
        if traces and not _model_is_local(self.model, self._data_dir()):
            warnings.append(
                f"tend: left out all {len(traces)} trace(s); {self.model} is not a local model, "
                "and a trace's task may hold the owner's words."
            )
            traces = []
        # A cut trace's task is a pointer (security round 3): the prompt is read
        # from its transcript here, by a local tend only, and kept in memory.
        # The pointer also names the trace's project, the folder its
        # transcript lives in, which the explain pass shows. Any other trace
        # has none.
        from opendaisugi.hook import parse_pointer, resolve_pointer_project

        texts: list[str] = []
        projects: list[str | None] = []
        resolved = []
        for t in traces:
            if parse_pointer(t.task) is None:
                text, project = t.task, None
            else:
                found = resolve_pointer_project(t.task)
                if found is None:
                    continue
                text, project = found
            resolved.append(t)
            texts.append(text)
            projects.append(project)
        if len(resolved) < len(traces):
            warnings.append(
                f"tend: left out {len(traces) - len(resolved)} trace(s) whose prompt its transcript "
                "no longer gives."
            )
        traces = resolved
        if len(traces) < self.min_traces:
            msg = (
                f"tend: only {len(traces)} successful trace(s) in the last "
                f"{self.lookback_days} days, below min_traces={self.min_traces}; "
                f"no pathways distilled."
            )
            _log.info(msg)
            return TendReport(
                created=0,
                updated=0,
                skipped=len(traces),
                pathways=[],
                duration_s=time.time() - started,
                warnings=[*warnings, msg],
            )

        tasks = texts
        embed_started = time.time()
        try:
            task_vecs = self._embed_tasks(tasks)
        except (ImportError, ModuleNotFoundError) as exc:
            # ADR-0019's fallback catches package absence before this point (a
            # missing [search]/[potion] resolves to lexical instead), so this
            # branch now fires only if numpy itself is missing or a package
            # vanished mid-process. Clustering is the token-saving payoff, but the
            # verified journal is already built — distilling zero pathways is a
            # degradation, not a failure. Return a warned report instead of
            # crashing the whole onboard/tend/auto-tend.
            backend = selected_matcher()
            hint = "opendaisugi[potion]" if backend == "potion" else "opendaisugi[search]"
            msg = (
                f"tend: the pathway embedder for matcher_model={backend!r} is not "
                f"available ({exc}); built the verified journal but distilled 0 "
                f"pathways. Install it with: pip install '{hint}', or set "
                f"matcher_model: lexical (no model needed)."
            )
            _log.warning(msg)
            return TendReport(
                created=0,
                updated=0,
                skipped=len(traces),
                pathways=[],
                duration_s=time.time() - started,
                warnings=[*warnings, msg],
            )
        except MatcherNotAvailable as exc:
            # matcher_model names an unbuilt embedder, a misconfiguration the
            # swap menu normally refuses, or a built one that cannot load its
            # model here. Degrade the same way rather than crash: journal
            # built, zero pathways, honest warning.
            msg = f"tend: {exc} Built the verified journal but distilled 0 pathways."
            _log.warning(msg)
            return TendReport(
                created=0,
                updated=0,
                skipped=len(traces),
                pathways=[],
                duration_s=time.time() - started,
                warnings=[*warnings, msg],
            )
        struct_vecs = None
        if self.structure_weight > 0:
            sigs = [t.structure_signature or "" for t in traces]
            struct_vecs = self._embed_plan_structures(sigs)
            # Weighted concatenation: distance over the concat = weighted
            # sum of per-component distances (under L2-normalized inputs).
            # Sentence-transformers returns L2-normalized vectors by default.
            import numpy as _np

            tw = (1.0 - self.structure_weight) ** 0.5
            sw = self.structure_weight**0.5
            vecs = _np.concatenate([task_vecs * tw, struct_vecs * sw], axis=1)
        else:
            vecs = task_vecs
        embed_s = time.time() - embed_started
        cluster_started = time.time()
        clustered = _cluster_with_centroids(
            list(range(len(traces))),
            vecs,
            threshold=self.similarity_threshold,
        )
        cluster_s = time.time() - cluster_started
        _log.info(
            "tend: embedded %d tasks in %.2fs; clustered into %d group(s) in %.2fs "
            "(sizes=%s, threshold=%.2f)",
            len(traces),
            embed_s,
            len(clustered),
            cluster_s,
            [len(c) for c, _ in clustered],
            self.similarity_threshold,
        )
        return _Formed(
            traces=traces,
            projects=projects,
            task_vecs=task_vecs,
            struct_vecs=struct_vecs,
            clusters=clustered,
        )

    async def _distill_cluster(
        self,
        cluster_traces: list,
        centroid: np.ndarray,
        warnings: list[str],
    ) -> "CompiledPathway | None":
        """Distill one cluster into a CompiledPathway, or None if validation fails hard."""
        from opendaisugi.pathway import CompiledPathway

        # Train/test split (chronological; newest traces in test set).
        split_idx = max(1, int(len(cluster_traces) * self.validation_split))
        train = cluster_traces[:split_idx]
        test = cluster_traces[split_idx:]

        # Load full records for train/test sets. A single corrupt YAML must
        # not kill the whole tend() run — skip+warn on parse failure.
        train_records = self._load_records(train, warnings)
        test_records = self._load_records(test, warnings) if test else []

        if not train_records:
            warnings.append("cluster skipped: no loadable train traces after errors")
            return None

        # The fenced-origin mark (security condition 3): one trace a fenced pane
        # caused is enough. A trace whose body did not load has an origin
        # nobody can read, so it counts as fenced (fail closed).
        from opendaisugi.journal import is_fenced_origin

        loaded = train_records + test_records
        fenced_only = len(loaded) < len(cluster_traces) or any(
            is_fenced_origin(getattr(r, "origin", None)) for r in loaded
        )
        # Each run's own context values in its paths become context
        # parameters before the intersection, so two leads' runs of the same
        # job keep {workspace}/... instead of losing every path (context
        # params, step 2). A trace with no recorded context stays as it is.
        from opendaisugi.context_params import lift_record

        train_records = [lift_record(r) for r in train_records]
        test_records = [lift_record(r) for r in test_records]

        # Intersect permissions across train envelopes.
        intersected = _intersect_permissions([r.envelope.permissions for r in train_records])

        # Representative: the last train run whose plan fits the permissions
        # every train run shares, else the last train run. The shared
        # permissions can leave out what one run used (a captured session's
        # envelope admits exactly its own calls); that run's plan would then
        # fail its own pathway's envelope, and the cluster would be dropped
        # although another run fits. The envelope is never widened to fit.
        representative = train_records[-1]
        for rec in reversed(train_records):
            candidate = rec.envelope.model_copy(
                update={"permissions": intersected, "generated_by": "distilled"}
            )
            fit = _verify(rec.plan, candidate)
            if fit.ok and not _z3_timed_out(fit):
                representative = rec
                break
        intersected_envelope = representative.envelope.model_copy(
            update={"permissions": intersected, "generated_by": "distilled"},
        )

        # Do-nothing salvage first (no LLM involved): a cluster whose plans
        # diverge in kind at some positions distills into a MIXED template —
        # invariant steps concrete, data variance typed, divergent positions
        # delegated as AgenticStep leaves under the same envelope. Falls
        # through to the ordinary generalization flow when nothing diverges, no
        # file_read glob gives the leaves a workspace, or the salvaged template
        # does not verify.
        from opendaisugi.pathway import CompiledPathway as _CP
        from opendaisugi.pathway_params import (
            build_delegated_template,
            plan_divergence,
            salvage_workspace,
        )

        try:
            all_plans = [r.plan for r in train_records] + [r.plan for r in test_records]
            divergent, salvage_params = plan_divergence(all_plans)
        except Exception as exc:
            warnings.append(f"divergence analysis failed (continuing frozen): {exc}")
            divergent, salvage_params = [], []
        workspace = (
            salvage_workspace(intersected_envelope.permissions.file_read) if divergent else None
        )
        if divergent and workspace is None:
            warnings.append(
                "delegated salvage skipped: no file_read glob gives the leaf a workspace; "
                "falling back to frozen generalization"
            )
        elif divergent:
            salvaged = build_delegated_template(
                representative.plan, divergent, all_plans, workspace=workspace
            )
            salvage_check = _verify(salvaged, intersected_envelope)
            salvage_timeout = _z3_timed_out(salvage_check)
            if salvage_check.ok and not salvage_timeout:
                try:
                    salvage_sig = plan_structure_signature(salvaged)
                except Exception:
                    salvage_sig = None
                _log.info(
                    "cluster salvaged: size=%d divergent_steps=%s typed_holes=%d",
                    len(cluster_traces),
                    divergent,
                    len(salvage_params),
                )
                return _CP(
                    id=f"pathway_{secrets.token_hex(4)}",
                    task_description=public_description(salvaged),
                    task_embedding=centroid.tolist(),
                    embedding_model=active_model_name(),
                    embedding_model_version=_EMBEDDING_MODEL_VERSION,
                    envelope=intersected_envelope,
                    plan_template=salvaged,
                    source_trace_ids=[t.trace_id for t in cluster_traces],
                    version=1,
                    hit_count=0,
                    distilled_at=time.time(),
                    structure_signature=salvage_sig,
                    parameters=salvage_params,
                    fenced_only=fenced_only,
                )
            if salvage_timeout:
                why = _Z3_TIMEOUT_REASON
            else:
                why = salvage_check.violations[0].message if salvage_check.violations else "unknown"
            warnings.append(
                f"delegated salvage template failed verification ({why})"
                " — falling back to frozen generalization"
            )

        # Pitfalls: all refinement records for cluster sessions.
        pitfalls: list[str] = []
        for t in cluster_traces:
            if t.run_id:
                records = self.journal.get_refinements(t.run_id).records
                pitfalls.extend(_extract_pitfalls(records))
        # Dedupe preserving order, then cap to avoid unbounded prompt growth.
        seen: set[str] = set()
        pitfalls = [p for p in pitfalls if not (p in seen or seen.add(p))]
        if len(pitfalls) > _MAX_PITFALLS:
            pitfalls = pitfalls[:_MAX_PITFALLS] + [
                f"... ({len(pitfalls) - _MAX_PITFALLS} more pitfall(s) truncated)"
            ]

        # No model names the cluster (security round 3): a model's free text
        # cannot be checked for the owner's words, so none is stored. The
        # description is written from the step types when the pathway is
        # stored, and the embedding comes from the prompts, in memory.
        generalized = GeneralizedTemplate(
            task_description=public_description(representative.plan),
            plan_template=representative.plan,
        )
        _ = pitfalls

        # Validate against test set.
        test_plans = [r.plan for r in test_records]
        score, failing = _validate_envelope(intersected_envelope, test_plans)

        # The improvement pass shows the model the failing plans, commands
        # as captured: a local model only (the one allow-list).
        if score < 0.5 and failing and _model_is_local(self.model, self._data_dir()):
            try:
                improved = await _improve_envelope(
                    envelope=intersected_envelope,
                    failing_plans=failing,
                    model=self.model,
                )
                new_score, _ = _validate_envelope(improved, test_plans)
                if new_score > score:
                    intersected_envelope = improved
                    score = new_score
                else:
                    warnings.append(
                        f"cluster improvement pass did not increase score ({score:.2f} → {new_score:.2f})"
                    )
            except Exception as exc:
                warnings.append(f"cluster improvement pass failed: {translate_llm_error(exc)}")

        _log.info(
            "cluster distilled: size=%d train=%d test=%d pitfalls=%d score=%.2f",
            len(cluster_traces),
            len(train_records),
            len(test_records),
            len(pitfalls),
            score,
        )
        # The stored pathway's core invariant is plan_template ⊆ envelope. The
        # template is LLM-generalized, so verify it against the intersected envelope
        # before storing — otherwise an inconsistent pathway is later served as a
        # Tier-0 cache hit and adapt_plan's fallback returns it unverified.
        from opendaisugi.verify import verify as _verify_plan

        tmpl_ok = _verify_plan(generalized.plan_template, intersected_envelope)
        if not tmpl_ok.ok or _z3_timed_out(tmpl_ok):
            if _z3_timed_out(tmpl_ok):
                why = _Z3_TIMEOUT_REASON
            else:
                why = tmpl_ok.violations[0].message if tmpl_ok.violations else "unknown"
            warnings.append(
                f"distilled plan_template does not verify against its envelope ({why}); dropping cluster"
            )
            return None

        try:
            structure_sig = plan_structure_signature(generalized.plan_template)
        except Exception:
            structure_sig = None
        # ADR-0008 B3: diff the cluster's concrete plans into typed data-holes,
        # then re-express them against the generalized template by position.
        # Empty ⇒ a frozen pathway (served verbatim). Never fails distillation.
        from opendaisugi.pathway_params import diff_plans_for_parameters, rekey_to_template

        try:
            cluster_plans = [r.plan for r in train_records] + [r.plan for r in test_records]
            parameters = rekey_to_template(
                diff_plans_for_parameters(cluster_plans), generalized.plan_template
            )
        except Exception as exc:
            warnings.append(f"parameter diff failed (kept frozen): {exc}")
            parameters = []
        return CompiledPathway(
            id=f"pathway_{secrets.token_hex(4)}",
            task_description=generalized.task_description,
            task_embedding=centroid.tolist(),
            embedding_model=active_model_name(),
            embedding_model_version=_EMBEDDING_MODEL_VERSION,
            envelope=intersected_envelope,
            plan_template=generalized.plan_template,
            source_trace_ids=[t.trace_id for t in cluster_traces],
            version=1,
            hit_count=0,
            distilled_at=time.time(),
            structure_signature=structure_sig,
            parameters=parameters,
            fenced_only=fenced_only,
        )

    def _load_records(self, trace_metas: list, warnings: list[str]) -> list:
        """Load TraceRecords for each metadata row, skipping failures with a warning."""
        records = []
        for t in trace_metas:
            try:
                records.append(self.journal.load_trace(t.trace_id))
            except Exception as exc:
                warnings.append(f"load_trace({t.trace_id}) failed: {exc}")
        return records

    def _find_existing_covering(self, cluster_traces: list) -> "CompiledPathway | None":
        """Look for a pathway whose source_trace_ids contain any cluster trace id."""
        existing = self.pathway_store.list_all()
        cluster_ids = {t.trace_id for t in cluster_traces}
        for p in existing:
            if cluster_ids & set(p.source_trace_ids):
                return p
        return None

    def _cluster_has_new_traces(
        self,
        pathway: "CompiledPathway",
        cluster_traces: list,
    ) -> bool:
        """True if any cluster trace isn't already in pathway.source_trace_ids."""
        known = set(pathway.source_trace_ids)
        return any(t.trace_id not in known for t in cluster_traces)


def _model_is_local(model: str, data_dir: "str | None" = None) -> bool:
    """Whether the model's requests stay local: its wire goes to exactly an
    endpoint `daisugi tiers setup` recorded in ``data_dir`` (model_locality,
    the one allow-list)."""
    from opendaisugi.model_locality import model_is_local

    return model_is_local(model, data_dir=data_dir)


async def adapt_plan(
    match: "PathwayMatch",
    task: str,
    *,
    model: str,
    z3_timeout_ms: int,
) -> ActionPlan | None:
    """Adapt a pathway's plan template to a specific task via LLM.

    On LLM failure or verification failure, the unmodified template is
    returned — callers always get back a plan that satisfies the pathway's
    envelope, never a half-validated adaptation.

    The model sees the pathway's public view only, never prompt text; a
    pathway whose steps hold free text is not sent, and no plan (None) is
    returned, so its template never comes back.
    """
    from opendaisugi.pathway_public import public_view

    # The template and envelope as given: what a fallback returns, and what
    # an adapted plan must satisfy. Only the prompt below sees the view.
    given = match.pathway
    view = public_view(given)
    if view is None:
        return None
    # The fallback runs the given commands under the view's task (the
    # step-type description), so no prompt text comes back with it.
    fallback = given.plan_template.model_copy(update={"task": view.plan_template.task}, deep=True)
    match = match.model_copy(update={"pathway": view})
    prompt = (
        "You are adapting a reusable plan template to a specific task.\n\n"
        f"Template plan (generalized):\n{match.pathway.plan_template.model_dump_json(indent=2)}\n\n"
        f"Template task: {match.pathway.task_description}\n"
        f"Specific task: {task}\n\n"
        "Produce an ActionPlan that follows the template's structure but is\n"
        "adapted to the specific task. Keep the same step types and general\n"
        "approach. Adjust paths, commands, URLs, and content to match the\n"
        "specific task."
    )
    try:
        # get_model_client can now raise LLMNotConfigured (preflight, v0.41)
        # before any network call — that is an LLM failure too, so it belongs
        # inside this try/except and falls back to the template like any other.
        client = get_model_client(model)
        adapted = await client.chat.completions.create(
            model=model,
            response_model=ActionPlan,
            messages=[
                {"role": "system", "content": "You adapt plan templates to specific tasks."},
                {"role": "user", "content": prompt},
            ],
            max_retries=2,
        )
    except Exception as exc:
        _log.warning("adapt_plan LLM call failed: %s — returning template", exc)
        return fallback

    verification = _verify(adapted, given.envelope, z3_timeout_ms=z3_timeout_ms)
    if not verification.ok:
        _log.warning(
            "adapted plan failed verification (%d violations) — returning template",
            len(verification.violations),
        )
        return fallback
    return adapted
