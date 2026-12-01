"""The potion matcher's model, read with numpy and our own tokenizer (ADR-0018, DS-4).

A potion model is a static table: one vector per token, mean-pooled over a
text's tokens. This module is model2vec's ``StaticModel.encode`` for such a
model, and the part of a ``tokenizers`` tokenizer.json that it runs, with
no model2vec, no tokenizers and no huggingface_hub. The Go port
(clients/go/internal/embed/potion) reads the same files the same way, and
both tokenizers read one set of tables, written by gen_tables.py from the
tokenizers library itself (``_bert_tables``).
The int8 matcher's MiniLM WordPiece is the same tokenizer with [CLS] and
[SEP], truncation and batch padding (``BertEncoder``).

The vectors match model2vec's bit for bit: the same numpy steps, in the
same dtype, in the same batches. A tokenizer.json or a safetensors file
with a part this module does not model is refused at load, never guessed at.
"""

from __future__ import annotations

import bisect
import json
import struct
from dataclasses import dataclass
from functools import lru_cache
from pathlib import Path
from typing import Any

from opendaisugi import _bert_tables as _t

# StaticModel.encode's defaults.
_MAX_LENGTH = 512
_BATCH = 1024


def _split(flat: tuple[int, ...]) -> tuple[list[int], list[int]]:
    return list(flat[0::2]), list(flat[1::2])


_REMOVED = _split(_t.NORM_REMOVED)
_SPACE = _split(_t.NORM_SPACE)
_CJK = _split(_t.NORM_CJK)
_PRE_SPACE = _split(_t.PRE_SPACE)
_PRE_PUNCT = _split(_t.PRE_PUNCT)


def _in(table: tuple[list[int], list[int]], cp: int) -> bool:
    lo, hi = table
    i = bisect.bisect_left(hi, cp)
    return i < len(hi) and lo[i] <= cp


@lru_cache(maxsize=65536)
def _norm_char(ch: str) -> str:
    """BertNormalizer for one code point."""
    cp = ord(ch)
    if _in(_REMOVED, cp):
        return ""
    if _in(_SPACE, cp):
        return " "
    if _in(_CJK, cp):
        return f" {ch} "
    if 0xAC00 <= cp <= 0xD7A3:
        n = cp - 0xAC00
        tail = 0x11A7 + n % 28
        return (
            chr(0x1100 + n // 588)
            + chr(0x1161 + (n % 588) // 28)
            + (chr(tail) if tail != 0x11A7 else "")
        )
    return _t.NORM_MAPPED.get(cp, ch)


def _normalize(s: str) -> str:
    return "".join(_norm_char(c) for c in s)


def _pre_tokenize(s: str) -> list[str]:
    """BertPreTokenizer: split on whitespace (dropped); each punctuation mark is a word."""
    out: list[str] = []
    start = -1
    for i, c in enumerate(s):
        cp = ord(c)
        if _in(_PRE_SPACE, cp):
            if start >= 0:
                out.append(s[start:i])
                start = -1
        elif _in(_PRE_PUNCT, cp):
            if start >= 0:
                out.append(s[start:i])
                start = -1
            out.append(c)
        elif start < 0:
            start = i
    if start >= 0:
        out.append(s[start:])
    return out


def _is_int(x: Any) -> bool:
    """A JSON integer: not a bool, not a float that happens to be whole."""
    return isinstance(x, int) and not isinstance(x, bool)


def _is_id(x: Any) -> bool:
    return _is_int(x) and x >= 0


class TokenizerError(ValueError):
    """tokenizer.json has a part this module does not model."""


class Tokenizer:
    """encode(text, add_special_tokens=False).ids of a BertNormalizer,
    BertPreTokenizer and WordPiece tokenizer.json, with its added tokens
    split out of the raw text first."""

    def __init__(self, raw: dict[str, Any], *, own_truncation_padding: bool = False):
        """``own_truncation_padding``: the caller replaces the file's truncation
        and padding with its own (BertEncoder), so they are not refused."""
        if not own_truncation_padding and (
            raw.get("truncation") is not None or raw.get("padding") is not None
        ):
            raise TokenizerError("tokenizer.json sets truncation or padding, which is not modelled")
        norm = raw.get("normalizer") or {}
        if (
            norm.get("type") != "BertNormalizer"
            or not norm.get("clean_text")
            or not norm.get("handle_chinese_chars")
            or not norm.get("lowercase")
            or norm.get("strip_accents") is False
        ):
            raise TokenizerError(
                "tokenizer.json has a normalizer that is not modelled (only BertNormalizer "
                "with clean_text, handle_chinese_chars and lowercase)"
            )
        if (raw.get("pre_tokenizer") or {}).get("type") != "BertPreTokenizer":
            raise TokenizerError(
                "tokenizer.json has a pre_tokenizer that is not modelled (only BertPreTokenizer)"
            )
        model = raw.get("model") or {}
        if model.get("type") != "WordPiece" or model.get("unk_token") is None:
            raise TokenizerError(
                "tokenizer.json has a model that is not modelled (only WordPiece with an unk_token)"
            )
        vocab = model.get("vocab")
        if not isinstance(vocab, dict) or not all(_is_id(v) for v in vocab.values()):
            raise TokenizerError(
                "tokenizer.json: the vocabulary must map each token to an id of 0 or more"
            )
        self.vocab: dict[str, int] = dict(vocab)
        self.unk: str = model["unk_token"]
        if self.unk not in self.vocab:
            raise TokenizerError(
                f"tokenizer.json: the unk_token {self.unk!r} is not in the vocabulary"
            )
        self.unk_id = self.vocab[self.unk]
        self.prefix: str = model.get("continuing_subword_prefix") or ""
        # tokenizers defaults a missing max_input_chars_per_word to 100; a file
        # without one is not modelled, so it is refused rather than guessed.
        max_chars = model.get("max_input_chars_per_word")
        if not _is_int(max_chars) or max_chars <= 0:
            raise TokenizerError(
                "tokenizer.json: max_input_chars_per_word is missing or not positive"
            )
        self.max_chars: int = max_chars
        self.all_tokens = dict(self.vocab)
        added: list[tuple[str, int]] = []
        for a in raw.get("added_tokens") or []:
            content = a.get("content") or ""
            if (
                a.get("single_word")
                or a.get("lstrip")
                or a.get("rstrip")
                or a.get("normalized")
                or not content
            ):
                raise TokenizerError(
                    f"tokenizer.json has an added token ({content!r}) with options that are not modelled"
                )
            if not _is_id(a.get("id")):
                raise TokenizerError(
                    f"tokenizer.json: the added token {content!r} needs an id of 0 or more"
                )
            added.append((content, a["id"]))
            self.all_tokens[content] = a["id"]
        # longest first; a stable sort keeps file order among equal lengths, as Go's does
        self.added = sorted(added, key=lambda x: -len(x[0].encode("utf-8")))

    @classmethod
    def from_file(cls, path: Path) -> Tokenizer:
        return cls(json.loads(Path(path).read_text(encoding="utf-8")))

    def get_vocab(self) -> dict[str, int]:
        return self.all_tokens

    def encode(self, text: str) -> list[int]:
        ids: list[int] = []
        while text:
            at, tok = self._find_added(text)
            if at < 0:
                self._segment(text, ids)
                break
            self._segment(text[:at], ids)
            ids.append(tok[1])
            text = text[at + len(tok[0]) :]
        return ids

    def _find_added(self, text: str) -> tuple[int, tuple[str, int]]:
        best, best_tok = -1, ("", 0)
        for a in self.added:
            i = text.find(a[0])
            if i >= 0 and (best < 0 or i < best):
                best, best_tok = i, a
        return best, best_tok

    def _segment(self, seg: str, ids: list[int]) -> None:
        if seg:
            for word in _pre_tokenize(_normalize(seg)):
                self._word_piece(word, ids)

    def _word_piece(self, word: str, ids: list[int]) -> None:
        """Greedy longest match, the prefix on each piece after the first; the
        whole word is unknown when a piece has no match or the word is too long."""
        if len(word) > self.max_chars:
            ids.append(self.unk_id)
            return
        sub: list[int] = []
        start = 0
        while start < len(word):
            end = len(word)
            found = -1
            while start < end:
                s = word[start:end]
                if start > 0:
                    s = self.prefix + s
                got = self.vocab.get(s)
                if got is not None:
                    found = got
                    break
                end -= 1
            if found < 0:
                ids.append(self.unk_id)
                return
            sub.append(found)
            start = end
        ids.extend(sub)


# The one post-processor a sentence-transformers BERT tokenizer.json has.
_CLS_A_SEP = [
    {"SpecialToken": {"id": "[CLS]", "type_id": 0}},
    {"Sequence": {"id": "A", "type_id": 0}},
    {"SpecialToken": {"id": "[SEP]", "type_id": 0}},
]


class BertEncoder:
    """``encode_batch`` of a BERT tokenizer.json after ``enable_truncation(max_length)``
    and ``enable_padding(pad_token="[PAD]")``, as the int8 matcher set them: each text is
    [CLS] text [SEP], its tokens cut so the whole fits ``max_length``, and the batch is
    padded with [PAD] on the right to its longest row. The file's own truncation and
    padding are replaced, never read. Only the [CLS] $A [SEP] post-processor is modelled."""

    def __init__(self, raw: dict[str, Any], *, max_length: int = 256):
        self.tok = Tokenizer(raw, own_truncation_padding=True)
        pp = raw.get("post_processor") or {}
        if pp.get("type") != "TemplateProcessing" or pp.get("single") != _CLS_A_SEP:
            raise TokenizerError(
                "tokenizer.json has a post_processor that is not modelled (only [CLS] $A [SEP])"
            )
        ids = {}
        for name in ("[CLS]", "[SEP]"):
            given = ((pp.get("special_tokens") or {}).get(name) or {}).get("ids")
            if name not in self.tok.all_tokens or given != [self.tok.all_tokens[name]]:
                raise TokenizerError(f"tokenizer.json: the special token {name} has no single id")
            ids[name] = self.tok.all_tokens[name]
        self.cls_id, self.sep_id = ids["[CLS]"], ids["[SEP]"]
        self.pad_id = self.tok.all_tokens.get("[PAD]", 0)
        if not _is_int(max_length) or max_length < 3:
            raise TokenizerError("max_length must leave room for [CLS], a token and [SEP]")
        self.max_length = max_length

    @classmethod
    def from_file(cls, path: Path, *, max_length: int = 256) -> BertEncoder:
        return cls(json.loads(Path(path).read_text(encoding="utf-8")), max_length=max_length)

    def encode_batch(self, texts: list[str]) -> tuple[list[list[int]], list[list[int]]]:
        """(ids, attention_mask) for each text, padded to the batch's longest."""
        rows = [
            [self.cls_id, *self.tok.encode(t)[: self.max_length - 2], self.sep_id] for t in texts
        ]
        width = max((len(r) for r in rows), default=0)
        ids = [r + [self.pad_id] * (width - len(r)) for r in rows]
        mask = [[1] * len(r) + [0] * (width - len(r)) for r in rows]
        return ids, mask


_DTYPES = {"F64": "<f8", "F32": "<f4", "F16": "<f2", "I64": "<i8", "I32": "<i4"}


class SafetensorsError(ValueError):
    """model.safetensors is malformed or holds a dtype that is not read."""


def read_safetensors(data: bytes) -> dict[str, Any]:
    """The tensors of a safetensors file, as numpy arrays in their own dtype:
    an 8-byte little-endian header length, a JSON header, then the bytes."""
    import numpy as np

    if len(data) < 8:
        raise SafetensorsError("model.safetensors is too short")
    (n,) = struct.unpack("<Q", data[:8])
    if n > len(data) - 8:
        raise SafetensorsError("model.safetensors: the header runs past the file")
    try:
        header = json.loads(data[8 : 8 + n])
    except ValueError as exc:
        raise SafetensorsError(f"model.safetensors header: {exc}") from exc
    if not isinstance(header, dict):
        raise SafetensorsError("model.safetensors: the header is not a JSON object")
    body = memoryview(data)[8 + n :]
    out: dict[str, Any] = {}
    for name, h in header.items():
        if name == "__metadata__":
            continue
        dtype = h.get("dtype") if isinstance(h, dict) else None
        shape = h.get("shape") if isinstance(h, dict) else None
        offsets = h.get("data_offsets") if isinstance(h, dict) else None
        if (
            not isinstance(dtype, str)
            or not isinstance(shape, list)
            or not all(_is_int(d) for d in shape)
            or not isinstance(offsets, list)
            or len(offsets) != 2
            or not all(_is_int(o) for o in offsets)
        ):
            raise SafetensorsError(f"model.safetensors: tensor {name!r} has a bad header")
        a, b = offsets
        if dtype not in _DTYPES:
            raise SafetensorsError(f"model.safetensors: dtype {dtype} is not read")
        if not 0 <= a <= b <= len(body):
            raise SafetensorsError(f"model.safetensors: tensor {name!r} runs past the file")
        dt = np.dtype(_DTYPES[dtype])
        count = 1
        for d in shape:
            if d < 0:
                raise SafetensorsError(
                    "model.safetensors: a tensor's shape does not match its size"
                )
            count *= d
        if count * dt.itemsize != b - a:
            raise SafetensorsError("model.safetensors: a tensor's size does not match its shape")
        out[name] = np.frombuffer(body[a:b], dtype=dt).reshape(shape)
    return out


@dataclass
class PotionModel:
    """A loaded model2vec StaticModel: the table, its optional weights and
    token mapping, the tokenizer and the config's normalize flag."""

    tokenizer: Tokenizer
    embedding: Any
    weights: Any
    mapping: Any
    normalize: bool
    median_token_length: int

    @property
    def dim(self) -> int:
        return int(self.embedding.shape[1])

    def _tokenize(self, texts: list[str]) -> list[list[int]]:
        m = _MAX_LENGTH * self.median_token_length
        unk = self.tokenizer.unk_id
        return [[i for i in self.tokenizer.encode(t[:m]) if i != unk][:_MAX_LENGTH] for t in texts]

    def _encode_batch(self, texts: list[str]):
        import numpy as np

        out = []
        for ids in self._tokenize(texts):
            if ids:
                rows = ids if self.mapping is None else self.mapping[ids]
                emb = self.embedding[rows]
                if self.weights is not None:
                    emb = emb * self.weights[ids][:, None]
                out.append(emb.mean(axis=0))
            else:
                out.append(np.zeros(self.dim))
        arr = np.stack(out)
        if self.normalize:
            arr = arr / (np.linalg.norm(arr, axis=1, keepdims=True) + 1e-32)
        return arr

    def encode(self, texts: list[str]):
        """StaticModel.encode(texts): float vectors, shape (len(texts), dim)."""
        import numpy as np

        texts = list(texts)
        if not texts:
            return np.zeros((0, self.dim))
        return np.concatenate(
            [self._encode_batch(texts[i : i + _BATCH]) for i in range(0, len(texts), _BATCH)],
            axis=0,
        )


def load_dir(folder: Path) -> PotionModel:
    """Read config.json, tokenizer.json and model.safetensors from one directory."""
    import numpy as np

    folder = Path(folder)
    config = json.loads((folder / "config.json").read_text(encoding="utf-8"))
    tok = Tokenizer.from_file(folder / "tokenizer.json")
    tensors = read_safetensors((folder / "model.safetensors").read_bytes())
    emb = tensors.get("embeddings")
    if emb is None or emb.ndim != 2 or emb.shape[1] <= 0:
        raise SafetensorsError("model.safetensors has no 2-D 'embeddings' tensor")
    if emb.dtype.kind != "f":
        raise SafetensorsError("model.safetensors: the embeddings tensor is not floating point")
    weights = tensors.get("weights")
    mapping = tensors.get("mapping")
    if mapping is not None and mapping.dtype.kind != "i":
        raise SafetensorsError("model.safetensors: the token mapping is not integer")
    tokens = [t for t, _ in sorted(tok.get_vocab().items(), key=lambda x: x[1])]
    if mapping is None and len(tokens) != emb.shape[0]:
        raise SafetensorsError(
            f"number of tokens ({len(tokens)}) does not match number of vectors ({emb.shape[0]})"
        )
    max_id = max(tok.get_vocab().values(), default=-1)
    if mapping is not None:
        if len(mapping) <= max_id:
            raise SafetensorsError(
                "model.safetensors: the token mapping is shorter than the vocabulary"
            )
        if len(mapping) and (mapping.min() < 0 or mapping.max() >= emb.shape[0]):
            raise SafetensorsError(
                "model.safetensors: the token mapping names a row past the table"
            )
    elif max_id >= emb.shape[0]:
        raise SafetensorsError("model.safetensors: a token id is past the table")
    if weights is not None and len(weights) <= max_id:
        raise SafetensorsError("model.safetensors: the weights are shorter than the vocabulary")
    median = int(np.median([len(t) for t in tokens])) if tokens else 0
    return PotionModel(
        tokenizer=tok,
        embedding=emb,
        weights=weights,
        mapping=mapping,
        normalize=bool(config.get("normalize", False)),
        median_token_length=median,
    )
