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


def _with_model(**over) -> dict:
    raw = _tokenizer_json()
    raw["model"] = {**raw["model"], **over}
    return raw


@pytest.mark.parametrize(
    "raw",
    [
        _with_model(max_input_chars_per_word=None),
        _with_model(max_input_chars_per_word=0),
        _with_model(max_input_chars_per_word=1.5),
        _with_model(vocab={**_tokenizer_json()["model"]["vocab"], "zz-neg": -1}),
        _with_model(vocab={**_tokenizer_json()["model"]["vocab"], "zz-float": 2.0}),
        _with_model(vocab=["[UNK]"]),
    ],
    ids=[
        "no max chars",
        "zero max chars",
        "float max chars",
        "negative id",
        "float id",
        "list vocab",
    ],
)
def test_a_vocab_or_word_limit_that_is_not_modelled_is_refused(raw):
    """A negative id would wrap to the table's last row in numpy; a missing
    limit would make every word unknown. Go refuses both too."""
    with pytest.raises(_potion.TokenizerError):
        _potion.Tokenizer(raw)


@pytest.mark.parametrize("bad_id", [-1, "3", None, True])
def test_an_added_token_needs_a_whole_id_of_0_or_more(bad_id):
    raw = _tokenizer_json()
    raw["added_tokens"] = [dict(raw["added_tokens"][0], id=bad_id)]
    with pytest.raises(_potion.TokenizerError):
        _potion.Tokenizer(raw)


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


def _raw_header(header) -> bytes:
    h = json.dumps(header).encode()
    return struct.pack("<Q", len(h)) + h + b"\x00" * 8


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
        _raw_header([]),
        _raw_header("x"),
        _raw_header({"t": []}),
        _raw_header({"t": {"dtype": ["F32"], "shape": [1], "data_offsets": [0, 4]}}),
        _raw_header({"t": {"dtype": "F32", "shape": [1.5], "data_offsets": [0, 4]}}),
        _raw_header({"t": {"dtype": "F32", "shape": [True], "data_offsets": [0, 4]}}),
        _raw_header({"t": {"dtype": "F32", "shape": [1], "data_offsets": ["0", "4"]}}),
        _raw_header({"t": {"dtype": "F32", "shape": [1], "data_offsets": [0, 4, 8]}}),
        _raw_header({"t": {"dtype": "F32", "shape": "1", "data_offsets": [0, 4]}}),
    ],
)
def test_a_malformed_safetensors_file_is_refused(data):
    """Every malformed header is a SafetensorsError, never a TypeError or a
    guessed shape (a float dim of 1.5 is not read as 1)."""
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
    # The int8 matcher's tokenizer too.
    ids, _ = _potion.BertEncoder(_bert_tiny(), max_length=8).encode_batch(["build it"])
    assert ids[0][0] == 2 and 3 in ids[0]


def test_the_potion_files_are_hashed_once_until_they_change(tmp_path, monkeypatch):
    """local_embedder checks the 30 MB table on every call; a file is read
    again only when its size, mtime, inode or device changes."""
    from opendaisugi import _model_fetch, _search

    f = tmp_path / "model.safetensors"
    f.write_bytes(b"one")
    calls = []
    real = _model_fetch.sha256_file
    monkeypatch.setattr(_model_fetch, "sha256_file", lambda p: calls.append(p) or real(p))
    monkeypatch.setattr(_search, "_SHA_SEEN", {})
    first = _search._cached_sha256(f)
    assert _search._cached_sha256(f) == first
    assert len(calls) == 1
    f.write_bytes(b"two!")
    assert _search._cached_sha256(f) != first
    assert len(calls) == 2
    assert _search._cached_sha256(tmp_path / "missing") is None
    assert _search._cached_sha256(tmp_path) is None


# --- the int8 matcher's tokenizer: BertEncoder --------------------------------


def _bert_tiny(**over) -> dict:
    raw = _tokenizer_json()
    raw["post_processor"] = json.loads(json.dumps(PINS["bert_tiny_post_processor"]))
    raw.update(over)
    return raw


def test_bert_encoder_is_tokenizers_with_truncation_and_batch_padding():
    """[CLS] text [SEP], cut to max_length, padded to the batch's longest:
    the ids and masks tokenizers gave the int8 matcher (pinned at max 8)."""
    pin = PINS["bert_tiny_max8"]
    ids, mask = _potion.BertEncoder(_bert_tiny(), max_length=8).encode_batch(pin["texts"])
    assert ids == pin["ids"]
    assert mask == pin["mask"]


def test_bert_encoder_skips_the_files_own_truncation_and_padding():
    raw = _bert_tiny(truncation={"max_length": 3}, padding={"strategy": {"Fixed": 50}})
    ids, _ = _potion.BertEncoder(raw, max_length=8).encode_batch(PINS["bert_tiny_max8"]["texts"])
    assert ids == PINS["bert_tiny_max8"]["ids"]


@pytest.mark.parametrize(
    "raw",
    [
        _bert_tiny(post_processor=None),
        _bert_tiny(post_processor={"type": "BertProcessing"}),
        _bert_tiny(
            post_processor={
                **PINS["bert_tiny_post_processor"],
                "single": [{"Sequence": {"id": "A", "type_id": 0}}],
            }
        ),
        _bert_tiny(
            post_processor={
                **PINS["bert_tiny_post_processor"],
                "special_tokens": {
                    "[CLS]": {"id": "[CLS]", "ids": [7], "tokens": ["[CLS]"]},
                    "[SEP]": {"id": "[SEP]", "ids": [3], "tokens": ["[SEP]"]},
                },
            }
        ),
    ],
    ids=["none", "other type", "no specials", "wrong cls id"],
)
def test_a_post_processor_that_is_not_modelled_is_refused(raw):
    with pytest.raises(_potion.TokenizerError):
        _potion.BertEncoder(raw)


def test_bert_encoder_needs_room_for_a_token():
    with pytest.raises(_potion.TokenizerError):
        _potion.BertEncoder(_bert_tiny(), max_length=2)


def _int8_tokenizer() -> Path | None:
    p = os.environ.get("OPENDAISUGI_INT8_TEST_TOKENIZER")
    return Path(p) if p and Path(p).is_file() else None


@pytest.mark.skipif(
    _int8_tokenizer() is None, reason="OPENDAISUGI_INT8_TEST_TOKENIZER names no tokenizer.json"
)
def test_the_int8_minilm_tokenizer_is_tokenizers_bit_for_bit():
    pin = PINS["int8_real"]
    ids, mask = _potion.BertEncoder.from_file(_int8_tokenizer(), max_length=256).encode_batch(
        pin["texts"]
    )
    assert ids[0] == pin["first_ids"]
    assert hashlib.sha256(json.dumps([ids, mask]).encode()).hexdigest() == pin["sha256"]
