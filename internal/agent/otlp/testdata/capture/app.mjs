// The scenario on the Node SDK, exporting JSON.
import { SpanKind, SpanStatusCode, context, trace } from "@opentelemetry/api";
import { SeverityNumber } from "@opentelemetry/api-logs";
import { OTLPLogExporter } from "@opentelemetry/exporter-logs-otlp-http";
import { OTLPTraceExporter } from "@opentelemetry/exporter-trace-otlp-http";
import { resourceFromAttributes } from "@opentelemetry/resources";
import { BatchLogRecordProcessor, LoggerProvider } from "@opentelemetry/sdk-logs";
import { BatchSpanProcessor, NodeTracerProvider } from "@opentelemetry/sdk-trace-node";

const resource = resourceFromAttributes({ "service.name": "node-shop", "service.version": "3.0.1", "deployment.environment.name": "dev" });
const tracing = new NodeTracerProvider({
  resource,
  spanProcessors: [new BatchSpanProcessor(new OTLPTraceExporter({ url: "http://capture:4318/node/v1/traces" }))],
});
tracing.register();
const tracer = trace.getTracer("shop");
const logs = new LoggerProvider({
  resource,
  processors: [new BatchLogRecordProcessor(new OTLPLogExporter({ url: "http://capture:4318/node/v1/logs" }))],
});
const log = logs.getLogger("shop.orders");

tracer.startActiveSpan("GET /items/:id", { kind: SpanKind.SERVER, attributes: { "http.method": "GET", "http.route": "/items/:id", "http.target": "/items/7?x=1", "http.status_code": 200 } }, (span) => {
  log.emit({ severityNumber: SeverityNumber.WARN, severityText: "WARN", body: "stock is low", attributes: { item: 7, ratio: 0.25, nested: { a: [1, "b"] } }, context: context.active() });
  tracer.startActiveSpan("redis-GET", { kind: SpanKind.CLIENT, attributes: { "db.system": "redis", "db.statement": "GET item:7" } }, (s) => s.end());
  tracer.startActiveSpan("render", (s) => s.end());
  span.end();
});
tracer.startActiveSpan("jobs process", { kind: SpanKind.CONSUMER, attributes: { "messaging.system": "bullmq", "messaging.destination.name": "jobs" } }, (span) => {
  span.recordException(new TypeError("bad payload"));
  span.setStatus({ code: SpanStatusCode.ERROR, message: "bad payload" });
  span.end();
});
await tracing.shutdown();
await (logs.shutdown?.() ?? logs.forceFlush());
