#!/usr/bin/env python3
"""
daily_brief_neon.py - 100% Stateless Hermes-Style Gemini 4 Neon Daily Brief Runner.

Gathers deterministic workshop context in a single short-lived process:
  1. Recent Pando summaries (`daisugi pando --store work view`)
  2. Active git commit pulse across public/work repos under --repos-root
  3. Sourcing rules from daily-brief-sources.md

Synthesizes one structured markdown brief. The default is the deterministic
offline synthesizer: nothing leaves the machine. Gemini 4 Neon (REST API or
`agy -p`) runs only when asked for with --backend, and then the prompt holds no
Pando lines and only the repos named in the overlay's cloud_repos list (empty
by default) whose remote is on github.com. It writes <out-dir>/<YYYY-MM-DD>.md atomically, and optionally pipes the brief into
brief_to_podcast.py when local TTS is available.

Optional personal watchlist/path overrides are loaded at runtime from
~/.opendaisugi/overlay/daily-brief-watchlist.json and
~/.opendaisugi/overlay/daily-brief-sources.md.

Exits cleanly with 0 lingering RAM.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

DEFAULT_OVERLAY_DIR = (
    Path(os.environ.get("OPENDAISUGI_HOME", str(Path.home() / ".opendaisugi"))) / "overlay"
)
DEFAULT_WATCHLIST_FILE = DEFAULT_OVERLAY_DIR / "daily-brief-watchlist.json"
DEFAULT_REPOS_ROOT = Path.home() / "code"
DEFAULT_SOURCES_FILE = DEFAULT_OVERLAY_DIR / "daily-brief-sources.md"
DEFAULT_OUT_DIR = Path.home() / ".local" / "share" / "opendaisugi" / "briefs" / "daily"
DEFAULT_PODCAST_SCRIPT = DEFAULT_OVERLAY_DIR / "brief_to_podcast.py"
DEFAULT_TTS_PYTHON = Path(os.environ.get("DAISUGI_TTS_PYTHON", sys.executable))
DEFAULT_MODEL = os.environ.get("DAISUGI_BRIEF_MODEL", "gemini-4-neon")

# Generic default exclusions; private repo names belong in ~/.opendaisugi/overlay/daily-brief-watchlist.json.
EXCLUDED_REPO_NAMES = {
    "private-notes",
    "security-notes",
    "household-notes",
    "example-secrets",
}

EXCLUDED_REPO_SUFFIXES = ("-worktrees",)


def load_overlay_watchlist(path: Path = DEFAULT_WATCHLIST_FILE) -> dict[str, Any]:
    """Load optional local overlay overrides without embedding personal paths in public code."""
    if not path.is_file():
        return {}
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else {}
    except (OSError, json.JSONDecodeError):
        return {}


def _expand_path(raw: str | None, fallback: Path) -> Path:
    if not raw or not str(raw).strip():
        return fallback
    return Path(str(raw).strip()).expanduser()


def sanitize_brief_prose(text: str) -> str:
    """Enforce house prose rules: zero Unicode em-dashes, zero banned words, no local paths."""
    s = text.replace("\u2014", " - ").replace("\u2013", "-").replace("&mdash;", " - ")
    s = re.sub(r"\bquietly\b", "silently", s, flags=re.IGNORECASE)
    s = re.sub(r"\bquiet\b", "calm", s, flags=re.IGNORECASE)
    s = re.sub(r"\bseams?\b", "boundaries", s, flags=re.IGNORECASE)
    s = re.sub(r"/home/[A-Za-z0-9._-]+/[^\s\)\]`\"']+", "[local-source]", s)
    return s.strip() + "\n"


def gather_pando_summaries(store: str = "work", max_lines: int = 24) -> list[str]:
    """Read recent Pando summary lines without retaining any daemon state."""
    daisugi = shutil.which("daisugi")
    if not daisugi:
        return []
    try:
        proc = subprocess.run(
            [daisugi, "pando", "--store", store, "view"],
            capture_output=True,
            text=True,
            timeout=10,
            check=False,
        )
    except (OSError, subprocess.SubprocessError):
        return []
    if proc.returncode != 0:
        return []
    lines = []
    for raw in proc.stdout.splitlines():
        clean = raw.strip()
        if not clean:
            continue
        lines.append(clean)
    return lines[-max_lines:]


_GITHUB_REMOTE = re.compile(
    r"^\S+\s+(https://github\.com/|ssh://git@github\.com/|git@github\.com:)\S+\s+\(fetch\)$"
)


def _has_github_remote(remote_v: str) -> bool:
    """True if `git remote -v` output names a github.com fetch URL."""
    return any(_GITHUB_REMOTE.match(line.strip()) for line in remote_v.splitlines())


def gather_git_pulse(
    repos_root: Path,
    since_hours: int = 120,
    max_repos: int = 12,
    max_commits_per_repo: int = 5,
    extra_excluded: set[str] | None = None,
    extra_suffixes: tuple[str, ...] = (),
    cloud_repos: set[str] | None = None,
) -> list[dict[str, Any]]:
    """Scan active git repositories under repos_root for recent commits.

    cloud_repos is set when the prompt leaves the machine. Then a repo is read
    only if the operator named it there AND one of its remotes is on
    github.com. Having a remote is not enough: a private repo can have a
    local rescue-bundle remote.
    """
    if not repos_root.exists() or not repos_root.is_dir():
        return []
    excluded_names = set(EXCLUDED_REPO_NAMES) | set(extra_excluded or ())
    excluded_sufs = tuple(EXCLUDED_REPO_SUFFIXES) + tuple(extra_suffixes)
    since_arg = f"--since={since_hours} hours ago"
    pulse: list[dict[str, Any]] = []
    for entry in sorted(repos_root.iterdir(), key=lambda p: p.name.lower()):
        name = entry.name
        if name.startswith(".") or name in excluded_names:
            continue
        if any(name.endswith(suf) for suf in excluded_sufs):
            continue
        if not entry.is_dir() or not (entry / ".git").exists():
            continue
        try:
            if cloud_repos is not None:
                if name not in cloud_repos:
                    continue
                remote_proc = subprocess.run(
                    ["git", "-C", str(entry), "remote", "-v"],
                    capture_output=True,
                    text=True,
                    timeout=4,
                    check=False,
                )
                if remote_proc.returncode != 0 or not _has_github_remote(remote_proc.stdout):
                    continue
            branch_proc = subprocess.run(
                ["git", "-C", str(entry), "rev-parse", "--abbrev-ref", "HEAD"],
                capture_output=True,
                text=True,
                timeout=4,
                check=False,
            )
            branch = branch_proc.stdout.strip() or "main"
            log_proc = subprocess.run(
                [
                    "git",
                    "-C",
                    str(entry),
                    "log",
                    since_arg,
                    f"-n{max_commits_per_repo}",
                    "--format=%h|%cs|%s",
                ],
                capture_output=True,
                text=True,
                timeout=4,
                check=False,
            )
            if log_proc.returncode != 0:
                continue
            commits = []
            for line in log_proc.stdout.splitlines():
                parts = line.split("|", 2)
                if len(parts) == 3:
                    commits.append(
                        {
                            "hash": parts[0].strip(),
                            "date": parts[1].strip(),
                            "subject": parts[2].strip(),
                        }
                    )
            if commits:
                pulse.append(
                    {
                        "repo": name,
                        "branch": branch,
                        "commits": commits,
                        "latest_date": commits[0]["date"],
                    }
                )
        except (OSError, subprocess.SubprocessError):
            continue
    pulse.sort(key=lambda r: (r["latest_date"], len(r["commits"]), r["repo"]), reverse=True)
    return pulse[:max_repos]


def read_sources_rules(sources_file: Path) -> dict[str, Any]:
    """Extract sourcing checklist and named source links from daily-brief-sources.md."""
    if not sources_file.exists():
        return {"present": False, "rules": [], "urls": [], "raw": ""}
    raw = sources_file.read_text(encoding="utf-8", errors="replace")
    rules: list[str] = []
    urls: list[str] = []
    in_rules = False
    for line in raw.splitlines():
        stripped = line.strip()
        if stripped.startswith("## "):
            in_rules = stripped.lower().startswith("## the rules")
            continue
        if in_rules and re.match(r"^\d+\.\s+", stripped):
            rules.append(re.sub(r"^\d+\.\s+", "", stripped))
        for m in re.findall(r"https?://[^\s\)\]|,]+", stripped):
            clean_url = m.rstrip(".")
            if clean_url not in urls:
                urls.append(clean_url)
    return {"present": True, "rules": rules[:8], "urls": urls[:16], "raw": raw[:3500]}


def build_prompt(
    date_str: str, pando_lines: list[str], git_pulse: list[dict[str, Any]], sources: dict[str, Any]
) -> str:
    """Assemble one concise stateless prompt for Gemini 4 Neon."""
    pando_block = (
        "\n".join(f"- {ln}" for ln in pando_lines)
        if pando_lines
        else "- (no recent Pando summaries)"
    )
    git_lines: list[str] = []
    for item in git_pulse:
        git_lines.append(f"### {item['repo']} ({item['branch']})")
        for c in item["commits"]:
            git_lines.append(f"- `{c['hash']}` ({c['date']}): {c['subject']}")
    git_block = "\n".join(git_lines) if git_lines else "- (no commits inside lookback window)"
    rules_block = (
        "\n".join(f"- {r}" for r in sources.get("rules", [])) or "- Keep links primary and public."
    )

    return (
        f"You are the stateless Hermes-style Daily Brief editor for {date_str}.\n"
        "Write a crisp, high-signal morning brief in Markdown.\n"
        "Strict rules:\n"
        "- Zero Unicode em-dashes (U+2014). Use colons, parentheses, or hyphens.\n"
        "- Never include local filesystem paths, hostnames, secrets, or personal family/finance details.\n"
        "- Preserve exact commit hashes and factual status from the supplied context.\n"
        "- Include four sections: Executive Signal, Active Repository Pulse, Pando Memory Digest, and Sourcing & Watchlist Check.\n\n"
        f"Sourcing Rules:\n{rules_block}\n\n"
        f"Pando Recent Summaries:\n{pando_block}\n\n"
        f"Active Git Commit Pulse:\n{git_block}\n"
    )


def call_gemini_rest(prompt: str, model: str, api_key: str, timeout_s: int = 45) -> str:
    """Invoke Gemini REST generateContent in one stateless HTTPS request."""
    # The key goes in a header: a URL ends up in proxy and error logs.
    url = f"https://generativelanguage.googleapis.com/v1beta/models/{model}:generateContent"
    payload = json.dumps(
        {
            "contents": [{"role": "user", "parts": [{"text": prompt}]}],
            "generationConfig": {"temperature": 0.2, "maxOutputTokens": 2048},
        }
    ).encode("utf-8")
    req = urllib.request.Request(
        url,
        data=payload,
        headers={"Content-Type": "application/json; charset=utf-8", "x-goog-api-key": api_key},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=timeout_s) as resp:
        data = json.loads(resp.read().decode("utf-8"))
    candidates = data.get("candidates") or []
    if not candidates:
        raise RuntimeError("Gemini API returned no candidates")
    parts = ((candidates[0].get("content") or {}).get("parts")) or []
    text = "\n".join(str(p.get("text", "")) for p in parts if p.get("text")).strip()
    if not text:
        raise RuntimeError("Gemini API returned empty text")
    return text


# agy is switched off in a brief, as the binary's pando.AgyHeld: no recorded
# turn proves that agy denies its outward tools. It goes when one does.
AGY_HELD = True
AGY_HELD_REASON = "agy is switched off: no recorded turn proves that agy denies its outward tools"


def call_agy_oneshot(prompt: str, model: str, timeout_s: int = 60) -> str:
    """Invoke agy in single-shot print mode with slash commands disabled."""
    if AGY_HELD:
        raise RuntimeError(AGY_HELD_REASON)
    agy = shutil.which("agy")
    if not agy:
        raise RuntimeError("agy binary not found on PATH")
    cmd = [agy, "-p", "--disable-slash-commands", "--output-format", "text"]
    if model:
        cmd.extend(["--model", model])
    proc = subprocess.run(
        cmd,
        input=prompt,
        capture_output=True,
        text=True,
        timeout=timeout_s,
        check=False,
    )
    if proc.returncode != 0 or not proc.stdout.strip():
        raise RuntimeError(f"agy failed (rc={proc.returncode}): {proc.stderr.strip()[:200]}")
    return proc.stdout.strip()


def synthesize_offline(
    date_str: str,
    pando_lines: list[str],
    git_pulse: list[dict[str, Any]],
    sources: dict[str, Any],
    model_label: str,
) -> str:
    """Deterministic offline brief synthesizer for tests, air-gapped runs, and zero-API verification."""
    total_commits = sum(len(r["commits"]) for r in git_pulse)
    active_names = (
        ", ".join(r["repo"] for r in git_pulse[:6]) if git_pulse else "no active commits in window"
    )

    out: list[str] = [
        f"# Workshop Daily Brief: {date_str}",
        "",
        f"> Mode: Stateless Hermes-style Neon runner (`{model_label}` · 0 lingering RAM)",
        "",
        "## Executive Signal",
        "",
        f"- **Repository activity:** {len(git_pulse)} active repositories logged {total_commits} recent commits ({active_names}).",
        f"- **Pando memory ledger:** {len(pando_lines)} recent summary entries gathered from the work store.",
        f"- **Sourcing policy:** {'loaded (' + str(len(sources.get('rules', []))) + ' rules, ' + str(len(sources.get('urls', []))) + ' reference feeds)' if sources.get('present') else 'watch-list file missing'}.",
        "",
        "## Active Repository Pulse",
        "",
    ]

    if not git_pulse:
        out.append("- No new commits detected inside the current lookback window.")
    else:
        for repo in git_pulse:
            out.append(f"### {repo['repo']} (`{repo['branch']}`)")
            for c in repo["commits"]:
                out.append(f"- `{c['hash']}` ({c['date']}): {c['subject']}")
            out.append("")

    out.append("## Pando Memory Digest")
    out.append("")
    if not pando_lines:
        out.append("- No recent Pando summaries were returned for the active store.")
    else:
        for ln in pando_lines[-12:]:
            out.append(f"- {ln}")

    out.extend(
        [
            "",
            "## Sourcing & Watchlist Check",
            "",
        ]
    )
    if sources.get("present"):
        for r in sources.get("rules", [])[:6]:
            out.append(f"- {r}")
        if sources.get("urls"):
            out.append("")
            out.append("Primary feeds tracked by the brief policy:")
            for u in sources["urls"][:8]:
                out.append(f"- {u}")
    else:
        out.append("- Watch-list file missing; skipped external feed verification.")

    out.extend(
        [
            "",
            "## Next Actions",
            "",
            "- Review open branches in top active repositories before merging.",
            "- Confirm daily audio synthesis via `brief_to_podcast.py` when Kokoro TTS is ready.",
            "",
        ]
    )
    return "\n".join(out)


def run_podcast_pipeline(
    brief_path: Path,
    podcast_script: Path,
    kokoro_python: Path,
    script_only: bool = False,
) -> tuple[bool, str]:
    """Optionally pipe the generated markdown brief to brief_to_podcast.py."""
    if not podcast_script.exists():
        return False, "podcast generator missing; skipped audio synthesis"
    cmd = [sys.executable, str(podcast_script), str(brief_path)]
    if script_only or not kokoro_python.exists():
        cmd.append("--script-only")
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=180, check=False)
    except (OSError, subprocess.SubprocessError) as exc:
        return False, f"podcast step error: {exc}"
    if proc.returncode != 0:
        return False, f"podcast step failed (rc={proc.returncode}): {proc.stderr.strip()[:200]}"
    return True, "podcast script generated" if (
        script_only or not kokoro_python.exists()
    ) else "podcast MP3 generated"


def atomic_write_text(dest: Path, content: str) -> None:
    dest.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".brief-", suffix=".tmp", dir=str(dest.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            fh.write(content)
        os.replace(tmp_name, dest)
    except Exception:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    ov = load_overlay_watchlist()
    p = argparse.ArgumentParser(
        prog="daisugi-daily-brief",
        description="Stateless Hermes-style Gemini 4 Neon Daily Brief generator.",
    )
    p.add_argument(
        "--date",
        default=dt.date.today().isoformat(),
        help="Target date YYYY-MM-DD (default: today)",
    )
    p.add_argument("--store", default="work", help="Pando store name (default: work)")
    p.add_argument(
        "--repos-root",
        type=Path,
        default=_expand_path(ov.get("repos_root"), DEFAULT_REPOS_ROOT),
        help="Root folder containing git repos",
    )
    p.add_argument(
        "--since-hours",
        type=int,
        default=168,
        help="Git commit pulse lookback in hours (default: 168)",
    )
    p.add_argument(
        "--sources-file",
        type=Path,
        default=_expand_path(ov.get("sources_file"), DEFAULT_SOURCES_FILE),
        help="Path to daily-brief-sources.md",
    )
    p.add_argument(
        "--out-dir",
        type=Path,
        default=_expand_path(ov.get("out_dir"), DEFAULT_OUT_DIR),
        help="Output folder for daily markdown briefs",
    )
    p.add_argument(
        "--model", default=DEFAULT_MODEL, help="Gemini model name (default: gemini-4-neon)"
    )
    p.add_argument(
        "--backend",
        choices=("offline", "gemini-api", "agy"),
        default="offline",
        help=(
            "Synthesis backend (default: offline, nothing leaves the machine). "
            "agy is switched off for now. gemini-api and agy send the prompt to Google: only the overlay's cloud_repos on github.com, no Pando lines."
        ),
    )
    p.add_argument(
        "--podcast", action="store_true", help="Pipe generated brief to brief_to_podcast.py"
    )
    p.add_argument(
        "--podcast-script-only",
        action="store_true",
        help="Generate podcast script without TTS audio",
    )
    p.add_argument(
        "--podcast-script",
        type=Path,
        default=_expand_path(ov.get("podcast_script"), DEFAULT_PODCAST_SCRIPT),
        help="Path to brief_to_podcast.py",
    )
    p.add_argument(
        "--tts-python",
        type=Path,
        default=_expand_path(ov.get("kokoro_python"), DEFAULT_TTS_PYTHON),
        help="Optional local TTS Python interpreter",
    )
    p.add_argument("--json", action="store_true", help="Emit JSON status summary on stdout")
    return p.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    if not re.fullmatch(r"\d{4}-\d{2}-\d{2}", args.date):
        print(f"error: --date must be YYYY-MM-DD, got {args.date!r}", file=sys.stderr)
        return 2

    if args.backend == "agy" and AGY_HELD:
        print(f"error: --backend agy: {AGY_HELD_REASON}", file=sys.stderr)
        return 1

    ov = load_overlay_watchlist()
    extra_excluded = {str(x) for x in (ov.get("excluded_repos") or []) if str(x).strip()}
    extra_suffixes = tuple(str(x) for x in (ov.get("excluded_suffixes") or []) if str(x).strip())

    # A cloud backend gets no Pando lines, and only the repos the operator
    # named in cloud_repos (none by default) whose remote is on github.com.
    cloud = args.backend in ("gemini-api", "agy")
    cloud_repos = (
        {str(x) for x in (ov.get("cloud_repos") or []) if str(x).strip()} if cloud else None
    )
    pando_lines = [] if cloud else gather_pando_summaries(store=args.store)
    git_pulse = gather_git_pulse(
        repos_root=args.repos_root,
        since_hours=args.since_hours,
        extra_excluded=extra_excluded,
        extra_suffixes=extra_suffixes,
        cloud_repos=cloud_repos,
    )
    sources = read_sources_rules(args.sources_file)
    prompt = build_prompt(args.date, pando_lines, git_pulse, sources)

    used_backend = "offline-fallback"
    raw_brief = ""
    api_key = os.environ.get("GEMINI_API_KEY", "").strip()

    if args.backend == "gemini-api":
        if not api_key:
            print("error: --backend gemini-api requires GEMINI_API_KEY", file=sys.stderr)
            return 1
        raw_brief = call_gemini_rest(prompt, args.model, api_key)
        used_backend = f"gemini-api:{args.model}"
    elif args.backend == "agy":
        raw_brief = call_agy_oneshot(prompt, args.model)
        used_backend = f"agy:{args.model}"
    else:
        raw_brief = synthesize_offline(
            args.date, pando_lines, git_pulse, sources, "offline-deterministic"
        )
        used_backend = "offline-deterministic"

    final_md = sanitize_brief_prose(raw_brief)
    out_path = args.out_dir / f"{args.date}.md"
    atomic_write_text(out_path, final_md)

    podcast_ok = False
    podcast_note = "skipped"
    if args.podcast or args.podcast_script_only:
        podcast_ok, podcast_note = run_podcast_pipeline(
            out_path,
            args.podcast_script,
            args.tts_python,
            script_only=args.podcast_script_only,
        )

    result = {
        "ok": True,
        "date": args.date,
        "output": str(out_path),
        "backend": used_backend,
        "repos_active": len(git_pulse),
        "pando_lines": len(pando_lines),
        "sources_loaded": bool(sources.get("present")),
        "podcast_ok": podcast_ok,
        "podcast_note": podcast_note,
    }
    if args.json:
        print(json.dumps(result))
    else:
        print(
            f"wrote {out_path} ({used_backend}, {len(git_pulse)} active repos, {len(pando_lines)} pando lines, podcast: {podcast_note})"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
