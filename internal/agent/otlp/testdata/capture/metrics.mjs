// Metrics from the Node SDK, as JSON: two exports of cumulative totals.
import { metrics } from "@opentelemetry/api";
import { OTLPMetricExporter } from "@opentelemetry/exporter-metrics-otlp-http";
import { resourceFromAttributes } from "@opentelemetry/resources";
import { MeterProvider, PeriodicExportingMetricReader } from "@opentelemetry/sdk-metrics";

const base = process.env.OTLP_BASE ?? "http://capture:4318/node/v1/";
const reader = (path) => new PeriodicExportingMetricReader({ exporter: new OTLPMetricExporter({ url: base + path }), exportIntervalMillis: 3_600_000 });
const first = reader("metrics");
const provider = new MeterProvider({
  resource: resourceFromAttributes({ "service.name": "node-shop", "service.version": "3.0.1", "deployment.environment.name": "dev" }),
  readers: [first],
});
metrics.setGlobalMeterProvider(provider);
const meter = metrics.getMeter("shop");
const orders = meter.createCounter("shop.orders");
const queue = meter.createUpDownCounter("shop.queue.depth");
const latency = meter.createHistogram("http.server.request.duration", { unit: "s", advice: { explicitBucketBoundaries: [0.005, 0.01, 0.05, 0.1, 0.5, 1] } });
meter.createObservableGauge("shop.temperature").addCallback((r) => r.observe(21.5, { room: "cellar" }));

const work = () => {
  orders.add(3, { kind: "book" });
  orders.add(1, { kind: "pen" });
  queue.add(5);
  queue.add(-2);
  for (const s of [0.004, 0.02, 0.03, 0.2, 2]) latency.record(s, { "http.request.method": "GET", "http.route": "/items/:id", "http.response.status_code": 200 });
};
work();
await provider.forceFlush();
if (process.env.OTLP_BASE) {
  await new Promise((r) => setTimeout(r, 1500));
  work();
  await provider.forceFlush();
}
await provider.shutdown().catch(() => {});
