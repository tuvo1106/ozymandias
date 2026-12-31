"""Redis: one ``redis.command`` span per command or pipeline, sync and ``redis.asyncio``.

* **Only the command's name is recorded.** Keys are user data often enough (``session:<token>``).
  An error keeps its *type* only, here and in the spans it passes through, because Redis messages
  quote the arguments.
* **Only inside a trace**: a root span would count as a request in the agent's statistics. That
  leaves out arq's polling of its queue.
"""

from __future__ import annotations

import functools
import logging
from collections.abc import Callable
from typing import Any

from .. import tracer as _tracer
from .._span import withhold_messages_from
from . import register_integration
from ._patching import PatchSet, active_span

_log = logging.getLogger("ozy")

_MAX_COMMAND_CHARS = 32

withhold_messages_from("redis")


def _command_name(args: tuple[Any, ...]) -> str:
    try:
        first = args[0]
        if isinstance(first, bytes | bytearray):
            first = bytes(first).decode("ascii", "replace")
        return str(first).split(" ", 1)[0].upper()[:_MAX_COMMAND_CHARS] or "UNKNOWN"
    except Exception:
        return "UNKNOWN"


def _start(resource: str) -> Any:
    return _tracer.start_span(
        "redis.command",
        resource=resource,
        type="cache",
        tags={"db.system": "redis", "span.kind": "client"},
        activate=False,
    )


def _fail(span: Any, exc: BaseException) -> None:
    span.error = 1
    cls = type(exc)
    span.set_tag("error.type", f"{cls.__module__}.{cls.__qualname__}")


def _wrap_async_command(original: Callable[..., Any]) -> Callable[..., Any]:
    @functools.wraps(original)
    async def execute_command(self: Any, *args: Any, **options: Any) -> Any:
        if active_span() is None:
            return await original(self, *args, **options)
        span = _start(_command_name(args))
        try:
            return await original(self, *args, **options)
        except Exception as exc:
            _fail(span, exc)
            raise
        finally:
            span.finish()

    return execute_command


def _wrap_sync_command(original: Callable[..., Any]) -> Callable[..., Any]:
    @functools.wraps(original)
    def execute_command(self: Any, *args: Any, **options: Any) -> Any:
        if active_span() is None:
            return original(self, *args, **options)
        span = _start(_command_name(args))
        try:
            return original(self, *args, **options)
        except Exception as exc:
            _fail(span, exc)
            raise
        finally:
            span.finish()

    return execute_command


def _pipeline_span(pipeline: Any) -> Any:
    span = _start("PIPELINE")
    try:
        span.set_metric("redis.pipeline.commands", len(getattr(pipeline, "command_stack", ())))
    except Exception:
        _log.debug("ozy: counting pipeline commands failed", exc_info=True)
    return span


def _wrap_async_pipeline(original: Callable[..., Any]) -> Callable[..., Any]:
    @functools.wraps(original)
    async def execute(self: Any, *args: Any, **kwargs: Any) -> Any:
        if active_span() is None:
            return await original(self, *args, **kwargs)
        span = _pipeline_span(self)
        try:
            return await original(self, *args, **kwargs)
        except Exception as exc:
            _fail(span, exc)
            raise
        finally:
            span.finish()

    return execute


def _wrap_sync_pipeline(original: Callable[..., Any]) -> Callable[..., Any]:
    @functools.wraps(original)
    def execute(self: Any, *args: Any, **kwargs: Any) -> Any:
        if active_span() is None:
            return original(self, *args, **kwargs)
        span = _pipeline_span(self)
        try:
            return original(self, *args, **kwargs)
        except Exception as exc:
            _fail(span, exc)
            raise
        finally:
            span.finish()

    return execute


class RedisIntegration:
    """Trace ``redis`` and ``redis.asyncio`` commands and pipelines."""

    name = "redis"

    def __init__(self) -> None:
        """Create an unpatched integration."""
        self._patches = PatchSet()

    def is_available(self) -> bool:
        """redis-py is importable."""
        try:
            import redis.asyncio.client  # noqa: F401
        except ImportError:
            return False
        return True

    def patch(self) -> None:
        """Wrap ``execute_command`` and pipeline ``execute`` on the sync and asyncio clients."""
        if self._patches.active or not self.is_available():
            return
        import redis.asyncio.client as aclient
        import redis.client as sclient

        self._patches.wrap(aclient.Redis, "execute_command", _wrap_async_command)
        self._patches.wrap(aclient.Pipeline, "execute", _wrap_async_pipeline)
        self._patches.wrap(sclient.Redis, "execute_command", _wrap_sync_command)
        self._patches.wrap(sclient.Pipeline, "execute", _wrap_sync_pipeline)

    def unpatch(self) -> None:
        """Restore the original methods."""
        self._patches.undo()


INTEGRATION = RedisIntegration()
register_integration(INTEGRATION)
