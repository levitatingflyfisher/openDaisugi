"""
Modular Stack Wiring & Guided Setup Helper (`L0..L4`) for Canopy Pristine v5.0.

Probes all 5 progressive layers (`L0` Folder/Git, `L1` Harnesses + Coppice,
`L2` Warden, `L3` Pando R2, `L4` Pure Steward) and emits structured `stack_wiring`
JSON plus dry-runnable setup previews. Never forces higher layers and never mutates disk.
"""

from __future__ import annotations

import json
import os
import shutil
from pathlib import Path
from typing import Any

from .adapters import (
    discover_coppice_panes,
    discover_tmux_panes,
    inspect_steward_config,
    probe_pando,
    probe_warden,
)
from .hygiene import CANOPY_VERSION, utc_now_iso


def _which(binary: str, env: dict[str, str] | None = None) -> str | None:
    path_str = env.get("PATH") if env is not None else os.environ.get("PATH")
    found = shutil.which(binary, path=path_str)
    if found:
        return found
    if env is None:
        cand = Path.home() / ".local" / "bin" / binary
        if cand.is_file() and os.access(cand, os.X_OK):
            return str(cand)
    return None


def _dir_has_entries(path: Path) -> bool:
    if not path.is_dir():
        return False
    try:
        return any(True for _ in path.iterdir())
    except OSError:
        return False


def build_stack_wiring(
    root_dir: str | Path,
    *,
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
    steward_state_dir: str | Path | None = None,
    session_counts: dict[str, int] | None = None,
) -> dict[str, Any]:
    """
    Probe all 5 layers (L0..L4) + all 7 harnesses + coppice + daisugi.
    Returns structured `stack_wiring` JSON with exact copyable setup commands.
    """
    root = Path(root_dir).expanduser().resolve(strict=False)
    base_home = home_dir if home_dir is not None else Path.home()
    counts = session_counts or {}

    daisugi_bin = _which("daisugi", env=env)
    coppice_bin = _which("coppice", env=env)
    git_bin = _which("git", env=env)

    # L0: Universal Filesystem & Git (ALWAYS active when root exists).
    l0_active = root.is_dir()
    l0_module = {
        "id": "l0_world",
        "level": "L0",
        "name": "Universal Folder & Git Scanner",
        "optional": False,
        "installed": True,
        "wired": l0_active,
        "status": "active" if l0_active else "available_unwired",
        "summary": f"Scanning {root} with zero config (git={'available' if git_bin else 'fallback'}).",
        "why_it_helps": "Maps any plain folder of git repos into an instant isometric city with branch and dirty badges. Zero lock-in.",
        "detected_details": {
            "root_dir": str(root),
            "root_exists": l0_active,
            "git_bin": git_bin or "",
        },
        "setup_commands": [
            f"python3 isometric-canopy/canopy_daemon.py --root {root} --port 8096",
        ],
        "verify_command": f"python3 isometric-canopy/coppice_shadow.py --root {root} --list",
    }

    # L1: All 7 Harnesses + Coppice.
    harness_specs: list[dict[str, Any]] = [
        {
            "id": "harness_agy",
            "binary": "agy",
            "name": "Antigravity CLI (agy)",
            "store_path": base_home / ".gemini" / "antigravity-cli" / "brain",
            "why": "Discovers live Antigravity conversations with 1-click conversation:// and `agy --resume` jump.",
            "install_hint": "agy --help  # Install Antigravity CLI via mise or release binary",
            "wire_cmds": [
                "agy --continue",
                "daisugi pando follow --source agy --once",
            ],
        },
        {
            "id": "harness_omp",
            "binary": "omp",
            "name": "oh-my-pi (omp)",
            "store_path": base_home / ".omp" / "agent" / "agent.db",
            "why": "Reads ~/.omp/agent/agent.db and ~/.omp/agent/sessions/ read-only so omp sessions map to your repo parcels.",
            "install_hint": "mise use -g omp  # or install oh-my-pi",
            "wire_cmds": [
                f"omp --cwd {root}",
                "omp --continue",
            ],
        },
        {
            "id": "harness_pi",
            "binary": "pi",
            "name": "pi Coding Agent",
            "store_path": base_home / ".pi" / "agent" / "sessions",
            "why": "Reads ~/.pi/agent/sessions/ read-only and gives 1-click `pi --session` resume per repo.",
            "install_hint": "npm i -g @mariozechner/pi-coding-agent",
            "wire_cmds": [
                f"cd {root} && pi",
                "pi --resume",
            ],
        },
        {
            "id": "harness_claude",
            "binary": "claude",
            "name": "Claude Code",
            "store_path": base_home / ".claude" / "projects",
            "why": "Maps ~/.claude/projects/ threads to every repo parcel with 1-click `claude --resume <id>`.",
            "install_hint": "npm i -g @anthropic-ai/claude-code",
            "wire_cmds": [
                f"cd {root} && claude",
                "daisugi install --harness claude",
            ],
        },
        {
            "id": "harness_codex",
            "binary": "codex",
            "name": "OpenAI Codex CLI",
            "store_path": base_home / ".codex" / "state_5.sqlite",
            "why": "Reads ~/.codex/state_5.sqlite read-only to list Codex threads and `codex resume <id>` commands.",
            "install_hint": "npm i -g @openai/codex",
            "wire_cmds": [
                f"cd {root} && codex",
                "codex resume --last",
            ],
        },
        {
            "id": "harness_opencode",
            "binary": "opencode",
            "name": "OpenCode",
            "store_path": base_home / ".local" / "share" / "opencode" / "opencode.db",
            "why": "Reads OpenCode's local SQLite store read-only (`?mode=ro&immutable=1`) for repo session drill-down.",
            "install_hint": "curl -fsSL https://opencode.ai/install | bash",
            "wire_cmds": [
                f"opencode {root}",
            ],
        },
    ]

    harness_modules: list[dict[str, Any]] = []
    any_l1_active = False

    for spec in harness_specs:
        bname = spec["binary"]
        bin_path = _which(bname, env=env)
        spath: Path = spec["store_path"]
        store_exists = spath.is_file() or _dir_has_entries(spath)
        scount = int(counts.get(bname, 0))
        installed = bool(bin_path) or store_exists
        omp_telemetry_only = False
        if bname == "omp":
            omp_sessions_dir = base_home / ".omp" / "agent" / "sessions"
            has_omp_sessions = scount > 0 or _dir_has_entries(omp_sessions_dir)
            wired = has_omp_sessions
            omp_telemetry_only = store_exists and not has_omp_sessions
        else:
            wired = store_exists or scount > 0
        if wired:
            any_l1_active = True
        status = "active" if wired else ("available_unwired" if installed else "not_installed")
        if wired:
            summary_txt = f"Store detected ({scount} sessions discovered, strictly read-only)."
        elif omp_telemetry_only:
            summary_txt = "Telemetry DB detected (~/.omp/agent/agent.db, 0 session transcripts yet, strictly read-only)."
        elif bin_path:
            summary_txt = f"Binary found at {bin_path}; start a session to populate local store."
        else:
            summary_txt = "Not installed (optional)."
        harness_modules.append(
            {
                "id": spec["id"],
                "harness": bname,
                "level": "L1",
                "name": spec["name"],
                "optional": True,
                "installed": installed,
                "wired": wired,
                "status": status,
                "session_count": scount,
                "summary": summary_txt,
                "why_it_helps": spec["why"],
                "detected_details": {
                    "binary": bin_path or "",
                    "store_path": str(spath),
                    "store_present": store_exists,
                    **({"telemetry_only": True} if omp_telemetry_only else {}),
                },
                "setup_commands": spec["wire_cmds"]
                if installed
                else [spec["install_hint"]] + spec["wire_cmds"],
                "verify_command": f"ls -la {spath}",
            }
        )

    # tmux probe
    tmux_sessions, tmux_diag = discover_tmux_panes(env=env)
    tmux_installed = bool(tmux_diag.get("installed"))
    tmux_active = bool(tmux_diag.get("running")) or len(tmux_sessions) > 0
    if tmux_active:
        any_l1_active = True
    harness_modules.append(
        {
            "id": "harness_tmux",
            "harness": "tmux",
            "level": "L1",
            "name": "tmux Live Panes",
            "optional": True,
            "installed": tmux_installed,
            "wired": tmux_active,
            "status": "active"
            if tmux_active
            else ("available_unwired" if tmux_installed else "not_installed"),
            "session_count": len(tmux_sessions),
            "summary": (
                f"{len(tmux_sessions)} live tmux panes detected."
                if tmux_active
                else (
                    "tmux installed; no active server running."
                    if tmux_installed
                    else "Not installed (optional)."
                )
            ),
            "why_it_helps": "Shows live terminal panes per repo with 1-click `tmux attach` commands.",
            "detected_details": tmux_diag,
            "setup_commands": [f"tmux new-session -s canopy -c {root}"],
            "verify_command": "tmux list-panes -a",
        }
    )

    # coppice probe
    coppice_sessions, coppice_diag = discover_coppice_panes(env=env)
    coppice_installed = bool(coppice_bin)
    coppice_active = bool(coppice_diag.get("running"))
    if coppice_active:
        any_l1_active = True
    harness_modules.append(
        {
            "id": "harness_coppice",
            "harness": "coppice",
            "level": "L1",
            "name": "Coppice Pane Transport",
            "optional": True,
            "installed": coppice_installed,
            "wired": coppice_active,
            "status": "active"
            if coppice_active
            else ("available_unwired" if coppice_installed else "not_installed"),
            "session_count": len(coppice_sessions),
            "summary": (
                f"{len(coppice_sessions)} live coppice panes detected."
                if coppice_active
                else (
                    "coppice installed; start server to manage panes."
                    if coppice_installed
                    else "Not installed (optional)."
                )
            ),
            "why_it_helps": "Pairs with Canopy's Terminal Shadow for seamless keyboard-first GUI <-> TUI switching.",
            "detected_details": coppice_diag,
            "setup_commands": [
                "coppice server start",
                f"coppice workspace create --cwd {root} --label canopy",
                f"python3 isometric-canopy/coppice_shadow.py --root {root}",
            ],
            "verify_command": "coppice pane list",
        }
    )

    l1_summary_module = {
        "id": "l1_harnesses",
        "level": "L1",
        "name": "Agent Harnesses & Terminal Panes",
        "optional": True,
        "installed": any(m["installed"] for m in harness_modules),
        "wired": any_l1_active,
        "status": (
            "active"
            if any_l1_active
            else (
                "available_unwired"
                if any(m["installed"] for m in harness_modules)
                else "not_installed"
            )
        ),
        "summary": f"{sum(1 for m in harness_modules if m['wired'])}/{len(harness_modules)} harness stores active.",
        "why_it_helps": "Auto-discovers agy, omp, pi, claude, codex, opencode, tmux, and coppice threads read-only.",
        "harnesses": harness_modules,
        "setup_commands": [
            f"python3 isometric-canopy/coppice_shadow.py --root {root} --stack",
        ],
        "verify_command": "curl -s http://127.0.0.1:8096/api/sessions",
    }

    # L2: Warden
    warden = probe_warden(home_dir=base_home, env=env, timeout=1.8)
    l2_status = (
        "active"
        if warden.get("wired")
        else ("available_unwired" if daisugi_bin else "not_installed")
    )
    l2_module = {
        "id": "l2_warden",
        "level": "L2",
        "name": "Daisugi Warden (Runtime Assurance)",
        "optional": True,
        "installed": bool(daisugi_bin),
        "wired": bool(warden.get("wired")),
        "status": l2_status,
        "summary": (
            f"Warden initialized ({warden.get('dir_info', {}).get('envelopes_count', 0)} envelopes)."
            if warden.get("wired")
            else (
                "daisugi installed; run `daisugi warden init` to wire envelopes."
                if daisugi_bin
                else "daisugi not installed (optional)."
            )
        ),
        "why_it_helps": "Verifies agent tool calls against declarative envelopes in audit or enforce mode.",
        "detected_details": warden,
        "setup_commands": [
            f"cd {root} && daisugi warden init",
            "daisugi install --harness claude",
            "daisugi warden status --json",
        ],
        "verify_command": "daisugi warden status --json",
    }

    # L3: Pando R2
    pando = probe_pando(home_dir=base_home, env=env)
    l3_status = (
        "active"
        if pando.get("wired")
        else ("available_unwired" if daisugi_bin else "not_installed")
    )
    pando_msgs = (pando.get("status") or {}).get("messages", 0)
    l3_module = {
        "id": "l3_pando",
        "level": "L3",
        "name": "Pando R2 (O(log N) Memory Tree)",
        "optional": True,
        "installed": bool(daisugi_bin),
        "wired": bool(pando.get("wired")),
        "status": l3_status,
        "summary": (
            f"Store '{pando.get('store', 'work')}' active ({pando_msgs} messages, {pando.get('pending_total', 0)} pending)."
            if pando.get("wired")
            else (
                "daisugi installed; run `daisugi pando follow --once` to start memory tree."
                if daisugi_bin
                else "daisugi not installed (optional)."
            )
        ),
        "why_it_helps": "Verbatim hierarchical conversation memory with O(log N) zoom drill-down into exact history.",
        "detected_details": pando,
        "setup_commands": [
            "daisugi pando --store work follow --once",
            "daisugi pando --store work status --json",
            "daisugi pando --store work zoom 1 1",
        ],
        "verify_command": "daisugi pando --json status",
    }

    # L4: Pure Steward
    steward_cfg = inspect_steward_config(
        Path(steward_state_dir) if steward_state_dir else None, home_dir=base_home
    )
    steward_wired = bool(daisugi_bin) and (
        steward_cfg["db_present"] or steward_cfg["config_present"]
    )
    l4_status = (
        "active" if steward_wired else ("available_unwired" if daisugi_bin else "not_installed")
    )
    l4_module = {
        "id": "l4_steward",
        "level": "L4",
        "name": "Pure Steward (Stateless Dispatch)",
        "optional": True,
        "installed": bool(daisugi_bin),
        "wired": steward_wired,
        "status": l4_status,
        "summary": (
            f"Steward store active (run_once_ready={steward_cfg['run_once_ready']})."
            if steward_wired
            else (
                "daisugi installed; create steward/config.json to wire run-once."
                if daisugi_bin
                else "daisugi not installed (optional)."
            )
        ),
        "why_it_helps": "Stateless idempotent inbox/ledger/cost dispatch capped strictly under 7 KiB per message.",
        "detected_details": steward_cfg,
        "setup_commands": [
            f"mkdir -p {steward_cfg['state_dir']}",
            "daisugi steward inbox --all --json",
            'daisugi steward send --from canopy --source owner --request-id hello-1 -- "Status check"',
        ],
        "verify_command": "daisugi steward inbox --all --json",
    }

    layers = [l0_module, l1_summary_module, l2_module, l3_module, l4_module]
    active_levels = [m["level"] for m in layers if m["status"] == "active"]
    highest_level = active_levels[-1] if active_levels else "L0"

    return {
        "ok": True,
        "canopy_version": CANOPY_VERSION,
        "generated_at": utc_now_iso(),
        "root_dir": str(root),
        "zero_lock_in": True,
        "l0_ready": l0_active,
        "highest_active_level": highest_level,
        "active_levels": active_levels,
        "daisugi_installed": bool(daisugi_bin),
        "coppice_installed": bool(coppice_bin),
        "layers": layers,
        "harnesses": harness_modules,
    }


def preview_setup_action(
    module_id: str,
    root_dir: str | Path,
    *,
    home_dir: Path | None = None,
) -> dict[str, Any]:
    """
    Generate a strictly dry-run setup recipe & starter config preview for any
    Canopy stack module (`l0_world`, `l2_warden`, `l3_pando`, `l4_steward`,
    `harness_pi`, `harness_omp`, `harness_claude`, `harness_agy`, `harness_coppice`, etc.).
    NEVER mutates disk.
    """
    root = Path(root_dir).expanduser().resolve(strict=False)
    base_home = home_dir if home_dir is not None else Path.home()
    mid = (module_id or "").strip().lower()

    if mid in ("l4_steward", "steward"):
        starter_cfg = {
            "workspace": str(root),
            "envelope": str(base_home / ".opendaisugi" / "warden" / "envelopes" / "steward.yaml"),
            "model": "sonnet",
            "pando_store": "work",
            "view_bytes": 65536,
            "mcp_allowlist": ["pando/zoom", "pando/date"],
        }
        cfg_path = base_home / ".opendaisugi" / "steward" / "config.json"
        return {
            "ok": True,
            "dry_run": True,
            "module_id": "l4_steward",
            "title": "Starter Pure Steward config.json",
            "target_path": str(cfg_path),
            "preview_content": json.dumps(starter_cfg, indent=2) + "\n",
            "commands": [
                f"mkdir -p {cfg_path.parent}",
                f"# Write preview JSON above to {cfg_path}",
                "daisugi steward inbox --all --json",
            ],
            "note": "Dry-run preview only. Nothing was written to disk.",
        }

    if mid in ("l2_warden", "warden"):
        return {
            "ok": True,
            "dry_run": True,
            "module_id": "l2_warden",
            "title": "Wire Daisugi Warden (Audit Mode First)",
            "commands": [
                f"cd {root} && daisugi warden init",
                "daisugi install --harness claude",
                "daisugi warden status --json",
            ],
            "note": "Starts in audit mode by default so existing agent workflows are never disrupted.",
        }

    if mid in ("l3_pando", "pando"):
        return {
            "ok": True,
            "dry_run": True,
            "module_id": "l3_pando",
            "title": "Wire Pando R2 Verbatim Memory Tree",
            "commands": [
                "daisugi pando --store work follow --once",
                "daisugi pando --store work status --json",
                "daisugi pando --store work pending",
            ],
            "note": "Read-only follow logs transcripts without paid model calls until you run tend.",
        }

    if mid in (
        "harness_pi",
        "pi",
        "harness_omp",
        "omp",
        "harness_claude",
        "claude",
        "harness_agy",
        "agy",
    ):
        short = mid.replace("harness_", "")
        cmds_map = {
            "pi": [f"cd {root} && pi", "pi --resume"],
            "omp": [f"omp --cwd {root}", "omp --continue"],
            "claude": [f"cd {root} && claude", "daisugi install --harness claude"],
            "agy": ["agy --continue", "daisugi pando follow --source agy --once"],
        }
        return {
            "ok": True,
            "dry_run": True,
            "module_id": f"harness_{short}",
            "title": f"Wire {short} Harness with Canopy",
            "commands": cmds_map.get(short, [f"{short} --help"]),
            "note": "Canopy discovers sessions read-only automatically as soon as the harness writes local state.",
        }

    if mid in ("harness_coppice", "coppice"):
        return {
            "ok": True,
            "dry_run": True,
            "module_id": "harness_coppice",
            "title": "Launch Coppice Terminal Shadow",
            "commands": [
                "coppice server start",
                f"python3 isometric-canopy/coppice_shadow.py --root {root}",
            ],
            "note": "Press 'g' in Terminal Shadow to open the exact focused repo and session in Canopy GUI.",
        }

    return {
        "ok": True,
        "dry_run": True,
        "module_id": mid or "l0_world",
        "title": "Scan Custom Workspace Root (L0)",
        "commands": [
            f"python3 isometric-canopy/canopy_daemon.py --root {root} --port 8096",
            f"python3 isometric-canopy/coppice_shadow.py --root {root} --list",
        ],
        "note": "L0 works on any plain folder of git repos with zero external dependencies.",
    }
