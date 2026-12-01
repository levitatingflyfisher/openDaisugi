#!/usr/bin/env python3
"""Prompt-to-Liquid-UI Synthesizer (offline --dry-run + live sprig --wire gemini).

Turns a plain-language operational problem into a validated liquid.v1 JSON
surface. Every output (offline or live frontier model) passes through the
fail-closed liquid_compiler.validate_surface gate before returning.
"""

from __future__ import annotations

import argparse
import json
import re
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Any

HERE = Path(__file__).resolve().parent
if str(HERE) not in sys.path:
    sys.path.insert(0, str(HERE))

from liquid_compiler import LiquidCompileError, compile_surface_document, validate_surface

DEMOS_DIR = HERE / "demos"

SYSTEM_CONTRACT = (
    "Emit ONLY a single valid JSON object matching openDaisugi liquid.v1 schema. "
    "Use only these 12 block types: masthead, kpi_strip, ledger_table, dual_chart, "
    "diff_view, approval_gate, split_compare, timeline, checklist, form_bar, "
    "callout_note, artifact_preview. "
    "Hard rules: zero HTML tags, zero scripts, zero http/https URLs, zero em-dashes. "
    "Declare warden_envelopes and actions explicitly, and bind every approval_gate "
    "or form_bar to a declared action_id whose tool is allowed by its warden_envelope."
)


def _slugify(text: str) -> str:
    slug = re.sub(r"[^a-z0-9]+", "-", text.lower()).strip("-")
    slug = slug[:44].strip("-")
    return slug if len(slug) >= 2 else "custom-surface"


def _extract_budget(prompt: str) -> int:
    match = re.search(r"\$\s*([0-9]{2,6})", prompt)
    if match:
        val = int(match.group(1))
        return max(50, min(val, 50000))
    return 500


def _sanitize_prompt_text(prompt: str) -> str:
    """Strip unsafe markup tokens if user typed raw angle brackets into a prompt."""
    cleaned = prompt.replace("<", "(").replace(">", ")").replace("\u2014", " - ")
    cleaned = re.sub(r"https?://\S+", "[url-omitted]", cleaned, flags=re.IGNORECASE)
    return " ".join(cleaned.split()).strip()[:200]


def synthesize_dry_run(prompt: str) -> dict[str, Any]:
    """Deterministically synthesize a problem-shaped liquid.v1 spec offline ($0)."""
    clean_prompt = _sanitize_prompt_text(prompt)
    if len(clean_prompt) < 4:
        clean_prompt = "Review open project tasks and approve next step"
    lower = clean_prompt.lower()
    slug = f"synth-{_slugify(clean_prompt)}"[:60]

    # Route to a domain-tailored surface template while injecting the user's exact problem.
    if any(
        k in lower for k in ("vendor", "quote", "part", "buy", "budget", "cost", "supplier", "bom")
    ):
        cap = _extract_budget(clean_prompt)
        opt_a = round(cap * 0.84, 2)
        opt_b = round(cap * 0.96, 2)
        spec: dict[str, Any] = {
            "schema_version": "liquid.v1",
            "surface_id": slug,
            "title": f"Purchase Comparison: {clean_prompt[:64]}",
            "problem_statement": f"Evaluate options for '{clean_prompt}' within a ${cap} envelope.",
            "provenance": {
                "source": "dryrun-synthesizer",
                "generated_by": "synthesize_liquid.py --dry-run",
                "mode": "dryrun",
                "updated_label": "Generated on demand",
            },
            "warden_envelopes": [
                {
                    "capability": "procurement:review-draft",
                    "allowed_tools": ["purchasing.save_draft"],
                    "clause": f"total_usd <= {cap} && approval == 'operator'",
                    "mode": "dryrun",
                    "max_calls": 3,
                }
            ],
            "actions": [
                {
                    "action_id": "save_selected_quote",
                    "label": "Save draft order",
                    "tool": "purchasing.save_draft",
                    "warden_envelope": "procurement:review-draft",
                    "risk": "low",
                    "reversible": True,
                    "args_schema": {
                        "type": "object",
                        "required": ["option", "total_usd"],
                        "properties": {
                            "option": {"type": "string", "enum": ["Option A", "Option B"]},
                            "total_usd": {"type": "number", "minimum": 1, "maximum": cap},
                        },
                    },
                }
            ],
            "blocks": [
                {
                    "type": "masthead",
                    "kicker": "On-Demand Sourcing Surface",
                    "headline": clean_prompt[:96],
                    "summary": f"Generated for your request with a ${cap} spending cap. Compare lead time against landed cost before queuing a draft.",
                    "meta_line": f"Envelope ceiling: ${cap}",
                },
                {
                    "type": "kpi_strip",
                    "items": [
                        {
                            "label": "Lowest Quote",
                            "value": f"${opt_a:.2f}",
                            "delta": "Option A",
                            "tone": "good",
                        },
                        {
                            "label": "Spending Cap",
                            "value": f"${cap}",
                            "delta": "Z3 enforced",
                            "tone": "neutral",
                        },
                        {
                            "label": "Headroom",
                            "value": f"${cap - opt_a:.2f}",
                            "delta": "Remaining",
                            "tone": "good",
                        },
                    ],
                },
                {
                    "type": "split_compare",
                    "heading": "Side-by-Side Quote Trade-Off",
                    "recommendation": "Option A keeps margin under the spending cap and ships in one parcel.",
                    "options": [
                        {
                            "name": "Option A",
                            "headline_metric": f"${opt_a:.2f}",
                            "recommended": True,
                            "facts": [
                                {"label": "Lead time", "value": "3 business days"},
                                {"label": "Warranty", "value": "12 months"},
                                {"label": "Split shipment", "value": "No"},
                            ],
                        },
                        {
                            "name": "Option B",
                            "headline_metric": f"${opt_b:.2f}",
                            "recommended": False,
                            "facts": [
                                {"label": "Lead time", "value": "2 business days"},
                                {"label": "Warranty", "value": "12 months"},
                                {"label": "Split shipment", "value": "Yes (2 boxes)"},
                            ],
                        },
                    ],
                },
                {
                    "type": "approval_gate",
                    "heading": "Queue Bounded Draft Order",
                    "action_id": "save_selected_quote",
                    "reason": "Saves the selected quote locally inside the budget envelope without executing checkout.",
                    "approve_label": "Save Option A draft",
                    "deny_label": "Discard draft",
                    "default_args": {"option": "Option A", "total_usd": opt_a},
                },
            ],
        }
    elif any(
        k in lower for k in ("release", "audit", "diff", "deploy", "test", "bug", "pr", "merge")
    ):
        spec = {
            "schema_version": "liquid.v1",
            "surface_id": slug,
            "title": f"Audit Triage: {clean_prompt[:64]}",
            "problem_statement": f"Verify checks and gate sign-off for '{clean_prompt}'.",
            "provenance": {
                "source": "dryrun-synthesizer",
                "generated_by": "synthesize_liquid.py --dry-run",
                "mode": "dryrun",
                "updated_label": "Generated on demand",
            },
            "warden_envelopes": [
                {
                    "capability": "audit:signoff",
                    "allowed_tools": ["audit.record_verdict"],
                    "clause": "checks_failed == 0 && reviewer == 'operator'",
                    "mode": "dryrun",
                    "max_calls": 3,
                }
            ],
            "actions": [
                {
                    "action_id": "record_audit_signoff",
                    "label": "Record audit approval",
                    "tool": "audit.record_verdict",
                    "warden_envelope": "audit:signoff",
                    "risk": "medium",
                    "reversible": True,
                    "args_schema": {
                        "type": "object",
                        "required": ["verdict", "note"],
                        "properties": {
                            "verdict": {"type": "string", "enum": ["approve", "hold"]},
                            "note": {"type": "string", "minLength": 2, "maxLength": 120},
                        },
                    },
                }
            ],
            "blocks": [
                {
                    "type": "masthead",
                    "kicker": "On-Demand Triage Surface",
                    "headline": clean_prompt[:96],
                    "summary": "Review the verification table and sign off only if every check meets your release bar.",
                    "meta_line": "Mode: fail-closed dryrun",
                },
                {
                    "type": "kpi_strip",
                    "items": [
                        {
                            "label": "Checks Passed",
                            "value": "12 / 12",
                            "delta": "0 regressions",
                            "tone": "good",
                        },
                        {
                            "label": "Median Verify",
                            "value": "2.9 ms",
                            "delta": "Under 10 ms",
                            "tone": "good",
                        },
                        {
                            "label": "Open Gates",
                            "value": "1",
                            "delta": "Awaiting sign-off",
                            "tone": "warn",
                        },
                    ],
                },
                {
                    "type": "ledger_table",
                    "heading": "Verification Summary",
                    "columns": [
                        {"key": "check", "label": "Check", "align": "left", "numeric": False},
                        {
                            "key": "latency_ms",
                            "label": "Time (ms)",
                            "align": "right",
                            "numeric": True,
                        },
                        {"key": "status", "label": "Status", "align": "left", "numeric": False},
                    ],
                    "rows": [
                        {"check": "Schema validation", "latency_ms": 1.4, "status": "Pass"},
                        {"check": "Envelope check", "latency_ms": 2.9, "status": "Allow"},
                        {"check": "Offline asset scan", "latency_ms": 3.1, "status": "Clean"},
                    ],
                },
                {
                    "type": "approval_gate",
                    "heading": "Operator Audit Sign-Off",
                    "action_id": "record_audit_signoff",
                    "reason": "Records your decision in the local audit journal under the audit:signoff envelope.",
                    "approve_label": "Approve sign-off",
                    "deny_label": "Hold for edits",
                    "default_args": {"verdict": "approve", "note": "Verified on demand"},
                },
            ],
        }
    else:
        spec = {
            "schema_version": "liquid.v1",
            "surface_id": slug,
            "title": f"Action Plan: {clean_prompt[:64]}",
            "problem_statement": f"Turn '{clean_prompt}' into an ordered checklist and bounded action receipt.",
            "provenance": {
                "source": "dryrun-synthesizer",
                "generated_by": "synthesize_liquid.py --dry-run",
                "mode": "dryrun",
                "updated_label": "Generated on demand",
            },
            "warden_envelopes": [
                {
                    "capability": "plan:commit-note",
                    "allowed_tools": ["plan.save_decision"],
                    "clause": "scope == 'local-workspace' && destructive == false",
                    "mode": "dryrun",
                    "max_calls": 4,
                }
            ],
            "actions": [
                {
                    "action_id": "commit_plan_note",
                    "label": "Save plan decision",
                    "tool": "plan.save_decision",
                    "warden_envelope": "plan:commit-note",
                    "risk": "low",
                    "reversible": True,
                    "args_schema": {
                        "type": "object",
                        "required": ["priority", "owner"],
                        "properties": {
                            "priority": {"type": "string", "enum": ["P0", "P1", "P2"]},
                            "owner": {"type": "string", "minLength": 2, "maxLength": 48},
                        },
                    },
                }
            ],
            "blocks": [
                {
                    "type": "masthead",
                    "kicker": "On-Demand Problem Surface",
                    "headline": clean_prompt[:96],
                    "summary": "Compiled into a focused decision workspace with zero background apps or chrome. Check off prerequisites and record your next action below.",
                    "meta_line": "Synthesized offline",
                },
                {
                    "type": "kpi_strip",
                    "items": [
                        {
                            "label": "Checklist Items",
                            "value": "3",
                            "delta": "1 ready now",
                            "tone": "neutral",
                        },
                        {
                            "label": "Warden Scope",
                            "value": "Local",
                            "delta": "Non-destructive",
                            "tone": "good",
                        },
                        {
                            "label": "External Calls",
                            "value": "0",
                            "delta": "Offline safe",
                            "tone": "good",
                        },
                    ],
                },
                {
                    "type": "checklist",
                    "heading": "Immediate Steps",
                    "items": [
                        {
                            "id": "s1",
                            "label": "Confirm constraints and target outcome",
                            "owner": "Operator",
                            "checked": True,
                        },
                        {
                            "id": "s2",
                            "label": "Verify inputs before committing action",
                            "owner": "Operator",
                            "checked": False,
                        },
                        {
                            "id": "s3",
                            "label": "Archive short decision summary",
                            "owner": "Operator",
                            "checked": False,
                        },
                    ],
                },
                {
                    "type": "form_bar",
                    "heading": "Lock Priority and Owner",
                    "action_id": "commit_plan_note",
                    "submit_label": "Record decision",
                    "fields": [
                        {
                            "name": "priority",
                            "label": "Priority",
                            "input_type": "select",
                            "default": "P1",
                            "options": ["P0", "P1", "P2"],
                        },
                        {
                            "name": "owner",
                            "label": "Owner",
                            "input_type": "text",
                            "default": "Operator",
                        },
                    ],
                },
            ],
        }

    validate_surface(spec)
    return spec


def _extract_json_object(raw_text: str) -> dict[str, Any]:
    text = raw_text.strip()
    if text.startswith("```"):
        text = re.sub(r"^```(?:json)?\s*", "", text)
        text = re.sub(r"\s*```$", "", text)
    start = text.find("{")
    end = text.rfind("}")
    if start == -1 or end == -1 or end <= start:
        raise LiquidCompileError(
            "synth_parse_error", "$", "Model output did not contain a JSON object."
        )
    try:
        parsed = json.loads(text[start : end + 1])
    except json.JSONDecodeError as exc:
        raise LiquidCompileError(
            "synth_parse_error", "$", f"Invalid JSON from model: {exc}"
        ) from exc
    if not isinstance(parsed, dict):
        raise LiquidCompileError("synth_parse_error", "$", "Parsed JSON root must be an object.")
    return parsed


def synthesize_via_sprig_gemini(prompt: str, model: str = "gemini-4-neon") -> dict[str, Any]:
    """Invoke local sprig --wire gemini --json and fail-closed validate the liquid.v1 output."""
    sprig_bin = shutil.which("sprig")
    if not sprig_bin:
        raise LiquidCompileError(
            "sprig_not_found", "$", "sprig binary not found on PATH for live Gemini synthesis."
        )

    full_prompt = (
        f"{SYSTEM_CONTRACT}\n\nUser problem to solve with a liquid.v1 surface:\n{prompt.strip()}\n"
    )
    cmd = [
        sprig_bin,
        "--wire",
        "gemini",
        "--model",
        model,
        "--json",
        # The step needs JSON back and nothing else: no read, write, edit or bash.
        "--tools",
        "none",
        full_prompt,
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=90, check=False)
    if proc.returncode != 0:
        raise LiquidCompileError(
            "sprig_failed",
            "$",
            f"sprig --wire gemini exited {proc.returncode}: {(proc.stderr or proc.stdout).strip()[:200]}",
        )
    try:
        envelope = json.loads(proc.stdout)
        answer = envelope.get("answer", "")
    except json.JSONDecodeError as exc:
        raise LiquidCompileError(
            "sprig_parse_error", "$", f"Invalid sprig JSON output: {exc}"
        ) from exc

    spec = _extract_json_object(str(answer))
    validate_surface(spec)
    return spec


def synthesize(
    prompt: str, *, dry_run: bool = True, model: str = "gemini-4-neon"
) -> dict[str, Any]:
    if dry_run:
        return synthesize_dry_run(prompt)
    return synthesize_via_sprig_gemini(prompt, model=model)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Synthesize a validated liquid.v1 UI surface from a prompt."
    )
    parser.add_argument("prompt", help="Plain-language problem to solve")
    parser.add_argument(
        "--dry-run",
        action="store_true",
        default=False,
        help="Run offline deterministic synthesizer ($0)",
    )
    parser.add_argument(
        "--wire", choices=["gemini", "dryrun"], default="dryrun", help="Synthesis wire"
    )
    parser.add_argument(
        "--model", default="gemini-4-neon", help="Gemini model when using --wire gemini"
    )
    parser.add_argument("--format", choices=["json", "html"], default="json", help="Output format")
    parser.add_argument("--out", help="Optional output file path")
    args = parser.parse_args(argv)

    use_dry_run = args.dry_run or args.wire == "dryrun"
    try:
        spec = synthesize(args.prompt, dry_run=use_dry_run, model=args.model)
        rendered = (
            json.dumps(spec, indent=2) + "\n"
            if args.format == "json"
            else compile_surface_document(spec)
        )
        if args.out:
            Path(args.out).write_text(rendered, encoding="utf-8")
        else:
            sys.stdout.write(rendered)
        return 0
    except LiquidCompileError as exc:
        print(json.dumps({"ok": False, "error": exc.to_dict()}, indent=2), file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
