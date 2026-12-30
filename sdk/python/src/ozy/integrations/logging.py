"""A ``logging`` formatter that writes one JSON object per line, with the active trace.

Usage::

    handler = logging.StreamHandler()
    handler.setFormatter(JSONFormatter())
    logging.getLogger().addHandler(handler)

    logging.getLogger("shop").info("order placed", extra={"order_id": 42})

emits (one line)::

    {"timestamp":"2026-10-04T12:00:00.123Z","level":"info","message":"order placed",
     "logger":"shop","order_id":42}

There is also ``exception`` and ``error.kind`` for a traceback, ``trace_id`` and ``span_id`` inside
a span, and ``service``, ``env`` and ``version`` when they are known. Everything in ``extra=`` is a
field too; one that collides with a field above is kept as ``<name>_``.

It never raises, and never writes two lines: a value it cannot serialize becomes its ``repr``.

The ids come from the log *record*. ``patch()`` of the ``logging`` integration stamps every record
in the process; :class:`TraceLogFilter` does it for one handler.
"""

from __future__ import annotations

import datetime
import json
import logging
import os
from collections.abc import Callable, Mapping
from typing import Any

from .. import tracer as _tracer
from . import register_integration

__all__ = ["INTEGRATION", "JSONFormatter", "LoggingIntegration", "TraceLogFilter"]

# What every LogRecord has. Anything else came from ``extra=`` or a filter.
_STANDARD = frozenset(logging.LogRecord("", 0, "", 0, "", (), None).__dict__.keys()) | {
    "message",
    "asctime",
    "taskName",
}

_RESERVED = frozenset(
    {
        "timestamp",
        "level",
        "message",
        "logger",
        "exception",
        "error.kind",
        "trace_id",
        "span_id",
        "service",
        "env",
        "version",
    }
)


class JSONFormatter(logging.Formatter):
    """Format a :class:`logging.LogRecord` as one line of JSON.

    Args:
        service, env, version: Added to every line when given. Default: the
            ``OZY_SERVICE``, ``OZY_ENV`` and ``OZY_VERSION`` environment
            variables, if set, read once at construction.
        static: Extra fixed fields added to every line (for instance
            ``{"component": "worker"}``).
    """

    def __init__(
        self,
        *,
        service: str | None = None,
        env: str | None = None,
        version: str | None = None,
        static: Mapping[str, Any] | None = None,
    ) -> None:
        """Build a formatter; see the class docstring for the arguments."""
        super().__init__()
        self._static: dict[str, Any] = {}
        for key, given in (("service", service), ("env", env), ("version", version)):
            value = given if given is not None else os.environ.get(f"OZY_{key.upper()}")
            if value:
                self._static[key] = value
        if static:
            self._static.update(static)

    def format(self, record: logging.LogRecord) -> str:
        """Return the record as one line of JSON; never raises."""
        try:
            return self._encode(self._fields(record))
        except Exception as exc:
            return self._fallback(record, exc)

    def _fields(self, record: logging.LogRecord) -> dict[str, Any]:
        out: dict[str, Any] = {
            "timestamp": _iso(record.created),
            "level": record.levelname.lower(),
            "message": record.getMessage(),
            "logger": record.name,
        }
        for key, value in self._static.items():
            out.setdefault(key, value)
        if record.exc_info and record.exc_info[0] is not None:
            out["exception"] = self.formatException(record.exc_info)
            out["error.kind"] = record.exc_info[0].__name__
        elif record.exc_text:
            out["exception"] = record.exc_text
        if record.stack_info:
            out["stack"] = self.formatStack(record.stack_info)
        for key, value in record.__dict__.items():
            if key in _STANDARD:
                continue
            if key in ("trace_id", "span_id"):
                if value:
                    out[key] = str(value)
                continue
            out[key + "_" if key in _RESERVED or key in out else key] = value
        return out

    @staticmethod
    def _encode(fields: dict[str, Any]) -> str:
        try:
            return json.dumps(fields, ensure_ascii=False, default=_default, separators=(",", ":"))
        except (TypeError, ValueError):
            # An unpaired surrogate cannot be written as UTF-8.
            return json.dumps(fields, ensure_ascii=True, default=_default, separators=(",", ":"))

    @staticmethod
    def _fallback(record: logging.LogRecord, exc: Exception) -> str:
        try:
            safe: dict[str, Any] = {
                "timestamp": _iso(record.created),
                "level": str(record.levelname).lower(),
                "message": _safe_message(record),
                "logger": str(record.name),
                "format_error": f"{type(exc).__name__}: {exc}",
            }
            return json.dumps(safe, ensure_ascii=True, default=str, separators=(",", ":"))
        except Exception:
            return '{"level":"error","message":"ozy: a log record could not be formatted"}'


def _safe_message(record: logging.LogRecord) -> str:
    try:
        return record.getMessage()
    except Exception:
        return str(getattr(record, "msg", ""))


def _iso(created: float) -> str:
    dt = datetime.datetime.fromtimestamp(created, tz=datetime.UTC)
    return dt.strftime("%Y-%m-%dT%H:%M:%S.") + f"{dt.microsecond // 1000:03d}Z"


def _default(value: Any) -> Any:
    if isinstance(value, (set, frozenset)):
        return sorted(value, key=str)
    if isinstance(value, (bytes, bytearray)):
        return bytes(value).decode("utf-8", "replace")
    if isinstance(value, BaseException):
        return f"{type(value).__name__}: {value}"
    if isinstance(value, (datetime.datetime, datetime.date)):
        return value.isoformat()
    return repr(value)


class TraceLogFilter(logging.Filter):
    """A :class:`logging.Filter` that stamps ``trace_id`` and ``span_id`` on each record.

    Attach it to a handler: a filter on a *logger* does not see its children's records. A record
    that already has a ``trace_id`` keeps it.
    """

    def filter(self, record: logging.LogRecord) -> bool:
        """Add the active span's ids to ``record``; always returns true."""
        _stamp(record)
        return True


def _stamp(record: logging.LogRecord) -> None:
    try:
        span = _tracer.current_span()
        if span is not None and not hasattr(record, "trace_id"):
            record.trace_id = span.trace_id
            record.span_id = span.span_id
    except Exception:  # a log call must never fail because of us
        pass


class LoggingIntegration:
    """Stamp every :class:`logging.LogRecord` in the process with the active trace and span ids."""

    name = "logging"

    def __init__(self) -> None:
        """Create an unpatched integration."""
        self._previous: Callable[..., logging.LogRecord] | None = None

    def is_available(self) -> bool:
        """The standard library is always there."""
        return True

    def patch(self) -> None:
        """Wrap the log record factory."""
        if self._previous is not None:
            return
        previous = logging.getLogRecordFactory()
        self._previous = previous

        def factory(*args: Any, **kwargs: Any) -> logging.LogRecord:
            record = previous(*args, **kwargs)
            _stamp(record)
            return record

        logging.setLogRecordFactory(factory)

    def unpatch(self) -> None:
        """Restore the previous factory."""
        if self._previous is not None:
            logging.setLogRecordFactory(self._previous)
            self._previous = None


INTEGRATION = LoggingIntegration()
register_integration(INTEGRATION)
