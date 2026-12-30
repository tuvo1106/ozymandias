"""httpx: one ``http.client`` span per outgoing request, with the trace headers injected.

Mental model
------------
``Client.send`` / ``AsyncClient.send`` is the one door every request leaves through
(``get``, ``post``, ``request``, redirects and all). Wrapping it gives a span for the
call and a place to write the propagation headers, so the service on the other end
continues the same trace::

    http.request (this service)
      └─ http.client  GET payments.internal     ── x-ozy-trace-id / -parent-id / -priority ──►
                                                     http.request (that service, same trace)

The span is type ``http``, resource ``"<METHOD> <host>"`` (the host, not the path:
paths carry ids and the host is what a service map wants), with ``http.method``,
``http.url`` (scheme, host and path only: no query string and no credentials, either of
which can hold secrets) and ``http.status_code``. A 5xx answer marks it as an error.

Headers are injected for **no** host by default, as in the Node SDK: a trace id and a
sampling decision are a correlation handle and a lever that a third party has no business
holding or setting. Set ``INTEGRATION.inject_hosts = {"payments.internal"}`` to allow-list
the services of yours that should join the trace (the span is recorded either way).

Only inside a trace, like every client integration.
"""

from __future__ import annotations

import functools
import logging
from collections.abc import Callable, Iterable
from typing import Any

from .. import tracer as _tracer
from .._tracer import NOOP_SPAN
from . import register_integration
from ._patching import PatchSet, active_span

_log = logging.getLogger("ozy")


def _safe_url(request: Any) -> str:
    url = request.url
    host = url.host
    port = f":{url.port}" if url.port else ""
    return f"{url.scheme}://{host}{port}{url.path}"


class HttpxIntegration:
    """Trace ``httpx.Client`` and ``httpx.AsyncClient`` requests.

    Attributes:
        inject_hosts: hostnames to inject the propagation headers for; empty by default,
            so no request carries them until you name the hosts that should.
    """

    name = "httpx"

    def __init__(self) -> None:
        """Create an unpatched integration."""
        self._patches = PatchSet()
        self.inject_hosts: Iterable[str] = ()

    def is_available(self) -> bool:
        """The httpx package is importable."""
        try:
            import httpx  # noqa: F401
        except ImportError:
            return False
        return True

    def _begin(self, request: Any) -> Any:
        try:
            span = _tracer.start_span(
                "http.client",
                resource=f"{request.method} {request.url.host}",
                type="http",
                tags={
                    "http.method": request.method,
                    "http.url": _safe_url(request),
                    "span.kind": "client",
                },
                activate=False,
            )
        except Exception:
            _log.debug("ozy: starting an http client span failed", exc_info=True)
            return NOOP_SPAN
        try:
            hosts = self.inject_hosts
            # A bare string is one host, not a substring search.
            if request.url.host in ((hosts,) if isinstance(hosts, str) else hosts):
                _tracer.inject(request.headers, span.context)
        except Exception:
            _log.debug("ozy: injecting the trace headers failed", exc_info=True)
        return span

    @staticmethod
    def _end(span: Any, response: Any) -> None:
        try:
            code = response.status_code
            span.set_tag("http.status_code", code)
            if code >= 500:
                span.set_error()
        except Exception:
            _log.debug("ozy: reading an http response failed", exc_info=True)

    def _wrap_async(self, original: Callable[..., Any]) -> Callable[..., Any]:
        @functools.wraps(original)
        async def send(client: Any, request: Any, *args: Any, **kwargs: Any) -> Any:
            if active_span() is None:
                return await original(client, request, *args, **kwargs)
            with self._begin(request) as span:
                response = await original(client, request, *args, **kwargs)
                self._end(span, response)
            return response

        return send

    def _wrap_sync(self, original: Callable[..., Any]) -> Callable[..., Any]:
        @functools.wraps(original)
        def send(client: Any, request: Any, *args: Any, **kwargs: Any) -> Any:
            if active_span() is None:
                return original(client, request, *args, **kwargs)
            with self._begin(request) as span:
                response = original(client, request, *args, **kwargs)
                self._end(span, response)
            return response

        return send

    def patch(self) -> None:
        """Wrap ``Client.send`` and ``AsyncClient.send``."""
        if self._patches.active or not self.is_available():
            return
        import httpx

        self._patches.wrap(httpx.AsyncClient, "send", self._wrap_async)
        self._patches.wrap(httpx.Client, "send", self._wrap_sync)

    def unpatch(self) -> None:
        """Restore the original methods."""
        self._patches.undo()


INTEGRATION = HttpxIntegration()
register_integration(INTEGRATION)
