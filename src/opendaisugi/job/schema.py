"""The part of JSON Schema a job checks a model's answer against.

A small closed set of keywords, so every port checks the same thing. A
schema that uses any other keyword is refused by ``check_schema``: an
answer is never passed by a rule nobody read. Patterns are RE2, the engine
Go and Rust also have.

A problem line names the place and the rule, never the value, so a problem
can go in a trace without carrying the answer's text.
"""

from __future__ import annotations

from typing import Any

import re2

# Keywords that say nothing about validity.
NOTES = ("$schema", "$id", "title", "description", "default", "examples")
CHECKED = (
    "type",
    "enum",
    "const",
    "properties",
    "required",
    "additionalProperties",
    "items",
    "minItems",
    "maxItems",
    "minLength",
    "maxLength",
    "minimum",
    "maximum",
    "pattern",
)
TYPES = ("object", "array", "string", "integer", "number", "boolean", "null")


def check_schema(schema: Any, at: str = "$") -> list[str]:
    """The problems in a schema itself: a keyword outside the set, or a
    keyword with a value of the wrong shape."""
    if not isinstance(schema, dict):
        return [f"{at}: a schema must be an object"]
    out: list[str] = []
    for key in schema:
        if key not in CHECKED and key not in NOTES:
            out.append(f"{at}: the keyword `{key}` is not checked here")
    t = schema.get("type")
    if t is not None:
        names = t if isinstance(t, list) else [t]
        if not names or any(n not in TYPES for n in names):
            out.append(f"{at}: unknown type")
    for key in ("enum", "required"):
        if key in schema and not isinstance(schema[key], list):
            out.append(f"{at}: `{key}` must be a list")
    for key in ("minItems", "maxItems", "minLength", "maxLength"):
        if key in schema and not _is_int(schema[key]):
            out.append(f"{at}: `{key}` must be a whole number")
    for key in ("minimum", "maximum"):
        if key in schema and not _is_number(schema[key]):
            out.append(f"{at}: `{key}` must be a number")
    if "pattern" in schema:
        try:
            re2.compile(schema["pattern"])
        except Exception:  # noqa: BLE001 - re2 raises its own error type
            out.append(f"{at}: `pattern` is not a regular expression RE2 reads")
    props = schema.get("properties")
    if props is not None:
        if not isinstance(props, dict):
            out.append(f"{at}: `properties` must be an object")
        else:
            for name, sub in props.items():
                out += check_schema(sub, f"{at}.{name}")
    extra = schema.get("additionalProperties")
    if extra is not None and not isinstance(extra, bool):
        out += check_schema(extra, f"{at}.*")
    if "items" in schema:
        out += check_schema(schema["items"], f"{at}[]")
    return out


def _is_int(v: Any) -> bool:
    return isinstance(v, int) and not isinstance(v, bool)


def _is_number(v: Any) -> bool:
    return isinstance(v, (int, float)) and not isinstance(v, bool)


def _has_type(v: Any, name: str) -> bool:
    if name == "object":
        return isinstance(v, dict)
    if name == "array":
        return isinstance(v, list)
    if name == "string":
        return isinstance(v, str)
    if name == "integer":
        return _is_int(v) or (isinstance(v, float) and v.is_integer())
    if name == "number":
        return _is_number(v)
    if name == "boolean":
        return isinstance(v, bool)
    if name == "null":
        return v is None
    return False


def validate(value: Any, schema: dict, at: str = "$") -> list[str]:
    """The problems ``value`` has against ``schema``, in a fixed order: the
    value's own rules, then its keys or items in the schema's order. The
    schema must have passed ``check_schema``."""
    out: list[str] = []
    t = schema.get("type")
    if t is not None:
        names = t if isinstance(t, list) else [t]
        if not any(_has_type(value, n) for n in names):
            return [f"{at}: not of type {' or '.join(names)}"]
    if "const" in schema and value != schema["const"]:
        out.append(f"{at}: not the fixed value")
    if "enum" in schema and not any(_same(value, e) for e in schema["enum"]):
        out.append(f"{at}: not one of the allowed values")
    if isinstance(value, str):
        if "minLength" in schema and len(value) < schema["minLength"]:
            out.append(f"{at}: shorter than {schema['minLength']}")
        if "maxLength" in schema and len(value) > schema["maxLength"]:
            out.append(f"{at}: longer than {schema['maxLength']}")
        if "pattern" in schema and re2.search(schema["pattern"], value) is None:
            out.append(f"{at}: does not match the pattern")
    if _is_number(value):
        if "minimum" in schema and value < schema["minimum"]:
            out.append(f"{at}: below the minimum {schema['minimum']}")
        if "maximum" in schema and value > schema["maximum"]:
            out.append(f"{at}: above the maximum {schema['maximum']}")
    if isinstance(value, list):
        if "minItems" in schema and len(value) < schema["minItems"]:
            out.append(f"{at}: fewer than {schema['minItems']} items")
        if "maxItems" in schema and len(value) > schema["maxItems"]:
            out.append(f"{at}: more than {schema['maxItems']} items")
        if "items" in schema:
            for i, item in enumerate(value):
                out += validate(item, schema["items"], f"{at}[{i}]")
    if isinstance(value, dict):
        props = schema.get("properties") or {}
        extra = schema.get("additionalProperties", True)
        for key in value:
            if key not in props and extra is False:
                out.append(f"{at}.{key}: not an allowed key")
        for key in schema.get("required") or []:
            if key not in value:
                out.append(f"{at}: the key `{key}` is missing")
        for key, sub in props.items():
            if key in value:
                out += validate(value[key], sub, f"{at}.{key}")
        if isinstance(extra, dict):
            for key in value:
                if key not in props:
                    out += validate(value[key], extra, f"{at}.{key}")
    return out


def _same(a: Any, b: Any) -> bool:
    """Equal, with true never equal to 1."""
    return type(a) is type(b) and a == b if isinstance(a, bool) or isinstance(b, bool) else a == b
