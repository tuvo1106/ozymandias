# The scenario on the Ruby SDK.
require "opentelemetry/sdk"
require "opentelemetry/exporter/otlp"

ENV["OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"] = "http://capture:4318/ruby/v1/traces"
OpenTelemetry::SDK.configure do |c|
  c.service_name = "ruby-shop"
  c.service_version = "0.9.0"
  c.resource = OpenTelemetry::SDK::Resources::Resource.create("deployment.environment" => "dev")
end
tracer = OpenTelemetry.tracer_provider.tracer("shop")
http = { "http.method" => "POST", "http.route" => "/drinks", "http.target" => "/drinks?size=l", "http.status_code" => 302 }
tracer.in_span("POST /drinks", kind: :server, attributes: http) do
  db = { "db.system" => "postgresql", "db.name" => "shop", "db.statement" => "SELECT * FROM drinks WHERE id = ?" }
  tracer.in_span("SELECT shop", kind: :client, attributes: db) {}
  tracer.in_span("mail publish", kind: :producer, attributes: { "messaging.system" => "sidekiq", "messaging.destination" => "mail" }) {}
end
begin
  job = { "messaging.system" => "sidekiq", "messaging.sidekiq.job_class" => "MailJob", "messaging.message_id" => "8f1c", "messaging.destination" => "mail" }
  tracer.in_span("mail process", kind: :consumer, attributes: job) { raise ArgumentError, "no such drink" }
rescue ArgumentError
end
OpenTelemetry.tracer_provider.shutdown
