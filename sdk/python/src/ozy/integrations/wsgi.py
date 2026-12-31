"""WSGI middleware and the Flask integration: the request metrics and one span per request.

The metrics are those of the ASGI middleware (:mod:`ozy.integrations.asgi`), tags included.

* **A request ends when the server closes the body**, not when ``app()`` returns: a streamed
  response, or a Flask teardown, runs after that.
* **The status** is the last one ``start_response`` accepted. If the app fails before the first
  non-empty chunk, the server answers 500, and so 500 is recorded.
* **The route and the error** come from the framework, through ``environ["ozy.route"]`` and
  ``environ["ozy.error"]``. :class:`FlaskIntegration` sets both; without an adapter every request is
  ``route:unmatched``.

Limits: there is no ``499``, because WSGI has no disconnect event. The wrapped body takes the
server's ``sendfile`` path away: exclude the paths of big static files. A thread that a handler
starts needs ``tracer.wrap_executor``.
"""

from __future__ import annotations

import functools
import logging
import time
from collections.abc import Callable, Iterable, Iterator
from typing import Any

from .. import StatsdClient, Tracer
from .. import statsd as _default_client
from .. import tracer as _default_tracer
from .._tracing import PROPAGATION_HEADERS, normalize_path
from . import register_integration
from ._patching import PatchSet
from .asgi import METHODS, OTHER, SERVER_ERROR, UNMATCHED, _status_code

Environ = dict[str, Any]
StartResponse = Callable[..., Callable[[bytes], object]]
WSGIApp = Callable[[Environ, StartResponse], Iterable[bytes]]

_log = logging.getLogger("ozy")

ROUTE_KEY = "ozy.route"
"""``environ`` key a framework adapter sets to the matched route pattern (a ``str``)."""

ERROR_KEY = "ozy.error"
"""``environ`` key a framework adapter sets to an exception it turned into a 5xx page."""

# Set by the outermost middleware: an app wrapped by hand *and* by the integration counts once.
_SEEN_KEY = "ozy.wsgi"

_ENVIRON_HEADERS = {"HTTP_" + name.upper().replace("-", "_"): name for name in PROPAGATION_HEADERS}


class MetricsMiddleware:
    """Record ``http.request.count`` and ``http.request.duration`` per WSGI request.

    Never raises into the request. The app's own exceptions pass through untouched.

    Args:
        app: The WSGI application to wrap.
        client: The statsd client to send to. Defaults to the process-wide
            ``ozy.statsd``, which is a no-op until ``ozy.init()`` enables it.
        exclude_paths: Exact values of ``PATH_INFO`` to leave unrecorded, such as health checks.
            Under a mount that is the path inside it.
        count_name: Metric name for the counter.
        duration_name: Metric name for the duration distribution.
    """

    def __init__(
        self,
        app: WSGIApp,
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

    def __call__(self, environ: Environ, start_response: StartResponse) -> Iterable[bytes]:
        """Run the wrapped app; the request is recorded when the server closes the body."""
        if (
            environ.get(_SEEN_KEY)
            or not self._active()
            or environ.get("PATH_INFO") in self._exclude
        ):
            return self.app(environ, start_response)
        environ[_SEEN_KEY] = True

        state = self._begin(environ)
        started = time.perf_counter()
        # Parsed only inside `_end`'s guard: a bad status must not break the app's response.
        status: Any = None
        answered = False  # a non-empty body chunk went out, and the headers with it
        finished = False

        def finish(failure: BaseException | None) -> None:
            nonlocal finished
            if finished:
                return
            finished = True
            # Before the headers go out, the server answers 500.
            line = status if failure is None or answered else None
            self._end(state, environ, line, (time.perf_counter() - started) * 1000.0, failure)

        def sent() -> None:
            nonlocal answered
            answered = True

        def start_response_wrapper(
            status_line: str, headers: list[tuple[str, str]], exc_info: Any = None
        ) -> Callable[[bytes], object]:
            nonlocal status
            # After the server accepted it. A server's two-argument start_response must not see a
            # third.
            write = (
                start_response(status_line, headers)
                if exc_info is None
                else start_response(status_line, headers, exc_info)
            )
            status = status_line

            def write_wrapper(data: bytes) -> object:
                result = write(data)
                if data:
                    sent()
                return result

            return write_wrapper

        try:
            result = self.app(environ, start_response_wrapper)
        except BaseException as exc:
            finish(exc)
            raise
        return _Body(result, sent, finish)

    # Hooks for the tracing subclass, which must not raise from them.
    def _active(self) -> bool:
        return self._client.enabled

    def _begin(self, environ: Environ) -> Any:
        return None

    def _end(
        self,
        state: Any,
        environ: Environ,
        status: Any,
        elapsed_ms: float,
        failure: BaseException | None,
    ) -> None:
        self._record(environ, status, elapsed_ms)

    def _record(self, environ: Environ, status: Any, elapsed_ms: float) -> None:
        try:
            code = _status_code(_parse_status(status))
            tags = [
                f"route:{_route_pattern(environ)}",
                f"method:{_method(environ)}",
                f"status:{code}",
                f"status_class:{code // 100}xx",
            ]
            self._client.increment(self._count_name, tags=tags)
            self._client.distribution(self._duration_name, elapsed_ms, tags=tags)
        except Exception:
            _log.debug("ozy: recording an http request failed", exc_info=True)


class _Body:
    """The app's body, passed through, that reports when it is done.

    Not a generator: one that the server drops early would report at some later garbage collection.
    """

    __slots__ = ("_finish", "_it", "_result", "_sent")

    def __init__(
        self,
        result: Iterable[bytes],
        sent: Callable[[], None],
        finish: Callable[[BaseException | None], None],
    ) -> None:
        self._result = result
        self._sent = sent
        self._finish = finish
        self._it: Iterator[bytes] | None = None

    def __iter__(self) -> _Body:
        return self

    def __next__(self) -> bytes:
        try:
            if self._it is None:
                self._it = iter(self._result)
            chunk = next(self._it)
        except StopIteration:
            # The server has sent the headers by now, so a failing close() is not a 500.
            self._sent()
            raise
        except BaseException as exc:
            self._finish(exc)
            raise
        if chunk:
            self._sent()
        return chunk

    def close(self) -> None:
        """Close the app's body, then record the request."""
        failure: BaseException | None = None
        try:
            close = getattr(self._result, "close", None)
            if close is not None:
                close()
        except BaseException as exc:
            failure = exc
            raise
        finally:
            self._finish(failure)
            failure = None  # the exception holds its traceback, which holds this frame


def _parse_status(status: Any) -> int | None:
    if not isinstance(status, str):
        return None
    head = status[:3]
    if len(status) >= 3 and head.isascii() and head.isdigit() and status[3:4] in ("", " "):
        return int(head)
    return None


def _route_pattern(environ: Environ) -> str:
    route = environ.get(ROUTE_KEY)
    return route if isinstance(route, str) and route else UNMATCHED


def _method(environ: Environ) -> str:
    method = environ.get("REQUEST_METHOD")
    return method if method in METHODS else OTHER


def _path(environ: Environ) -> str:
    script = environ.get("SCRIPT_NAME")
    path = environ.get("PATH_INFO")
    return (script if isinstance(script, str) else "") + (path if isinstance(path, str) else "")


class TraceMiddleware(MetricsMiddleware):
    """:class:`MetricsMiddleware` that also records an ``http.request`` span per request.

    Its resource is ``"<METHOD> <route pattern>"``, or the normalized path without a route, and
    ``http.url`` is the path without its query string. The span is active while the app runs and
    while its body is iterated.

    Args:
        app: The WSGI application to wrap.
        client: The statsd client for the request metrics (default ``ozy.statsd``).
        tracer: The tracer for spans (default ``ozy.tracer``).
        exclude_paths: Exact ``PATH_INFO`` values to leave untraced and unrecorded.
        count_name: Metric name for the counter.
        duration_name: Metric name for the duration distribution.
    """

    def __init__(
        self,
        app: WSGIApp,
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

    def _begin(self, environ: Environ) -> Any:
        try:
            if not self._tracer.enabled:
                return None
            carrier = {
                name: environ[key] for key, name in _ENVIRON_HEADERS.items() if key in environ
            }
            return self._tracer.start_span(
                "http.request",
                type="web",
                tags={"span.kind": "server"},
                child_of=self._tracer.extract(carrier),
            )
        except Exception:
            _log.debug("ozy: starting the request span failed", exc_info=True)
            return None

    def _end(
        self,
        state: Any,
        environ: Environ,
        status: Any,
        elapsed_ms: float,
        failure: BaseException | None,
    ) -> None:
        if state is not None:
            try:
                self._finish_span(state, environ, status, failure)
            except Exception:
                _log.debug("ozy: finishing the request span failed", exc_info=True)
        super()._end(state, environ, status, elapsed_ms, failure)

    @staticmethod
    def _finish_span(
        span: Any, environ: Environ, status: Any, failure: BaseException | None
    ) -> None:
        code = _status_code(_parse_status(status))
        method = _method(environ)
        route = _route_pattern(environ)
        path = _path(environ)
        span.resource = f"{method} {route if route != UNMATCHED else normalize_path(path)}"
        span.set_tag("http.method", method)
        span.set_tag("http.url", path)
        if route != UNMATCHED:
            span.set_tag("http.route", route)
        span.set_tag("http.status_code", code)
        swallowed = environ.get(ERROR_KEY)
        if isinstance(failure, Exception):
            span.set_error(failure)
        elif code >= SERVER_ERROR:
            span.set_error(swallowed if isinstance(swallowed, Exception) else None)
        span.finish()


class FlaskIntegration:
    """Trace every Flask app, with route patterns, with no code change.

    It patches the ``Flask`` class, so apps made before ``patch()`` are covered too. Middleware
    added with ``app.wsgi_app = Other(app.wsgi_app)`` is outside the span.

    Attributes:
        exclude_paths: Request paths left unrecorded, e.g. ``{"/healthz"}``. Can be set at any time.
    """

    name = "flask"

    def __init__(self) -> None:
        """Create an unpatched integration."""
        self._patches = PatchSet()
        self.exclude_paths: Iterable[str] = ()

    def is_available(self) -> bool:
        """Flask is importable."""
        try:
            import flask  # noqa: F401
        except ImportError:
            return False
        return True

    def patch(self) -> None:
        """Wrap ``wsgi_app``, ``full_dispatch_request`` and ``handle_exception``."""
        if self._patches.active or not self.is_available():
            return
        from flask import Flask

        self._patches.wrap(Flask, "wsgi_app", _wrap_wsgi_app)
        self._patches.wrap(Flask, "full_dispatch_request", _wrap_dispatch)
        self._patches.wrap(Flask, "handle_exception", _wrap_handle_exception)

    def unpatch(self) -> None:
        """Restore the three methods."""
        self._patches.undo()


def _wrap_wsgi_app(original: Callable[..., Iterable[bytes]]) -> Callable[..., Iterable[bytes]]:
    @functools.wraps(original)
    def wsgi_app(self: Any, environ: Environ, start_response: StartResponse) -> Iterable[bytes]:
        try:
            # Per request, because the app is `self`.
            middleware = TraceMiddleware(
                functools.partial(original, self), exclude_paths=INTEGRATION.exclude_paths
            )
        except Exception:
            _log.debug("ozy: wrapping a flask request failed", exc_info=True)
            return original(self, environ, start_response)
        return middleware(environ, start_response)

    return wsgi_app


def _wrap_dispatch(original: Callable[..., Any]) -> Callable[..., Any]:
    @functools.wraps(original)
    def full_dispatch_request(self: Any, *args: Any, **kwargs: Any) -> Any:
        try:
            from flask import request

            rule = request.url_rule
            if rule is not None:
                request.environ[ROUTE_KEY] = rule.rule
        except Exception:
            _log.debug("ozy: reading the flask route failed", exc_info=True)
        return original(self, *args, **kwargs)

    return full_dispatch_request


def _wrap_handle_exception(original: Callable[..., Any]) -> Callable[..., Any]:
    @functools.wraps(original)
    def handle_exception(self: Any, e: Exception, *args: Any, **kwargs: Any) -> Any:
        try:
            from flask import request

            request.environ[ERROR_KEY] = e
        except Exception:
            _log.debug("ozy: recording the flask error failed", exc_info=True)
        return original(self, e, *args, **kwargs)

    return handle_exception


INTEGRATION = FlaskIntegration()
register_integration(INTEGRATION)
