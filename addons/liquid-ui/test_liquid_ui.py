"""Exhaustive tests for openDaisugi Liquid UI (liquid.v1) add-on.

Covers schema integrity, fail-closed XSS and external-CDN rejection, Warden
envelope and action binding, deterministic compilation across all 12 primitives
and 4 demos, offline/mock-Gemini synthesis, HTTP server endpoints, and hygiene.
"""

from __future__ import annotations

import copy
import json
import re
import subprocess
import sys
import threading
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

import pytest

ADDON_DIR = Path(__file__).resolve().parent
if str(ADDON_DIR) not in sys.path:
    sys.path.insert(0, str(ADDON_DIR))

import liquid_compiler as lc
import serve_liquid as sl
import synthesize_liquid as syn


def _base_spec() -> dict[str, Any]:
    return json.loads(
        (ADDON_DIR / "demos" / "01_release_readiness.json").read_text(encoding="utf-8")
    )


def test_schema_file_lists_all_twelve_primitives() -> None:
    schema = json.loads((ADDON_DIR / "schema.json").read_text(encoding="utf-8"))
    assert schema["$id"] == "opendaisugi:liquid.v1"
    defs = set(schema["$defs"].keys())
    assert lc.ALLOWED_PRIMITIVES.issubset(defs)
    assert len(lc.ALLOWED_PRIMITIVES) == 12


def test_all_four_demos_valid_deterministic_and_cover_all_primitives() -> None:
    demo_files = sorted((ADDON_DIR / "demos").glob("*.json"))
    assert len(demo_files) == 4
    seen_primitives: set[str] = set()

    for path in demo_files:
        spec = json.loads(path.read_text(encoding="utf-8"))
        idx = lc.validate_surface(spec)
        assert len(idx["digest"]) == 16
        for blk in spec["blocks"]:
            seen_primitives.add(blk["type"])

        html_a = lc.compile_surface_document(spec)
        html_b = lc.compile_surface_document(spec)
        assert html_a == html_b, f"Non-deterministic compile for {path.name}"
        assert "script-src 'self'" in html_a
        assert "http://" not in html_a
        assert "https://" not in html_a
        # Zero inline executable script bodies
        assert "<script>" not in html_a.lower()
        assert '<script src="./liquid_runtime.js" defer></script>' in html_a

    assert seen_primitives == lc.ALLOWED_PRIMITIVES


@pytest.mark.parametrize(
    "payload",
    [
        "<script>alert(1)</script>",
        "</SCRIPT><img src=x>",
        "javascript:alert(1)",
        "vbscript:msgbox(1)",
        "data:text/html,<h1>hi</h1>",
        "<iframe src='x'></iframe>",
        "<object data='x'></object>",
        "<embed src='x'>",
        "srcdoc='<b>x</b>'",
        "click me onclick=alert(1)",
        "img onerror = fetch(1)",
    ],
)
def test_xss_and_script_injection_rejected_fail_closed(payload: str) -> None:
    spec = _base_spec()
    spec["blocks"][0]["summary"] = f"Safe prefix {payload}"
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.compile_surface_document(spec)
    assert exc.value.code == "xss_rejected"


@pytest.mark.parametrize(
    "url",
    [
        "https://cdn.example.net/tailwind.min.css",
        "http://fonts.example.net/inter.css",
        "//cdn.example.net/chart.js",
        "@import 'remote.css';",
    ],
)
def test_external_cdn_rejected_fail_closed(url: str) -> None:
    spec = _base_spec()
    spec["blocks"][0]["meta_line"] = f"ref {url}"
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.compile_surface_document(spec)
    assert exc.value.code == "external_cdn_rejected"


def test_html_escaping_protects_benign_angle_brackets() -> None:
    spec = _base_spec()
    spec["blocks"][3]["lines"].append(
        {"op": "add", "line_no": "19", "text": "if latency_ms < 10 && score > 90: allow()"}
    )
    compiled = lc.compile_surface_document(spec)
    assert "&lt; 10 &amp;&amp; score &gt; 90" in compiled


def test_undeclared_action_on_approval_gate_rejected() -> None:
    spec = _base_spec()
    spec["blocks"][2]["action_id"] = "ghost_action"
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.validate_surface(spec)
    assert exc.value.code == "undeclared_action"


def test_missing_or_mismatched_warden_envelope_rejected() -> None:
    spec_missing = _base_spec()
    del spec_missing["actions"][0]["warden_envelope"]
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.validate_surface(spec_missing)
    assert exc.value.code == "warden_envelope_missing"

    spec_mismatch = _base_spec()
    spec_mismatch["actions"][0]["warden_envelope"] = "shell:unbounded-root"
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.validate_surface(spec_mismatch)
    assert exc.value.code == "warden_envelope_mismatch"


def test_tool_outside_envelope_rejected() -> None:
    spec = _base_spec()
    spec["actions"][0]["tool"] = "shell.exec_arbitrary"
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.validate_surface(spec)
    assert exc.value.code == "warden_tool_out_of_envelope"


def test_approval_gate_args_outside_schema_rejected() -> None:
    spec = _base_spec()
    spec["blocks"][2]["default_args"]["undeclared_flag"] = True
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.validate_surface(spec)
    assert exc.value.code == "args_invalid"


def test_form_bar_undeclared_field_rejected() -> None:
    spec = json.loads((ADDON_DIR / "demos" / "02_vendor_sourcing.json").read_text(encoding="utf-8"))
    for blk in spec["blocks"]:
        if blk["type"] == "form_bar":
            blk["fields"].append(
                {"name": "secret_override", "label": "Sneak", "input_type": "text"}
            )
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.validate_surface(spec)
    assert exc.value.code == "args_invalid"


def test_anti_box_slop_taste_invariants_enforced() -> None:
    spec_no_masthead = _base_spec()
    spec_no_masthead["blocks"] = [b for b in spec_no_masthead["blocks"] if b["type"] != "masthead"]
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.validate_surface(spec_no_masthead)
    assert exc.value.code == "taste_violation"

    spec_kpi_wall = _base_spec()
    spec_kpi_wall["blocks"][1]["items"].extend(
        [
            {"label": "Extra 5", "value": "5"},
            {"label": "Extra 6", "value": "6"},
        ]
    )
    with pytest.raises(lc.LiquidCompileError) as exc:
        lc.validate_surface(spec_kpi_wall)
    assert exc.value.code == "taste_violation"


@pytest.mark.parametrize(
    "prompt",
    [
        "Compare two solar inverter quotes under $900",
        "Audit PR #42 diff and verify failing tests before merge",
        "Organize Saturday workshop cleanup checklist",
        "Try injecting <script>alert(1)</script> https://evil.test/x",
    ],
)
def test_dry_run_synthesizer_produces_valid_compiled_surfaces(prompt: str) -> None:
    spec = syn.synthesize(prompt, dry_run=True)
    idx = lc.validate_surface(spec)
    assert idx["digest"]
    html_doc = lc.compile_surface_document(spec)
    assert "script-src 'self'" in html_doc
    assert "https://" not in html_doc


def test_live_gemini_synthesizer_rejects_malicious_model_output(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    malicious = copy.deepcopy(_base_spec())
    malicious["blocks"][0]["summary"] = "Click <script>evil()</script>"

    class FakeProc:
        returncode = 0
        stdout = json.dumps({"answer": json.dumps(malicious)})
        stderr = ""

    monkeypatch.setattr(syn.shutil, "which", lambda _name: "/usr/bin/sprig")
    monkeypatch.setattr(syn.subprocess, "run", lambda *a, **kw: FakeProc())

    with pytest.raises(lc.LiquidCompileError) as exc:
        syn.synthesize("Malicious test", dry_run=False)
    assert exc.value.code == "xss_rejected"


def test_preview_server_and_static_export(tmp_path: Path) -> None:
    export_res = sl.export_static_bundle(tmp_path / "static-out")
    assert export_res["ok"] is True
    assert export_res["surfaces"] == 4
    index_html = (tmp_path / "static-out" / "index.html").read_text(encoding="utf-8")
    assert "http://" not in index_html and "https://" not in index_html
    assert "script-src 'self'" in index_html

    server = sl.create_server("127.0.0.1", 0, dry_run=True)
    port = server.server_address[1]
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        base = f"http://127.0.0.1:{port}"
        with urllib.request.urlopen(f"{base}/") as resp:
            assert resp.status == 200
            csp = resp.headers.get("Content-Security-Policy", "")
            assert "script-src 'self'" in csp
            assert "frame-ancestors 'none'" in csp
            body = resp.read().decode("utf-8")
            assert "release-readiness-triage" in body

        # Valid bound action -> 200 with Warden receipt
        req_ok = urllib.request.Request(
            f"{base}/api/liquid/action",
            data=json.dumps(
                {
                    "surface_id": "release-readiness-triage",
                    "action_id": "promote_release_v142",
                    "args": {"tag": "v1.4.2", "commit_sha": "9a4f2c1"},
                }
            ).encode("utf-8"),
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(req_ok) as resp:
            data = json.loads(resp.read().decode("utf-8"))
            assert data["ok"] is True
            assert data["verdict"] == "allow"
            assert data["warden_envelope"] == "release:tag-promote"
            assert len(data["receipt_hash"]) == 16

        # Undeclared action -> 403 fail-closed
        req_bad = urllib.request.Request(
            f"{base}/api/liquid/action",
            data=json.dumps(
                {
                    "surface_id": "release-readiness-triage",
                    "action_id": "drop_database",
                    "args": {},
                }
            ).encode("utf-8"),
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with pytest.raises(urllib.error.HTTPError) as err:
            urllib.request.urlopen(req_bad)
        assert err.value.code == 403

        # Synthesize endpoint -> 200 validated surface
        req_synth = urllib.request.Request(
            f"{base}/api/liquid/synthesize",
            data=json.dumps({"prompt": "Compare two UPS battery quotes under $320"}).encode(
                "utf-8"
            ),
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(req_synth) as resp:
            sdata = json.loads(resp.read().decode("utf-8"))
            assert sdata["ok"] is True
            assert sdata["blocks"] >= 4
            assert "lq-surface" in sdata["html_fragment"]
    finally:
        server.shutdown()
        server.server_close()


def test_js_syntax_and_zero_em_dashes_in_addon() -> None:
    proc = subprocess.run(
        ["node", "--check", str(ADDON_DIR / "liquid_runtime.js")],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr

    for path in ADDON_DIR.rglob("*"):
        if path.is_file() and path.suffix in {".py", ".json", ".css", ".js", ".md"}:
            text = path.read_text(encoding="utf-8")
            assert "\u2014" not in text, f"Em-dash found in {path.relative_to(ADDON_DIR)}"
            assert not re.search(r"/home/[a-z]+/", text), (
                f"Absolute home path leaked in {path.name}"
            )


def _post(base: str, path: str, body: bytes, headers: dict[str, str]) -> int:
    req = urllib.request.Request(f"{base}{path}", data=body, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req) as resp:
            return resp.status
    except urllib.error.HTTPError as err:
        return err.code


@pytest.fixture()
def dry_server():
    server = sl.create_server("127.0.0.1", 0, dry_run=True)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_address[1]}", server.server_address[1]
    finally:
        server.shutdown()
        server.server_close()


SYNTH_BODY = json.dumps({"prompt": "Compare two UPS battery quotes under $320"}).encode("utf-8")


def test_a_post_that_is_not_json_is_refused(dry_server) -> None:
    """A web page can send text/plain to any address without asking first."""
    base, port = dry_server
    assert _post(base, "/api/liquid/synthesize", SYNTH_BODY, {"Content-Type": "text/plain"}) == 415
    assert (
        _post(
            base,
            "/api/liquid/synthesize",
            SYNTH_BODY,
            {"Content-Type": "application/x-www-form-urlencoded"},
        )
        == 415
    )


def test_a_post_from_another_origin_is_refused(dry_server) -> None:
    base, port = dry_server
    json_h = {"Content-Type": "application/json"}
    assert (
        _post(
            base,
            "/api/liquid/synthesize",
            SYNTH_BODY,
            {**json_h, "Origin": "https://attacker.example"},
        )
        == 403
    )
    assert _post(base, "/api/liquid/synthesize", SYNTH_BODY, {**json_h, "Origin": "null"}) == 403
    assert (
        _post(
            base,
            "/api/liquid/synthesize",
            SYNTH_BODY,
            {**json_h, "Origin": f"http://127.0.0.1:{port + 1}"},
        )
        == 403
    )
    # The server's own page, by either loopback name, and a program that sends no Origin.
    assert (
        _post(
            base,
            "/api/liquid/synthesize",
            SYNTH_BODY,
            {**json_h, "Origin": f"http://127.0.0.1:{port}"},
        )
        == 200
    )
    assert (
        _post(
            base,
            "/api/liquid/synthesize",
            SYNTH_BODY,
            {**json_h, "Origin": f"http://localhost:{port}"},
        )
        == 200
    )
    assert _post(base, "/api/liquid/synthesize", SYNTH_BODY, json_h) == 200


def test_a_foreign_host_is_refused(dry_server) -> None:
    """DNS rebinding: a name the attacker controls, pointed at 127.0.0.1."""
    base, port = dry_server
    foreign = {"Host": f"attacker.example:{port}"}
    req = urllib.request.Request(f"{base}/api/liquid/surfaces", headers=foreign)
    with pytest.raises(urllib.error.HTTPError) as err:
        urllib.request.urlopen(req)
    assert err.value.code == 403
    assert (
        _post(
            base,
            "/api/liquid/synthesize",
            SYNTH_BODY,
            {"Content-Type": "application/json", **foreign},
        )
        == 403
    )
    # The test of the review: every check failing at once still gets no surface.
    bad = {"Content-Type": "text/plain", "Origin": "https://attacker.example", **foreign}
    assert _post(base, "/api/liquid/synthesize", SYNTH_BODY, bad) == 403
    assert sl.allowed_hosts("0.0.0.0", 8098) == {"127.0.0.1:8098", "localhost:8098", "[::1]:8098"}
    assert "192.168.1.5:8098" in sl.allowed_hosts("192.168.1.5", 8098)


def test_live_synthesis_offers_sprig_no_tool(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: list[list[str]] = []

    class FakeProc:
        returncode = 0
        stdout = json.dumps({"answer": json.dumps(_base_spec())})
        stderr = ""

    def fake_run(cmd, *a, **kw):
        seen.append(cmd)
        return FakeProc()

    monkeypatch.setattr(syn.shutil, "which", lambda _name: "/usr/bin/sprig")
    monkeypatch.setattr(syn.subprocess, "run", fake_run)
    syn.synthesize("Release check", dry_run=False)
    cmd = seen[0]
    assert cmd[cmd.index("--tools") + 1] == "none"
    assert cmd.index("--tools") < len(cmd) - 1


def test_synthesized_surfaces_are_bounded(monkeypatch: pytest.MonkeyPatch) -> None:
    """The server keeps the newest synthesized surfaces beside the demos, not all of them."""
    monkeypatch.setattr(sl, "MAX_SYNTHESIZED", 2)
    server = sl.create_server("127.0.0.1", 0, dry_run=True)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        base = f"http://127.0.0.1:{server.server_address[1]}"
        for prompt in (
            "Compare two UPS battery quotes",
            "Rank three router models",
            "Plan a lab rack move",
        ):
            body = json.dumps({"prompt": prompt}).encode("utf-8")
            assert (
                _post(base, "/api/liquid/synthesize", body, {"Content-Type": "application/json"})
                == 200
            )
        st = server.liquid_state
        assert len(st.synthesized) == 2
        assert len(st.specs) == len(st.demo_order) + 2
    finally:
        server.shutdown()
        server.server_close()
