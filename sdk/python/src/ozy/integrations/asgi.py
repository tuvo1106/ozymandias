"""ASGI middleware: the request metrics, and an ``http.request`` span, for every HTTP request.

::

    http.request.count     c  tags: route, method, status, status_class
    http.request.duration  d  milliseconds, same tags

* **The route** is the pattern (``/problems/{slug}``), read from ``scope["route"]`` once the app has
  run: Starlette and FastAPI put it there. Any other request is ``unmatched``, so a scanner is one
  series. Under a Starlette ``Mount`` it may be missing or relative to the mount: add the middleware
  inside the sub-app instead.
* **The method** is a standard verb or ``OTHER``.
* **The duration** ends with the last of the response. The span stays open until the app returns, so
  that a background task is in the trace, but its time is not the request's.
* **The status** is 500 if the app fails before it answers. It is 499 if the client was seen to
  disconnect *and* the failure looks like a closed connection; any other exception is a handler's
  bug. The disconnect is seen only if the app reads ``receive``.
* **Pure ASGI**, because Starlette's ``BaseHTTPMiddleware`` runs the app in another task and breaks
  streaming, background tasks and context variables.

:class:`TraceMiddleware` does both jobs, so the span and the metrics agree on route and status. It
continues the caller's trace; a 5xx or an exception marks the span as an error, a 499 does not.
"""

from __future__ import annotations

import asyncio
import functools
import logging
import time
from collections.abc import Awaitable, Callable, Iterable, MutableMapping
from typing import Any

from .. import StatsdClient, Tracer
from .. import statsd as _default_client
from .. import tracer as _default_tracer
from .._tracing import PROPAGATION_HEADERS, normalize_path
from . import register_integration
from ._patching import PatchSet

Scope = MutableMapping[str, Any]
Message = MutableMapping[str, Any]
Receive = Callable[[], Awaitable[Message]]
Send = Callable[[Message], Awaitable[None]]
ASGIApp = Callable[[Scope, Receive, Send], Awaitable[None]]

_log = logging.getLogger("ozy")

UNMATCHED = "unmatched"
CLIENT_CLOSED = 499
SERVER_ERROR = 500
OTHER = "OTHER"

# A client can send any token as a method, and a tag is a series.
METHODS = frozenset({"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"})


class MetricsMiddleware:
    """Record ``http.request.count`` and ``http.request.duration`` per request.

    Never raises into the request. The app's own exceptions pass through untouched.

    Args:
        app: The ASGI application to wrap.
        client: The statsd client to send to. Defaults to the process-wide
            ``ozy.statsd``, which is a no-op until ``ozy.init()`` enables it.
        exclude_paths: Exact values of ``scope["path"]`` to leave unrecorded, such as health
            checks. ``/healthz`` does not exclude ``/healthz/``.
        count_name: Metric name for the counter.
        duration_name: Metric name for the duration distribution.
    """

    def __init__(
        self,
        app: ASGIApp,
        *,
        client: StatsdClient | None = None,
        exclude_paths: Iterable[str] = (),
        count_name: str = "http.request.count",
        duration_name: str = "http.request.duration",
    ) -> None:
        """Wrap ``app``; see the class docstring for the arguments."""
        self.app = app
        self._client = client if client is not None else _default_client
        # A bare string is one path.
        paths = (exclude_paths,) if isinstance(exclude_paths, str) else exclude_paths
        self._exclude = frozenset(paths)
        self._count_name = count_name
        self._duration_name = duration_name

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        """Run the wrapped app, then record the request."""
        if scope.get("type") != "http" or not self._active():
            await self.app(scope, receive, send)
            return
        if scope.get("path") in self._exclude:
            await self.app(scope, receive, send)
            return

        state = self._begin(scope)
        started = time.perf_counter()
        # Coerced only inside `_record`'s guard: a bad status must not break the app's response.
        status: Any = None
        responded = False
        disconnected = False
        answered_ms: float | None = None

        async def receive_wrapper() -> Message:
            nonlocal disconnected
            message = await receive()
            if message.get("type") == "http.disconnect":
                disconnected = True
            return message

        async def send_wrapper(message: Message) -> None:
            nonlocal status, responded, answered_ms
            if message.get("type") == "http.response.start" and not responded:
                # After the write: if it raises, nothing reached the client.
                await send(message)
                responded = True
                status = message.get("status")
                return
            await send(message)
            if answered_ms is None and _is_last(message):
                answered_ms = (time.perf_counter() - started) * 1000.0
                self._answered(state)

        failure: BaseException | None = None
        try:
            await self.app(scope, receive_wrapper, send_wrapper)
        except BaseException as exc:
            failure = exc
            # Only failures that look like a closed connection: a handler's bug after a disconnect
            # is still a 5xx.
            if not responded:
                status = CLIENT_CLOSED if disconnected and _client_gone(exc) else SERVER_ERROR
            raise
        finally:
            if answered_ms is None:
                answered_ms = (time.perf_counter() - started) * 1000.0
            self._end(state, scope, status, answered_ms, failure)
            failure = None  # the exception holds its traceback, which holds this frame

    # Hooks for the tracing subclass, which must not raise from them.
    def _active(self) -> bool:
        return self._client.enabled

    def _begin(self, scope: Scope) -> Any:
        return None

    def _answered(self, state: Any) -> None:
        pass

    def _end(
        self,
        state: Any,
        scope: Scope,
        status: Any,
        elapsed_ms: float,
        failure: BaseException | None,
    ) -> None:
        self._record(scope, status, elapsed_ms)

    def _record(self, scope: Scope, status: Any, elapsed_ms: float) -> None:
        try:
            code = _status_code(status)
            tags = [
                f"route:{_route_pattern(scope)}",
                f"method:{_method(scope)}",
                f"status:{code}",
                f"status_class:{code // 100}xx",
            ]
            self._client.increment(self._count_name, tags=tags)
            self._client.distribution(self._duration_name, elapsed_ms, tags=tags)
        except Exception:
            _log.debug("ozy: recording an http request failed", exc_info=True)


def _is_last(message: Message) -> bool:
    kind = message.get("type")
    if kind == "http.response.body":
        return not message.get("more_body", False)
    return bool(kind == "http.response.pathsend")


def _route_pattern(scope: Scope) -> str:
    route = scope.get("route")
    path = getattr(route, "path", None)
    return path if isinstance(path, str) and path else UNMATCHED


def _method(scope: Scope) -> str:
    method = scope.get("method")
    return method if method in METHODS else OTHER


def _status_code(status: Any) -> int:
    # An app that returned without answering is a 500 to its client; so is a nonsense status, which
    # must not become a series.
    if isinstance(status, int) and not isinstance(status, bool) and 100 <= status <= 599:
        return status
    return SERVER_ERROR


# By name, because this module does not import them: Starlette's and trio's.
_CONNECTION_GONE_NAMES = frozenset({"ClientDisconnect", "Cancelled"})


def _client_gone(exc: BaseException) -> bool:
    return (
        isinstance(exc, asyncio.CancelledError | OSError)
        or type(exc).__name__ in _CONNECTION_GONE_NAMES
    )


_PROPAGATION_HEADERS = {name.encode() for name in PROPAGATION_HEADERS}


class TraceMiddleware(MetricsMiddleware):
    """:class:`MetricsMiddleware` that also records an ``http.request`` span per request.

    Its resource is ``"<METHOD> <route pattern>"``, or the normalized path if nothing matched, and
    ``http.url`` is the path without its query string. WebSockets and lifespan pass through.

    Args:
        app: The ASGI application to wrap.
        client: The statsd client for the request metrics (default ``ozy.statsd``).
        tracer: The tracer for spans (default ``ozy.tracer``).
        exclude_paths: Exact paths to leave untraced and unrecorded (health checks).
        count_name: Metric name for the counter.
        duration_name: Metric name for the duration distribution.
    """

    def __init__(
        self,
        app: ASGIApp,
        *,
        client: StatsdClient | None = None,
        tracer: Tracer | None = None,
        exclude_paths: Iterable[str] = (),
        count_name: str = "http.request.count",
        duration_name: str = "http.request.duration",
    ) -> None:
        """Wrap ``app``; see the class docstring for the arguments."""
        super().__init__(
            app,
            client=client,
            exclude_paths=exclude_paths,
            count_name=count_name,
            duration_name=duration_name,
        )
        self._tracer = tracer if tracer is not None else _default_tracer

    def _active(self) -> bool:
        return self._client.enabled or self._tracer.enabled

    def _begin(self, scope: Scope) -> Any:
        try:
            if not self._tracer.enabled:
                return None
            carrier: dict[str, bytes] = {}
            for name, value in scope.get("headers") or ():
                if name in _PROPAGATION_HEADERS:
                    key = name.decode("latin-1")
                    # A repeated header is one list, as WSGI servers have it.
                    carrier[key] = carrier[key] + b"," + value if key in carrier else value
            return self._tracer.start_span(
                "http.request",
                type="web",
                tags={"span.kind": "server"},
                child_of=self._tracer.extract(carrier),
            )
        except Exception:
            _log.debug("ozy: starting the request span failed", exc_info=True)
            return None

    def _answered(self, state: Any) -> None:
        try:
            if state is not None:
                state._stop_clock()
        except Exception:
            _log.debug("ozy: stopping the request span's clock failed", exc_info=True)

    def _end(
        self,
        state: Any,
        scope: Scope,
        status: Any,
        elapsed_ms: float,
        failure: BaseException | None,
    ) -> None:
        if state is not None:
            try:
                self._finish_span(state, scope, status, failure)
            except Exception:
                _log.debug("ozy: finishing the request span failed", exc_info=True)
        super()._end(state, scope, status, elapsed_ms, failure)

    @staticmethod
    def _finish_span(span: Any, scope: Scope, status: Any, failure: BaseException | None) -> None:
        code = _status_code(status)
        method = _method(scope)
        route = _route_pattern(scope)
        path = scope.get("path")
        path = path if isinstance(path, str) else ""
        span.resource = f"{method} {route if route != UNMATCHED else normalize_path(path)}"
        span.set_tag("http.method", method)
        span.set_tag("http.url", path)
        if route != UNMATCHED:
            span.set_tag("http.route", route)
        span.set_tag("http.status_code", code)
        if isinstance(failure, Exception):
            span.set_error(failure)
        elif code >= 500:
            span.set_error()
        span.finish()


class AsgiIntegration:
    """Trace every Starlette / FastAPI app built after ``patch()`` (no code change needed).

    The :class:`TraceMiddleware` sits outermost, where it sees the 500 that Starlette sends for an
    unhandled exception. An app that already added one of these middlewares is left alone.
    """

    name = "asgi"

    def __init__(self) -> None:
        """Create an unpatched integration."""
        self._patches = PatchSet()

    def is_available(self) -> bool:
        """Starlette (which FastAPI is built on) is importable."""
        try:
            import starlette.applications  # noqa: F401
        except ImportError:
            return False
        return True

    def patch(self) -> None:
        """Wrap ``build_middleware_stack`` on Starlette (and FastAPI, which overrides it)."""
        if self._patches.active or not self.is_available():
            return
        from starlette.applications import Starlette

        self._patches.wrap(Starlette, "build_middleware_stack", _wrap_build)
        try:
            from fastapi import FastAPI
        except ImportError:
            return
        self._patches.wrap(FastAPI, "build_middleware_stack", _wrap_build)

    def unpatch(self) -> None:
        """Restore ``build_middleware_stack``."""
        self._patches.undo()


def _wrap_build(original: Callable[..., ASGIApp]) -> Callable[..., ASGIApp]:
    @functools.wraps(original)
    def build_middleware_stack(self: Any) -> ASGIApp:
        stack = original(self)
        try:
            for user in getattr(self, "user_middleware", ()):
                cls = getattr(user, "cls", None)
                if isinstance(cls, type) and issubclass(cls, MetricsMiddleware):
                    return stack
            return TraceMiddleware(stack)
        except Exception:
            _log.debug("ozy: wrapping the middleware stack failed", exc_info=True)
            return stack

    return build_middleware_stack


INTEGRATION = AsgiIntegration()
register_integration(INTEGRATION)
