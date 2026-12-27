# Captured exports

`../golden/` holds request bodies that real OpenTelemetry SDKs sent, unedited. `./run.sh` recreates
them in throwaway containers (Docker needed); every id and time changes, so commit all of them or none.

| File | From |
|---|---|
| `python-traces.pb`, `python-logs.pb`, `python-metrics.pb` | Python SDK, HTTP/protobuf |
| `ruby-traces.pb` | Ruby SDK, HTTP/protobuf (the only encoding it has) |
| `node-traces.json`, `node-logs.json`, `node-metrics.json` | Node SDK, HTTP/JSON |
| `otlp.binpb` | Not a body: the official OTLP schema as a `FileDescriptorSet`, the test oracle's source of field numbers |

Each program does the same work: a server request that queries a database, calls another service and
enqueues a job, then a job that fails with an exception. All the data is made up.
