"""The potion loader and tokenizer read model2vec's files as model2vec and tokenizers do (DS-4).

The expectations in tests/fixtures/potion_pins.json were made once with
model2vec 0.9.0 and tokenizers 0.23.2. The real-model test runs when
OPENDAISUGI_POTION_TEST_MODEL names a directory holding potion-base-8M.
"""

from __future__ import annotations

import codecs
import hashlib
import json
import os
import re
import struct
from pathlib import Path

import numpy as np
import pytest

from opendaisugi import _bert_tables, _potion

REPO = Path(__file__).resolve().parent.parent
PINS = json.loads((REPO / "tests" / "fixtures" / "potion_pins.json").read_text(encoding="utf-8"))
TINY = REPO / "clients" / "fixtures" / "pathways" / "potion-tiny"
GO_TABLES = REPO / "clients" / "go" / "internal" / "embed" / "potion" / "tables_gen.go"


def _go_tables() -> tuple[dict[str, tuple[int, ...]], dict[int, str]]:
    text = GO_TABLES.read_text(encoding="utf-8")
    ranges = {}
    for name, body in re.findall(r"var (\w+) = \[\]rng\{(.*?)\n\}", text, re.S):
        ranges[name] = tuple(int(x, 16) for x in re.findall(r"0x([0-9A-F]+)", body))
    body = re.search(r"var normMapped = \[\]mapped\{(.*?)\n\}", text, re.S).group(1)
    mapped = {
        int(cp, 16): codecs.decode(s, "unicode_escape")
        for cp, s in re.findall(r'\{0x([0-9A-F]+), "((?:[^"\\]|\\.)*)"\}', body)
    }
    return ranges, mapped


def test_the_python_tables_are_the_go_tables():
    ranges, mapped = _go_tables()
    assert ranges == {
        "normRemoved": _bert_tables.NORM_REMOVED,
        "normSpace": _bert_tables.NORM_SPACE,
        "normCJK": _bert_tables.NORM_CJK,
        "preSpace": _bert_tables.PRE_SPACE,
        "prePunct": _bert_tables.PRE_PUNCT,
    }
    assert mapped == _bert_tables.NORM_MAPPED


@pytest.mark.parametrize(("text", "want"), PINS["norm"])
def test_normalize_is_bert_normalizer(text, want):
    assert _potion._normalize(text) == want


def test_tiny_tokenizer_ids_are_tokenizers_ids():
    tok = _potion.Tokenizer.from_file(TINY / "tokenizer.json")
    assert [tok.encode(t) for t in PINS["texts"]] == PINS["tiny_ids"]


def test_tiny_vectors_are_model2vec_vectors():
    got = _potion.load_dir(TINY).encode(PINS["texts"])
    np.testing.assert_array_equal(got, np.array(PINS["tiny_vectors"]))


def test_an_empty_text_is_a_zero_vector_and_no_texts_is_no_rows():
    m = _potion.load_dir(TINY)
    assert m.encode([""]).tolist() == [[0.0] * m.dim]
    assert m.encode([]).shape == (0, m.dim)


def _real_model() -> Path | None:
    p = os.environ.get("OPENDAISUGI_POTION_TEST_MODEL")
    return Path(p) if p and Path(p).is_dir() else None


@pytest.mark.skipif(
    _real_model() is None, reason="OPENDAISUGI_POTION_TEST_MODEL names no model dir"
)
def test_potion_base_8m_ids_and_vectors_are_model2vec_bit_for_bit():
    m = _potion.load_dir(_real_model())
    assert [m.tokenizer.encode(t) for t in PINS["texts"]] == PINS["real_ids"]
    v = m.encode(PINS["texts"])
    assert str(v.dtype) == PINS["real_vectors_dtype"]
    assert (
        hashlib.sha256(np.ascontiguousarray(v).tobytes()).hexdigest() == PINS["real_vectors_sha256"]
    )


def _tokenizer_json(**over) -> dict:
    raw = json.loads((TINY / "tokenizer.json").read_text(encoding="utf-8"))
    raw.update(over)
    return raw


@pytest.mark.parametrize(
    "over",
    [
        {"truncation": {"max_length": 8}},
        {"padding": {"length": 8}},
        {"normalizer": {"type": "NFC"}},
        {"pre_tokenizer": {"type": "Whitespace"}},
        {"model": {"type": "BPE", "vocab": {}}},
    ],
)
def test_a_tokenizer_part_that_is_not_modelled_is_refused(over):
    with pytest.raises(_potion.TokenizerError):
        _potion.Tokenizer(_tokenizer_json(**over))


def test_an_added_token_with_options_is_refused():
    raw = _tokenizer_json()
    raw["added_tokens"] = [dict(raw["added_tokens"][0], lstrip=True)]
    with pytest.raises(_potion.TokenizerError):
        _potion.Tokenizer(raw)


def _safetensors(tensors: dict[str, tuple[str, list[int], bytes]]) -> bytes:
    header, body, off = {}, b"", 0
    for name, (dtype, shape, data) in tensors.items():
        header[name] = {"dtype": dtype, "shape": shape, "data_offsets": [off, off + len(data)]}
        body += data
        off += len(data)
    h = json.dumps(header).encode()
    return struct.pack("<Q", len(h)) + h + body


@pytest.mark.parametrize(
    ("dtype", "np_dtype"),
    [("F32", "<f4"), ("F16", "<f2"), ("F64", "<f8"), ("I32", "<i4"), ("I64", "<i8")],
)
def test_safetensors_reads_each_dtype(dtype, np_dtype):
    a = np.arange(6, dtype=np_dtype).reshape(2, 3)
    got = _potion.read_safetensors(_safetensors({"t": (dtype, [2, 3], a.tobytes())}))["t"]
    assert got.dtype == np.dtype(np_dtype)
    np.testing.assert_array_equal(got, a)


@pytest.mark.parametrize(
    "data",
    [
        b"\x01",
        struct.pack("<Q", 999) + b"{}",
        _safetensors({"t": ("BF16", [1], b"\x00\x00")}),
        _safetensors({"t": ("F32", [2], b"\x00\x00\x00\x00")}),
        _safetensors({"t": ("F32", [-1], b"")}),
    ],
)
def test_a_malformed_safetensors_file_is_refused(data):
    with pytest.raises(_potion.SafetensorsError):
        _potion.read_safetensors(data)


def test_potion_loads_and_encodes_with_no_model2vec_tokenizers_or_hub(monkeypatch):
    """DS-4: the potion path imports none of the three packages it replaced."""
    import builtins

    from opendaisugi import _search

    blocked = ("model2vec", "tokenizers", "huggingface_hub")
    real_import = builtins.__import__

    def _guarded(name, *a, **k):
        if name in blocked or any(name.startswith(b + ".") for b in blocked):
            raise ImportError(f"blocked: {name}")
        return real_import(name, *a, **k)

    monkeypatch.setattr(builtins, "__import__", _guarded)
    emb = _search._PotionEmbedder(str(TINY), source=TINY)
    out = emb.encode(PINS["texts"][:3])
    np.testing.assert_allclose(np.linalg.norm(out, axis=1), 1.0)
