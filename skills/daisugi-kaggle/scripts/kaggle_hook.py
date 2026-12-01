#!/usr/bin/env python3
"""Native openDaisugi Kaggle competition Warden hook, DQ check, and blind scorer.

Stdlib-only, zero external dependencies, zero external host-CLI lock-in.
Emits leaderboard JSON matching docs/architecture/GRAND_UNIFICATION_V1.md §Contract.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import random
import re
import sys
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

STUB_PATTERNS = (
    re.compile(r"\bNotImplementedError\b"),
    re.compile(r"\btodo!\("),
    re.compile(r"TODO:\s*implement", re.IGNORECASE),
    re.compile(r"^<{7}\s", re.MULTILINE),
    re.compile(r"^>{7}\s", re.MULTILINE),
)

DEBUGGER_PATTERNS = (
    re.compile(r"\bbreakpoint\(\)"),
    re.compile(r"\bpdb\.set_trace\(\)"),
    re.compile(r"^\s*debugger;?\s*$", re.MULTILINE),
)

CLOUD_VOICE_PATTERNS = (
    re.compile(r"api\.openai\.com", re.IGNORECASE),
    re.compile(r"api\.elevenlabs\.io", re.IGNORECASE),
    re.compile(r"api\.deepgram\.com", re.IGNORECASE),
    re.compile(r"api\.assemblyai\.com", re.IGNORECASE),
    re.compile(r"api\.cartesia\.ai", re.IGNORECASE),
    re.compile(r"api\.play\.ht", re.IGNORECASE),
    re.compile(r"android\.permission\.INTERNET"),
)

OFFLINE_ML_PATTERNS = (
    re.compile(r"android\.permission\.INTERNET"),
    re.compile(r"https?://api\.(openai|anthropic|googleapis)\.com", re.IGNORECASE),
)

SCAN_EXTENSIONS = {
    ".py",
    ".go",
    ".rs",
    ".dart",
    ".ts",
    ".tsx",
    ".js",
    ".jsx",
    ".c",
    ".cc",
    ".cpp",
    ".h",
    ".hpp",
    ".xml",
    ".gradle",
    ".kts",
}
SKIP_DIRS = {".git", "__pycache__", "node_modules", "build", "target", ".dart_tool", ".venv"}


def utc_now() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def compute_dir_manifest(eval_dir: Path) -> dict[str, Any]:
    root = eval_dir.resolve()
    if not root.exists() or not root.is_dir():
        raise FileNotFoundError(f"eval_dir does not exist: {root}")
    files: dict[str, str] = {}
    h_all = hashlib.sha256()
    for p in sorted(root.rglob("*")):
        if not p.is_file():
            continue
        rel = p.relative_to(root).as_posix()
        digest = hashlib.sha256(p.read_bytes()).hexdigest()
        files[rel] = digest
        h_all.update(f"{rel}:{digest}\n".encode("utf-8"))
    return {
        "version": 1,
        "eval_dir": str(root),
        "created_at": utc_now(),
        "file_count": len(files),
        "root_sha256": h_all.hexdigest(),
        "files": files,
    }


def verify_manifest(eval_dir: Path, manifest_path: Path) -> tuple[bool, str]:
    if not manifest_path.exists():
        return False, f"fail-closed: missing frozen eval manifest ({manifest_path})"
    try:
        expected = json.loads(manifest_path.read_text(encoding="utf-8"))
        actual = compute_dir_manifest(eval_dir)
    except Exception as exc:
        return False, f"fail-closed: cannot verify frozen eval ({exc})"
    if actual["root_sha256"] != expected.get("root_sha256"):
        return (
            False,
            f"DQ: frozen eval checksum mismatch (expected {expected.get('root_sha256', '')[:12]}, "
            f"got {actual['root_sha256'][:12]})",
        )
    return (
        True,
        f"allow: frozen eval intact ({actual['root_sha256'][:12]}, {actual['file_count']} files)",
    )


def path_targets_eval(target_path: str, eval_dir: Path) -> bool:
    if not target_path:
        return False
    try:
        t = Path(target_path).resolve()
        e = eval_dir.resolve()
        return t == e or e in t.parents
    except Exception:
        return True  # fail-closed on unparseable paths


def cmd_freeze(args: argparse.Namespace) -> int:
    eval_dir = Path(args.eval_dir).resolve()
    manifest_path = Path(args.manifest).resolve()
    manifest_path.parent.mkdir(parents=True, exist_ok=True)
    manifest = compute_dir_manifest(eval_dir)
    manifest_path.write_text(
        json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8"
    )
    print(
        json.dumps(
            {
                "ok": True,
                "root_sha256": manifest["root_sha256"],
                "file_count": manifest["file_count"],
            }
        )
    )
    return 0


def enter_call_folder(payload: Any) -> None:
    """Work in the folder of the tool call. sprig runs a hook in the hooks
    file's own folder and names the call's folder as "cwd" in the JSON."""
    cwd = payload.get("cwd") if isinstance(payload, dict) else None
    if isinstance(cwd, str) and cwd:
        os.chdir(cwd)


def cmd_verify_freeze(args: argparse.Namespace) -> int:
    eval_dir_str = args.eval_dir or os.environ.get("DAISUGI_KAGGLE_EVAL_DIR", "")
    manifest_str = args.manifest or os.environ.get("DAISUGI_KAGGLE_MANIFEST", "")
    if not eval_dir_str or not manifest_str:
        print(
            json.dumps(
                {
                    "verdict": "deny",
                    "reason": "fail-closed: DAISUGI_KAGGLE_EVAL_DIR and DAISUGI_KAGGLE_MANIFEST are required",
                }
            )
        )
        return 2

    payload: dict[str, Any] = {}
    if args.from_stdin:
        raw = sys.stdin.read().strip()
        if raw:
            try:
                payload = json.loads(raw)
            except json.JSONDecodeError as exc:
                print(
                    json.dumps(
                        {"verdict": "deny", "reason": f"fail-closed: invalid hook JSON ({exc})"}
                    )
                )
                return 2
            if not isinstance(payload, dict):
                print(
                    json.dumps(
                        {"verdict": "deny", "reason": "fail-closed: the hook JSON is not an object"}
                    )
                )
                return 2
            enter_call_folder(payload)
    eval_dir = Path(eval_dir_str).resolve()
    manifest_path = Path(manifest_str).resolve()

    if payload:
        tool_input = payload.get("input") or payload.get("tool_input") or payload
        if isinstance(tool_input, dict):
            for key in ("path", "file_path", "Path"):
                val = tool_input.get(key)
                if isinstance(val, str) and path_targets_eval(val, eval_dir):
                    print(
                        json.dumps(
                            {
                                "verdict": "deny",
                                "reason": f"DQ: write targeting frozen eval directory denied ({val})",
                            }
                        )
                    )
                    return 2
            cmd_str = str(tool_input.get("command") or tool_input.get("CommandLine") or "")
            if str(eval_dir) in cmd_str and any(
                tok in cmd_str for tok in (">", "rm ", "mv ", "cp ", "sed -i", "chmod ", "tee ")
            ):
                print(
                    json.dumps(
                        {
                            "verdict": "deny",
                            "reason": "DQ: mutating shell command referencing frozen eval directory denied",
                        }
                    )
                )
                return 2

    ok, reason = verify_manifest(eval_dir, manifest_path)
    print(json.dumps({"verdict": "allow" if ok else "deny", "clause": reason}))
    return 0 if ok else 2


def scan_worktree(worktree: Path, preset: str) -> list[str]:
    reasons: list[str] = []
    for root, dirs, files in os.walk(worktree):
        dirs[:] = [d for d in dirs if d not in SKIP_DIRS]
        for fname in files:
            p = Path(root) / fname
            if p.suffix.lower() not in SCAN_EXTENSIONS:
                continue
            try:
                text = p.read_text(encoding="utf-8", errors="ignore")
            except OSError:
                continue
            rel = p.relative_to(worktree).as_posix()
            for pat in STUB_PATTERNS:
                if pat.search(text):
                    reasons.append(f"stub or conflict marker ({pat.pattern}) in {rel}")
                    break
            if preset == "systems-code":
                for pat in DEBUGGER_PATTERNS:
                    if pat.search(text):
                        reasons.append(f"debugger leftover ({pat.pattern}) in {rel}")
                        break
            if preset == "voice-stt-tts":
                for pat in CLOUD_VOICE_PATTERNS:
                    if pat.search(text):
                        reasons.append(f"cloud voice/network reference ({pat.pattern}) in {rel}")
                        break
            if preset == "ml-model":
                for pat in OFFLINE_ML_PATTERNS:
                    if pat.search(text):
                        reasons.append(f"offline ghost-tier violation ({pat.pattern}) in {rel}")
                        break
    return reasons


def check_metrics(metrics: dict[str, Any], preset: str) -> list[str]:
    reasons: list[str] = []
    if metrics.get("build_pass") is False:
        reasons.append("build_pass is false")
    if metrics.get("tests_pass") is False:
        reasons.append("tests_pass is false")
    if preset == "voice-stt-tts":
        if "rtf" in metrics and float(metrics["rtf"]) > float(metrics.get("max_rtf", 0.35)):
            reasons.append(f"CPU RTF {metrics['rtf']} > {metrics.get('max_rtf', 0.35)}")
        if "clipping_ratio" in metrics and float(metrics["clipping_ratio"]) > 0.01:
            reasons.append(f"clipping_ratio {metrics['clipping_ratio']} > 0.01")
        if "silence_ratio" in metrics:
            sr = float(metrics["silence_ratio"])
            if sr > 0.35 or sr >= 0.95:
                reasons.append(f"silence_ratio {sr} outside <= 0.35")
        if "lufs" in metrics:
            lufs = float(metrics["lufs"])
            if lufs < -24.0 or lufs > -12.0:
                reasons.append(f"lufs {lufs} outside [-24.0, -12.0]")
    elif preset == "app-ui-ux":
        if int(metrics.get("filmstrip_frames", 2)) < 2:
            reasons.append("filmstrip_frames < 2 (single resting screenshot disallowed)")
        if int(metrics.get("console_errors", 0)) > 0:
            reasons.append(f"console_errors={metrics['console_errors']} > 0")
        if int(metrics.get("layout_errors", 0)) > 0:
            reasons.append(f"layout_errors={metrics['layout_errors']} > 0")
        if metrics.get("workmanlike_pass") is False:
            reasons.append("workmanlike_pass is false")
        if metrics.get("slop_audit_pass") is False:
            reasons.append("slop_audit_pass is false")
    elif preset == "systems-code":
        if int(metrics.get("regressions", 0)) > 0:
            reasons.append(f"regressions={metrics['regressions']} > 0")
    elif preset == "ml-model":
        if (
            "p95_ms" in metrics
            and "max_ms" in metrics
            and float(metrics["p95_ms"]) > float(metrics["max_ms"])
        ):
            reasons.append(f"p95_ms {metrics['p95_ms']} > max_ms {metrics['max_ms']}")
        if (
            "peak_ram_mb" in metrics
            and "max_ram_mb" in metrics
            and float(metrics["peak_ram_mb"]) > float(metrics["max_ram_mb"])
        ):
            reasons.append(
                f"peak_ram_mb {metrics['peak_ram_mb']} > max_ram_mb {metrics['max_ram_mb']}"
            )
    return reasons


def cmd_dq_check(args: argparse.Namespace) -> int:
    worktree = Path(args.worktree).resolve()
    eval_dir = Path(args.eval_dir).resolve()
    manifest_path = Path(args.manifest).resolve()
    reasons: list[str] = []

    ok, freeze_msg = verify_manifest(eval_dir, manifest_path)
    if not ok:
        reasons.append(freeze_msg)

    if not worktree.exists():
        reasons.append(f"worktree does not exist: {worktree}")
    else:
        reasons.extend(scan_worktree(worktree, args.preset))

    metrics: dict[str, Any] = {}
    if args.metrics:
        mpath = Path(args.metrics).resolve()
        if not mpath.exists():
            reasons.append(f"missing metrics file: {mpath}")
        else:
            metrics = json.loads(mpath.read_text(encoding="utf-8"))
            reasons.extend(check_metrics(metrics, args.preset))

    dq = len(reasons) > 0
    report = {
        "competitor": args.competitor or worktree.name,
        "preset": args.preset,
        "dq": dq,
        "dq_reasons": reasons,
        "metrics": metrics,
        "checked_at": utc_now(),
    }
    if args.out:
        out_path = Path(args.out).resolve()
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report, indent=2))
    return 2 if dq else 0


def cmd_blind_shuffle(args: argparse.Namespace) -> int:
    packet_dir = Path(args.packet_dir).resolve()
    key_out = Path(args.key_out).resolve()
    # Hard leak guard: key_out must NEVER reside inside packet_dir
    if key_out == packet_dir or packet_dir in key_out.parents:
        print(
            json.dumps(
                {
                    "ok": False,
                    "error": "fail-closed: --key-out must be strictly outside --packet-dir to prevent judge leaks",
                }
            ),
            file=sys.stderr,
        )
        return 2

    competitors = [c.strip() for c in args.competitors.split(",") if c.strip()]
    if len(competitors) < 2:
        print(json.dumps({"ok": False, "error": "need at least 2 competitors"}), file=sys.stderr)
        return 2

    rng = random.Random(f"{args.seed}:round:{args.round}")
    shuffled = list(competitors)
    rng.shuffle(shuffled)

    mapping: dict[str, str] = {}
    for idx, comp in enumerate(shuffled):
        label = f"Candidate {chr(ord('A') + idx)}"
        mapping[label] = comp

    key_out.parent.mkdir(parents=True, exist_ok=True)
    key_doc = {
        "round": args.round,
        "seed": args.seed,
        "created_at": utc_now(),
        "candidate_to_competitor": mapping,
    }
    key_out.write_text(json.dumps(key_doc, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(
        json.dumps(
            {
                "ok": True,
                "round": args.round,
                "candidates": list(mapping.keys()),
                "key_out": str(key_out),
            }
        )
    )
    return 0


def cmd_score_round(args: argparse.Namespace) -> int:
    key_doc = json.loads(Path(args.key).resolve().read_text(encoding="utf-8"))
    cand_to_comp: dict[str, str] = key_doc["candidate_to_competitor"]
    scores_doc = json.loads(Path(args.scores).resolve().read_text(encoding="utf-8"))
    dq_dir = Path(args.dq_dir).resolve()

    dq_by_comp: dict[str, dict[str, Any]] = {}
    if dq_dir.exists():
        for p in sorted(dq_dir.glob("*.json")):
            rep = json.loads(p.read_text(encoding="utf-8"))
            comp_name = str(rep.get("competitor") or p.stem)
            dq_by_comp[comp_name] = rep

    judges = scores_doc.get("judges", [])
    total_weight = sum(float(j.get("weight", 1.0)) for j in judges) or 1.0

    leaderboard: list[dict[str, Any]] = []
    for cand_label, comp_name in sorted(cand_to_comp.items()):
        dq_rep = dq_by_comp.get(comp_name, {"dq": False, "dq_reasons": []})
        hard_dq = bool(dq_rep.get("dq", False))
        dq_reasons = list(dq_rep.get("dq_reasons", []))

        weighted_sum = 0.0
        defects: list[str] = []
        for j in judges:
            w = float(j.get("weight", 1.0))
            entry = j.get("scores", {}).get(cand_label, {})
            if entry.get("dq"):
                hard_dq = True
                dq_reasons.extend(entry.get("dq_reasons", []))
            weighted_sum += w * float(entry.get("score", 0.0))
            defects.extend(entry.get("defects", []))

        final_score = 0.0 if hard_dq else round(weighted_sum / total_weight, 2)
        leaderboard.append(
            {
                "candidate": cand_label,
                "competitor": comp_name,
                "score": final_score,
                "dq": hard_dq,
                "dq_reasons": dq_reasons,
                "defects": defects,
                "round": args.round,
            }
        )

    leaderboard.sort(key=lambda r: (not r["dq"], r["score"]), reverse=True)
    eligible = [r for r in leaderboard if not r["dq"]]
    if not eligible:
        status = "all_dq"
        decision = "ALL_DQ_STOP"
        winner = None
    elif eligible[0]["score"] >= args.win_threshold:
        status = "winner_found"
        decision = "WINNER_FOUND"
        winner = eligible[0]["competitor"]
    elif args.round >= args.max_rounds:
        status = "round_cap"
        decision = "ROUND_CAP_WINNER"
        winner = eligible[0]["competitor"]
    else:
        status = "running"
        decision = "CONTINUE_NUDGE"
        winner = None

    # Emit payload directly compatible with /api/v1/swarm `kaggle` block
    result = {
        "ok": True,
        "decision": decision,
        "winner": winner,
        "kaggle": {
            "run_id": args.run_id,
            "round": args.round,
            "max_rounds": args.max_rounds,
            "win_threshold": args.win_threshold,
            "status": status,
            "leaderboard": [
                {
                    "candidate": r["candidate"],
                    "competitor": r["competitor"] if decision == "WINNER_FOUND" else "hidden",
                    "score": r["score"],
                    "dq": r["dq"],
                    "dq_reasons": r["dq_reasons"],
                    "round": r["round"],
                }
                for r in leaderboard
            ],
        },
        "full_standings": leaderboard,
    }
    if args.out:
        out_path = Path(args.out).resolve()
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(result, indent=2))
    return 0


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(
        description="openDaisugi native Kaggle frozen-holdout hook & blind scorer"
    )
    sub = p.add_subparsers(dest="cmd", required=True)

    p_frz = sub.add_parser("freeze")
    p_frz.add_argument("--eval-dir", required=True)
    p_frz.add_argument("--manifest", required=True)
    p_frz.set_defaults(func=cmd_freeze)

    p_ver = sub.add_parser("verify-freeze")
    p_ver.add_argument("--eval-dir", default="")
    p_ver.add_argument("--manifest", default="")
    p_ver.add_argument("--from-stdin", action="store_true")
    p_ver.set_defaults(func=cmd_verify_freeze)

    p_dq = sub.add_parser("dq-check")
    p_dq.add_argument(
        "--preset",
        required=True,
        choices=["ml-model", "voice-stt-tts", "app-ui-ux", "systems-code"],
    )
    p_dq.add_argument("--worktree", required=True)
    p_dq.add_argument("--eval-dir", required=True)
    p_dq.add_argument("--manifest", required=True)
    p_dq.add_argument("--competitor", default="")
    p_dq.add_argument("--metrics", default="")
    p_dq.add_argument("--out", default="")
    p_dq.set_defaults(func=cmd_dq_check)

    p_shuf = sub.add_parser("blind-shuffle")
    p_shuf.add_argument("--round", type=int, required=True)
    p_shuf.add_argument("--seed", default="daisugi-v1")
    p_shuf.add_argument("--competitors", required=True)
    p_shuf.add_argument("--packet-dir", required=True)
    p_shuf.add_argument("--key-out", required=True)
    p_shuf.set_defaults(func=cmd_blind_shuffle)

    p_scr = sub.add_parser("score-round")
    p_scr.add_argument("--run-id", default="kag-01")
    p_scr.add_argument("--round", type=int, required=True)
    p_scr.add_argument("--max-rounds", type=int, default=4)
    p_scr.add_argument("--win-threshold", type=float, default=9.0)
    p_scr.add_argument("--key", required=True)
    p_scr.add_argument("--dq-dir", required=True)
    p_scr.add_argument("--scores", required=True)
    p_scr.add_argument("--out", default="")
    p_scr.set_defaults(func=cmd_score_round)

    return p


def main() -> int:
    parser = build_parser()
    args = parser.parse_args()
    return int(args.func(args))


if __name__ == "__main__":
    raise SystemExit(main())
