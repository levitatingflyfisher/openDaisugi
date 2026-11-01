"""Pando R2, the conversation memory: stdlib-only reader, writer, and verifier.

A store is a directory ``<data home>/pando/<store>`` holding:
- ``main/YYYY-MM-DD.jsonl`` (verbatim log),
- ``tree/YYYY-MM-DD.jsonl`` (binary summary tree),
- ``view.json`` (saved view),
- ``store.json`` (optional ``mode: chat | corpus``),
- ``lock`` (exclusive POSIX ``flock`` shared with Go and Rust).

:class:`PandoStore` remains strictly read-only (ADR-0023, PD-R-10).
:class:`PandoWriter` provides flock-synchronized writes and :func:`verify_store`
checks on-disk invariants.
"""

from __future__ import annotations

from opendaisugi.pando.store import (
    DEFAULT_NODE_BYTES,
    DEFAULT_STORE,
    MODE_CHAT,
    MODE_CORPUS,
    STORE_META_FILE,
    ZOOM_PAGE_BYTES,
    Message,
    PandoStore,
    chain_for_message,
    list_stores,
    reply_line,
    store_dir,
    store_mode,
    valid_mode,
    valid_store,
)
from opendaisugi.pando.verifier import VerifyIssue, VerifyReport, verify_store
from opendaisugi.pando.writer import PandoLockError, PandoWriter, StoreLock, set_store_mode

__all__ = [
    "DEFAULT_NODE_BYTES",
    "DEFAULT_STORE",
    "MODE_CHAT",
    "MODE_CORPUS",
    "STORE_META_FILE",
    "ZOOM_PAGE_BYTES",
    "Message",
    "PandoLockError",
    "PandoStore",
    "PandoWriter",
    "StoreLock",
    "VerifyIssue",
    "VerifyReport",
    "chain_for_message",
    "list_stores",
    "reply_line",
    "set_store_mode",
    "store_dir",
    "store_mode",
    "valid_mode",
    "valid_store",
    "verify_store",
]
