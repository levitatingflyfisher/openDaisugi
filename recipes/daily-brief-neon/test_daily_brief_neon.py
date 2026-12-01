#!/usr/bin/env python3
"""Unit tests for the stateless Gemini 4 Neon Daily Brief runner."""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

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
            subprocess.run(["git", "-C", str(repo), "config", "user.email", "test@example.com"], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.name", "Test"], check=True)
            (repo / "README.md").write_text("hello\n", encoding="utf-8")
            subprocess.run(["git", "-C", str(repo), "add", "README.md"], check=True)
            subprocess.run(["git", "-C", str(repo), "commit", "-q", "-m", "initial commit"], check=True)

            sources = root / "sources.md"
            sources.write_text(
                "# Daily brief\n\n## The rules\n1. **Every item has a link.** https://example.org/spec\n",
                encoding="utf-8",
            )
            out_dir = root / "daily"

            rc = dbn.main(
                [
                    "--date",
                    "2026-12-07",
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
            brief = out_dir / "2026-12-07.md"
            self.assertTrue(brief.exists())
            text = brief.read_text(encoding="utf-8")
            self.assertIn("# Workshop Daily Brief: 2026-12-07", text)
            self.assertIn("sample-repo", text)
            self.assertIn("initial commit", text)
            self.assertNotIn("\u2014", text)

    def test_invalid_date_returns_usage_code(self) -> None:
        rc = dbn.main(["--date", "not-a-date", "--backend", "offline"])
        self.assertEqual(rc, 2)


if __name__ == "__main__":
    unittest.main()
