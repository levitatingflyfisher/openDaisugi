"""
Canopy v8.5 Stateless Leads Registry & Live Telemetry Adapter.

Reads the master stateless lead registry from
`~/.local/state/opendaisugi/leads/registry.json` along with per-lead
`config.json`, `lead.json`, `rules.md`, `notes.jsonl`, read-only SQLite
`steward.db` inbox counts, and live Pando R2 branch message counts.

Zero PTY writes, zero mutations, pure stdlib Python.
"""

from __future__ import annotations

import sqlite3
from pathlib import Path
from typing import Any

from .datahome_compat import resolve_state_home
from .hygiene import parse_json_safe, scrub_text, utc_now_iso
from .pando_tree import resolve_pando_paths, validate_branch

DEFAULT_LEADS_RELPATH = Path(".local") / "state" / "opendaisugi" / "leads"
MAX_RULES_INJECT_BYTES = 4096

# Map Canopy workshop estate IDs and common aliases to canonical stateless lead IDs.
_ESTATE_TO_LEAD_MAP: dict[str, str] = {
    "lead-steward-floor": "steward",
    "steward": "steward",
    "floor": "steward",
    "lead-opendaisugi": "opendaisugi",
    "lead-pando-memory": "pando",
    "opendaisugi": "opendaisugi",
    "pando": "pando",
    "willow": "willow",
    "lead-canopy-studio": "canopy",
}

# Quarter mapping so stateless leads align cleanly with Canopy's 5 City Quarters.
_LEAD_QUARTER_MAP: dict[str, str] = {
    "steward": "Q1_PLATFORM",
    "core": "Q1_PLATFORM",
    "pando": "Q1_PLATFORM",
    "hermes": "Q1_PLATFORM",
    "canopy": "Q1_PLATFORM",
    "docs": "Q2_APPS",
    "apps": "Q2_APPS",
    "data": "Q2_APPS",
    "studio": "Q3_VENTURES",
    "press": "Q3_VENTURES",
    "hardware": "Q4_RESEARCH",
    "research": "Q4_RESEARCH",
    "archive": "Q5_ARCHIVE",
}


def resolve_leads_dir(
    *,
    home_dir: Path | str | None = None,
    leads_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
) -> Path:
    if leads_dir is not None:
        return Path(leads_dir).expanduser()
    base = Path(home_dir).expanduser() if home_dir is not None else None
    return resolve_state_home(env=env, home=base) / "opendaisugi" / "leads"


def _count_notes_jsonl(notes_path: Path) -> int:
    if not notes_path.is_file():
        return 0
    count = 0
    try:
        for line in notes_path.read_text(encoding="utf-8", errors="replace").splitlines():
            if line.strip():
                count += 1
    except OSError:
        return 0
    return count


def _count_steward_db_pending(state_dir: Path) -> int:
    db_path = state_dir / "steward.db"
    if not db_path.is_file():
        return 0
    conn: sqlite3.Connection | None = None
    try:
        conn = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True, timeout=1.0)
        cur = conn.cursor()
        cur.execute(
            "SELECT COUNT(*) FROM events WHERE lower(coalesce(status, 'pending')) "
            "IN ('pending', 'queued', 'open', 'unread', 'new', '')"
        )
        row = cur.fetchone()
        return int(row[0]) if row and row[0] is not None else 0
    except (sqlite3.Error, OSError, ValueError):
        return 0
    finally:
        if conn is not None:
            try:
                conn.close()
            except sqlite3.Error:
                pass


def _read_json_file(path: Path) -> dict[str, Any]:
    if not path.is_file():
        return {}
    try:
        obj, _ = parse_json_safe(path.read_text(encoding="utf-8", errors="replace"))
        return obj if isinstance(obj, dict) else {}
    except OSError:
        return {}


_GENERIC_LEAD_NAMES = frozenset(
    {"code", "work", "workspace", "src", "repos", "projects", "home", "root"}
)


def _derive_lead_display_name(
    item: dict[str, Any],
    meta: dict[str, Any],
    lid: str,
    *,
    pando_branch: str = "",
    role: str = "",
) -> str:
    """Derive a meaningful lead title instead of a bare root folder name like 'code'."""
    raw_name = scrub_text(str(item.get("name") or meta.get("name") or "")).strip()
    if raw_name and raw_name.lower() not in _GENERIC_LEAD_NAMES:
        return raw_name
    if pando_branch and pando_branch.lower() not in _GENERIC_LEAD_NAMES:
        return scrub_text(pando_branch.replace("-", " ").replace("_", " ").title())
    if role:
        short_role = scrub_text(role).split(",")[0].split(".")[0].strip()
        if short_role:
            return short_role[:40]
    return scrub_text(lid.replace("-", " ").replace("_", " ").title())


def load_stateless_registry(
    *,
    home_dir: Path | str | None = None,
    leads_dir: Path | str | None = None,
) -> dict[str, Any]:
    """Load raw registry + merged per-lead config.json and lead.json metadata."""
    root = resolve_leads_dir(home_dir=home_dir, leads_dir=leads_dir)
    reg_path = root / "registry.json"
    reg = _read_json_file(reg_path)
    raw_leads = reg.get("leads") if isinstance(reg.get("leads"), list) else []

    leads: list[dict[str, Any]] = []
    for item in raw_leads:
        if not isinstance(item, dict):
            continue
        lid = str(item.get("id") or "").strip().lower()
        if not lid:
            continue
        sdir = Path(str(item.get("state_dir") or (root / lid))).expanduser()
        cfg = _read_json_file(sdir / "config.json")
        meta = _read_json_file(sdir / "lead.json")

        pando_branch = str(
            cfg.get("pando_branch") or meta.get("pando_branch") or item.get("pando_branch") or ""
        ).strip()
        pando_store = (
            str(
                cfg.get("pando_store")
                or meta.get("pando_store")
                or item.get("pando_store")
                or "work"
            ).strip()
            or "work"
        )
        workspace = str(
            cfg.get("workspace") or meta.get("workspace") or item.get("workspace") or ""
        ).strip()
        rules_path_str = str(
            cfg.get("rules")
            or meta.get("rules_path")
            or item.get("rules_path")
            or (sdir / "rules.md")
        ).strip()
        notes_path = Path(
            str(meta.get("notes_path") or item.get("notes_path") or (sdir / "notes.jsonl"))
        ).expanduser()

        harness = str(cfg.get("harness") or item.get("harness") or "auto").strip().lower() or "auto"
        warden_mode = (
            str(cfg.get("warden_mode") or item.get("warden_mode") or "off").strip().lower() or "off"
        )
        view_bytes = int(cfg.get("view_bytes") or item.get("view_bytes") or 24576)
        max_turns = int(cfg.get("max_turns") or item.get("max_turns") or 8)

        rules_p = Path(rules_path_str).expanduser()
        rules_bytes = rules_p.stat().st_size if rules_p.is_file() else 0
        seeded_notes = _count_notes_jsonl(notes_path)
        todo_count = seeded_notes or int(item.get("todo_count") or meta.get("todo_count") or 0)

        role_text = scrub_text(str(item.get("role") or meta.get("role") or ""))
        display_name = _derive_lead_display_name(
            item,
            meta,
            lid,
            pando_branch=pando_branch,
            role=role_text,
        )
        leads.append(
            {
                "id": lid,
                "name": display_name,
                "role": role_text,
                "legacy_pane_id": str(
                    item.get("legacy_pane_id") or meta.get("legacy_pane_id") or ""
                ),
                "legacy_pane_parked": bool(
                    item.get("legacy_pane_id") or meta.get("legacy_pane_id")
                ),
                "workspace": workspace,
                "pando_store": pando_store,
                "pando_branch": pando_branch,
                "pando_branch_display": pando_branch or "root",
                "state_dir": str(sdir),
                "config_path": str(sdir / "config.json"),
                "rules_path": str(rules_p),
                "notes_path": str(notes_path),
                "rules_bytes": rules_bytes,
                "seeded_notes_count": seeded_notes,
                "todo_count": todo_count,
                "harness": harness,
                "warden_mode": warden_mode,
                "view_bytes": view_bytes,
                "max_turns": max_turns,
                "wave": int(
                    item.get("wave") if item.get("wave") is not None else meta.get("wave", 0)
                ),
                "quarter_id": _LEAD_QUARTER_MAP.get(lid, "Q1_PLATFORM"),
                "mode": str(item.get("mode") or "stateless"),
                "migrated_at": str(
                    item.get("migrated_at") or reg.get("migrated_at") or "2026-11-28"
                ),
            }
        )

    return {
        "registry_path": str(reg_path),
        "exists": reg_path.is_file(),
        "schema_version": str(reg.get("schema_version") or "1.0.0"),
        "migrated_at": str(reg.get("migrated_at") or "2026-11-28"),
        "leads": leads,
    }


def read_lead_rules(lead: dict[str, Any], *, max_bytes: int = MAX_RULES_INJECT_BYTES) -> str:
    """Safely read a stateless lead's rules.md, bounded to max_bytes."""
    raw_path = str(lead.get("rules_path") or "").strip()
    if not raw_path:
        sdir = str(lead.get("state_dir") or "").strip()
        if sdir:
            raw_path = str(Path(sdir) / "rules.md")
    if not raw_path:
        return ""
    p = Path(raw_path).expanduser()
    if not p.is_file():
        return ""
    try:
        data = p.read_bytes()
    except OSError:
        return ""
    if len(data) > max_bytes:
        data = data[:max_bytes]
    return data.decode("utf-8", errors="ignore").strip()


def resolve_stateless_lead(
    identifier: str | None = None,
    *,
    branch: str | None = None,
    repo_path: str | None = None,
    home_dir: Path | str | None = None,
    leads_dir: Path | str | None = None,
) -> dict[str, Any] | None:
    """
    Resolve a stateless lead from any of:
      - lead_id / name (e.g. 'docs', 'Docs')
      - Canopy workshop estate ID / repo ID (e.g. 'lead-docs', 'docs')
      - Pando branch name (e.g. 'frontend', 'gpu-scheduler', 'docs')
      - legacy coppice pane ID (e.g. 'w1:p303')
      - workspace path prefix match
    """
    reg = load_stateless_registry(home_dir=home_dir, leads_dir=leads_dir)
    leads = reg.get("leads") or []
    if not leads:
        return None

    by_id = {ld["id"].lower(): ld for ld in leads}
    by_name = {ld["name"].lower(): ld for ld in leads}
    by_pane = {ld["legacy_pane_id"].lower(): ld for ld in leads if ld.get("legacy_pane_id")}
    by_branch = {ld["pando_branch"].lower(): ld for ld in leads if ld.get("pando_branch")}

    def _lookup_token(tok: str) -> dict[str, Any] | None:
        clean = tok.strip().lower()
        if not clean or clean in ("root", "main", "steward"):
            if clean == "steward" and "steward" in by_id:
                return by_id["steward"]
            return None
        if clean in by_id:
            return by_id[clean]
        if clean in by_name:
            return by_name[clean]
        if clean in by_pane:
            return by_pane[clean]
        if clean in by_branch:
            return by_branch[clean]
        mapped = _ESTATE_TO_LEAD_MAP.get(clean)
        if mapped and mapped in by_id:
            return by_id[mapped]
        # Strip optional "lead-" or "stateless-" prefix
        for prefix in ("stateless-", "lead-"):
            if clean.startswith(prefix):
                rest = clean[len(prefix) :]
                if rest in by_id:
                    return by_id[rest]
                mapped2 = _ESTATE_TO_LEAD_MAP.get(rest)
                if mapped2 and mapped2 in by_id:
                    return by_id[mapped2]
        return None

    if identifier:
        found = _lookup_token(str(identifier))
        if found:
            return found

    if branch:
        b_clean = str(branch).strip().lower()
        if b_clean in by_branch:
            return by_branch[b_clean]
        found_b = _lookup_token(b_clean)
        if found_b:
            return found_b

    if repo_path:
        rp = str(repo_path).rstrip("/")
        # Prefer longest exact/subpath workspace match so ~/code/project/sub beats ~/code.
        best: dict[str, Any] | None = None
        best_len = -1
        for ld in leads:
            ws = str(ld.get("workspace") or "").rstrip("/")
            if not ws:
                continue
            if rp == ws or rp.startswith(ws + "/"):
                if len(ws) > best_len:
                    best = ld
                    best_len = len(ws)
        if best is not None:
            return best

    return None


def _fast_pando_branch_count(
    *,
    store: str = "work",
    branch: str = "",
    home_dir: Path | str | None = None,
) -> int:
    """Fast O(1) read-only message count from Pando R2 `view.json` (no full JSONL scan)."""
    _clean_store, _data_root, store_dir = resolve_pando_paths(store=store, home_dir=home_dir)
    if store_dir is None or not store_dir.is_dir():
        return 0
    bclean = validate_branch(branch or "root")
    if bclean is None:
        return 0
    target_dir = store_dir if bclean == "root" else (store_dir / "branches" / bclean)
    vj = target_dir / "view.json"
    if vj.is_file():
        obj = _read_json_file(vj)
        cnt = obj.get("count")
        if isinstance(cnt, int) and cnt >= 0:
            return cnt
    return 0


def summarize_stateless_leads(
    *,
    home_dir: Path | str | None = None,
    leads_dir: Path | str | None = None,
) -> dict[str, Any]:
    """Sub-millisecond summary for `/api/health` directly from `registry.json`."""
    root = resolve_leads_dir(home_dir=home_dir, leads_dir=leads_dir)
    reg = _read_json_file(root / "registry.json")
    raw_leads = reg.get("leads") if isinstance(reg.get("leads"), list) else []
    total = len(raw_leads)
    migrated = sum(
        1
        for ld in raw_leads
        if isinstance(ld, dict) and str(ld.get("mode") or "stateless") == "stateless"
    )
    ratio = f"{migrated}/{total}" if total else "0/0"
    return {
        "migrated": migrated,
        "total": total,
        "ratio": ratio,
        "badge": f"{ratio} Leads Stateless",
    }


def probe_stateless_leads(
    *,
    home_dir: Path | str | None = None,
    leads_dir: Path | str | None = None,
    store: str = "work",
) -> dict[str, Any]:
    """
    Build the live `GET /api/leads/stateless` payload combining registry metadata,
    fast O(1) Pando R2 branch message counts, and read-only SQLite inbox counts.
    """
    reg = load_stateless_registry(home_dir=home_dir, leads_dir=leads_dir)
    leads = reg.get("leads") or []

    count_cache: dict[tuple[str, str], int] = {}
    enriched: list[dict[str, Any]] = []
    stateless_count = 0
    total_todos = 0
    total_pending = 0

    for ld in leads:
        item = dict(ld)
        pstore = str(item.get("pando_store") or store or "work").strip() or "work"
        pbranch = str(item.get("pando_branch") or "").strip()
        ckey = (pstore, pbranch)
        if ckey not in count_cache:
            count_cache[ckey] = _fast_pando_branch_count(
                store=pstore, branch=pbranch, home_dir=home_dir
            )
        pmsgs = count_cache[ckey]
        inbox_pending = _count_steward_db_pending(Path(item["state_dir"]))
        wmode = str(item.get("warden_mode") or "off").lower()
        warden_label = "Warden OFF" if wmode == "off" else f"Warden {wmode.upper()}"
        badge = f"Stateless · Neon ({warden_label})"

        item.update(
            {
                "mode": "stateless",
                "badge": badge,
                "pando_messages": pmsgs,
                "inbox_pending": inbox_pending,
                "legacy_pane_parked": True,
            }
        )
        if item["mode"] == "stateless":
            stateless_count += 1
        total_todos += int(item.get("todo_count") or 0)
        total_pending += inbox_pending
        enriched.append(item)

    total = len(enriched)
    return {
        "ok": True,
        "mode": "stateless",
        "registry_path": reg["registry_path"],
        "registry_exists": reg["exists"],
        "migrated_at": reg["migrated_at"],
        "total_leads": total,
        "stateless_count": stateless_count,
        "migrated_ratio": f"{stateless_count}/{total}" if total else "0/0",
        "badge": f"{stateless_count}/{total} Leads Stateless" if total else "0/0 Leads Stateless",
        "total_todos": total_todos,
        "total_inbox_pending": total_pending,
        "default_harness": "auto",
        "default_warden_mode": "off",
        "leads": enriched,
        "timestamp": utc_now_iso(),
    }
