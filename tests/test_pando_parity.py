"""Parity tests for stdlib-only opendaisugi.pando reader, writer, verifier, and flock."""

from __future__ import annotations

import datetime
import os
import subprocess
import sys

import pytest

from opendaisugi.pando import (
    MODE_CHAT,
    MODE_CORPUS,
    PandoLockError,
    PandoStore,
    PandoWriter,
    StoreLock,
    reply_line,
    set_store_mode,
    store_dir,
    store_mode,
    verify_store,
)

_T0 = datetime.datetime(2026, 11, 23, 12, 0, 0, tzinfo=datetime.timezone.utc)


def test_pando_store_stays_read_only_and_writer_round_trips(tmp_path):
    assert not hasattr(PandoStore, "append")
    d = store_dir(tmp_path, "work")

    with PandoWriter(d, mode=MODE_CHAT, now=lambda: _T0, fsync=False) as w:
        m0 = w.append("user", "the sqlite index lives in router.db")
        m1 = w.append(
            "steward",
            "Checked schema.\n<pando-line>Verified sqlite index in router.db</pando-line>",
        )
        assert m0.i == 0
        assert m1.i == 1
        assert m1.line == "Verified sqlite index in router.db"
        assert w.pending == 0

    s = PandoStore.open(d)
    assert s.mode == MODE_CHAT
    assert s.count == 2
    assert s.pending == 0
    assert s.not_in_view == 0
    assert s.zoom(0, 1) == "the sqlite index lives in router.db"
    assert s.date(0) == "2026-11-23T12:00:00Z"
    hits = s.recall("sqlite index", 2)
    assert hits and hits[0].id in ("0+1", "1+1")
    rep = s.verify()
    assert rep.ok is True
    assert rep.message_count == 2
    assert rep.view_count == 2
    assert rep.mode == MODE_CHAT


def test_pando_corpus_mode_blocks_harness_writes(tmp_path):
    d = store_dir(tmp_path, "books")
    set_store_mode(d, MODE_CORPUS)
    assert store_mode(d) == MODE_CORPUS

    with PandoWriter(d, now=lambda: _T0, fsync=False) as w:
        assert w.mode == MODE_CORPUS
        # Direct corpus ingestion works
        w.append("note", "Chapter 1: Sovereignty of the household.")
        # Harness writes are refused fail-closed in corpus mode
        with pytest.raises(PermissionError, match="corpus"):
            w.append("user", "chat turn", harness=True)

    s = PandoStore.open(d)
    assert s.mode == MODE_CORPUS
    assert s.count == 1
    assert s.verify().ok is True


def test_pando_self_summary_line_avoids_pending_node(tmp_path):
    d = store_dir(tmp_path, "work")
    long_body = "x" * 700
    with PandoWriter(d, node_bytes=512, now=lambda: _T0, fsync=False) as w:
        # Without <pando-line>, a >512 byte message leaves a pending level-0 node
        w.append("user", long_body)
        assert w.pending == 1
        assert w.pending_ids() == [(0, 0)]

        # With <pando-line>, the self-summary fits in 512 bytes and settles level-0 immediately
        w.append("steward", long_body + "\n<pando-line>Short self summary</pando-line>")
        assert (0, 1) not in w.pending_ids()
        assert (1, 0) in w.pending_ids()

        # Manually commit the two pending nodes
        w.write_node(0, 0, "Compressed user message")
        w.write_node(1, 0, "Merged pair 0+2")
        assert w.pending == 0

    s = PandoStore.open(d)
    assert s.pending == 0
    assert s.not_in_view == 0
    assert s.verify().ok is True
    assert (
        reply_line("body\n<pando-line>first</pando-line>\n<pando-line>last</pando-line>") == "last"
    )


def test_pando_act_idempotency(tmp_path):
    d = store_dir(tmp_path, "work")
    with PandoWriter(d, now=lambda: _T0, fsync=False) as w:
        m1 = w.append("user", "once", act="act-42")
        m2 = w.append("user", "once", act="act-42")
        assert m1.i == m2.i == 0
        assert w.count == 1


def test_pando_flock_cross_process_contention(tmp_path):
    d = store_dir(tmp_path, "work")
    d.mkdir(parents=True)
    lock_file = d / "lock"

    # Hold flock in a child Python process and verify PandoWriter / StoreLock raises PandoLockError.
    holder = subprocess.Popen(
        [
            sys.executable,
            "-c",
            (
                "import fcntl, sys\n"
                "f = open(sys.argv[1], 'a+')\n"
                "fcntl.flock(f.fileno(), fcntl.LOCK_EX)\n"
                "print('LOCKED', flush=True)\n"
                "sys.stdin.readline()\n"
            ),
            str(lock_file),
        ],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        text=True,
    )
    try:
        assert holder.stdout is not None
        assert holder.stdout.readline().strip() == "LOCKED"
        with pytest.raises(PandoLockError):
            StoreLock(d, blocking=False).acquire()
        with pytest.raises(PandoLockError):
            PandoWriter(d, blocking_lock=False)
    finally:
        if holder.stdin is not None:
            holder.stdin.write("release\n")
            holder.stdin.flush()
        holder.wait(timeout=5)

    # Once released, writer acquires cleanly.
    with PandoWriter(d, now=lambda: _T0, fsync=False) as w:
        w.append("user", "after unlock")
        assert w.count == 1


def test_pando_symlink_and_malformed_jsonl_hardening(tmp_path):
    d = store_dir(tmp_path, "work")
    (d / "main").mkdir(parents=True)
    (d / "tree").mkdir(parents=True)
    # Malformed lines & lone surrogates in tree/ and main/ must not crash PandoStore.open
    (d / "main" / "2026-11-23.jsonl").write_text(
        'null\n{"no_id":1}\n{"i":0,"kind":"user","text":"ok","size":2,"date":"2026-11-23T12:00:00Z"}\n',
        encoding="utf-8",
    )
    (d / "tree" / "2026-11-23.jsonl").write_bytes(
        b'null\n{"l":0,"i":0,"text":"\\ud800","size":1}\n{"l":0,"i":0,"text":"ok","size":2}\n'
    )
    s = PandoStore.open(d)
    assert s.count == 1
    assert s.pending == 0

    # Verifier reports the malformed lines & lone surrogates clearly
    rep = verify_store(d)
    assert rep.ok is False
    assert any("lone surrogate" in iss.message for iss in rep.issues)

    # Symlink at store.json or branches must be refused (bug fixed for Go parity)
    secret = tmp_path / "other.json"
    secret.write_text('{"mode":"corpus"}\n', encoding="utf-8")
    os.symlink(secret, d / "store.json")
    with pytest.raises(ValueError, match="symbolic link"):
        PandoStore.open(d)


def test_pando_zoom_cleans_legacy_ansi_and_bidi_o42(tmp_path):
    """Regression for O42 parity bug caught by pando_compare (hook-o42-review)."""
    d = store_dir(tmp_path, "work")
    (d / "main").mkdir(parents=True)
    (d / "main" / "2026-03-01.jsonl").write_text(
        '{"i":0,"kind":"user","text":"a\\u001b[2J\\u202eb\\n42+1|x","size":16,"date":"2026-03-01T10:00:00Z"}\n',
        encoding="utf-8",
    )
    s = PandoStore.open(d)
    assert s.zoom(0, 1) == "a[2Jb\n42+1|x"
