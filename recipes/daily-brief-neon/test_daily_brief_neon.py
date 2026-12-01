#!/usr/bin/env python3
"""Unit tests for the stateless Gemini 4 Neon Daily Brief runner."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import daily_brief_neon as dbn


class DailyBriefNeonTests(unittest.TestCase):
    def test_sanitize_prose_removes_em_dash_and_paths(self) -> None:
        raw = "Status \u2014 quietly updated seam in /home/alice/secret/file.md"
        clean = dbn.sanitize_brief_prose(raw)
        self.assertNotIn("\u2014", clean)
        self.assertNotIn("quiet", clean.lower())
        self.assertNotIn("seam", clean.lower())
        self.assertNotIn("/home/alice", clean)

    def test_offline_run_generates_valid_daily_brief(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = root / "sample-repo"
            repo.mkdir()
            subprocess.run(["git", "-C", str(repo), "init", "-q"], check=True)
            subprocess.run(
                ["git", "-C", str(repo), "config", "user.email", "test@example.com"], check=True
            )
            subprocess.run(["git", "-C", str(repo), "config", "user.name", "Test"], check=True)
            (repo / "README.md").write_text("hello\n", encoding="utf-8")
            subprocess.run(["git", "-C", str(repo), "add", "README.md"], check=True)
            subprocess.run(
                ["git", "-C", str(repo), "commit", "-q", "-m", "initial commit"], check=True
            )

            sources = root / "sources.md"
            sources.write_text(
                "# Daily brief\n\n## The rules\n1. **Every item has a link.** https://example.org/spec\n",
                encoding="utf-8",
            )
            out_dir = root / "daily"

            with mock.patch.object(dbn, "gather_pando_summaries", return_value=[]):
                rc = dbn.main(
                    [
                        "--date",
                        "2026-12-01",
                        "--repos-root",
                        str(root),
                        "--sources-file",
                        str(sources),
                        "--out-dir",
                        str(out_dir),
                        "--backend",
                        "offline",
                        "--json",
                    ]
                )
            self.assertEqual(rc, 0)
            brief = out_dir / "2026-12-01.md"
            self.assertTrue(brief.exists())
            text = brief.read_text(encoding="utf-8")
            self.assertIn("# Workshop Daily Brief: 2026-12-01", text)
            self.assertIn("sample-repo", text)
            self.assertIn("initial commit", text)
            self.assertNotIn("\u2014", text)

    def test_invalid_date_returns_usage_code(self) -> None:
        rc = dbn.main(["--date", "not-a-date", "--backend", "offline"])
        self.assertEqual(rc, 2)

    def _repo(self, root: Path, name: str, remote: str | None) -> None:
        repo = root / name
        repo.mkdir()
        run = lambda *a: subprocess.run(["git", "-C", str(repo), *a], check=True)
        run("init", "-q")
        run("config", "user.email", "test@example.com")
        run("config", "user.name", "Test")
        (repo / "README.md").write_text("hello\n", encoding="utf-8")
        run("add", "README.md")
        run("commit", "-q", "-m", f"work in {name}")
        if remote:
            run("remote", "add", "origin", remote)

    def test_default_backend_is_offline(self) -> None:
        self.assertEqual(dbn.parse_args([]).backend, "offline")
        with self.assertRaises(SystemExit):
            dbn.parse_args(["--backend", "auto"])

    def test_a_key_in_the_environment_sends_nothing_by_default(self) -> None:
        with (
            tempfile.TemporaryDirectory() as tmp,
            mock.patch.dict(os.environ, {"GEMINI_API_KEY": "k"}),
            mock.patch.object(dbn, "call_gemini_rest") as cloud,
            mock.patch.object(dbn, "call_agy_oneshot") as agy,
            mock.patch.object(dbn, "gather_pando_summaries", return_value=[]),
        ):
            rc = dbn.main(["--date", "2026-12-01", "--repos-root", tmp, "--out-dir", tmp])
        self.assertEqual(rc, 0)
        cloud.assert_not_called()
        agy.assert_not_called()

    def test_the_key_goes_in_a_header_not_the_url(self) -> None:
        seen = {}

        class Resp:
            def __enter__(self):
                return self

            def __exit__(self, *a):
                return False

            def read(self):
                return json.dumps(
                    {"candidates": [{"content": {"parts": [{"text": "ok"}]}}]}
                ).encode()

        def fake_urlopen(req, timeout=0):
            seen["url"] = req.full_url
            seen["key"] = req.get_header("X-goog-api-key")
            return Resp()

        with mock.patch.object(dbn.urllib.request, "urlopen", fake_urlopen):
            self.assertEqual(dbn.call_gemini_rest("p", "m", "sekrit"), "ok")
        self.assertNotIn("sekrit", seen["url"])
        self.assertNotIn("key=", seen["url"])
        self.assertEqual(seen["key"], "sekrit")

    def test_a_cloud_prompt_has_only_named_github_repos_and_no_pando(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            self._repo(root, "notes-private", None)
            self._repo(root, "family-rescued", str(root / "rescue.bundle"))
            self._repo(root, "named-elsewhere", "https://example.org/x.git")
            self._repo(root, "tool-public", "https://github.com/example/tool.git")
            self._repo(root, "tool-unnamed", "git@github.com:example/other.git")
            sent = {}
            overlay = {
                "cloud_repos": [
                    "notes-private",
                    "family-rescued",
                    "named-elsewhere",
                    "tool-public",
                ]
            }

            def fake_cloud(prompt, model, key, timeout_s=45):
                sent["prompt"] = prompt
                return "brief"

            with (
                mock.patch.dict(os.environ, {"GEMINI_API_KEY": "k"}),
                mock.patch.object(dbn, "call_gemini_rest", fake_cloud),
                mock.patch.object(
                    dbn, "gather_pando_summaries", return_value=["PANDO-PRIVATE-LINE"]
                ),
                mock.patch.object(dbn, "load_overlay_watchlist", return_value=overlay),
            ):
                rc = dbn.main(
                    [
                        "--date",
                        "2026-12-01",
                        "--repos-root",
                        tmp,
                        "--out-dir",
                        tmp,
                        "--backend",
                        "gemini-api",
                    ]
                )
            self.assertEqual(rc, 0)
            self.assertIn("tool-public", sent["prompt"])
            for private in ("notes-private", "family-rescued", "named-elsewhere", "tool-unnamed"):
                self.assertNotIn(private, sent["prompt"])
            self.assertNotIn("PANDO-PRIVATE-LINE", sent["prompt"])

    def test_a_cloud_prompt_reads_no_repo_by_default(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            self._repo(root, "tool-public", "https://github.com/example/tool.git")
            pulse = dbn.gather_git_pulse(root, cloud_repos=set())
            self.assertEqual(pulse, [])

    def test_the_offline_brief_still_reads_every_repo(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            self._repo(root, "notes-private", None)
            pulse = dbn.gather_git_pulse(root)
            self.assertEqual([r["repo"] for r in pulse], ["notes-private"])


if __name__ == "__main__":
    unittest.main()
