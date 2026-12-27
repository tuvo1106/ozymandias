"""The scenario on the Python SDK. Also dumps the OTLP schema the exporter was built from."""
import logging

from google.protobuf.descriptor_pb2 import FileDescriptorSet
from opentelemetry._logs import set_logger_provider
from opentelemetry.exporter.otlp.proto.http._log_exporter import OTLPLogExporter
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.proto.collector.logs.v1 import logs_service_pb2
from opentelemetry.proto.collector.metrics.v1 import metrics_service_pb2
from opentelemetry.proto.collector.trace.v1 import trace_service_pb2
from opentelemetry.sdk._logs import LoggerProvider, LoggingHandler
from opentelemetry.sdk._logs.export import BatchLogRecordProcessor
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor
from opentelemetry.trace import SpanKind

schema, seen = FileDescriptorSet(), set()


def add(fd):
    if fd.name in seen:
        return
    seen.add(fd.name)
    for dep in fd.dependencies:
        add(dep)
    fd.CopyToProto(schema.file.add())


add(trace_service_pb2.DESCRIPTOR)
add(logs_service_pb2.DESCRIPTOR)
add(metrics_service_pb2.DESCRIPTOR)
with open("/out/otlp.binpb", "wb") as f:
    f.write(schema.SerializeToString())

resource = Resource.create({"service.name": "py-shop", "service.version": "1.2.0", "deployment.environment": "dev"})
tracing = TracerProvider(resource=resource)
tracing.add_span_processor(BatchSpanProcessor(OTLPSpanExporter("http://capture:4318/python/v1/traces")))
tracer = tracing.get_tracer("shop")
logs = LoggerProvider(resource=resource)
set_logger_provider(logs)
logs.add_log_record_processor(BatchLogRecordProcessor(OTLPLogExporter("http://capture:4318/python/v1/logs")))
log = logging.getLogger("shop.orders")
log.setLevel(logging.DEBUG)
log.addHandler(LoggingHandler(logger_provider=logs))

server = {"http.request.method": "POST", "http.route": "/orders", "url.path": "/orders", "http.response.status_code": 201}
with tracer.start_as_current_span("POST /orders", kind=SpanKind.SERVER, attributes=server):
    log.info("order placed", extra={"order_id": 42, "total": 12.5})
    db = {"db.system.name": "postgresql", "db.namespace": "shop", "db.query.text": "INSERT INTO orders (item) VALUES (?)"}
    with tracer.start_as_current_span("INSERT orders", kind=SpanKind.CLIENT, attributes=db):
        pass
    http = {"http.request.method": "GET", "url.full": "http://stock/items/7?token=abc", "http.response.status_code": 200}
    with tracer.start_as_current_span("GET", kind=SpanKind.CLIENT, attributes=http):
        pass
    queue = {"messaging.system": "celery", "messaging.destination.name": "mail", "retry": True, "tags": ["a", "b"]}
    with tracer.start_as_current_span("send mail", kind=SpanKind.PRODUCER, attributes=queue):
        pass
try:
    with tracer.start_as_current_span("process mail", kind=SpanKind.CONSUMER, attributes={"messaging.system": "celery"}):
        raise ValueError("mailbox is full")
except ValueError:
    log.exception("job failed")
tracing.shutdown()
logs.shutdown()
