"""extended StatsD line formatting (``docs/wire-protocol.md`` §A): decides every byte on the wire.

Pure functions, pinned by goldens that the Go parser and both SDKs load. Only the characters that
would corrupt a datagram's framing are replaced; the agent normalizes everything else.
"""

from __future__ import annotations

import math
from collections.abc import Iterable

# str.translate tables are the fastest way to do several single-character
# replacements in CPython: one C-level pass instead of one .replace() each.
_NAME_TABLE = str.maketrans({"|": "_", ",": "_", "\n": "_", ":": "_"})
_TAG_TABLE = str.maketrans({"|": "_", ",": "_", "\n": "_"})


def sanitize_name(name: str) -> str:
    """Make a metric name safe to frame: ``|``, ``,``, ``:`` and newline become ``_``."""
    return name.translate(_NAME_TABLE)


def sanitize_tag(tag: str) -> str:
    """Make a tag (or set member) safe to frame: ``|``, ``,`` and newline become ``_``.

    ``:`` is kept because it separates a tag's key from its value, and a set
    member comes after the name's ``:`` so it cannot end anything.
    """
    return tag.translate(_TAG_TABLE)


def format_number(value: object) -> str | None:
    """Render a number as every ozymandias SDK does, or ``None`` for NaN and ±Inf.

    The shortest string that round-trips a float64, without a trailing ``.0``.

    Raises:
        TypeError, ValueError, OverflowError: ``value`` does not convert to a float64.
    """
    if isinstance(value, str):
        # float("3") would accept a mistake that the other SDK rejects.
        raise TypeError("metric value must be a number, not str")
    f = float(value)  # type: ignore[arg-type]  # guarded by callers' error handling
    if not math.isfinite(f):
        return None
    if f == 0:
        return "0"  # normalizes -0.0, which repr would print as "-0"
    text = repr(f)
    # Above 1e16 repr has no ".0".
    return text[:-2] if text.endswith(".0") else text


def plain_text(value: object) -> str | None:
    """``value`` as text if it is a string, boolean or number, else ``None``.

    The text of any other object may hold its address: a new series or resource every call.
    """
    if isinstance(value, str):
        return value
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, float):
        return format_number(value) or str(value)
    return str(value) if isinstance(value, int) else None


def format_line(
    name: str,
    value: str,
    metric_type: str,
    sample_rate: float,
    tags: Iterable[str],
) -> str:
    """Assemble one extended StatsD message: ``name:value|type[|@rate][|#tags]``.

    ``name`` is sanitized here; ``value`` and ``tags`` must already be
    formatted and sanitized (the caller combines call tags with the
    precomputed global tags, which are sanitized once at ``init()``).
    ``|@rate`` is written only when ``sample_rate < 1`` because a rate of 1
    is the agent's default and the goldens expect it omitted.
    """
    line = f"{sanitize_name(name)}:{value}|{metric_type}"
    if sample_rate < 1:
        rate = format_number(sample_rate)
        line += f"|@{rate}"
    joined = ",".join(tags)
    if joined:
        line += f"|#{joined}"
    return line
