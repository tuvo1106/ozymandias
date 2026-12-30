// Package agent assembles the ozymandias agent: the per-host process that
// collects telemetry near where it is produced and forwards it to ozyd.
//
// Why an agent at all, instead of apps sending straight to the server? Three
// reasons:
//
//   - Aggregation at the edge: an app emits one statsd packet per event; the
//     agent turns thousands of them into one point per series per 10 seconds,
//     so the network and the server see a fraction of the volume.
//   - Things only a local process can see: host CPU and memory, other
//     containers' stats and stdout, log files on disk.
//   - Isolation: the app hands data to a local process over UDP or loopback and
//     moves on. Retries, buffering and a slow or dead server are the agent's
//     problem, never the app's.
//
// The subpackages are the agent's pipeline stages; this package wires them
// together and owns the agent's own HTTP listener: trace intake, GET /healthz
// and GET /debug/vars.
package agent
