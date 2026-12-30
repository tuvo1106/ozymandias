"""ozy: send metrics and traces from any Python app to an ozymandias agent.

Usage::

    import ozy
    from ozy import statsd, tracer

    ozy.init(service="shop", env="dev", version="1.2.0", integrations=["sqlalchemy", "httpx"])
    statsd.increment("checkout.completed", tags=["payment:card"])

    with tracer.trace("judge.run", resource="python", type="worker") as span:
        span.set_tag("problem.id", pid)

A background thread sends metrics over UDP and another sends traces over HTTP: the app never waits
on the network, and never sees an exception from this package.

Without ``OZY_AGENT_HOST`` (or ``init(agent_host=...)``) every call is a no-op, so instrumentation
can stay in code that runs where there is no agent.
"""

from __future__ import annotations

import contextlib
import logging
from collections.abc import Sequence
from typing import TYPE_CHECKING

from ._config import Config, resolve_config
from ._statsd import Stats, StatsdClient, Timed
from ._tracer import Span, Tracer, TracerStats
from ._tracing import Context, normalize_path

if TYPE_CHECKING:
    from .integrations import Integration

__version__ = "0.2.0"

__all__ = [
    "Config",
    "Context",
    "Span",
    "Stats",
    "StatsdClient",
    "Timed",
    "Tracer",
    "TracerStats",
    "__version__",
    "init",
    "normalize_path",
    "statsd",
    "tracer",
]

statsd: StatsdClient = StatsdClient()
"""The process-wide statsd client, disabled until :func:`init` enables it.

``init()`` reconfigures this same object, so references taken before it stay valid.
"""

tracer: Tracer = Tracer()
"""The process-wide tracer, disabled until :func:`init` enables it.

``init()`` reconfigures this same object, so references taken before it stay valid.
"""


def init(
    *,
    service: str | None = None,
    env: str | None = None,
    version: str | None = None,
    tags: Sequence[str] | None = None,
    agent_host: str | None = None,
    statsd_port: int | None = None,
    debug: bool | None = None,
    max_payload: int | None = None,
    flush_interval: float | None = None,
    trace_enabled: bool | None = None,
    trace_port: int | None = None,
    trace_sample_rate: float | None = None,
    integrations: Sequence[str | Integration] | None = None,
) -> None:
    """Configure the SDK from arguments layered over ``OZY_*`` environment variables.

    An argument left as ``None`` falls back to its variable, then to the default. Calling ``init()``
    again flushes and closes the previous configuration first. No socket or thread is made before
    the first metric or span, and buffered data is sent at interpreter exit.

    Never raises: a failure is logged to the ``ozy`` logger and leaves the SDK disabled.

    Args:
        service: Global ``service:`` tag. Env: ``OZY_SERVICE``.
        env: Global ``env:`` tag. Env: ``OZY_ENV``.
        version: Global ``version:`` tag. Env: ``OZY_VERSION``.
        tags: Extra tags on every metric. Env: ``OZY_TAGS`` (comma list).
        agent_host: Agent host; unset disables the SDK. Env:
            ``OZY_AGENT_HOST``. ``""`` disables even if the env var is set.
        statsd_port: Agent UDP port. Env: ``OZY_STATSD_PORT``. Default 8125.
        debug: Log send failures (warning) and payloads (debug) to the
            ``ozy`` logger. Env: ``OZY_DEBUG`` (``1``/``true``/``yes``/``on``).
        max_payload: Datagram size limit in bytes. Default 1432 (one MTU).
            Raise it only for loopback/jumbo-frame networks; the agent reads
            at most 8192.
        flush_interval: Seconds between background flushes. Default 0.1.
        trace_enabled: Record spans when an agent host is set. Env:
            ``OZY_TRACE_ENABLED``. Default true.
        trace_port: Agent TCP port for traces. Env: ``OZY_TRACE_PORT``. Default 8126.
        trace_sample_rate: Head-sampling rate in [0, 1] until the agent's
            ``rate_by_service`` overrides it. Env: ``OZY_TRACE_SAMPLE_RATE``. Default 1.
        integrations: Names (``"sqlalchemy"``, ``"redis"``, ``"httpx"``, ``"arq"``,
            ``"logging"``, ``"asgi"``) or :class:`~ozy.integrations.Integration`
            objects to patch, only when tracing is enabled. Each one whose library is
            missing is skipped.
    """
    try:
        config = resolve_config(
            service=service,
            env=env,
            version=version,
            tags=tags,
            agent_host=agent_host,
            statsd_port=statsd_port,
            debug=debug,
            max_payload=max_payload,
            flush_interval=flush_interval,
            trace_enabled=trace_enabled,
            trace_port=trace_port,
            trace_sample_rate=trace_sample_rate,
        )
        statsd.configure(config)
        tracer.configure(config)
        if integrations and config.traces_enabled:
            from .integrations import patch

            patch(integrations)
    except Exception:
        logging.getLogger("ozy").warning("ozy: init failed; SDK disabled", exc_info=True)
        with contextlib.suppress(Exception):
            statsd.configure(Config())
            tracer.configure(Config())
