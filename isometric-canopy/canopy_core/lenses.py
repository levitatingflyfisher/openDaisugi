"""
Canopy v7.0 Canonical Non-Physical Lens Projections (`GET /api/colony` & `GET /api/kanban`).

Pure stateless projections computed directly from the EXACT same source of truth as
the 2.5D Isometric City (`world` + `sessions` + `steward` + `warden`):
  - Colony Roster (OG Law #1 strict operator priority):
      1. Needs Input / Warden Asks (pinned at top!)
      2. Active Agents (with honest prompt-cache warmth derived from session age)
      3. Dirty Repos
      4. Calm
  - Kanban Board (`dec_motif_007` canonical 4-column partition):
      Needs Input | Active | Dirty / Queued | Clean / Done
"""

from __future__ import annotations

import datetime as dt
import re
from typing import Any

from .hygiene import scrub_text, utc_now_iso

_ATTENTION_STATES = {
    "waiting",
    "blocked",
    "needs_input",
    "needs-input",
    "attention",
    "approval",
    "ask",
    "paused",
    "error",
}


def _parse_iso_epoch(ts: str) -> float | None:
    raw = str(ts or "").strip()
    if not raw:
        return None
    try:
        # Handle trailing Z and nanosecond fractional timestamps cleanly.
        norm = re.sub(r"\.(\d{6})\d+Z$", r".\1+00:00", raw)
        if norm.endswith("Z"):
            norm = norm[:-1] + "+00:00"
        return dt.datetime.fromisoformat(norm).timestamp()
    except ValueError:
        return None


def _compute_cache_warmth(
    age_seconds: float | None, *, is_live_pane: bool = False
) -> dict[str, Any]:
    """
    Honest prompt-cache warmth indicator computed strictly from session recency:
      - hot:     live pane or <= 5 minutes (prompt cache likely warm)
      - warm:    <= 30 minutes
      - cooling: <= 2 hours
      - cold:    > 2 hours or no session
    """
    if is_live_pane:
        return {"level": "hot", "label": "Hot (live)", "age_seconds": int(age_seconds or 0)}
    if age_seconds is None or age_seconds < 0:
        return {"level": "cold", "label": "Cold", "age_seconds": None}
    age_i = int(age_seconds)
    if age_i <= 300:
        return {"level": "hot", "label": f"Hot ({max(1, age_i // 60)}m)", "age_seconds": age_i}
    if age_i <= 1800:
        return {"level": "warm", "label": f"Warm ({age_i // 60}m)", "age_seconds": age_i}
    if age_i <= 7200:
        return {"level": "cooling", "label": f"Cooling ({age_i // 60}m)", "age_seconds": age_i}
    hours = max(2, age_i // 3600)
    return {"level": "cold", "label": f"Cold ({hours}h+)", "age_seconds": age_i}


def _session_needs_input(sess: dict[str, Any]) -> str | None:
    meta = sess.get("meta") if isinstance(sess.get("meta"), dict) else {}
    state = str(meta.get("state") or "").strip().lower()
    if state in _ATTENTION_STATES:
        return f"{sess.get('harness', 'agent')} pane {sess.get('session_id', '')} is {state}"
    return None


def _extract_steward_inbox_by_repo(
    steward_payload: dict[str, Any] | None,
) -> tuple[list[dict[str, Any]], dict[str, list[dict[str, Any]]]]:
    """Collect pending Steward inbox items globally and keyed by repo/project hint."""
    if not isinstance(steward_payload, dict):
        return [], {}
    inbox = steward_payload.get("inbox")
    if not isinstance(inbox, list):
        return [], {}

    pending_all: list[dict[str, Any]] = []
    by_token: dict[str, list[dict[str, Any]]] = {}
    for item in inbox:
        if not isinstance(item, dict):
            continue
        status = str(item.get("status") or "pending").lower()
        if status not in ("pending", "queued", "unread", "new", "open", ""):
            continue
        pending_all.append(item)
        body_txt = str(item.get("body") or "")
        # Parse `[Canopy | <project_id> | <project_name>]` header if present.
        m = re.match(r"^\s*\[Canopy\s*\|\s*([^|\]]+)(?:\s*\|\s*([^\]]+))?\]", body_txt)
        if m:
            tok1 = m.group(1).strip().lower()
            if tok1:
                by_token.setdefault(tok1, []).append(item)
            if m.group(2):
                tok2 = m.group(2).strip().lower()
                if tok2:
                    by_token.setdefault(tok2, []).append(item)
    return pending_all, by_token


def _is_parked_legacy_pty(sess: dict[str, Any], parked_pane_ids: set[str]) -> bool:
    """Return True when a session record is an idle parked legacy coppice PTY."""
    harness = str(sess.get("harness") or "").strip().lower()
    if harness != "coppice":
        return False
    sid = str(sess.get("session_id") or "").strip().lower()
    meta = sess.get("meta") if isinstance(sess.get("meta"), dict) else {}
    state = str(meta.get("state") or "").strip().lower()
    if sid and sid in parked_pane_ids and state in ("", "idle", "paused", "stopped"):
        return True
    return False


def _match_city_estate_for_lead(
    lead: dict[str, Any], workshop_leads: list[dict[str, Any]]
) -> dict[str, Any] | None:
    """Find the best Canopy City estate matching a stateless lead for smooth Glide (G)."""
    lid = str(lead.get("id") or "").lower()
    ws = str(lead.get("workspace") or "").rstrip("/").lower()
    ws_tail = ws.split("/")[-1] if ws else ""
    pbranch = str(lead.get("pando_branch") or "").lower()
    estate_hints = {
        "steward": "lead-steward-floor",
        "docs": "lead-docs",
        "core": "lead-core",
        "pando": "lead-pando-memory",
        "archive": "lead-archive",
        "hardware": "lead-hardware",
        "hermes": "lead-steward-floor",
        "canopy": "lead-canopy-studio",
        "press": "lead-ventures-press",
        "research": "lead-research-frontier",
        "studio": "lead-studio",
        "data": "lead-data",
        "apps": "lead-apps",
    }
    hint_id = estate_hints.get(lid, "")
    for est in workshop_leads:
        if hint_id and str(est.get("id") or "").lower() == hint_id:
            return est
    for est in workshop_leads:
        hay = f"{est.get('id', '')} {est.get('name', '')} {est.get('lead', '')} {est.get('primaryRepo', '')}".lower()
        if lid in hay or (pbranch and pbranch in hay) or (ws_tail and ws_tail in hay):
            return est
    return workshop_leads[0] if workshop_leads else None


def _collect_canonical_units(
    world: dict[str, Any],
    sessions_payload: dict[str, Any] | None,
    steward_payload: dict[str, Any] | None,
    warden_payload: dict[str, Any] | None,
    *,
    view_mode: str | None = None,
    stateless_leads_payload: dict[str, Any] | None = None,
) -> tuple[str, list[dict[str, Any]], dict[str, Any]]:
    """
    Build normalized per-building/per-estate records from the exact same `world`,
    `sessions`, `steward`, `warden`, and stateless leads registry used by Canopy.
    """
    now_epoch = dt.datetime.now(dt.timezone.utc).timestamp()
    stateless_leads = (
        stateless_leads_payload.get("leads")
        if isinstance(stateless_leads_payload, dict)
        and isinstance(stateless_leads_payload.get("leads"), list)
        else []
    )
    parked_pane_ids = {
        str(ld.get("legacy_pane_id") or "").strip().lower()
        for ld in stateless_leads
        if ld.get("legacy_pane_id") and ld.get("legacy_pane_parked", True)
    }

    resolved_view = (view_mode or world.get("defaultViewMode") or "filesystem").strip().lower()
    if resolved_view not in ("leads", "filesystem"):
        resolved_view = "leads" if (world.get("workshopLeads") or stateless_leads) else "filesystem"

    leads = world.get("workshopLeads") or []
    entries = world.get("entries") or []
    use_stateless_leads = resolved_view == "leads" and len(stateless_leads) > 0
    use_leads = resolved_view == "leads" and len(leads) > 0

    raw_sessions = (sessions_payload or {}).get("sessions") or []
    if not isinstance(raw_sessions, list):
        raw_sessions = []
    # Filter out idle parked legacy coppice PTYs for migrated stateless leads.
    all_sessions = [
        s
        for s in raw_sessions
        if isinstance(s, dict) and not _is_parked_legacy_pty(s, parked_pane_ids)
    ]

    pending_inbox, inbox_by_tok = _extract_steward_inbox_by_repo(steward_payload)

    # Warden proposals count (read-only).
    warden_info = (
        warden_payload
        if isinstance(warden_payload, dict)
        else (steward_payload or {}).get("warden") or {}
    )
    dir_info = warden_info.get("dir_info") if isinstance(warden_info, dict) else {}
    warden_proposals = int((dir_info or {}).get("proposals_count") or 0)
    if isinstance(warden_info.get("data"), dict):
        warden_proposals = max(
            warden_proposals, int(warden_info["data"].get("pending_proposals") or 0)
        )

    # Index world entries by id, lowercase name, and normalized path.
    entry_by_id: dict[str, dict[str, Any]] = {}
    entry_by_path: dict[str, dict[str, Any]] = {}
    for e in entries:
        eid = str(e.get("id") or e.get("repo_id") or "")
        epath = str(e.get("path") or "").rstrip("/")
        if eid:
            entry_by_id[eid.lower()] = e
        if epath:
            entry_by_path[epath] = e

    # Index stateless leads by workspace path for filesystem-mode annotation.
    stateless_by_ws: dict[str, dict[str, Any]] = {}
    for ld in stateless_leads:
        ws = str(ld.get("workspace") or "").rstrip("/")
        if ws:
            stateless_by_ws[ws] = ld

    def _match_sessions(
        unit_ids: set[str], unit_names: set[str], unit_paths: list[str]
    ) -> list[dict[str, Any]]:
        matched: list[dict[str, Any]] = []
        for s in all_sessions:
            if not isinstance(s, dict):
                continue
            sid_repo = str(s.get("repo_id") or "").lower()
            sname_repo = str(s.get("repo_name") or "").lower()
            spath = str(s.get("repo_path") or "").rstrip("/")
            if sid_repo and sid_repo in unit_ids:
                matched.append(s)
                continue
            if sname_repo and sname_repo in unit_names:
                matched.append(s)
                continue
            if spath and any(
                up and (spath == up or spath.startswith(up + "/")) for up in unit_paths
            ):
                matched.append(s)
                continue
        return matched

    normalized: list[dict[str, Any]] = []

    if use_stateless_leads:
        for ld in stateless_leads:
            lid = str(ld.get("id") or "")
            name = scrub_text(str(ld.get("name") or lid))
            role = scrub_text(str(ld.get("role") or ""))
            ws = str(ld.get("workspace") or "").rstrip("/")
            pbranch = str(ld.get("pando_branch") or "").strip() or "root"
            pmsgs = int(ld.get("pando_messages") or 0)
            todo_count = int(ld.get("todo_count") or 0)
            inbox_pending = int(ld.get("inbox_pending") or 0)
            badge = str(ld.get("badge") or "Stateless · Neon (Warden OFF)")
            wmode = str(ld.get("warden_mode") or "off")

            # Match corresponding world git entry & City estate for real dirty status and Glide (G).
            matched_entry = entry_by_path.get(ws)
            if matched_entry is None and ws:
                # Try parent workspace path (e.g. ~/code/project/sub -> project)
                for epath, eobj in entry_by_path.items():
                    if ws.startswith(epath + "/"):
                        matched_entry = eobj
                        break
            est = _match_city_estate_for_lead(ld, leads)
            qid = str(ld.get("quarter_id") or (est.get("quarterId") if est else "Q1_PLATFORM"))
            gx = int((est or {}).get("gx") or 0)
            gy = int((est or {}).get("gy") or 0)
            sprite_id = str((est or {}).get("spriteId") or "b01")
            city_unit_id = str((est or {}).get("id") or (matched_entry or {}).get("id") or lid)

            git_obj = (
                (matched_entry or {}).get("git")
                if isinstance((matched_entry or {}).get("git"), dict)
                else {}
            )
            git_branch = str(git_obj.get("branch") or "")
            is_dirty = bool(git_obj.get("isDirty"))
            dirty_count = int(git_obj.get("dirtyCount") or (1 if is_dirty else 0))
            is_broken = bool(git_obj.get("isBroken"))

            unit_ids = {lid.lower(), city_unit_id.lower()}
            unit_names = {name.lower(), lid.lower(), pbranch.lower()}
            unit_paths = [ws] if ws else []
            matched_sessions = _match_sessions(unit_ids, unit_names, unit_paths)
            matched_sessions.sort(key=lambda s: str(s.get("updated_at") or ""), reverse=True)

            harnesses = sorted(
                {str(s.get("harness") or "") for s in matched_sessions if s.get("harness")}
            )
            latest_sess = matched_sessions[0] if matched_sessions else None
            is_live_pane = any(s.get("harness") in ("tmux", "coppice") for s in matched_sessions)

            freshest_age: float | None = None
            if latest_sess:
                ep = _parse_iso_epoch(str(latest_sess.get("updated_at") or ""))
                if ep is not None:
                    freshest_age = max(0.0, now_epoch - ep)
            warmth = (
                _compute_cache_warmth(freshest_age, is_live_pane=is_live_pane)
                if latest_sess
                else {"level": "warm", "label": "Stateless (24 KiB)", "age_seconds": 0}
            )

            queued_items: list[dict[str, Any]] = []
            seen_q: set[str] = set()
            for tok in unit_ids | unit_names:
                for qi in inbox_by_tok.get(tok, []):
                    qkey = str(qi.get("request_id") or qi.get("id") or "")
                    if qkey not in seen_q:
                        seen_q.add(qkey)
                        queued_items.append(qi)

            needs_input_reasons: list[str] = []
            for s in matched_sessions:
                reason = _session_needs_input(s)
                if reason:
                    needs_input_reasons.append(reason)
            if is_broken:
                needs_input_reasons.append("Git metadata needs repair")
            if warden_proposals > 0 and lid in ("steward", "core"):
                needs_input_reasons.append(f"{warden_proposals} Warden proposal(s) awaiting review")
            total_queued = len(queued_items) + inbox_pending
            if total_queued > 0:
                needs_input_reasons.append(f"{total_queued} pending Steward inbox request(s)")

            is_active = bool(
                is_live_pane
                or (freshest_age is not None and freshest_age <= 7200)
                or (len(matched_sessions) > 0 and warmth["level"] in ("hot", "warm", "cooling"))
            )

            normalized.append(
                {
                    "id": lid,
                    "repo_id": lid,
                    "lead_id": lid,
                    "city_unit_id": city_unit_id,
                    "name": name,
                    "lead": role,
                    "quarter_id": qid,
                    "gx": gx,
                    "gy": gy,
                    "sprite_id": sprite_id,
                    "path": ws,
                    "pando_key": pbranch,
                    "pando_branch": pbranch,
                    "pando_messages": pmsgs,
                    "todo_count": todo_count,
                    "inbox_pending": inbox_pending,
                    "stateless": True,
                    "mode": "stateless",
                    "stateless_badge": badge,
                    "warden_mode": wmode,
                    "legacy_pane_id": str(ld.get("legacy_pane_id") or ""),
                    "legacy_pane_parked": bool(ld.get("legacy_pane_parked", True)),
                    "summary": role,
                    "branch": git_branch or pbranch,
                    "is_dirty": is_dirty,
                    "dirty_count": dirty_count,
                    "is_broken": is_broken,
                    "member_count": 1,
                    "sessions_count": len(matched_sessions),
                    "active_sessions": len(matched_sessions) if is_active else 0,
                    "harnesses": harnesses,
                    "cache_warmth": warmth,
                    "latest_session": (
                        {
                            "harness": latest_sess.get("harness", ""),
                            "session_id": latest_sess.get("session_id", ""),
                            "title": latest_sess.get("title", ""),
                            "updated_at": latest_sess.get("updated_at", ""),
                            "resume_command": latest_sess.get("resume_command", ""),
                            "resume_uri": latest_sess.get("resume_uri", ""),
                        }
                        if latest_sess
                        else None
                    ),
                    "resume_command": str((latest_sess or {}).get("resume_command") or ""),
                    "steward_queued": total_queued,
                    "needs_input": len(needs_input_reasons) > 0,
                    "needs_input_reasons": needs_input_reasons,
                    "is_active": is_active,
                    "freshest_age_seconds": freshest_age,
                }
            )
    else:
        raw_units = leads if use_leads else entries
        for item in raw_units:
            uid = str(item.get("id") or item.get("repo_id") or "")
            name = scrub_text(str(item.get("name") or uid))
            lead_name = scrub_text(str(item.get("lead") or ""))
            qid = str(item.get("quarterId") or "")
            gx = int(item.get("gx") or 0)
            gy = int(item.get("gy") or 0)
            sprite_id = str(item.get("spriteId") or "b01")
            pando_key = str(item.get("pandoKey") or item.get("primaryRepo") or name)
            path = str(item.get("path") or "")
            summary = scrub_text(str(item.get("summary") or ""))

            unit_ids = {uid.lower()}
            unit_names = {name.lower()}
            unit_paths = [path.rstrip("/")] if path else []

            member_repos = item.get("memberRepos") or item.get("repos") or []
            git_obj = item.get("git") if isinstance(item.get("git"), dict) else {}
            branch = str(git_obj.get("branch") or item.get("branch") or "")
            is_dirty = bool(git_obj.get("isDirty") or item.get("isDirty"))
            dirty_count = int(
                git_obj.get("dirtyCount") or item.get("dirtyCount") or (1 if is_dirty else 0)
            )
            is_broken = bool(git_obj.get("isBroken"))
            member_count = int(item.get("repoCount") or len(member_repos) or 1)

            if use_leads:
                prim = str(item.get("primaryRepo") or "").lower()
                if prim:
                    unit_names.add(prim)
                for m in member_repos:
                    if isinstance(m, dict):
                        mid = str(m.get("id") or "").lower()
                        mname = str(m.get("name") or "").lower()
                        mpath = str(m.get("path") or "").rstrip("/")
                        if mid:
                            unit_ids.add(mid)
                        if mname:
                            unit_names.add(mname)
                        if mpath:
                            unit_paths.append(mpath)
                        mgit = m.get("git") if isinstance(m.get("git"), dict) else {}
                        if mgit.get("isDirty"):
                            is_dirty = True
                            dirty_count = max(dirty_count, int(mgit.get("dirtyCount") or 1))
                        if mgit.get("isBroken"):
                            is_broken = True
                        if not branch and mgit.get("branch"):
                            branch = str(mgit.get("branch"))
                    elif isinstance(m, str):
                        unit_names.add(m.lower())
                        ent = entry_by_id.get(m.lower())
                        if ent:
                            epath = str(ent.get("path") or "").rstrip("/")
                            if epath:
                                unit_paths.append(epath)

            matched_sessions = _match_sessions(unit_ids, unit_names, unit_paths)
            matched_sessions.sort(key=lambda s: str(s.get("updated_at") or ""), reverse=True)

            harnesses = sorted(
                {str(s.get("harness") or "") for s in matched_sessions if s.get("harness")}
            )
            latest_sess = matched_sessions[0] if matched_sessions else None
            is_live_pane = any(s.get("harness") in ("tmux", "coppice") for s in matched_sessions)

            freshest_age: float | None = None
            if latest_sess:
                ep = _parse_iso_epoch(str(latest_sess.get("updated_at") or ""))
                if ep is not None:
                    freshest_age = max(0.0, now_epoch - ep)

            warmth = _compute_cache_warmth(freshest_age, is_live_pane=is_live_pane)

            queued_items: list[dict[str, Any]] = []
            seen_q: set[str] = set()
            for tok in unit_ids | unit_names:
                for qi in inbox_by_tok.get(tok, []):
                    qkey = str(qi.get("request_id") or qi.get("id") or "")
                    if qkey not in seen_q:
                        seen_q.add(qkey)
                        queued_items.append(qi)

            needs_input_reasons: list[str] = []
            for s in matched_sessions:
                reason = _session_needs_input(s)
                if reason:
                    needs_input_reasons.append(reason)
            if is_broken:
                needs_input_reasons.append("Git metadata needs repair")
            if warden_proposals > 0 and (
                "steward" in uid.lower() or "opendaisugi" in uid.lower() or "steward" in unit_names
            ):
                needs_input_reasons.append(f"{warden_proposals} Warden proposal(s) awaiting review")
            if queued_items:
                needs_input_reasons.append(f"{len(queued_items)} pending Steward inbox request(s)")

            is_active = bool(
                is_live_pane
                or (freshest_age is not None and freshest_age <= 7200)
                or (len(matched_sessions) > 0 and warmth["level"] in ("hot", "warm", "cooling"))
            )

            matched_sl = stateless_by_ws.get(path.rstrip("/")) if path else None
            row_out: dict[str, Any] = {
                "id": uid,
                "repo_id": uid,
                "name": name,
                "lead": lead_name,
                "quarter_id": qid,
                "gx": gx,
                "gy": gy,
                "sprite_id": sprite_id,
                "path": path,
                "pando_key": pando_key,
                "summary": summary,
                "branch": branch,
                "is_dirty": is_dirty,
                "dirty_count": dirty_count,
                "is_broken": is_broken,
                "member_count": member_count,
                "sessions_count": len(matched_sessions),
                "active_sessions": len(matched_sessions) if is_active else 0,
                "harnesses": harnesses,
                "cache_warmth": warmth,
                "latest_session": (
                    {
                        "harness": latest_sess.get("harness", ""),
                        "session_id": latest_sess.get("session_id", ""),
                        "title": latest_sess.get("title", ""),
                        "updated_at": latest_sess.get("updated_at", ""),
                        "resume_command": latest_sess.get("resume_command", ""),
                        "resume_uri": latest_sess.get("resume_uri", ""),
                    }
                    if latest_sess
                    else None
                ),
                "resume_command": str((latest_sess or {}).get("resume_command") or ""),
                "steward_queued": len(queued_items),
                "needs_input": len(needs_input_reasons) > 0,
                "needs_input_reasons": needs_input_reasons,
                "is_active": is_active,
                "freshest_age_seconds": freshest_age,
            }
            if matched_sl is not None:
                row_out.update(
                    {
                        "stateless": True,
                        "mode": "stateless",
                        "lead_id": matched_sl.get("id", ""),
                        "stateless_badge": matched_sl.get("badge")
                        or "Stateless · Neon (Warden OFF)",
                        "pando_branch": matched_sl.get("pando_branch") or "root",
                        "pando_messages": int(matched_sl.get("pando_messages") or 0),
                        "todo_count": int(matched_sl.get("todo_count") or 0),
                        "legacy_pane_parked": True,
                    }
                )
            normalized.append(row_out)

    stateless_summary = {
        "migrated": int((stateless_leads_payload or {}).get("stateless_count") or 0),
        "total": int((stateless_leads_payload or {}).get("total_leads") or 0),
        "ratio": str((stateless_leads_payload or {}).get("migrated_ratio") or "0/0"),
        "badge": str((stateless_leads_payload or {}).get("badge") or "0/0 Leads Stateless"),
        "total_todos": int((stateless_leads_payload or {}).get("total_todos") or 0),
    }

    meta = {
        "view_mode": "leads" if (use_stateless_leads or use_leads) else "filesystem",
        "total_units": len(normalized),
        "total_sessions": len(all_sessions),
        "steward_pending_inbox": len(pending_inbox),
        "warden_proposals": warden_proposals,
        "warden_wired": bool(warden_info.get("wired")) if isinstance(warden_info, dict) else False,
        "steward_wired": bool((steward_payload or {}).get("ok"))
        if isinstance(steward_payload, dict)
        else False,
        "stateless_summary": stateless_summary,
    }
    return meta["view_mode"], normalized, meta


def build_colony_projection(
    world: dict[str, Any],
    sessions_payload: dict[str, Any] | None = None,
    steward_payload: dict[str, Any] | None = None,
    warden_payload: dict[str, Any] | None = None,
    *,
    view_mode: str | None = None,
    stateless_leads_payload: dict[str, Any] | None = None,
) -> dict[str, Any]:
    """
    Canonical Colony Roster projection (OG Law #1 strict priority order):
      1. Needs Input (pinned at top!)
      2. Active Agents
      3. Dirty Repos
      4. Calm
    """
    resolved_view, units, meta = _collect_canonical_units(
        world,
        sessions_payload,
        steward_payload,
        warden_payload,
        view_mode=view_mode,
        stateless_leads_payload=stateless_leads_payload,
    )

    buckets: dict[str, list[dict[str, Any]]] = {
        "needs_input": [],
        "active_agents": [],
        "dirty_repos": [],
        "calm": [],
    }

    for u in units:
        row = dict(u)
        if row["needs_input"]:
            lane = "needs_input"
            rank = 0
        elif row["is_active"]:
            lane = "active_agents"
            rank = 1
        elif row["is_dirty"]:
            lane = "dirty_repos"
            rank = 2
        else:
            lane = "calm"
            rank = 3
        row["lane"] = lane
        row["priority_rank"] = rank
        buckets[lane].append(row)

    # Deterministic intra-bucket sorting.
    buckets["needs_input"].sort(
        key=lambda r: (-len(r["needs_input_reasons"]), -r["dirty_count"], r["name"].lower())
    )
    buckets["active_agents"].sort(
        key=lambda r: (
            r["freshest_age_seconds"] if r["freshest_age_seconds"] is not None else 1e12,
            -r["sessions_count"],
            r["name"].lower(),
        )
    )
    buckets["dirty_repos"].sort(key=lambda r: (-r["dirty_count"], r["name"].lower()))
    buckets["calm"].sort(key=lambda r: (-r["sessions_count"], r["name"].lower()))

    groups = [
        {
            "id": "needs_input",
            "title": "Needs Input",
            "priority": 1,
            "pinned": True,
            "count": len(buckets["needs_input"]),
            "items": buckets["needs_input"],
        },
        {
            "id": "active_agents",
            "title": "Active Agents",
            "priority": 2,
            "pinned": False,
            "count": len(buckets["active_agents"]),
            "items": buckets["active_agents"],
        },
        {
            "id": "dirty_repos",
            "title": "Dirty Repos",
            "priority": 3,
            "pinned": False,
            "count": len(buckets["dirty_repos"]),
            "items": buckets["dirty_repos"],
        },
        {
            "id": "calm",
            "title": "Calm",
            "priority": 4,
            "pinned": False,
            "count": len(buckets["calm"]),
            "items": buckets["calm"],
        },
    ]

    flat_items = (
        buckets["needs_input"] + buckets["active_agents"] + buckets["dirty_repos"] + buckets["calm"]
    )

    return {
        "ok": True,
        "lens": "colony",
        "ordering_law": "OG_LAW_1_NEEDS_INPUT_FIRST",
        "stateless": True,
        "view_mode": resolved_view,
        "source_of_truth": {
            "world_generated_at": world.get("generatedAt", ""),
            "world_mode": world.get("worldMode", ""),
            "total_sessions": meta["total_sessions"],
            "steward_wired": meta["steward_wired"],
            "warden_wired": meta["warden_wired"],
        },
        "counts": {
            "needs_input": len(buckets["needs_input"]),
            "active_agents": len(buckets["active_agents"]),
            "dirty_repos": len(buckets["dirty_repos"]),
            "calm": len(buckets["calm"]),
            "total": len(flat_items),
        },
        "steward_summary": {
            "pending_inbox": meta["steward_pending_inbox"],
            "wired": meta["steward_wired"],
        },
        "warden_summary": {
            "pending_proposals": meta["warden_proposals"],
            "wired": meta["warden_wired"],
        },
        "stateless_summary": meta["stateless_summary"],
        "groups": groups,
        "items": flat_items,
        "generated_at": utc_now_iso(),
    }


def build_kanban_projection(
    world: dict[str, Any],
    sessions_payload: dict[str, Any] | None = None,
    steward_payload: dict[str, Any] | None = None,
    warden_payload: dict[str, Any] | None = None,
    *,
    view_mode: str | None = None,
    stateless_leads_payload: dict[str, Any] | None = None,
) -> dict[str, Any]:
    """
    Canonical Kanban Board projection (`Needs Input | Active | Dirty / Queued | Clean / Done`).
    Exact disjoint & exhaustive partition over the same canonical world entities.
    """
    resolved_view, units, meta = _collect_canonical_units(
        world,
        sessions_payload,
        steward_payload,
        warden_payload,
        view_mode=view_mode,
        stateless_leads_payload=stateless_leads_payload,
    )

    cols: dict[str, list[dict[str, Any]]] = {
        "needs_input": [],
        "active": [],
        "dirty_queued": [],
        "clean_done": [],
    }

    for u in units:
        card = dict(u)
        # In Kanban, Steward queued items without blocking asks sit cleanly in Dirty / Queued,
        # while Warden asks, waiting panes, or broken repos sit in Needs Input.
        has_blocking_ask = bool(
            u["is_broken"]
            or any("warden" in r.lower() or "pane" in r.lower() for r in u["needs_input_reasons"])
        )
        if has_blocking_ask:
            col_id = "needs_input"
        elif u["is_active"]:
            col_id = "active"
        elif u["is_dirty"] or u["steward_queued"] > 0:
            col_id = "dirty_queued"
        else:
            col_id = "clean_done"
        card["column_id"] = col_id
        cols[col_id].append(card)

    cols["needs_input"].sort(key=lambda c: (-len(c["needs_input_reasons"]), c["name"].lower()))
    cols["active"].sort(
        key=lambda c: (
            c["freshest_age_seconds"] if c["freshest_age_seconds"] is not None else 1e12,
            c["name"].lower(),
        )
    )
    cols["dirty_queued"].sort(
        key=lambda c: (-c["steward_queued"], -c["dirty_count"], c["name"].lower())
    )
    cols["clean_done"].sort(key=lambda c: (-c["sessions_count"], c["name"].lower()))

    columns = [
        {
            "id": "needs_input",
            "title": "Needs Input",
            "count": len(cols["needs_input"]),
            "cards": cols["needs_input"],
        },
        {
            "id": "active",
            "title": "Active",
            "count": len(cols["active"]),
            "cards": cols["active"],
        },
        {
            "id": "dirty_queued",
            "title": "Dirty / Queued",
            "count": len(cols["dirty_queued"]),
            "cards": cols["dirty_queued"],
        },
        {
            "id": "clean_done",
            "title": "Clean / Done",
            "count": len(cols["clean_done"]),
            "cards": cols["clean_done"],
        },
    ]

    all_cards = cols["needs_input"] + cols["active"] + cols["dirty_queued"] + cols["clean_done"]

    return {
        "ok": True,
        "lens": "kanban",
        "stateless": True,
        "view_mode": resolved_view,
        "source_of_truth": {
            "world_generated_at": world.get("generatedAt", ""),
            "world_mode": world.get("worldMode", ""),
            "total_sessions": meta["total_sessions"],
            "steward_wired": meta["steward_wired"],
            "warden_wired": meta["warden_wired"],
        },
        "counts": {
            "needs_input": len(cols["needs_input"]),
            "active": len(cols["active"]),
            "dirty_queued": len(cols["dirty_queued"]),
            "clean_done": len(cols["clean_done"]),
            "total": len(all_cards),
        },
        "steward_summary": {
            "pending_inbox": meta["steward_pending_inbox"],
            "wired": meta["steward_wired"],
        },
        "warden_summary": {
            "pending_proposals": meta["warden_proposals"],
            "wired": meta["warden_wired"],
        },
        "stateless_summary": meta["stateless_summary"],
        "columns": columns,
        "cards": all_cards,
        "generated_at": utc_now_iso(),
    }
