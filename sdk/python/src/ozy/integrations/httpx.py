"""httpx: one ``http.client`` span per outgoing request, with the trace headers injected.

* The resource is ``"<METHOD> <host>"``: paths carry ids.
* ``http.url`` has no query string and no credentials, either of which can hold secrets.
* Headers go to **no** host by default: a trace id and a sampling decision are not for third
  parties. ``INTEGRATION.inject_hosts = {"payments.internal"}`` names the services that join. A
  redirect to any other host loses them.
* Only inside a trace, like every client integration.
"""

from __future__ import annotations

import functools
import logging
from collections.abc import Callable, Iterable
from typing import Any

from .. import tracer as _tracer
from .._tracer import NOOP_SPAN
from .._tracing import PROPAGATION_HEADERS
from . import register_integration
from ._patching import PatchSet, active_span

_log = logging.getLogger("ozy")

_INJECTED = "ozy.injected"  # the trace headers are ours, not the app's


def _safe_url(request: Any) -> str:
    url = request.url
    host = url.host
    port = f":{url.port}" if url.port else ""
    return f"{url.scheme}://{host}{port}{url.path}"


class HttpxIntegration:
    """Trace ``httpx.Client`` and ``httpx.AsyncClient`` requests.

    Attributes:
        inject_hosts: Hostnames to inject the propagation headers for; none by default.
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

    def _allows(self, host: str) -> bool:
        hosts = self.inject_hosts
        # A bare string is one host, not a substring search.
        return host in ((hosts,) if isinstance(hosts, str) else hosts)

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
            if self._allows(request.url.host):
                _tracer.inject(request.headers, span.context)
                # httpx hands the extensions on to a redirect.
                request.extensions = {**request.extensions, _INJECTED: True}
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

    def _wrap_redirect(self, original: Callable[..., Any]) -> Callable[..., Any]:
        @functools.wraps(original)
        def redirect_headers(client: Any, request: Any, url: Any, method: str) -> Any:
            # httpx copies a request's headers to wherever it is redirected.
            headers = original(client, request, url, method)
            try:
                if request.extensions.get(_INJECTED) and not self._allows(url.host):
                    for name in PROPAGATION_HEADERS:
                        headers.pop(name, None)
            except Exception:
                _log.debug("ozy: removing the trace headers failed", exc_info=True)
            return headers

        return redirect_headers

    def patch(self) -> None:
        """Wrap ``send`` on both clients, and what builds the headers of a redirect."""
        if self._patches.active or not self.is_available():
            return
        import httpx

        self._patches.wrap(httpx.AsyncClient, "send", self._wrap_async)
        self._patches.wrap(httpx.Client, "send", self._wrap_sync)
        for client in (httpx.AsyncClient, httpx.Client):
            if hasattr(client, "_redirect_headers"):  # private: a later httpx may not have it
                self._patches.wrap(client, "_redirect_headers", self._wrap_redirect)

    def unpatch(self) -> None:
        """Restore the original methods."""
        self._patches.undo()


INTEGRATION = HttpxIntegration()
register_integration(INTEGRATION)
