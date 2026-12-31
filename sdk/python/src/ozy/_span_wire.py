"""A finished span as wire-protocol §B has it. Twin of ``normalizeWireSpan`` in the Node SDK."""

from __future__ import annotations

import math
from collections.abc import Callable, Mapping
from typing import Any

from ._format import plain_text
from ._span import Span, meta_value

SPAN_TYPES = frozenset({"web", "db", "cache", "queue", "http", "worker", "custom"})
MAX_RESOURCE_BYTES = 5000
MAX_META_VALUE_BYTES = 5000
MAX_KEY_BYTES = 100
MAX_META_ENTRIES = 100
MAX_METRIC_ENTRIES = 50
MAX_NAME_BYTES = 100
MAX_SERVICE_BYTES = 100

_RESERVED_METRICS = ("_sampling_priority", "_top_level", "_measured")


def to_wire(span: Span, env: str | None, version: str | None) -> dict[str, Any]:
    """``span`` as the agent takes it, cut to the limits past which the agent would refuse it."""
    meta = dict(span.meta)
    if env and "env" not in meta:
        meta["env"] = env
    if version and "version" not in meta:
        meta["version"] = version
    return {
        "trace_id": span.trace_id,
        "span_id": span.span_id,
        "parent_id": span.parent_id,
        "service": _clip(span.service, MAX_SERVICE_BYTES) or "unknown",
        "name": _clip(span.name, MAX_NAME_BYTES) or "unnamed",
        "resource": _clip(span.resource, MAX_RESOURCE_BYTES),
        "type": span.type if isinstance(span.type, str) and span.type in SPAN_TYPES else "custom",
        "start": span._start_us,
        "duration": span.duration_us or 0,
        "error": 1 if span.error else 0,
        "meta": _limit(
            meta, MAX_META_ENTRIES, (), lambda v: _clip(meta_value(v), MAX_META_VALUE_BYTES)
        ),
        # One NaN would make the whole chunk unencodable.
        "metrics": _limit(
            {
                k: float(v)
                for k, v in span.metrics.items()
                if isinstance(v, int | float) and math.isfinite(v)
            },
            MAX_METRIC_ENTRIES,
            _RESERVED_METRICS,
            float,
        ),
    }


def _clip(value: object, limit: int) -> str:
    """``value`` as text, cut to ``limit`` bytes of UTF-8 without splitting a character.

    An object that is not plain text or a number is its type's name.
    """
    text = plain_text(value)
    if text is None:
        text = type(value).__name__
    if len(text) * 4 <= limit:
        return text  # even at 4 bytes a character it fits
    raw = text.encode("utf-8", "replace")
    if len(raw) <= limit:
        return text
    return raw[:limit].decode("utf-8", "ignore")


def _limit[V](
    items: Mapping[str, V],
    max_entries: int,
    protected: tuple[str, ...],
    fix: Callable[[V], V],
) -> dict[str, V]:
    """The agent's limits for a map: key length, then entry count in sorted key order.

    ``protected`` keys survive the count: they tell the agent what to do with the span.
    """
    keep = {k: v for k, v in items.items() if k and _clip(k, MAX_KEY_BYTES) == k}
    if len(keep) > max_entries:
        keys = [k for k in sorted(keep) if k not in protected]
        kept_protected = [k for k in protected if k in keep]
        room = max_entries - len(kept_protected)
        keep = {k: keep[k] for k in sorted([*kept_protected, *keys[: max(room, 0)]])}
    return {k: fix(v) for k, v in keep.items()}
