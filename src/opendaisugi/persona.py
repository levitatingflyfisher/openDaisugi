"""Universal SoulSpec / Hermes / Muse / Grok Bot persona builder and interop.

Provides stateless creation, pack initialization, and bidirectional import/export
between native openDaisugi SoulSpec directories (SOUL.md + soul.json + AGENTS.md),
Hermes SOUL.md bundles, Muse/OpenClaw metadata bundles, and Grok Bot YAML/JSON
blueprints with fail-closed outbound quarantine envelopes.
"""

from __future__ import annotations

import json
import re
import shutil
from pathlib import Path
from typing import Any

import yaml

VALID_SLUG_RE = re.compile(r"^[a-z0-9][a-z0-9_-]{0,47}$")

OUTBOUND_KEYWORDS = (
    "send",
    "email",
    "gmail",
    "mail",
    "smtp",
    "post",
    "publish",
    "submit",
    "file",
    "tweet",
    "x_post",
    "slack_post",
    "webhook",
    "pay",
    "transfer",
    "delete",
    "foia_submit",
)

REPO_PACKS_ROOT = Path(__file__).resolve().parent.parent.parent / "personas" / "packs"


def slugify(raw: str) -> str:
    slug = re.sub(r"[^a-z0-9]+", "-", raw.lower()).strip("-")
    if not slug or not slug[0].isalnum():
        slug = f"persona-{slug}" if slug else "imported-persona"
    return slug[:48].rstrip("-")


def is_outbound_name(name: str) -> bool:
    low = name.lower()
    return any(tok in low for tok in OUTBOUND_KEYWORDS)


def detect_format(path: Path) -> str:
    if path.is_dir():
        if (path / "persona.toml").exists() or (path / "muse.toml").exists():
            return "muse"
        if (path / "soul.json").exists():
            txt = (path / "soul.json").read_text(encoding="utf-8", errors="ignore").lower()
            if '"muse"' in txt or '"openclaw"' in txt:
                return "muse"
            return "soulspec"
        if (path / "SOUL.md").exists():
            return "hermes"
        for child in sorted(path.iterdir()):
            if child.suffix.lower() in (".yaml", ".yml", ".json"):
                return detect_format(child)
        return "hermes"
    low = path.name.lower()
    if low == "soul.md" or low.endswith(".md"):
        return "hermes"
    if low.endswith(".toml"):
        return "muse"
    raw = path.read_text(encoding="utf-8", errors="ignore")
    low_text = raw.lower()
    if any(
        k in low_text for k in ("bot_name", "profile_description", "approval_rules", "routines")
    ):
        return "grokbot"
    if low.endswith((".yaml", ".yml")):
        return "grokbot"
    return "soulspec"


def _parse_md_summary(slug: str, text: str) -> tuple[str, str, str, str]:
    name = slug.replace("-", " ").title()
    title = "Persona"
    quote = ""
    domain = ""
    for line in text.splitlines():
        s = line.strip()
        if s.startswith("# "):
            heading = s[2:].strip()
            if "(" in heading and heading.endswith(")"):
                idx = heading.index("(")
                name = heading[:idx].strip()
                title = heading[idx + 1 : -1].strip()
            elif heading:
                name = heading
        elif s.startswith("> ") and not quote:
            quote = s[2:].strip()
        elif s.lower().startswith("- **domain:**") and not domain:
            domain = s[len("- **domain:**") :].strip()
    if not quote:
        for line in text.splitlines():
            s = line.strip()
            if s and not s.startswith(("#", "<!--", "-")):
                quote = s[:140]
                break
    return name, title, quote or "Ready inside the active Warden envelope.", domain


PERSONA_WARDEN_LINE = (
    "Every tool call is checked against the warden envelope this run is under, "
    "narrowed by this persona's warden-envelope.json when the folder has one; "
    "a persona can narrow it, never widen it."
)


def check_persona_envelope(env: dict[str, Any]) -> None:
    """Refuse a persona envelope that is not an Envelope: sprig hands the file
    to ``warden check --narrow``, which denies every call of a file it cannot
    read as one."""
    from opendaisugi.models import Envelope

    try:
        Envelope.model_validate(env)
    except Exception as exc:  # noqa: BLE001 — any validation failure refuses it
        first = str(exc).splitlines()[0] if str(exc) else type(exc).__name__
        raise ValueError(f"the warden envelope is not an envelope: {first}") from None


def _envelope_in(pdir: Path) -> dict[str, Any] | None:
    """pdir's warden-envelope.json, None when there is none; an error when it
    is not an envelope."""
    f = pdir / "warden-envelope.json"
    if not f.exists():
        return None
    try:
        env = json.loads(f.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        raise ValueError(f"{f}: the warden envelope is not an envelope") from None
    if not isinstance(env, dict):
        raise ValueError(f"{f}: the warden envelope is not an envelope")
    try:
        check_persona_envelope(env)
    except ValueError as exc:
        raise ValueError(f"{f}: {exc}") from None
    return env


def _write_persona(
    dest: Path, spec: dict[str, Any], soul_md: str, warden_envelope: dict[str, Any] | None = None
) -> Path:
    if warden_envelope is not None:
        check_persona_envelope(warden_envelope)
    # The envelope lives in its own file, the one sprig enforces.
    spec = {k: v for k, v in spec.items() if k != "warden_envelope"}
    dest.mkdir(parents=True, exist_ok=True)
    (dest / "SOUL.md").write_text(soul_md.rstrip() + "\n", encoding="utf-8")
    (dest / "soul.json").write_text(json.dumps(spec, indent=2) + "\n", encoding="utf-8")
    agents_md = (
        f"# AGENTS.md ({spec['name']})\n\n"
        "Load `SOUL.md` as the primary persona identity and `soul.json` for runtime metadata.\n"
        f"- Pando store: `{spec.get('pando_store', 'work')}`\n"
        f"- Willow handle: `{spec.get('willow_handle', '@' + spec['slug'])}`\n"
        f"- Sprig profile: `{spec.get('sprig_profile', 'default')}`\n"
    )
    (dest / "AGENTS.md").write_text(agents_md, encoding="utf-8")
    if warden_envelope is not None:
        (dest / "warden-envelope.json").write_text(
            json.dumps(warden_envelope, indent=2) + "\n", encoding="utf-8"
        )
    return dest


def init_pack(
    pack: str, personas_dir: Path, packs_root: Path = REPO_PACKS_ROOT, force: bool = False
) -> list[str]:
    pack_dir = packs_root / pack
    if not pack_dir.is_dir():
        raise ValueError(f"Unknown starter pack: {pack}")
    personas_dir.mkdir(parents=True, exist_ok=True)
    installed: list[str] = []
    for member_dir in sorted(p for p in pack_dir.iterdir() if p.is_dir()):
        dest = personas_dir / member_dir.name
        if dest.exists() and not force:
            installed.append(member_dir.name)
            continue
        dest.mkdir(parents=True, exist_ok=True)
        for item in member_dir.iterdir():
            if item.is_file():
                shutil.copy2(item, dest / item.name)
        installed.append(member_dir.name)
    return installed


def create_persona(
    slug: str,
    personas_dir: Path,
    *,
    name: str,
    role: str,
    avatar: str = "software-factory/planner",
    pando_store: str = "work",
    willow_handle: str | None = None,
    profile: str = "default",
    quote: str = "Focused, verified, and bounded by the active Warden envelope.",
    warden_envelope: dict[str, Any] | None = None,
) -> Path:
    clean_slug = slug.strip().lower()
    if not VALID_SLUG_RE.match(clean_slug):
        raise ValueError(f"Invalid persona slug: {slug!r}")
    if profile not in ("default", "freehand"):
        raise ValueError(f"Invalid sprig profile: {profile!r}")
    env = warden_envelope
    portrait_ref = (
        f"portraits/packs/{avatar}.webp"
        if "/" in avatar and not avatar.startswith("portraits/")
        else avatar
    )
    portrait_128 = (
        portrait_ref.replace(".webp", "-128.webp")
        if portrait_ref.endswith(".webp")
        else portrait_ref
    )
    spec = {
        "schema_version": 1,
        "spec": "soulspec/v1",
        "id": clean_slug,
        "slug": clean_slug,
        "name": name,
        "title": role,
        "role": role,
        "badge": "CUSTOM",
        "accent": "#3b6ea5",
        "domain": role,
        "quote": quote,
        "command": f"sprig --persona {clean_slug}",
        "portrait": portrait_ref,
        "portrait_128": portrait_128,
        "pando_store": pando_store,
        "willow_handle": willow_handle or f"@{clean_slug}",
        "sprig_profile": profile,
        "priority": 10,
        "tags": ["custom", profile],
        "source_format": "soulspec",
    }
    soul_md = (
        f"# {name} ({role})\n\n"
        f"- **Slug:** `{clean_slug}`\n"
        f"- **Role:** {role}\n"
        f"- **Domain:** {role}\n\n"
        f"## Voice\n\n> {quote}\n\n"
        "## Boundaries\n\n"
        f"- {PERSONA_WARDEN_LINE}\n"
        "- Require explicit human approval before outbound sends or irreversible actions.\n"
    )
    return _write_persona(personas_dir / clean_slug, spec, soul_md, env)


def import_persona(
    src: Path, personas_dir: Path, fmt: str = "auto", slug: str | None = None
) -> tuple[str, Path]:
    resolved_fmt = detect_format(src) if fmt == "auto" else fmt.lower()
    if resolved_fmt not in ("soulspec", "hermes", "muse", "grokbot"):
        raise ValueError(f"Unsupported format: {fmt}")

    warden_env: dict[str, Any] | None = None
    if resolved_fmt == "grokbot":
        target = src
        if src.is_dir():
            cands = [
                p for p in sorted(src.iterdir()) if p.suffix.lower() in (".yaml", ".yml", ".json")
            ]
            if not cands:
                raise ValueError(f"No Grok Bot YAML/JSON found in {src}")
            target = cands[0]
        parsed = yaml.safe_load(target.read_text(encoding="utf-8"))
        if not isinstance(parsed, dict):
            raise ValueError("Grok Bot blueprint must decode to a mapping")
        bot_name = str(parsed.get("bot_name") or parsed.get("name") or "Imported Bot").strip()
        title = str(parsed.get("title") or f"Sovereign local port of {bot_name}").strip()
        desc = str(parsed.get("profile_description") or parsed.get("instructions") or "").strip()
        integrations = [
            str(x).strip() for x in (parsed.get("integrations") or []) if str(x).strip()
        ]
        skills = [
            x.get("name", str(x)) if isinstance(x, dict) else str(x)
            for x in (parsed.get("skills") or [])
        ]
        rules = [str(x).strip() for x in (parsed.get("approval_rules") or []) if str(x).strip()]

        clean_slug = slug or slugify(bot_name)
        allowed = ["pando/view", "pando/zoom", "pando/recall", "pando/date"]
        quarantined: list[str] = []
        for integ in integrations:
            if is_outbound_name(integ):
                quarantined.append(integ)
            else:
                allowed.append(f"{integ.lower().replace(' ', '_')}/read")
        for sk in skills:
            if is_outbound_name(sk):
                quarantined.append(sk)
        if not quarantined:
            quarantined = ["send_email", "submit_foia", "post_comment", "file_records_request"]
        quarantined = sorted(set(quarantined))
        allowed = sorted(set(allowed))

        warden_env = {
            "generated_by": f"daisugi-persona-import:{clean_slug}",
            "task": f"Sovereign openDaisugi port of Grok Bot '{bot_name}': {title}",
            "stakes": "high",
            "summary": f"{bot_name}: local read/draft allowed; outbound sends require approval"[
                :80
            ],
            "permissions": {
                "file_read": [f"**/{clean_slug}/**"],
                "file_write": [f"**/{clean_slug}/drafts/**", f"**/{clean_slug}/state/**"],
                "network": True,
                "network_hosts": [],
                "shell": False,
                "shell_allowlist": [],
                "mcp_allowlist": allowed,
                "max_execution_time_s": 60,
                "max_output_size_mb": 10,
            },
            "invariants": [
                {
                    "type": "no_autonomous_outbound_send",
                    "description": "Every outbound action requires explicit human eyes and one-call Warden approval.",
                    "enforce": True,
                    "expr": {
                        "op": "forall_steps",
                        "pred": {
                            "op": "and",
                            "items": [
                                {"op": "not_equals", "path": "type", "value": q}
                                for q in quarantined
                            ],
                        },
                    },
                }
            ],
        }
        spec = {
            "schema_version": 1,
            "spec": "soulspec/v1",
            "id": clean_slug,
            "slug": clean_slug,
            "name": bot_name,
            "title": title,
            "role": title,
            "badge": "GROKBOT",
            "accent": "#a8382b",
            "domain": desc or title,
            "quote": "Local read and draft allowed; every outbound action waits for human Warden approval.",
            "command": f"sprig --persona {clean_slug}",
            "portrait": "portraits/packs/software-factory/warden-auditor.webp",
            "portrait_128": "portraits/packs/software-factory/warden-auditor-128.webp",
            "pando_store": clean_slug,
            "willow_handle": f"@{clean_slug}",
            "sprig_profile": "default",
            "priority": 20,
            "tags": ["grokbot", "imported", "quarantined-outbound"],
            "source_format": "grokbot",
        }
        soul_md = (
            f"# {bot_name} ({title})\n\n"
            f"- **Slug:** `{clean_slug}`\n"
            f"- **Isolated Pando Store:** `{clean_slug}`\n\n"
            f"## Mission & Instructions\n\n{desc or 'Local sovereign port.'}\n\n"
            "## Hard Warden Approval Boundaries\n\n"
            + "\n".join(
                f"- {r}" for r in (rules or ["Nothing goes out without explicit human approval."])
            )
            + f"\n\nQuarantined outbound actions: {', '.join(f'`{q}`' for q in quarantined)}.\n"
        )
        dest = _write_persona(personas_dir / clean_slug, spec, soul_md, warden_env)
        return clean_slug, dest

    if resolved_fmt == "hermes":
        md_file = (src / "SOUL.md") if src.is_dir() else src
        soul_md = md_file.read_text(encoding="utf-8")
        clean_slug = slug or slugify(
            src.name
            if src.is_dir()
            else (src.parent.name if src.stem.lower() == "soul" else src.stem)
        )
        name, title, quote, domain = _parse_md_summary(clean_slug, soul_md)
        spec = {
            "schema_version": 1,
            "spec": "soulspec/v1",
            "id": clean_slug,
            "slug": clean_slug,
            "name": name,
            "title": title,
            "role": title,
            "badge": "HERMES",
            "accent": "#2d7d9a",
            "domain": domain or "Imported from Hermes SOUL.md",
            "quote": quote,
            "command": f"sprig --persona {clean_slug}",
            "portrait": "portraits/packs/software-factory/planner.webp",
            "portrait_128": "portraits/packs/software-factory/planner-128.webp",
            "pando_store": "work",
            "willow_handle": f"@{clean_slug}",
            "sprig_profile": "default",
            "priority": 25,
            "tags": ["hermes", "imported"],
            "source_format": "hermes",
        }
        dest = _write_persona(personas_dir / clean_slug, spec, soul_md)
        return clean_slug, dest

    # soulspec or muse
    pdir = src if src.is_dir() else src.parent
    spec: dict[str, Any] = {}
    if (pdir / "soul.json").exists():
        spec = json.loads((pdir / "soul.json").read_text(encoding="utf-8"))
    if resolved_fmt == "muse":
        for toml_name in ("persona.toml", "muse.toml"):
            tf = pdir / toml_name
            if tf.exists():
                for line in tf.read_text(encoding="utf-8").splitlines():
                    s = line.strip()
                    if "=" in s and not s.startswith(("#", "[")):
                        k, v = s.split("=", 1)
                        k = k.strip().strip("\"'")
                        v = v.strip().strip("\"'")
                        if k and v and k not in spec:
                            spec[k] = v
    soul_md = ""
    for md_name in ("SOUL.md", "identity.md"):
        mf = pdir / md_name
        if mf.exists():
            soul_md = mf.read_text(encoding="utf-8")
            break
    clean_slug = slug or slugify(str(spec.get("slug") or spec.get("id") or pdir.name))
    md_name, md_title, md_quote, md_domain = _parse_md_summary(clean_slug, soul_md)
    spec.setdefault("schema_version", 1)
    spec.setdefault("spec", "soulspec/v1")
    spec["id"] = clean_slug
    spec["slug"] = clean_slug
    spec.setdefault("name", md_name)
    spec.setdefault("title", md_title)
    spec.setdefault("role", spec["title"])
    spec.setdefault("badge", "MUSE" if resolved_fmt == "muse" else "SOULSPEC")
    spec.setdefault("accent", "#4e8a6e" if resolved_fmt == "muse" else "#3b6ea5")
    spec.setdefault("domain", md_domain or spec["role"])
    spec.setdefault("quote", md_quote)
    spec["command"] = f"sprig --persona {clean_slug}"
    spec.setdefault("pando_store", "work")
    spec.setdefault("willow_handle", f"@{clean_slug}")
    spec.setdefault("sprig_profile", "default")
    spec["source_format"] = resolved_fmt
    if not soul_md:
        soul_md = f"# {spec['name']} ({spec['title']})\n\n> {spec['quote']}\n"
    dest = _write_persona(personas_dir / clean_slug, spec, soul_md, _envelope_in(pdir))
    for fn in ("portrait.webp", "portrait-128.webp", "portrait.png"):
        if (pdir / fn).exists():
            shutil.copy2(pdir / fn, dest / fn)
    return clean_slug, dest


def export_persona(slug: str, personas_dir: Path, fmt: str, out_dir: Path) -> Path:
    pdir = personas_dir / slug
    if not (pdir / "soul.json").exists() and not (pdir / "SOUL.md").exists():
        raise FileNotFoundError(f"Persona {slug!r} not found in {personas_dir}")
    spec = (
        json.loads((pdir / "soul.json").read_text(encoding="utf-8"))
        if (pdir / "soul.json").exists()
        else {"slug": slug, "name": slug, "title": "Persona"}
    )
    soul_md = (
        (pdir / "SOUL.md").read_text(encoding="utf-8")
        if (pdir / "SOUL.md").exists()
        else f"# {spec.get('name', slug)}\n"
    )
    out_dir.mkdir(parents=True, exist_ok=True)

    fmt_low = fmt.lower()
    if fmt_low == "soulspec":
        _write_persona(out_dir, spec, soul_md, _envelope_in(pdir))
        for fn in ("portrait.webp", "portrait-128.webp", "portrait.png"):
            if (pdir / fn).exists():
                shutil.copy2(pdir / fn, out_dir / fn)
    elif fmt_low == "hermes":
        (out_dir / "SOUL.md").write_text(soul_md, encoding="utf-8")
        cfg = {
            "persona": slug,
            "name": spec.get("name", slug),
            "pando_store": spec.get("pando_store", "work"),
            "sprig_profile": spec.get("sprig_profile", "default"),
        }
        (out_dir / "config.yaml").write_text(yaml.safe_dump(cfg, sort_keys=False), encoding="utf-8")
    elif fmt_low == "muse":
        _write_persona(out_dir, spec, soul_md)
        toml_lines = [
            "# Muse / OpenClaw persona metadata",
            f'id = "{slug}"',
            f'name = "{spec.get("name", slug)}"',
            f'title = "{spec.get("title", "Persona")}"',
            f'role = "{spec.get("role", spec.get("title", "Persona"))}"',
            f'domain = "{spec.get("domain", "")}"',
            f'pando_store = "{spec.get("pando_store", "work")}"',
            f'sprig_profile = "{spec.get("sprig_profile", "default")}"',
        ]
        (out_dir / "persona.toml").write_text("\n".join(toml_lines) + "\n", encoding="utf-8")
    elif fmt_low == "grokbot":
        gb = {
            "bot_name": spec.get("name", slug),
            "title": spec.get("title", "Persona"),
            "profile_description": spec.get("domain", spec.get("quote", "")),
            "integrations": ["pando_memory"],
            "skills": [spec.get("role", "analysis")],
            "approval_rules": ["Every outbound action requires explicit human Warden approval."],
        }
        (out_dir / f"{slug}.grokbot.yaml").write_text(
            yaml.safe_dump(gb, sort_keys=False), encoding="utf-8"
        )
        env = _envelope_in(pdir)
        if env is not None:
            (out_dir / "warden-envelope.json").write_text(
                json.dumps(env, indent=2) + "\n", encoding="utf-8"
            )
    else:
        raise ValueError(f"Unsupported export format: {fmt}")
    return out_dir
