#!/usr/bin/env python3
"""Standalone preview server and static exporter for openDaisugi Liquid UI.

Serves the interactive 4-surface gallery, handles fail-closed Warden-bound
action execution (/api/liquid/action), and supports on-demand prompt synthesis
(/api/liquid/synthesize) in offline --dry-run or live sprig --wire gemini mode.
"""

from __future__ import annotations

import argparse
import html
import json
import shutil
import sys
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

HERE = Path(__file__).resolve().parent
if str(HERE) not in sys.path:
    sys.path.insert(0, str(HERE))

from liquid_compiler import (
    META_CSP,
    LiquidCompileError,
    compile_surface_document,
    render_surface_fragment,
    validate_surface,
    verify_action_invocation,
)
from synthesize_liquid import synthesize

DEMOS_DIR = HERE / "demos"
CSS_PATH = HERE / "liquid_editorial.css"
JS_PATH = HERE / "liquid_runtime.js"

HTTP_CSP = META_CSP + "; frame-ancestors 'none'"

SHORT_TAB_LABELS = {
    "release-readiness-triage": "Release",
    "vendor-part-sourcing": "Sourcing",
    "model-benchmark-workbench": "Models",
    "weekly-priority-brief": "Weekly",
}


def load_demo_specs(demos_dir: Path = DEMOS_DIR) -> list[dict[str, Any]]:
    specs: list[dict[str, Any]] = []
    for path in sorted(demos_dir.glob("*.json")):
        spec = json.loads(path.read_text(encoding="utf-8"))
        validate_surface(spec)
        specs.append(spec)
    return specs


def build_gallery_html(specs: list[dict[str, Any]], *, live_api: bool = False) -> str:
    """Render the interactive multi-surface Liquid UI gallery with strict CSP."""
    tabs_html: list[str] = []
    panels_html: list[str] = []

    for idx, spec in enumerate(specs):
        sid = spec["surface_id"]
        tab_label = SHORT_TAB_LABELS.get(sid, spec["title"][:28])
        selected = "true" if idx == 0 else "false"
        hidden_attr = "" if idx == 0 else " hidden"
        tabs_html.append(
            f'<button type="button" class="lq-tab-btn" role="tab" '
            f'aria-selected="{selected}" data-surface-tab="{html.escape(sid, quote=True)}">'
            f"{html.escape(tab_label)}</button>"
        )
        fragment = render_surface_fragment(spec, headline_tag="h2")
        panels_html.append(
            f'<div class="lq-surface-panel" role="tabpanel" '
            f'data-surface-panel="{html.escape(sid, quote=True)}"{hidden_attr}>'
            f"{fragment}</div>"
        )

    tabs_html.append(
        '<button type="button" class="lq-tab-btn" role="tab" aria-selected="false" '
        'data-surface-tab="__custom__" hidden>Custom Surface</button>'
    )
    panels_html.append(
        '<div class="lq-surface-panel" role="tabpanel" id="lq-custom-panel" '
        'data-surface-panel="__custom__" hidden></div>'
    )

    live_attr = "true" if live_api else "false"
    mode_label = "Live Server" if live_api else "Static Preview"

    return (
        "<!doctype html>\n"
        '<html lang="en">\n'
        "<head>\n"
        '<meta charset="utf-8">\n'
        '<meta name="viewport" content="width=device-width,initial-scale=1">\n'
        '<link rel="icon" type="image/png" href="data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mOUO1D/HwAEHwI5q4A7hAAAAABJRU5ErkJggg==">\n'
        f'<meta http-equiv="Content-Security-Policy" content="{META_CSP}">\n'
        "<title>openDaisugi Liquid UI | On-Demand Editorial Surfaces</title>\n"
        '<link rel="stylesheet" href="./liquid_editorial.css">\n'
        "</head>\n"
        f'<body data-live-api="{live_attr}">\n'
        '<div class="lq-page">\n'
        '<header class="lq-topbar">\n'
        '<span class="lq-brand">openDaisugi Liquid UI</span>\n'
        '<div class="lq-topbar-right">\n'
        f'<span class="lq-mono-tag">{mode_label}</span>\n'
        '<button type="button" class="lq-btn lq-btn-secondary lq-btn-sm" data-theme-toggle>Dark mode</button>\n'
        "</div>\n"
        "</header>\n"
        '<section class="lq-gallery-intro">\n'
        '<h1 class="lq-gallery-title">On-demand editorial surfaces</h1>\n'
        '<p class="lq-gallery-lead">Four compiled problem surfaces bound to explicit Z3 Warden envelopes. Zero third-party scripts.</p>\n'
        "</section>\n"
        '<nav class="lq-tab-nav" role="tablist" aria-label="Liquid surfaces">\n'
        f"{''.join(tabs_html)}\n"
        "</nav>\n"
        '<main class="lq-main">\n'
        f"{''.join(panels_html)}\n"
        "</main>\n"
        '<section class="lq-block lq-synth-bar" aria-label="Prompt to Liquid surface">\n'
        '<h2 class="lq-sec-head">Synthesize a surface from a prompt</h2>\n'
        '<form class="lq-synth-form" id="lq-synth-form">\n'
        '<div class="lq-synth-input-wrap">\n'
        '<label class="lq-field-label" for="lq-synth-prompt">Describe the decision or triage job</label>\n'
        '<input class="lq-input" id="lq-synth-prompt" name="prompt" type="text" '
        'placeholder="Example: Compare two solar inverter quotes under $900" required>\n'
        "</div>\n"
        '<button type="submit" class="lq-btn lq-btn-primary">Compile surface</button>\n'
        "</form>\n"
        '<p class="lq-synth-status" id="lq-synth-status" aria-live="polite"></p>\n'
        "</section>\n"
        "</div>\n"
        '<script src="./liquid_runtime.js" defer></script>\n'
        "</body>\n"
        "</html>\n"
    )


def export_static_bundle(out_dir: Path, demos_dir: Path = DEMOS_DIR) -> dict[str, Any]:
    """Export the full zero-CDN playable gallery and standalone demo pages."""
    out_dir.mkdir(parents=True, exist_ok=True)
    specs = load_demo_specs(demos_dir)

    shutil.copyfile(CSS_PATH, out_dir / "liquid_editorial.css")
    shutil.copyfile(JS_PATH, out_dir / "liquid_runtime.js")

    gallery_html = build_gallery_html(specs, live_api=False)
    (out_dir / "index.html").write_text(gallery_html, encoding="utf-8")

    exported: list[str] = ["index.html", "liquid_editorial.css", "liquid_runtime.js"]
    for spec in specs:
        fname = f"{spec['surface_id']}.html"
        (out_dir / fname).write_text(compile_surface_document(spec), encoding="utf-8")
        exported.append(fname)

    return {"ok": True, "out_dir": str(out_dir), "files": exported, "surfaces": len(specs)}


# The loopback names the server answers to. A browser sends Host and Origin
# itself, so a page from any other site cannot pass for this one, and a name
# that is pointed at 127.0.0.1 later (DNS rebinding) is refused too.
LOOPBACK_NAMES = ("127.0.0.1", "localhost", "[::1]")
# How many synthesized surfaces are kept beside the demos; the oldest goes first.
MAX_SYNTHESIZED = 64


def allowed_hosts(bind_host: str, port: int) -> frozenset[str]:
    """The Host values this server answers: a loopback name or the address it
    was bound to, with its port. A wildcard bind adds no name."""
    names = set(LOOPBACK_NAMES)
    if bind_host not in ("", "0.0.0.0", "::"):
        names.add(f"[{bind_host}]" if ":" in bind_host else bind_host)
    return frozenset(f"{n}:{port}" for n in names)


class LiquidServerState:
    def __init__(
        self, demos_dir: Path = DEMOS_DIR, *, dry_run: bool = True, model: str = "gemini-4-neon"
    ) -> None:
        self.demos_dir = demos_dir
        self.dry_run = dry_run
        self.model = model
        self.specs: dict[str, dict[str, Any]] = {}
        self.demo_order: list[str] = []
        self.synthesized: list[str] = []
        for spec in load_demo_specs(demos_dir):
            sid = spec["surface_id"]
            self.specs[sid] = spec
            self.demo_order.append(sid)

    def gallery_html(self) -> str:
        ordered = [self.specs[sid] for sid in self.demo_order]
        return build_gallery_html(ordered, live_api=True)


def make_handler(state: LiquidServerState) -> type[BaseHTTPRequestHandler]:
    class LiquidHandler(BaseHTTPRequestHandler):
        def log_message(self, format: str, *args: Any) -> None:  # noqa: A003
            return

        def _send_bytes(self, code: int, content_type: str, body: bytes) -> None:
            self.send_response(code)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Content-Security-Policy", HTTP_CSP)
            self.send_header("X-Content-Type-Options", "nosniff")
            self.send_header("Referrer-Policy", "no-referrer")
            self.end_headers()
            self.wfile.write(body)

        def _send_json(self, code: int, payload: dict[str, Any]) -> None:
            raw = json.dumps(payload, sort_keys=True).encode("utf-8")
            self._send_bytes(code, "application/json; charset=utf-8", raw)

        def _read_json_body(self) -> dict[str, Any]:
            try:
                length = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                length = 0
            if length <= 0 or length > 256_000:
                raise LiquidCompileError("bad_request", "$", "Request body empty or too large.")
            raw = self.rfile.read(length)
            try:
                parsed = json.loads(raw.decode("utf-8"))
            except Exception as exc:
                raise LiquidCompileError("bad_request", "$", f"Invalid JSON body: {exc}") from exc
            if not isinstance(parsed, dict):
                raise LiquidCompileError("bad_request", "$", "JSON body must be an object.")
            return parsed

        def _hosts(self) -> frozenset[str]:
            host, port = self.server.server_address[:2]
            return allowed_hosts(str(host), int(port))

        def _refuse(self, code: int, what: str) -> None:
            self._send_json(code, {"ok": False, "error": {"code": "refused", "message": what}})

        def _host_ok(self) -> bool:
            if self.headers.get("Host", "") in self._hosts():
                return True
            self._refuse(
                HTTPStatus.FORBIDDEN, "Unknown Host. Open this server by 127.0.0.1 or localhost."
            )
            return False

        def _post_ok(self) -> bool:
            """A POST is JSON from this server's own page. A browser always sends
            Origin with a POST; a request with none comes from a program, not a
            web page."""
            ctype = self.headers.get("Content-Type", "").split(";", 1)[0].strip().lower()
            if ctype != "application/json":
                self._refuse(HTTPStatus.UNSUPPORTED_MEDIA_TYPE, "Send application/json.")
                return False
            origin = self.headers.get("Origin")
            if origin is not None and origin.removeprefix("http://") not in self._hosts():
                self._refuse(
                    HTTPStatus.FORBIDDEN, "Requests come from this server's own page only."
                )
                return False
            return True

        def do_GET(self) -> None:
            if not self._host_ok():
                return
            path = self.path.split("?", 1)[0]
            if path in ("/", "/index.html"):
                self._send_bytes(
                    HTTPStatus.OK, "text/html; charset=utf-8", state.gallery_html().encode("utf-8")
                )
                return
            if path == "/liquid_editorial.css":
                self._send_bytes(HTTPStatus.OK, "text/css; charset=utf-8", CSS_PATH.read_bytes())
                return
            if path == "/liquid_runtime.js":
                self._send_bytes(
                    HTTPStatus.OK, "application/javascript; charset=utf-8", JS_PATH.read_bytes()
                )
                return
            if path == "/api/liquid/surfaces":
                self._send_json(
                    HTTPStatus.OK,
                    {
                        "ok": True,
                        "dry_run": state.dry_run,
                        "surfaces": [
                            {"surface_id": sid, "title": state.specs[sid]["title"]}
                            for sid in state.demo_order
                        ],
                    },
                )
                return
            if path.startswith("/surface/") and path.endswith(".html"):
                sid = path[len("/surface/") : -len(".html")]
                spec = state.specs.get(sid)
                if not spec:
                    self._send_json(
                        HTTPStatus.NOT_FOUND,
                        {"ok": False, "error": {"code": "not_found", "message": "Unknown surface"}},
                    )
                    return
                doc = compile_surface_document(
                    spec, css_href="/liquid_editorial.css", js_src="/liquid_runtime.js"
                )
                self._send_bytes(HTTPStatus.OK, "text/html; charset=utf-8", doc.encode("utf-8"))
                return
            self._send_json(
                HTTPStatus.NOT_FOUND,
                {"ok": False, "error": {"code": "not_found", "message": "Route not found"}},
            )

        def do_POST(self) -> None:
            if not (self._host_ok() and self._post_ok()):
                return
            path = self.path.split("?", 1)[0]
            if path == "/api/liquid/action":
                try:
                    body = self._read_json_body()
                    sid = str(body.get("surface_id", ""))
                    aid = str(body.get("action_id", ""))
                    args = body.get("args", {})
                    spec = state.specs.get(sid)
                    if not spec:
                        raise LiquidCompileError(
                            "surface_not_found", "$.surface_id", f"Unknown surface '{sid}'."
                        )
                    receipt = verify_action_invocation(spec, aid, args)
                    self._send_json(HTTPStatus.OK, receipt)
                except LiquidCompileError as exc:
                    self._send_json(HTTPStatus.FORBIDDEN, {"ok": False, "error": exc.to_dict()})
                return

            if path == "/api/liquid/synthesize":
                try:
                    body = self._read_json_body()
                    prompt = str(body.get("prompt", "")).strip()
                    if not prompt:
                        raise LiquidCompileError(
                            "bad_request", "$.prompt", "Prompt must not be empty."
                        )
                    spec = synthesize(prompt, dry_run=state.dry_run, model=state.model)
                    index = validate_surface(spec)
                    sid = spec["surface_id"]
                    if sid not in state.demo_order:
                        if sid in state.synthesized:
                            state.synthesized.remove(sid)
                        state.synthesized.append(sid)
                        while len(state.synthesized) > MAX_SYNTHESIZED:
                            state.specs.pop(state.synthesized.pop(0), None)
                    state.specs[sid] = spec
                    fragment = render_surface_fragment(spec, headline_tag="h2")
                    self._send_json(
                        HTTPStatus.OK,
                        {
                            "ok": True,
                            "surface_id": spec["surface_id"],
                            "digest": index["digest"],
                            "blocks": len(spec["blocks"]),
                            "spec": spec,
                            "html_fragment": fragment,
                        },
                    )
                except LiquidCompileError as exc:
                    self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": exc.to_dict()})
                return

            self._send_json(
                HTTPStatus.NOT_FOUND,
                {"ok": False, "error": {"code": "not_found", "message": "Route not found"}},
            )

    return LiquidHandler


def create_server(
    host: str = "127.0.0.1",
    port: int = 8098,
    *,
    dry_run: bool = True,
    model: str = "gemini-4-neon",
) -> ThreadingHTTPServer:
    state = LiquidServerState(DEMOS_DIR, dry_run=dry_run, model=model)
    server = ThreadingHTTPServer((host, port), make_handler(state))
    server.liquid_state = state  # type: ignore[attr-defined]
    return server


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Serve or statically export openDaisugi Liquid UI."
    )
    parser.add_argument("--host", default="127.0.0.1", help="Bind host (default 127.0.0.1)")
    parser.add_argument("--port", type=int, default=8098, help="Bind port (default 8098)")
    parser.add_argument(
        "--live-gemini",
        action="store_true",
        help="Use live sprig --wire gemini for /api/liquid/synthesize",
    )
    parser.add_argument(
        "--model", default="gemini-4-neon", help="Gemini model when --live-gemini is set"
    )
    parser.add_argument(
        "--export-static",
        help="Export standalone static playable gallery into this directory and exit",
    )
    args = parser.parse_args(argv)

    if args.export_static:
        result = export_static_bundle(Path(args.export_static))
        print(json.dumps(result, indent=2))
        return 0

    server = create_server(args.host, args.port, dry_run=not args.live_gemini, model=args.model)
    print(
        f"openDaisugi Liquid UI listening at http://{args.host}:{args.port}/ (dry_run={not args.live_gemini})"
    )
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
