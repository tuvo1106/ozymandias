"""arq: carry a trace across the Redis queue, from the request that enqueued a job to the job.

The context travels in a reserved keyword argument, ``_ozymandias``, a dict of plain values. The
``arq.enqueue`` span is the parent of ``arq.job``, which records the time in the queue as
``queue.wait_ms``.

``inject_job_kwargs`` (or ``patch()``) adds the argument, and :func:`traced` / :func:`traced_job`
removes it. **Wrap the worker's functions and deploy workers before the API**: an unwrapped one
gets an argument it does not declare and fails with a ``TypeError``.

A job without a carrier, such as a cron job, starts a new trace. An ``arq.Retry`` is not an error.
"""

from __future__ import annotations

import dataclasses
import functools
import logging
import time
from collections.abc import Callable
from typing import Any

from .. import tracer as _tracer
from .._tracer import NOOP_SPAN
from .._tracing import Context
from . import register_integration
from ._patching import PatchSet, active_span

_log = logging.getLogger("ozy")

CARRIER_KWARG = "_ozymandias"
"""The reserved job kwarg that carries the trace context."""


def _carrier(context: Context) -> dict[str, Any]:
    return {
        "trace_id": context.trace_id,
        "parent_id": context.span_id,
        "sampling_priority": context.sampling_priority,
    }


def inject_job_kwargs(kwargs: dict[str, Any], *, function: str | None = None) -> dict[str, Any]:
    """Return ``kwargs`` plus the ``_ozymandias`` carrier, inside an ``arq.enqueue`` span.

    Use it when you enqueue by hand and have not called ``patch()``::

        await pool.enqueue_job("judge", **inject_job_kwargs({"submission_id": sid}))

    The span is an instant: it does not time the Redis write, as ``patch()`` does. Returns a new
    dict, without the carrier when tracing is disabled. Never raises.
    """
    out = dict(kwargs)
    try:
        span = _tracer.start_span(
            "arq.enqueue",
            resource=function or "arq.enqueue",
            type="queue",
            tags={"span.kind": "producer"},
            activate=False,
        )
        if span.span_id.strip("0"):
            out[CARRIER_KWARG] = _carrier(span.context)
        span.finish()
    except Exception:
        _log.debug("ozy: injecting job kwargs failed", exc_info=True)
    return out


def _wait_ms(enqueue_time: Any, now: float) -> float | None:
    try:
        wait = float((now - enqueue_time.timestamp()) * 1000.0)
    except Exception:
        return None
    return max(0.0, wait)


def traced[F](func: F) -> F:
    """Wrap an arq job so it runs inside an ``arq.job`` span continuing the enqueuer's trace.

    Accepts a coroutine function, an ``arq.func(...)`` or an ``arq.cron(...)``. The job's name and
    options are unchanged, and your function never sees the carrier. An exception marks the span and
    propagates unchanged.
    """
    if getattr(func, "__ozy_traced__", False):
        return func  # already wrapped: a second wrapper would nest a spurious root job span
    if dataclasses.is_dataclass(func) and not isinstance(func, type) and hasattr(func, "coroutine"):
        if getattr(func.coroutine, "__ozy_traced__", False):
            return func
        return dataclasses.replace(
            func, coroutine=_wrap(func.coroutine, getattr(func, "name", None))
        )
    return _wrap(func)  # type: ignore[no-any-return]


traced_job = traced
"""Alias of :func:`traced`, for use as a decorator."""


def _wrap(func: Any, name: str | None = None) -> Any:
    # What the enqueuer called.
    job_name = name or getattr(func, "__qualname__", None) or "arq.job"

    @functools.wraps(func)
    async def wrapper(ctx: Any, *args: Any, **kwargs: Any) -> Any:
        # First and always: the job must never receive the carrier.
        carrier = kwargs.pop(CARRIER_KWARG, None)
        span = _start_job_span(ctx, job_name, carrier)
        try:
            result = await func(ctx, *args, **kwargs)
        except Exception as exc:
            if type(exc).__name__ == "Retry":
                # arq.Retry is control flow, not a failure.
                span.set_tag("job.retry", True)
            else:
                span.set_error(exc)
            span.finish()
            raise
        except BaseException:
            span.finish()  # cancellation or shutdown: end the span, do not call it an error
            raise
        span.finish()
        return result

    wrapper.__ozy_traced__ = True  # type: ignore[attr-defined]
    return wrapper


def _start_job_span(ctx: Any, name: str, carrier: Any) -> Any:
    try:
        parent = _tracer.extract(carrier) if isinstance(carrier, dict) else None
        span = _tracer.start_span(
            "arq.job",
            resource=name,
            type="worker",
            tags={"span.kind": "consumer"},
            child_of=parent,
        )
        if isinstance(ctx, dict):
            span.set_tag("job.id", ctx.get("job_id"))
            span.set_tag("job.try", ctx.get("job_try"))
            wait = _wait_ms(ctx.get("enqueue_time"), time.time())
            if wait is not None:
                span.set_metric("queue.wait_ms", wait)
        return span
    except Exception:
        _log.debug("ozy: starting the job span failed", exc_info=True)
        return NOOP_SPAN


def _wrap_enqueue(original: Callable[..., Any]) -> Callable[..., Any]:
    @functools.wraps(original)
    async def enqueue_job(self: Any, function: str, *args: Any, **kwargs: Any) -> Any:
        if active_span() is None:  # outside a trace there is nothing to continue
            return await original(self, function, *args, **kwargs)
        span = _tracer.start_span(
            "arq.enqueue",
            resource=str(function),
            type="queue",
            tags={"span.kind": "producer"},
            activate=False,
        )
        with span:
            try:
                if span.span_id.strip("0"):
                    kwargs[CARRIER_KWARG] = _carrier(span.context)
            except Exception:
                _log.debug("ozy: injecting job kwargs failed", exc_info=True)
            job = await original(self, function, *args, **kwargs)
            span.set_tag("job.id", getattr(job, "job_id", None))
        return job

    return enqueue_job


class ArqIntegration:
    """Inject the carrier on every ``ArqRedis.enqueue_job`` made inside a trace.

    The producer half only; the worker's functions need :func:`traced`, deployed first.
    """

    name = "arq"

    def __init__(self) -> None:
        """Create an unpatched integration."""
        self._patches = PatchSet()

    def is_available(self) -> bool:
        """The arq package is importable."""
        try:
            import arq.connections  # noqa: F401
        except ImportError:
            return False
        return True

    def patch(self) -> None:
        """Wrap ``ArqRedis.enqueue_job``."""
        if self._patches.active or not self.is_available():
            return
        from arq.connections import ArqRedis

        self._patches.wrap(ArqRedis, "enqueue_job", _wrap_enqueue)

    def unpatch(self) -> None:
        """Restore ``ArqRedis.enqueue_job``."""
        self._patches.undo()


INTEGRATION = ArqIntegration()
register_integration(INTEGRATION)

__all__ = [
    "CARRIER_KWARG",
    "ArqIntegration",
    "inject_job_kwargs",
    "traced",
    "traced_job",
]
