#!/usr/bin/env python3
"""openDaisugi Liquid UI (liquid.v1) fail-closed validator and editorial compiler.

Compiles typed, Warden-bound Liquid Surface JSON into deterministic, zero-CDN,
Butterick + Vignelli + Tufte HTML/SVG surfaces. Rejects arbitrary scripts,
external CDNs, unsafe URLs, and undeclared or out-of-envelope actions before
emitting a single byte of markup.
"""

from __future__ import annotations

import argparse
import hashlib
import html
import json
import math
import re
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Any

SCHEMA_VERSION = "liquid.v1"

ALLOWED_PRIMITIVES = frozenset(
    {
        "masthead",
        "kpi_strip",
        "ledger_table",
        "dual_chart",
        "diff_view",
        "approval_gate",
        "split_compare",
        "timeline",
        "checklist",
        "form_bar",
        "callout_note",
        "artifact_preview",
    }
)

SURFACE_ID_RE = re.compile(r"^[a-z0-9][a-z0-9_-]{1,63}$")
ACTION_ID_RE = re.compile(r"^[a-z][a-z0-9_-]{1,63}$")
TOOL_RE = re.compile(r"^[a-z][a-z0-9_.-]{1,63}$")
CAPABILITY_RE = re.compile(r"^[a-z][a-z0-9_.-]*:[a-z][a-z0-9_.*:/-]*$")
FIELD_NAME_RE = re.compile(r"^[a-z][a-z0-9_]{0,47}$")
FILENAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")

# Fail-closed injection patterns scanned across every string in the spec.
FORBIDDEN_XSS_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("script_tag", re.compile(r"<\s*/?\s*script\b", re.IGNORECASE)),
    ("javascript_url", re.compile(r"\bjavascript\s*:", re.IGNORECASE)),
    ("vbscript_url", re.compile(r"\bvbscript\s*:", re.IGNORECASE)),
    ("data_html_url", re.compile(r"\bdata\s*:\s*text/html", re.IGNORECASE)),
    ("iframe_tag", re.compile(r"<\s*iframe\b", re.IGNORECASE)),
    ("object_embed_tag", re.compile(r"<\s*(object|embed)\b", re.IGNORECASE)),
    ("srcdoc_attr", re.compile(r"\bsrcdoc\s*=", re.IGNORECASE)),
    (
        "inline_event_handler",
        re.compile(
            r"\bon(?:click|dblclick|load|error|mouseover|mouseenter|focus|blur|input|change|submit|keydown|keyup)\s*=",
            re.IGNORECASE,
        ),
    ),
)

# Zero external CDN or remote asset loads anywhere in the spec.
FORBIDDEN_CDN_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("external_http_url", re.compile(r"https?://", re.IGNORECASE)),
    ("protocol_relative_url", re.compile(r"(?:^|[\s\"'(])//[A-Za-z0-9.-]+\.[A-Za-z]{2,}")),
    ("css_import", re.compile(r"@import\b", re.IGNORECASE)),
)

# Strict CSP for compiled standalone HTML documents (no frame-ancestors in meta to avoid browser warnings).
META_CSP = (
    "default-src 'none'; "
    "style-src 'self'; "
    "script-src 'self'; "
    "img-src 'self' data:; "
    "font-src 'self'; "
    "connect-src 'self'; "
    "form-action 'self'; "
    "base-uri 'none'"
)


@dataclass(frozen=True)
class LiquidCompileError(ValueError):
    """Structured fail-closed compilation error."""

    code: str
    path: str
    message: str

    def __str__(self) -> str:
        return f"[{self.code}] {self.path}: {self.message}"

    def to_dict(self) -> dict[str, str]:
        return {"code": self.code, "path": self.path, "message": self.message}


def _fail(code: str, path: str, message: str) -> None:
    raise LiquidCompileError(code=code, path=path, message=message)


def _esc(value: Any) -> str:
    return html.escape(str(value), quote=True)


def _canonical_digest(spec: dict[str, Any]) -> str:
    canonical = json.dumps(spec, sort_keys=True, separators=(",", ":"), ensure_ascii=True)
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()[:16]


def _scan_strings_fail_closed(obj: Any, path: str = "$") -> None:
    """Recursively reject XSS payloads, raw script tags, and external CDN URLs."""
    if isinstance(obj, str):
        for label, pattern in FORBIDDEN_XSS_PATTERNS:
            if pattern.search(obj):
                _fail(
                    "xss_rejected",
                    path,
                    f"Forbidden executable markup or URL pattern ({label}) detected.",
                )
        for label, pattern in FORBIDDEN_CDN_PATTERNS:
            if pattern.search(obj):
                _fail(
                    "external_cdn_rejected",
                    path,
                    f"External network or CDN reference ({label}) is forbidden in offline liquid.v1 surfaces.",
                )
        return
    if isinstance(obj, list):
        for idx, item in enumerate(obj):
            _scan_strings_fail_closed(item, f"{path}[{idx}]")
        return
    if isinstance(obj, dict):
        for key, val in obj.items():
            if not isinstance(key, str):
                _fail("schema_invalid", path, "Object keys must be strings.")
            _scan_strings_fail_closed(key, f"{path}.<key:{key}>")
            _scan_strings_fail_closed(val, f"{path}.{key}")


def _require_str(
    obj: dict[str, Any], key: str, path: str, min_len: int = 1, max_len: int = 400
) -> str:
    val = obj.get(key)
    if not isinstance(val, str) or len(val.strip()) < min_len or len(val) > max_len:
        _fail("schema_invalid", f"{path}.{key}", f"Expected string of length {min_len}..{max_len}.")
    return val


def _validate_args_against_schema(
    args: dict[str, Any], args_schema: dict[str, Any], path: str
) -> dict[str, Any]:
    """Validate an action's arguments strictly against its declared args_schema."""
    if not isinstance(args, dict):
        _fail("args_invalid", path, "Action arguments must be a JSON object.")
    props = args_schema.get("properties")
    if not isinstance(props, dict):
        _fail("schema_invalid", f"{path}.args_schema", "args_schema.properties must be an object.")
    required = args_schema.get("required", [])
    if not isinstance(required, list):
        _fail("schema_invalid", f"{path}.args_schema", "args_schema.required must be a list.")

    for req_key in required:
        if req_key not in args or args[req_key] is None or args[req_key] == "":
            _fail("args_invalid", f"{path}.{req_key}", f"Missing required argument '{req_key}'.")

    cleaned: dict[str, Any] = {}
    for key, val in args.items():
        if key not in props:
            _fail(
                "args_invalid",
                f"{path}.{key}",
                f"Undeclared argument '{key}' rejected fail-closed.",
            )
        spec = props[key]
        expected_type = spec.get("type")
        if expected_type == "string":
            if not isinstance(val, str):
                _fail("args_invalid", f"{path}.{key}", "Expected string value.")
            if "minLength" in spec and len(val) < int(spec["minLength"]):
                _fail(
                    "args_invalid", f"{path}.{key}", f"Length below minLength {spec['minLength']}."
                )
            if "maxLength" in spec and len(val) > int(spec["maxLength"]):
                _fail(
                    "args_invalid", f"{path}.{key}", f"Length above maxLength {spec['maxLength']}."
                )
        elif expected_type == "integer":
            if isinstance(val, bool) or not isinstance(val, int):
                _fail("args_invalid", f"{path}.{key}", "Expected integer value.")
            if "minimum" in spec and val < spec["minimum"]:
                _fail("args_invalid", f"{path}.{key}", f"Value below minimum {spec['minimum']}.")
            if "maximum" in spec and val > spec["maximum"]:
                _fail("args_invalid", f"{path}.{key}", f"Value above maximum {spec['maximum']}.")
        elif expected_type == "number":
            if isinstance(val, bool) or not isinstance(val, (int, float)) or not math.isfinite(val):
                _fail("args_invalid", f"{path}.{key}", "Expected finite numeric value.")
            if "minimum" in spec and val < spec["minimum"]:
                _fail("args_invalid", f"{path}.{key}", f"Value below minimum {spec['minimum']}.")
            if "maximum" in spec and val > spec["maximum"]:
                _fail("args_invalid", f"{path}.{key}", f"Value above maximum {spec['maximum']}.")
        elif expected_type == "boolean":
            if not isinstance(val, bool):
                _fail("args_invalid", f"{path}.{key}", "Expected boolean value.")
        else:
            _fail("schema_invalid", f"{path}.{key}", f"Unsupported schema type '{expected_type}'.")

        if "enum" in spec and val not in spec["enum"]:
            _fail(
                "args_invalid",
                f"{path}.{key}",
                f"Value '{val}' not in allowed enum {spec['enum']}.",
            )
        cleaned[key] = val
    return cleaned


def validate_surface(spec: dict[str, Any]) -> dict[str, Any]:
    """Validate a liquid.v1 surface fail-closed.

    Returns an index dict containing normalized envelopes, actions, and digest.
    Raises LiquidCompileError on any schema, security, Warden, or taste violation.
    """
    if not isinstance(spec, dict):
        _fail("schema_invalid", "$", "Surface spec must be a JSON object.")

    _scan_strings_fail_closed(spec, "$")

    if spec.get("schema_version") != SCHEMA_VERSION:
        _fail("schema_invalid", "$.schema_version", f"Expected '{SCHEMA_VERSION}'.")

    surface_id = _require_str(spec, "surface_id", "$", 2, 64)
    if not SURFACE_ID_RE.match(surface_id):
        _fail("schema_invalid", "$.surface_id", "surface_id must match ^[a-z0-9][a-z0-9_-]{1,63}$.")

    _require_str(spec, "title", "$", 2, 120)
    _require_str(spec, "problem_statement", "$", 8, 280)

    prov = spec.get("provenance")
    if not isinstance(prov, dict):
        _fail("schema_invalid", "$.provenance", "Missing provenance object.")
    _require_str(prov, "source", "$.provenance", 1, 120)
    _require_str(prov, "generated_by", "$.provenance", 1, 120)
    if prov.get("mode") not in {"enforce", "dryrun", "audit"}:
        _fail("schema_invalid", "$.provenance.mode", "mode must be one of enforce, dryrun, audit.")

    # 1. Validate Warden Envelopes
    raw_envelopes = spec.get("warden_envelopes")
    if not isinstance(raw_envelopes, list) or not (1 <= len(raw_envelopes) <= 16):
        _fail("warden_envelope_missing", "$.warden_envelopes", "Declare 1..16 warden_envelopes.")

    envelopes_by_cap: dict[str, dict[str, Any]] = {}
    for idx, env in enumerate(raw_envelopes):
        epath = f"$.warden_envelopes[{idx}]"
        if not isinstance(env, dict):
            _fail("schema_invalid", epath, "Envelope must be an object.")
        cap = _require_str(env, "capability", epath, 3, 120)
        if not CAPABILITY_RE.match(cap):
            _fail(
                "warden_envelope_invalid", f"{epath}.capability", f"Invalid capability tag '{cap}'."
            )
        if cap in envelopes_by_cap:
            _fail(
                "warden_envelope_duplicate", f"{epath}.capability", f"Duplicate capability '{cap}'."
            )
        tools = env.get("allowed_tools")
        if (
            not isinstance(tools, list)
            or not tools
            or not all(isinstance(t, str) and TOOL_RE.match(t) for t in tools)
        ):
            _fail(
                "warden_envelope_invalid",
                f"{epath}.allowed_tools",
                "allowed_tools must be non-empty list of valid tool identifiers.",
            )
        _require_str(env, "clause", epath, 3, 240)
        if env.get("mode") not in {"enforce", "dryrun", "audit"}:
            _fail(
                "warden_envelope_invalid",
                f"{epath}.mode",
                "Envelope mode must be enforce, dryrun, or audit.",
            )
        envelopes_by_cap[cap] = env

    # 2. Validate Declared Actions & Envelope Binding
    raw_actions = spec.get("actions")
    if not isinstance(raw_actions, list) or not (1 <= len(raw_actions) <= 24):
        _fail("action_declaration_missing", "$.actions", "Declare 1..24 typed actions.")

    actions_by_id: dict[str, dict[str, Any]] = {}
    for idx, act in enumerate(raw_actions):
        apath = f"$.actions[{idx}]"
        if not isinstance(act, dict):
            _fail("schema_invalid", apath, "Action must be an object.")
        aid = _require_str(act, "action_id", apath, 2, 64)
        if not ACTION_ID_RE.match(aid):
            _fail("action_invalid", f"{apath}.action_id", f"Invalid action_id '{aid}'.")
        if aid in actions_by_id:
            _fail("action_duplicate", f"{apath}.action_id", f"Duplicate action_id '{aid}'.")
        _require_str(act, "label", apath, 2, 80)
        tool = _require_str(act, "tool", apath, 2, 64)
        if not TOOL_RE.match(tool):
            _fail("action_invalid", f"{apath}.tool", f"Invalid tool name '{tool}'.")
        cap = act.get("warden_envelope")
        if not isinstance(cap, str) or not CAPABILITY_RE.match(cap):
            _fail(
                "warden_envelope_missing",
                f"{apath}.warden_envelope",
                f"Action '{aid}' must declare a valid warden_envelope capability tag.",
            )
        if cap not in envelopes_by_cap:
            _fail(
                "warden_envelope_mismatch",
                f"{apath}.warden_envelope",
                f"Action '{aid}' references undeclared warden_envelope '{cap}'.",
            )
        env = envelopes_by_cap[cap]
        if tool not in env["allowed_tools"]:
            _fail(
                "warden_tool_out_of_envelope",
                f"{apath}.tool",
                f"Tool '{tool}' is not permitted by envelope '{cap}' (allowed: {env['allowed_tools']}).",
            )
        args_schema = act.get("args_schema")
        if (
            not isinstance(args_schema, dict)
            or args_schema.get("type") != "object"
            or not isinstance(args_schema.get("properties"), dict)
        ):
            _fail(
                "schema_invalid",
                f"{apath}.args_schema",
                f"Action '{aid}' must define an object args_schema with properties.",
            )
        for pname, pspec in args_schema["properties"].items():
            if not isinstance(pspec, dict) or pspec.get("type") not in {
                "string",
                "number",
                "integer",
                "boolean",
            }:
                _fail(
                    "schema_invalid",
                    f"{apath}.args_schema.properties.{pname}",
                    "Property type must be string, number, integer, or boolean.",
                )
        actions_by_id[aid] = act

    # 3. Validate Blocks
    blocks = spec.get("blocks")
    if not isinstance(blocks, list) or not (1 <= len(blocks) <= 16):
        _fail("schema_invalid", "$.blocks", "Surface must contain 1..16 editorial blocks.")

    has_masthead = False
    for idx, blk in enumerate(blocks):
        bpath = f"$.blocks[{idx}]"
        if not isinstance(blk, dict):
            _fail("schema_invalid", bpath, "Block must be an object.")
        btype = blk.get("type")
        if btype not in ALLOWED_PRIMITIVES:
            _fail("primitive_unknown", f"{bpath}.type", f"Unsupported primitive '{btype}'.")

        if btype == "masthead":
            has_masthead = True
            _require_str(blk, "kicker", bpath, 2, 80)
            _require_str(blk, "headline", bpath, 2, 120)
            _require_str(blk, "summary", bpath, 4, 320)

        elif btype == "kpi_strip":
            items = blk.get("items")
            if not isinstance(items, list) or not (2 <= len(items) <= 5):
                _fail(
                    "taste_violation",
                    f"{bpath}.items",
                    "kpi_strip must contain 2..5 hairline metrics.",
                )
            for j, item in enumerate(items):
                if not isinstance(item, dict):
                    _fail("schema_invalid", f"{bpath}.items[{j}]", "KPI item must be an object.")
                _require_str(item, "label", f"{bpath}.items[{j}]", 1, 48)
                _require_str(item, "value", f"{bpath}.items[{j}]", 1, 36)
                tone = item.get("tone", "neutral")
                if tone not in {"neutral", "good", "warn", "bad"}:
                    _fail("schema_invalid", f"{bpath}.items[{j}].tone", "Invalid KPI tone.")

        elif btype == "ledger_table":
            _require_str(blk, "heading", bpath, 2, 100)
            cols = blk.get("columns")
            rows = blk.get("rows")
            if not isinstance(cols, list) or not (2 <= len(cols) <= 7):
                _fail("schema_invalid", f"{bpath}.columns", "ledger_table requires 2..7 columns.")
            col_keys = []
            for j, col in enumerate(cols):
                if not isinstance(col, dict):
                    _fail("schema_invalid", f"{bpath}.columns[{j}]", "Column must be an object.")
                ck = _require_str(col, "key", f"{bpath}.columns[{j}]", 1, 40)
                _require_str(col, "label", f"{bpath}.columns[{j}]", 1, 48)
                col_keys.append(ck)
            if not isinstance(rows, list) or not (1 <= len(rows) <= 50):
                _fail("schema_invalid", f"{bpath}.rows", "ledger_table requires 1..50 rows.")
            for r_i, row in enumerate(rows):
                if not isinstance(row, dict):
                    _fail("schema_invalid", f"{bpath}.rows[{r_i}]", "Row must be an object.")
                for ck in col_keys:
                    if ck not in row:
                        _fail(
                            "schema_invalid", f"{bpath}.rows[{r_i}].{ck}", f"Missing column '{ck}'."
                        )

        elif btype == "dual_chart":
            _require_str(blk, "heading", bpath, 2, 100)
            for side in ("left_chart", "right_chart"):
                ch = blk.get(side)
                cpath = f"{bpath}.{side}"
                if not isinstance(ch, dict):
                    _fail("schema_invalid", cpath, f"Missing {side}.")
                if ch.get("kind") not in {"sparkline", "bar", "sawtooth"}:
                    _fail(
                        "schema_invalid",
                        f"{cpath}.kind",
                        "Chart kind must be sparkline, bar, or sawtooth.",
                    )
                _require_str(ch, "title", cpath, 2, 80)
                _require_str(ch, "unit", cpath, 0, 24)
                pts = ch.get("points")
                if not isinstance(pts, list) or not (2 <= len(pts) <= 24):
                    _fail("schema_invalid", f"{cpath}.points", "Chart requires 2..24 points.")
                for p_i, pt in enumerate(pts):
                    if not isinstance(pt, dict):
                        _fail(
                            "schema_invalid", f"{cpath}.points[{p_i}]", "Point must be an object."
                        )
                    _require_str(pt, "label", f"{cpath}.points[{p_i}]", 1, 36)
                    val = pt.get("value")
                    if (
                        isinstance(val, bool)
                        or not isinstance(val, (int, float))
                        or not math.isfinite(val)
                    ):
                        _fail(
                            "schema_invalid",
                            f"{cpath}.points[{p_i}].value",
                            "Point value must be finite number.",
                        )

        elif btype == "diff_view":
            _require_str(blk, "heading", bpath, 2, 100)
            _require_str(blk, "file_label", bpath, 1, 120)
            lines = blk.get("lines")
            if not isinstance(lines, list) or not (1 <= len(lines) <= 80):
                _fail("schema_invalid", f"{bpath}.lines", "diff_view requires 1..80 lines.")
            for l_i, line in enumerate(lines):
                if not isinstance(line, dict) or line.get("op") not in {
                    "ctx",
                    "add",
                    "del",
                    "hunk",
                }:
                    _fail(
                        "schema_invalid",
                        f"{bpath}.lines[{l_i}]",
                        "Diff line op must be ctx, add, del, or hunk.",
                    )
                if not isinstance(line.get("text"), str):
                    _fail(
                        "schema_invalid",
                        f"{bpath}.lines[{l_i}].text",
                        "Diff line text must be string.",
                    )

        elif btype == "approval_gate":
            _require_str(blk, "heading", bpath, 2, 100)
            aid = _require_str(blk, "action_id", bpath, 2, 64)
            if aid not in actions_by_id:
                _fail(
                    "undeclared_action",
                    f"{bpath}.action_id",
                    f"approval_gate references undeclared action '{aid}'.",
                )
            _require_str(blk, "reason", bpath, 4, 300)
            default_args = blk.get("default_args")
            _validate_args_against_schema(
                default_args, actions_by_id[aid]["args_schema"], f"{bpath}.default_args"
            )

        elif btype == "split_compare":
            _require_str(blk, "heading", bpath, 2, 100)
            opts = blk.get("options")
            if not isinstance(opts, list) or not (2 <= len(opts) <= 3):
                _fail("taste_violation", f"{bpath}.options", "split_compare requires 2..3 options.")
            for o_i, opt in enumerate(opts):
                opath = f"{bpath}.options[{o_i}]"
                if not isinstance(opt, dict):
                    _fail("schema_invalid", opath, "Option must be an object.")
                _require_str(opt, "name", opath, 1, 64)
                _require_str(opt, "headline_metric", opath, 1, 48)
                facts = opt.get("facts")
                if not isinstance(facts, list) or not (1 <= len(facts) <= 8):
                    _fail("schema_invalid", f"{opath}.facts", "Option requires 1..8 facts.")
                for f_i, fact in enumerate(facts):
                    if not isinstance(fact, dict):
                        _fail("schema_invalid", f"{opath}.facts[{f_i}]", "Fact must be an object.")
                    _require_str(fact, "label", f"{opath}.facts[{f_i}]", 1, 48)
                    _require_str(fact, "value", f"{opath}.facts[{f_i}]", 1, 120)

        elif btype == "timeline":
            _require_str(blk, "heading", bpath, 2, 100)
            events = blk.get("events")
            if not isinstance(events, list) or not (1 <= len(events) <= 20):
                _fail("schema_invalid", f"{bpath}.events", "timeline requires 1..20 events.")
            for e_i, ev in enumerate(events):
                epath = f"{bpath}.events[{e_i}]"
                if not isinstance(ev, dict):
                    _fail("schema_invalid", epath, "Event must be an object.")
                _require_str(ev, "when", epath, 1, 40)
                _require_str(ev, "title", epath, 2, 100)
                if ev.get("status") not in {"done", "active", "pending", "blocked"}:
                    _fail(
                        "schema_invalid",
                        f"{epath}.status",
                        "Event status must be done, active, pending, or blocked.",
                    )

        elif btype == "checklist":
            _require_str(blk, "heading", bpath, 2, 100)
            oc_aid = blk.get("on_complete_action_id")
            if oc_aid is not None and oc_aid not in actions_by_id:
                _fail(
                    "undeclared_action",
                    f"{bpath}.on_complete_action_id",
                    f"Undeclared action '{oc_aid}'.",
                )
            items = blk.get("items")
            if not isinstance(items, list) or not (1 <= len(items) <= 20):
                _fail("schema_invalid", f"{bpath}.items", "checklist requires 1..20 items.")
            for c_i, item in enumerate(items):
                cpath = f"{bpath}.items[{c_i}]"
                if not isinstance(item, dict):
                    _fail("schema_invalid", cpath, "Checklist item must be an object.")
                _require_str(item, "id", cpath, 1, 48)
                _require_str(item, "label", cpath, 2, 160)
                if not isinstance(item.get("checked"), bool):
                    _fail("schema_invalid", f"{cpath}.checked", "checked must be boolean.")

        elif btype == "form_bar":
            _require_str(blk, "heading", bpath, 2, 100)
            aid = _require_str(blk, "action_id", bpath, 2, 64)
            if aid not in actions_by_id:
                _fail(
                    "undeclared_action",
                    f"{bpath}.action_id",
                    f"form_bar references undeclared action '{aid}'.",
                )
            action_props = actions_by_id[aid]["args_schema"]["properties"]
            fields = blk.get("fields")
            if not isinstance(fields, list) or not (1 <= len(fields) <= 6):
                _fail("schema_invalid", f"{bpath}.fields", "form_bar requires 1..6 fields.")
            for f_i, field in enumerate(fields):
                fpath = f"{bpath}.fields[{f_i}]"
                if not isinstance(field, dict):
                    _fail("schema_invalid", fpath, "Field must be an object.")
                fname = _require_str(field, "name", fpath, 1, 48)
                if not FIELD_NAME_RE.match(fname):
                    _fail("schema_invalid", f"{fpath}.name", f"Invalid field name '{fname}'.")
                if fname not in action_props:
                    _fail(
                        "args_invalid",
                        f"{fpath}.name",
                        f"Form field '{fname}' is not declared in action '{aid}' args_schema.",
                    )
                _require_str(field, "label", fpath, 1, 64)
                itype = field.get("input_type")
                if itype not in {"text", "number", "select"}:
                    _fail(
                        "schema_invalid",
                        f"{fpath}.input_type",
                        "input_type must be text, number, or select.",
                    )
                if itype == "select":
                    opts = field.get("options")
                    if not isinstance(opts, list) or not opts:
                        _fail(
                            "schema_invalid",
                            f"{fpath}.options",
                            "select field requires non-empty options.",
                        )

        elif btype == "callout_note":
            if blk.get("tone") not in {"info", "warn", "proof"}:
                _fail(
                    "schema_invalid",
                    f"{bpath}.tone",
                    "callout_note tone must be info, warn, or proof.",
                )
            _require_str(blk, "label", bpath, 2, 64)
            _require_str(blk, "body", bpath, 4, 360)

        elif btype == "artifact_preview":
            _require_str(blk, "heading", bpath, 2, 100)
            fname = _require_str(blk, "filename", bpath, 1, 64)
            if not FILENAME_RE.match(fname):
                _fail("schema_invalid", f"{bpath}.filename", f"Invalid filename '{fname}'.")
            if blk.get("format") not in {"text", "json", "yaml", "spoken_digest"}:
                _fail("schema_invalid", f"{bpath}.format", "Invalid artifact format.")
            _require_str(blk, "content", bpath, 1, 4000)

    if not has_masthead:
        _fail("taste_violation", "$.blocks", "Surface must include a masthead block.")

    return {
        "envelopes": envelopes_by_cap,
        "actions": actions_by_id,
        "digest": _canonical_digest(spec),
    }


def verify_action_invocation(
    spec: dict[str, Any], action_id: str, args: dict[str, Any]
) -> dict[str, Any]:
    """Fail-closed server/runtime check for an interactive Liquid UI action."""
    index = validate_surface(spec)
    if action_id not in index["actions"]:
        _fail(
            "undeclared_action",
            f"$.actions.{action_id}",
            f"Action '{action_id}' is not declared on this surface.",
        )
    action = index["actions"][action_id]
    envelope = index["envelopes"][action["warden_envelope"]]
    cleaned_args = _validate_args_against_schema(
        args, action["args_schema"], f"$.invoke.{action_id}.args"
    )
    receipt_payload = json.dumps(
        {
            "surface_id": spec["surface_id"],
            "action_id": action_id,
            "tool": action["tool"],
            "warden_envelope": action["warden_envelope"],
            "clause": envelope["clause"],
            "args": cleaned_args,
        },
        sort_keys=True,
        separators=(",", ":"),
    )
    receipt_hash = hashlib.sha256(receipt_payload.encode("utf-8")).hexdigest()[:16]
    return {
        "ok": True,
        "verdict": "allow",
        "mode": envelope["mode"],
        "surface_id": spec["surface_id"],
        "action_id": action_id,
        "tool": action["tool"],
        "warden_envelope": action["warden_envelope"],
        "clause": envelope["clause"],
        "args": cleaned_args,
        "receipt_hash": receipt_hash,
    }


def _render_svg_chart(chart: dict[str, Any]) -> str:
    """Render a zero-chartjunk Tufte inline SVG (sparkline, bar, or sawtooth)."""
    kind = chart["kind"]
    title = _esc(chart["title"])
    unit = _esc(chart["unit"])
    points = chart["points"]
    values = [float(p["value"]) for p in points]
    v_min = min(values)
    v_max = max(values)
    span = (v_max - v_min) if v_max != v_min else 1.0

    width = 440
    height = 176
    pad_l = 12
    pad_r = 12
    pad_t = 22
    pad_b = 34
    plot_w = width - pad_l - pad_r
    plot_h = height - pad_t - pad_b

    parts: list[str] = [
        '<figure class="lq-chart">',
        f'<figcaption class="lq-chart-head"><span class="lq-chart-title">{title}</span>'
        f'<span class="lq-chart-unit">{unit}</span></figcaption>',
        f'<svg class="lq-svg" viewBox="0 0 {width} {height}" role="img" aria-label="{title}">',
        f"<title>{title}</title>",
    ]

    if kind == "bar":
        max_bar = max(v_max, 0.0001)
        row_h = min(28, max(18, int((height - 16) / max(1, len(points)))))
        svg_h = max(120, len(points) * (row_h + 6) + 12)
        parts[2] = (
            f'<svg class="lq-svg" viewBox="0 0 {width} {svg_h}" role="img" aria-label="{title}">'
        )
        label_w = 132
        val_w = 68
        bar_area = width - label_w - val_w - 16
        for idx, pt in enumerate(points):
            y = 8 + idx * (row_h + 6)
            val = float(pt["value"])
            bw = max(4.0, (max(0.0, val) / max_bar) * bar_area)
            bar_cls = "lq-bar-fill lq-bar-accent" if pt.get("highlight") else "lq-bar-fill"
            val_fmt = f"{val:g}"
            parts.append(
                f'<text class="lq-svg-label" x="0" y="{y + row_h - 6}">{_esc(pt["label"])}</text>'
                f'<rect class="{bar_cls}" x="{label_w}" y="{y + 3}" width="{bw:.1f}" height="{row_h - 8}" rx="1"/>'
                f'<text class="lq-svg-num" x="{width - 2}" y="{y + row_h - 6}" text-anchor="end">{_esc(val_fmt)}</text>'
            )
    else:
        # Sparkline or sawtooth line with hairline baseline and endpoint labels
        step = plot_w / max(1, len(points) - 1)
        coords: list[tuple[float, float, dict[str, Any]]] = []
        for idx, pt in enumerate(points):
            x = pad_l + idx * step
            norm = (float(pt["value"]) - v_min) / span
            y = pad_t + plot_h - (norm * plot_h)
            coords.append((x, y, pt))

        # Subtle baseline rule
        parts.append(
            f'<line class="lq-svg-axis" x1="{pad_l}" y1="{pad_t + plot_h}" x2="{width - pad_r}" y2="{pad_t + plot_h}"/>'
        )
        if kind == "sawtooth":
            # Vertical drop needles emphasizing step/sawtooth transitions
            for x, y, _ in coords:
                parts.append(
                    f'<line class="lq-svg-drop" x1="{x:.1f}" y1="{y:.1f}" x2="{x:.1f}" y2="{pad_t + plot_h}"/>'
                )
        poly = " ".join(f"{x:.1f},{y:.1f}" for x, y, _ in coords)
        parts.append(f'<polyline class="lq-svg-line" fill="none" points="{poly}"/>')

        # Mark first, last, peak, and highlighted points cleanly
        peak_idx = max(range(len(values)), key=lambda i: values[i])
        for idx, (x, y, pt) in enumerate(coords):
            is_hi = bool(pt.get("highlight")) or idx in {0, len(coords) - 1, peak_idx}
            dot_cls = (
                "lq-svg-dot lq-svg-dot-hi"
                if pt.get("highlight") or idx == peak_idx
                else "lq-svg-dot"
            )
            if is_hi:
                parts.append(f'<circle class="{dot_cls}" cx="{x:.1f}" cy="{y:.1f}" r="3.2"/>')
            if idx == 0 or idx == len(coords) - 1 or idx == peak_idx:
                anchor = "start" if idx == 0 else ("end" if idx == len(coords) - 1 else "middle")
                parts.append(
                    f'<text class="lq-svg-tick" x="{x:.1f}" y="{height - 10}" text-anchor="{anchor}">{_esc(pt["label"])}</text>'
                )
                if idx == peak_idx or idx == len(coords) - 1:
                    val_fmt = f"{float(pt['value']):g}"
                    parts.append(
                        f'<text class="lq-svg-num" x="{x:.1f}" y="{max(12.0, y - 7):.1f}" text-anchor="{anchor}">{_esc(val_fmt)}</text>'
                    )

    parts.append("</svg></figure>")
    return "".join(parts)


def render_surface_fragment(spec: dict[str, Any], *, headline_tag: str = "h1") -> str:
    """Compile a validated liquid.v1 spec into an editorial HTML <article> fragment."""
    htag = "h2" if headline_tag == "h2" else "h1"
    index = validate_surface(spec)
    actions_by_id = index["actions"]
    envelopes_by_cap = index["envelopes"]
    digest = index["digest"]
    surface_id = _esc(spec["surface_id"])

    out: list[str] = [
        f'<article class="lq-surface" data-surface-id="{surface_id}" data-spec-digest="{digest}">'
    ]

    for idx, blk in enumerate(spec["blocks"]):
        btype = blk["type"]
        bid = _esc(blk.get("id") or f"{spec['surface_id']}-b{idx}")

        if btype == "masthead":
            meta_line = blk.get("meta_line", "")
            prov = spec["provenance"]
            meta_parts = [f"Source: {prov['source']}", f"Mode: {prov['mode']}"]
            if prov.get("updated_label"):
                meta_parts.append(prov["updated_label"])
            if meta_line:
                meta_parts.append(meta_line)
            out.append(
                f'<header class="lq-masthead" id="{bid}">'
                f'<p class="lq-kicker">{_esc(blk["kicker"])}</p>'
                f'<{htag} class="lq-headline">{_esc(blk["headline"])}</{htag}>'
                f'<p class="lq-summary">{_esc(blk["summary"])}</p>'
                f'<p class="lq-meta">{" &middot; ".join(_esc(p) for p in meta_parts)}</p>'
                f"</header>"
            )

        elif btype == "kpi_strip":
            heading = blk.get("heading")
            head_html = f'<h2 class="lq-sec-head">{_esc(heading)}</h2>' if heading else ""
            cells = []
            for item in blk["items"]:
                tone = _esc(item.get("tone", "neutral"))
                delta = item.get("delta")
                delta_html = (
                    f'<span class="lq-kpi-delta lq-tone-{tone}">{_esc(delta)}</span>'
                    if delta
                    else ""
                )
                cells.append(
                    f'<div class="lq-kpi-item">'
                    f'<span class="lq-kpi-label">{_esc(item["label"])}</span>'
                    f'<span class="lq-kpi-value lq-tone-{tone}">{_esc(item["value"])}</span>'
                    f"{delta_html}"
                    f"</div>"
                )
            out.append(
                f'<section class="lq-block lq-kpi-strip" id="{bid}" aria-label="Key metrics">'
                f"{head_html}"
                f'<div class="lq-kpi-grid">{"".join(cells)}</div>'
                f"</section>"
            )

        elif btype == "ledger_table":
            placeholder = _esc(blk.get("filter_placeholder", "Filter rows..."))
            caption = blk.get("caption")
            cap_html = f'<p class="lq-caption">{_esc(caption)}</p>' if caption else ""
            th_cells = []
            for c_idx, col in enumerate(blk["columns"]):
                align = "right" if col.get("align") == "right" or col.get("numeric") else "left"
                num_attr = "true" if col.get("numeric") else "false"
                th_cells.append(
                    f'<th class="lq-align-{align}">'
                    f'<button type="button" class="lq-sort-btn" data-col-index="{c_idx}" data-numeric="{num_attr}">'
                    f'{_esc(col["label"])} <span class="lq-sort-ind" aria-hidden="true"></span>'
                    f"</button></th>"
                )
            tr_rows = []
            for row in blk["rows"]:
                tds = []
                for col in blk["columns"]:
                    align = "right" if col.get("align") == "right" or col.get("numeric") else "left"
                    raw_val = row[col["key"]]
                    cls = f"lq-align-{align}" + (" lq-num" if col.get("numeric") else "")
                    tds.append(
                        f'<td class="{cls}" data-label="{_esc(col["label"])}">{_esc(raw_val)}</td>'
                    )
                tr_rows.append(f"<tr>{''.join(tds)}</tr>")
            out.append(
                f'<section class="lq-block lq-ledger" id="{bid}">'
                f'<div class="lq-sec-row">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f'<label class="lq-filter-wrap"><span class="lq-sr-only">Filter table</span>'
                f'<input type="search" class="lq-filter-input" placeholder="{placeholder}" data-filter-table="{bid}">'
                f"</label></div>"
                f"{cap_html}"
                f'<div class="lq-table-scroll">'
                f'<table class="lq-table" data-sortable-table="{bid}">'
                f"<thead><tr>{''.join(th_cells)}</tr></thead>"
                f"<tbody>{''.join(tr_rows)}</tbody>"
                f"</table></div></section>"
            )

        elif btype == "dual_chart":
            cap = blk.get("caption")
            cap_html = f'<p class="lq-caption">{_esc(cap)}</p>' if cap else ""
            out.append(
                f'<section class="lq-block lq-dual-chart" id="{bid}">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f"{cap_html}"
                f'<div class="lq-chart-grid">'
                f"{_render_svg_chart(blk['left_chart'])}"
                f"{_render_svg_chart(blk['right_chart'])}"
                f"</div></section>"
            )

        elif btype == "diff_view":
            summary = blk.get("summary")
            sum_html = f'<p class="lq-caption">{_esc(summary)}</p>' if summary else ""
            line_html = []
            prefix_map = {"add": "+", "del": "-", "ctx": " ", "hunk": " "}
            for line in blk["lines"]:
                op = line["op"]
                lno = "" if op == "hunk" else _esc(line.get("line_no", ""))
                pfx = prefix_map[op]
                line_html.append(
                    f'<div class="lq-diff-line lq-diff-{op}">'
                    f'<span class="lq-diff-no">{lno}</span>'
                    f'<span class="lq-diff-op">{pfx}</span>'
                    f'<code class="lq-diff-text">{_esc(line["text"])}</code>'
                    f"</div>"
                )
            out.append(
                f'<section class="lq-block lq-diff" id="{bid}">'
                f'<div class="lq-sec-row">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f'<span class="lq-mono-tag">{_esc(blk["file_label"])}</span>'
                f"</div>"
                f"{sum_html}"
                f'<div class="lq-diff-body" role="region" aria-label="Diff for {_esc(blk["file_label"])}">'
                f"{''.join(line_html)}</div></section>"
            )

        elif btype == "approval_gate":
            act = actions_by_id[blk["action_id"]]
            env = envelopes_by_cap[act["warden_envelope"]]
            approve_lbl = _esc(blk.get("approve_label") or act["label"])
            deny_lbl = _esc(blk.get("deny_label") or "Deny")
            args_json = _esc(json.dumps(blk["default_args"], sort_keys=True))
            out.append(
                f'<section class="lq-block lq-gate" id="{bid}" data-action-id="{_esc(act["action_id"])}" '
                f'data-envelope="{_esc(act["warden_envelope"])}" data-tool="{_esc(act["tool"])}">'
                f'<div class="lq-sec-row">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f'<span class="lq-mono-tag">Envelope: {_esc(act["warden_envelope"])}</span>'
                f"</div>"
                f'<p class="lq-prose">{_esc(blk["reason"])}</p>'
                f'<dl class="lq-proof-dl">'
                f"<dt>Tool</dt><dd><code>{_esc(act['tool'])}</code></dd>"
                f"<dt>Z3 Clause</dt><dd><code>{_esc(env['clause'])}</code></dd>"
                f"<dt>Arguments</dt><dd><code>{args_json}</code></dd>"
                f"</dl>"
                f'<div class="lq-btn-row">'
                f'<button type="button" class="lq-btn lq-btn-primary" data-gate-decision="approve" '
                f'data-action-id="{_esc(act["action_id"])}" data-args="{args_json}">{approve_lbl}</button>'
                f'<button type="button" class="lq-btn lq-btn-secondary" data-gate-decision="deny" '
                f'data-action-id="{_esc(act["action_id"])}">{deny_lbl}</button>'
                f"</div>"
                f'<p class="lq-receipt" data-receipt-for="{bid}" aria-live="polite"></p>'
                f"</section>"
            )

        elif btype == "split_compare":
            rec = blk.get("recommendation")
            rec_html = f'<p class="lq-prose lq-rec">{_esc(rec)}</p>' if rec else ""
            cols_html = []
            for opt in blk["options"]:
                rec_cls = " lq-compare-rec" if opt.get("recommended") else ""
                rec_tag = (
                    '<span class="lq-rec-mark">Recommended</span>' if opt.get("recommended") else ""
                )
                facts_html = "".join(
                    f'<div class="lq-fact-row"><dt>{_esc(f["label"])}</dt><dd>{_esc(f["value"])}</dd></div>'
                    for f in opt["facts"]
                )
                cols_html.append(
                    f'<div class="lq-compare-col{rec_cls}">'
                    f'<div class="lq-compare-head"><h3 class="lq-sub-head">{_esc(opt["name"])}</h3>{rec_tag}</div>'
                    f'<p class="lq-compare-metric">{_esc(opt["headline_metric"])}</p>'
                    f'<dl class="lq-fact-dl">{facts_html}</dl>'
                    f"</div>"
                )
            out.append(
                f'<section class="lq-block lq-compare" id="{bid}">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f"{rec_html}"
                f'<div class="lq-compare-grid lq-cols-{len(blk["options"])}">{"".join(cols_html)}</div>'
                f"</section>"
            )

        elif btype == "timeline":
            rows_html = []
            for ev in blk["events"]:
                status = _esc(ev["status"])
                actor_html = (
                    f'<span class="lq-tl-actor">{_esc(ev["actor"])}</span>'
                    if ev.get("actor")
                    else ""
                )
                detail_html = (
                    f'<p class="lq-tl-detail">{_esc(ev["detail"])}</p>' if ev.get("detail") else ""
                )
                rows_html.append(
                    f'<li class="lq-tl-item lq-status-{status}">'
                    f'<span class="lq-tl-when">{_esc(ev["when"])}</span>'
                    f'<div class="lq-tl-main">'
                    f'<div class="lq-tl-top"><strong class="lq-tl-title">{_esc(ev["title"])}</strong>'
                    f'<span class="lq-tl-state">{status}</span>{actor_html}</div>'
                    f"{detail_html}</div></li>"
                )
            out.append(
                f'<section class="lq-block lq-timeline" id="{bid}">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f'<ol class="lq-tl-list">{"".join(rows_html)}</ol>'
                f"</section>"
            )

        elif btype == "checklist":
            done_count = sum(1 for i in blk["items"] if i["checked"])
            total_count = len(blk["items"])
            oc_aid = blk.get("on_complete_action_id")
            oc_attr = f' data-on-complete-action="{_esc(oc_aid)}"' if oc_aid else ""
            li_html = []
            for item in blk["items"]:
                chk = " checked" if item["checked"] else ""
                owner_html = (
                    f'<span class="lq-chk-owner">{_esc(item["owner"])}</span>'
                    if item.get("owner")
                    else ""
                )
                li_html.append(
                    f'<li class="lq-chk-item">'
                    f'<label class="lq-chk-label">'
                    f'<input type="checkbox" class="lq-chk-box" data-item-id="{_esc(item["id"])}"{chk}>'
                    f'<span class="lq-chk-text">{_esc(item["label"])}</span>'
                    f"{owner_html}"
                    f"</label></li>"
                )
            out.append(
                f'<section class="lq-block lq-checklist" id="{bid}"{oc_attr}>'
                f'<div class="lq-sec-row">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f'<span class="lq-mono-tag" data-check-progress="{bid}">{done_count}/{total_count} complete</span>'
                f"</div>"
                f'<ul class="lq-chk-list">{"".join(li_html)}</ul>'
                f"</section>"
            )

        elif btype == "form_bar":
            act = actions_by_id[blk["action_id"]]
            submit_lbl = _esc(blk.get("submit_label") or act["label"])
            fields_html = []
            for field in blk["fields"]:
                fname = _esc(field["name"])
                flabel = _esc(field["label"])
                itype = field["input_type"]
                default_val = field.get("default", "")
                if itype == "select":
                    opts = "".join(
                        f'<option value="{_esc(o)}"{" selected" if str(o) == str(default_val) else ""}>{_esc(o)}</option>'
                        for o in field["options"]
                    )
                    ctrl = f'<select class="lq-input" name="{fname}" id="{bid}-{fname}">{opts}</select>'
                else:
                    html_type = "number" if itype == "number" else "text"
                    ctrl = (
                        f'<input class="lq-input" type="{html_type}" name="{fname}" '
                        f'id="{bid}-{fname}" value="{_esc(default_val)}" required>'
                    )
                fields_html.append(
                    f'<div class="lq-field"><label class="lq-field-label" for="{bid}-{fname}">{flabel}</label>{ctrl}</div>'
                )
            out.append(
                f'<section class="lq-block lq-form-bar" id="{bid}">'
                f'<div class="lq-sec-row">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f'<span class="lq-mono-tag">Envelope: {_esc(act["warden_envelope"])}</span>'
                f"</div>"
                f'<form class="lq-form" data-action-form="{_esc(act["action_id"])}" data-block-id="{bid}">'
                f'<div class="lq-form-grid">{"".join(fields_html)}</div>'
                f'<button type="submit" class="lq-btn lq-btn-primary">{submit_lbl}</button>'
                f"</form>"
                f'<p class="lq-receipt" data-receipt-for="{bid}" aria-live="polite"></p>'
                f"</section>"
            )

        elif btype == "callout_note":
            tone = _esc(blk["tone"])
            out.append(
                f'<aside class="lq-block lq-callout lq-callout-{tone}" id="{bid}">'
                f'<p class="lq-callout-label">{_esc(blk["label"])}</p>'
                f'<p class="lq-prose">{_esc(blk["body"])}</p>'
                f"</aside>"
            )

        elif btype == "artifact_preview":
            fname = _esc(blk["filename"])
            fmt = _esc(blk["format"])
            out.append(
                f'<section class="lq-block lq-artifact" id="{bid}">'
                f'<div class="lq-sec-row">'
                f'<h2 class="lq-sec-head">{_esc(blk["heading"])}</h2>'
                f'<div class="lq-artifact-actions">'
                f'<span class="lq-mono-tag">{fname} ({fmt})</span>'
                f'<button type="button" class="lq-btn lq-btn-secondary lq-btn-sm" data-copy-target="{bid}-code">Copy</button>'
                f'<button type="button" class="lq-btn lq-btn-secondary lq-btn-sm" data-download-target="{bid}-code" data-filename="{fname}">Download</button>'
                f"</div></div>"
                f'<pre class="lq-code" id="{bid}-code"><code>{_esc(blk["content"])}</code></pre>'
                f"</section>"
            )

    # Embedded validated surface metadata in inert <template> for static/dry-run runtime receipts
    runtime_meta = {
        "surface_id": spec["surface_id"],
        "digest": digest,
        "provenance": spec["provenance"],
        "actions": {
            aid: {
                "action_id": aid,
                "label": act["label"],
                "tool": act["tool"],
                "warden_envelope": act["warden_envelope"],
                "clause": envelopes_by_cap[act["warden_envelope"]]["clause"],
                "mode": envelopes_by_cap[act["warden_envelope"]]["mode"],
                "args_schema": act["args_schema"],
            }
            for aid, act in actions_by_id.items()
        },
    }
    out.append(
        f'<template class="lq-runtime-manifest" data-surface-id="{surface_id}">'
        f"{_esc(json.dumps(runtime_meta, sort_keys=True, separators=(',', ':')))}"
        f"</template>"
    )
    out.append("</article>")
    return "".join(out)


def compile_surface_document(
    spec: dict[str, Any],
    *,
    css_href: str = "./liquid_editorial.css",
    js_src: str = "./liquid_runtime.js",
) -> str:
    """Compile a validated liquid.v1 spec into a full standalone strict-CSP HTML document."""
    fragment = render_surface_fragment(spec)
    title = _esc(spec["title"])
    return (
        "<!doctype html>\n"
        '<html lang="en">\n'
        "<head>\n"
        '<meta charset="utf-8">\n'
        '<meta name="viewport" content="width=device-width,initial-scale=1">\n'
        '<link rel="icon" type="image/png" href="data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mOUO1D/HwAEHwI5q4A7hAAAAABJRU5ErkJggg==">\n'
        f'<meta http-equiv="Content-Security-Policy" content="{META_CSP}">\n'
        f"<title>{title} | openDaisugi Liquid UI</title>\n"
        f'<link rel="stylesheet" href="{_esc(css_href)}">\n'
        "</head>\n"
        "<body>\n"
        '<div class="lq-page">\n'
        '<div class="lq-topbar">'
        '<span class="lq-brand">openDaisugi Liquid Surface</span>'
        '<button type="button" class="lq-btn lq-btn-secondary lq-btn-sm" data-theme-toggle>Dark mode</button>'
        "</div>\n"
        '<main class="lq-main">\n'
        f"{fragment}\n"
        "</main>\n"
        "</div>\n"
        f'<script src="{_esc(js_src)}" defer></script>\n'
        "</body>\n"
        "</html>\n"
    )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Validate and compile a liquid.v1 JSON surface.")
    parser.add_argument("spec_path", help="Path to liquid.v1 JSON file")
    parser.add_argument("--out", help="Write compiled standalone HTML to this path")
    parser.add_argument("--check", action="store_true", help="Validate only and print JSON verdict")
    args = parser.parse_args(argv)

    spec_path = Path(args.spec_path)
    try:
        spec = json.loads(spec_path.read_text(encoding="utf-8"))
        index = validate_surface(spec)
        if args.check:
            print(
                json.dumps(
                    {
                        "ok": True,
                        "surface_id": spec["surface_id"],
                        "digest": index["digest"],
                        "blocks": len(spec["blocks"]),
                        "actions": len(index["actions"]),
                        "envelopes": len(index["envelopes"]),
                    },
                    indent=2,
                )
            )
            return 0
        doc = compile_surface_document(spec)
        if args.out:
            Path(args.out).write_text(doc, encoding="utf-8")
        else:
            sys.stdout.write(doc)
        return 0
    except LiquidCompileError as exc:
        print(json.dumps({"ok": False, "error": exc.to_dict()}, indent=2), file=sys.stderr)
        return 2
    except Exception as exc:
        print(
            json.dumps({"ok": False, "error": {"code": "io_or_json", "message": str(exc)}}),
            file=sys.stderr,
        )
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
