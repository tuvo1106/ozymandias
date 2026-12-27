"""Metrics from the Python SDK, as protobuf: one export of cumulative totals."""
import os

from opentelemetry.exporter.otlp.proto.http.metric_exporter import OTLPMetricExporter
from opentelemetry.metrics import Observation
from opentelemetry.sdk.metrics import MeterProvider
from opentelemetry.sdk.metrics.export import PeriodicExportingMetricReader
from opentelemetry.sdk.resources import Resource

base = os.environ.get("OTLP_BASE", "http://capture:4318/python/v1/")
provider = MeterProvider(
    resource=Resource.create({"service.name": "py-shop", "service.version": "1.2.0", "deployment.environment": "dev"}),
    metric_readers=[PeriodicExportingMetricReader(OTLPMetricExporter(base + "metrics"), export_interval_millis=3_600_000)],
)
meter = provider.get_meter("shop", "0.1", attributes={"team": "orders"})
meter.create_observable_gauge("shop.temperature", [lambda _: [Observation(21.5, {"room": "cellar"})]])
orders = meter.create_counter("shop.orders")
queue = meter.create_up_down_counter("shop.queue.depth")
latency = meter.create_histogram("http.server.request.duration", unit="s", explicit_bucket_boundaries_advisory=[0.005, 0.01, 0.05, 0.1, 0.5, 1])


def work():
    orders.add(3, {"kind": "book"})
    orders.add(1, {"kind": "pen"})
    queue.add(5)
    queue.add(-2)
    for seconds in (0.004, 0.02, 0.03, 0.2, 2):
        latency.record(seconds, {"http.request.method": "GET", "http.route": "/items/{id}", "http.response.status_code": 200})


work()
provider.force_flush()
if os.environ.get("OTLP_BASE"):
    work()
provider.shutdown()  # exports again
