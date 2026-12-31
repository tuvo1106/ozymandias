"""Spans: what the tracer hands to user code, and the inert one it hands out when it is off."""

from __future__ import annotations

import contextlib
import logging
import math
import traceback
from types import TracebackType
from typing import TYPE_CHECKING, Any

from ._tracing import PRIORITY_AUTO_DROP, PRIORITY_AUTO_KEEP, Context

if TYPE_CHECKING:
    from ._tracer import Tracer

_log = logging.getLogger("ozy")

ZERO_TRACE_ID = "0" * 32
_WITHHELD = "_ozy_message_withheld"
_quoting_packages: set[str] = set()


class TraceBuffer:
    """Finished spans of one trace in this process, owned by its local root."""

    __slots__ = ("priority", "root_finished", "spans")

    def __init__(self, priority: int) -> None:
        self.priority = priority
        self.spans: list[dict[str, Any]] = []
        self.root_finished = False


class Span:
    """One timed unit of work. Create with :meth:`Tracer.trace` or :meth:`Tracer.start_span`.

    A context manager, sync and async: leaving the block finishes the span, and an exception marks
    it as an error and propagates **unchanged**. No method raises, on a finished span either.

    Attributes:
        trace_id: 32 lowercase hex characters.
        span_id: 16 lowercase hex characters, never zero.
        parent_id: The parent's span id, or ``None`` for a trace root.
        name: Low-cardinality operation name (``http.request``).
        resource: What was operated on (``POST /items/{id}``, SQL text, job name).
        service: Service this span belongs to (defaults from ``init``).
        type: One of ``web db cache queue http worker custom``.
        error: ``1`` once marked as an error, else ``0``.
        meta: String tags.
        metrics: Numeric tags.
        duration_us: Microseconds, set at ``finish()``; ``None`` before.
    """

    __slots__ = (
        "_activated",
        "_buf",
        "_finished",
        "_is_root",
        "_prev",
        "_start_us",
        "_t0_ns",
        "_tracer",
        "duration_us",
        "error",
        "meta",
        "metrics",
        "name",
        "parent_id",
        "resource",
        "service",
        "span_id",
        "trace_id",
        "type",
    )

    def __init__(
        self,
        tracer: Tracer | None,
        buf: TraceBuffer | None,
        *,
        trace_id: str,
        span_id: str,
        parent_id: str | None,
        name: str,
        resource: str,
        service: str,
        type: str,
        is_root: bool,
        start_us: int,
        t0_ns: int,
    ) -> None:
        """Internal: spans are created by the tracer."""
        self._tracer = tracer
        self._buf = buf
        self.trace_id = trace_id
        self.span_id = span_id
        self.parent_id = parent_id
        self.name = name
        self.resource = resource
        self.service = service
        self.type = type
        self.error = 0
        self.meta: dict[str, str] = {}
        self.metrics: dict[str, float] = {}
        self.duration_us: int | None = None
        self._is_root = is_root
        self._start_us = start_us
        self._t0_ns = t0_ns
        self._finished = False
        self._activated = False
        self._prev: Span | None = None

    @property
    def context(self) -> Context:
        """The :class:`Context` a child (in this or another process) needs."""
        buf = self._buf
        return Context(
            self.trace_id,
            self.span_id,
            buf.priority if buf is not None else PRIORITY_AUTO_KEEP,
        )

    @property
    def finished(self) -> bool:
        """Whether ``finish()`` has run."""
        return self._finished

    def set_tag(self, key: str, value: Any) -> None:
        """Set a string tag. ``None`` is ignored; other values are stringified."""
        try:
            if value is None or self._finished:
                return
            self.meta[str(key)] = meta_value(value)
        except Exception:
            _log.debug("ozy: set_tag failed", exc_info=True)

    def set_metric(self, key: str, value: float) -> None:
        """Set a numeric tag. Non-finite or non-numeric values are ignored."""
        try:
            if self._finished:
                return
            number = float(value)
            if math.isfinite(number):
                self.metrics[str(key)] = number
        except Exception:
            _log.debug("ozy: set_metric failed", exc_info=True)

    def set_error(self, exc: BaseException | None = None) -> None:
        """Mark the span as an error, recording the exception's type, message and stack.

        There is no message if the exception, or one that led to it, came from a database library:
        those quote the values they were given.
        """
        try:
            if self._finished:
                return
            self.error = 1
            if exc is not None:
                self.meta["error.type"] = _qualified_name(type(exc))
                chain = _chain(exc)
                if any(_may_quote_values(e) for e in chain):
                    # The others may quote it, so none of their messages is safe.
                    self.meta["error.stack"] = _stack_without_messages(chain)
                else:
                    self.meta["error.message"] = _safe_str(exc)
                    self.meta["error.stack"] = "".join(traceback.format_exception(exc))
        except Exception:
            _log.debug("ozy: set_error failed", exc_info=True)

    def _stop_clock(self) -> None:
        """Fix the duration now, for a span that stays the parent of what still runs."""
        if self._tracer is not None and not self._finished:
            self.duration_us = self._tracer._elapsed_us(self)

    def finish(self) -> None:
        """End the span. Idempotent: only the first call records anything."""
        tracer = self._tracer
        if tracer is None or self._finished:
            return
        try:
            tracer._finish(self)
        except Exception:
            _log.debug("ozy: finishing a span failed", exc_info=True)

    def __enter__(self) -> Span:
        """Enter the block; the span is already active (``trace()`` activates it)."""
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        """Finish the span; an ``Exception`` marks it as an error. Never swallows."""
        # A CancelledError is control flow, not a failure.
        if isinstance(exc, Exception):
            self.set_error(exc)
        self.finish()

    async def __aenter__(self) -> Span:
        """Async twin of :meth:`__enter__`."""
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        """Async twin of :meth:`__exit__`."""
        self.__exit__(exc_type, exc, tb)


class NoopSpan(Span):
    """What ``trace()`` returns when tracing is disabled: same API, does nothing.

    One shared instance, never activated: ``current_span()`` stays ``None``.
    """

    __slots__ = ()

    def __init__(self) -> None:
        """Create the shared instance."""
        super().__init__(
            None,
            None,
            trace_id=ZERO_TRACE_ID,
            span_id="0" * 16,
            parent_id=None,
            name="",
            resource="",
            service="",
            type="custom",
            is_root=False,
            start_us=0,
            t0_ns=0,
        )
        self._finished = True

    @property
    def context(self) -> Context:
        """A zero context: never propagated (``inject`` skips it)."""
        return Context(ZERO_TRACE_ID, "0" * 16, PRIORITY_AUTO_DROP)

    def set_tag(self, key: str, value: Any) -> None:
        """Do nothing."""

    def set_metric(self, key: str, value: float) -> None:
        """Do nothing."""

    def set_error(self, exc: BaseException | None = None) -> None:
        """Do nothing."""

    def finish(self) -> None:
        """Do nothing."""

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        """Do nothing."""


NOOP_SPAN = NoopSpan()


def meta_value(value: Any) -> str:
    if isinstance(value, bool):
        return "true" if value else "false"
    return value if isinstance(value, str) else str(value)


def withhold_message(exc: BaseException | None) -> None:
    """Keep the message of ``exc`` out of every span that it, or an error it causes, passes."""
    if exc is not None:
        with contextlib.suppress(Exception):  # a class with slots takes no attribute
            setattr(exc, _WITHHELD, True)


def withhold_messages_from(package: str) -> None:
    """Do the same for every exception that ``package`` defines or raises."""
    _quoting_packages.add(package)


def _may_quote_values(exc: BaseException) -> bool:
    if getattr(exc, _WITHHELD, False):
        return True
    if any(_package(c.__module__) in _quoting_packages for c in type(exc).__mro__):
        return True
    # A plain ValueError about a stored value. Only the innermost frame counts: these libraries also
    # call the app's own functions.
    tb = exc.__traceback__
    while tb is not None and tb.tb_next is not None:
        tb = tb.tb_next
    return tb is not None and _package(tb.tb_frame.f_globals.get("__name__")) in _quoting_packages


def _package(module: object) -> str:
    return str(module).partition(".")[0]


def _chain(exc: BaseException) -> list[BaseException]:
    """``exc`` and everything that led to it, a suppressed context and a group's members too."""
    found: dict[int, BaseException] = {}
    todo: list[BaseException | None] = [exc]
    while todo:
        e = todo.pop()
        if e is None or id(e) in found:
            continue
        found[id(e)] = e
        todo += [e.__cause__, e.__context__]
        if isinstance(e, BaseExceptionGroup):
            todo += e.exceptions
    return list(found.values())


def _stack_without_messages(chain: list[BaseException]) -> str:
    return "\n".join(
        "Traceback (most recent call last):\n"
        + "".join(traceback.format_tb(e.__traceback__))
        + _qualified_name(type(e))
        + "\n"
        for e in reversed(chain)
    )


def _safe_str(exc: BaseException) -> str:
    try:
        return str(exc)
    except Exception:
        return f"<unprintable {type(exc).__name__}>"


def _qualified_name(cls: type) -> str:
    module = cls.__module__
    return cls.__qualname__ if module == "builtins" else f"{module}.{cls.__qualname__}"
