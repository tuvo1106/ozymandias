# Extending ozymandias

The places where ozymandias takes something new, each with a worked example. To connect an app, start
with [onboarding.md](onboarding.md): it needs none of this.

| You want to | Change |
|---|---|
| Collect from something new | [a check](#an-agent-check) (Go) |
| Read a new log format | [a log source](#a-log-source) (YAML) |
| Trace a library | [an SDK integration](#an-sdk-integration) (Python or Node, in your own code) |
| Send alerts somewhere | [a notifier](#a-notifier) (YAML; Go for a new kind) |
| Ship dashboards and monitors | [JSON files](#dashboards-and-monitors-as-code) |
| Draw something new | [a widget](#a-widget) (Go and TypeScript) |
| Store data elsewhere | [a store](#a-store) (Go) |

There are no plugins loaded at run time. A Go extension is compiled in, which means a fork or a pull
request. Everything in YAML or JSON, and the SDK integrations, needs neither.

## An agent check

A check is a function that turns settings into something with a `Collect` method. This one reports how many
files are in a directory. It is
[`checks_example_test.go`](../internal/agent/checks_example_test.go), which the test suite runs:

```go
func newDirSize(inst collector.Instance) (collector.Collector, error) {
	var cfg struct {
		Path string `yaml:"path"`
	}
	if err := inst.Decode(&cfg); err != nil { // refuses a misspelt setting
		return nil, err
	}
	if inst.Discovered { // from a container's labels, but the path would be the agent's
		return nil, errors.New(inst.Name + ": configure dir_size in agent.d, not with labels")
	}
	if cfg.Path == "" {
		return nil, errors.New(inst.Name + ": path is required")
	}
	return &dirSize{name: inst.Name, path: cfg.Path}, nil
}

func (d *dirSize) Name() string            { return d.name }
func (d *dirSize) Interval() time.Duration { return 0 } // the default

func (d *dirSize) Collect(_ context.Context, emit collector.Emit) error {
	entries, err := os.ReadDir(d.path)
	if err != nil {
		return err
	}
	emit(collector.Metric{Name: "dir.files", Kind: collector.Gauge, Value: float64(len(entries)), Tags: []string{"path:" + d.path}})
	return nil
}
```

1. Put it in `internal/agent/check/<name>/`.
2. Add a line to `DefaultChecks` in [`internal/agent/checks.go`](../internal/agent/checks.go).
3. Configure it. The path is the agent's own, so for the compose stack mount the directory into the agent:

```yaml
collectors:
  checks:
    dir_size:
      instances:
        - {name: spool, path: /var/spool/jobs}
```

A check that talks to its target over the network can be configured by the target container's labels as well, with no more code
(`ozy.check.<name>.<setting>`, with `%%host%%` for the address). This one reads the agent's own disk, so it refuses that: `inst.Discovered`
says that an instance came from labels.

A returned error is counted and logged, and the check runs again next time. Honour `ctx`: it carries the timeout. Send a counter
that only grows as a rate, with `collector.Rates`.

**Before you write one:** if the target has a Prometheus endpoint, the `openmetrics` check already reads it.

## A log source

A source says where lines come from and how to read them. A format of your own is a pattern with named groups:

```yaml
# deploy/agent.d/shop.yaml
logs:
  sources:
    - type: file
      path: /var/log/apps/shop/*.log
      service: shop
      source: plain
      grok:
        - pattern: '^(?P<timestamp>\S+) (?P<level>[A-Z]+) \[(?P<trace_id>[0-9a-f]{32})\] (?P<message>.*)$'
      redact:
        rules: [{pattern: 'customerRef=\S+'}]   # in the text
        keys: [customerRef]                     # in a field of that name
```

Redaction needs both lines: `keys` does not look inside a message, and `rules` is for text. Passwords, tokens and emails are
hidden without either.

`message`, `level`, `timestamp`, `trace_id` and `span_id` fill the log's own fields; other groups become attributes,
as numbers if the name ends in `_int` or `_float`. Every key is in the commented `logs:` section of
[`deploy/agent.yaml`](../deploy/agent.yaml). **A container's labels cannot do this.** They set only `ozy.logs.enabled`, `source`, `service`, `multiline_start` and `tags`. For a pattern or
redaction of its own, a container needs a source here too, with `type: docker` and `include_labels: ["com.docker.compose.service=shop"]` in
place of the path. Its labels, where it has any, win over that source.

## An SDK integration

An object with a name and a way to wrap and unwrap a library, built on the public tracer. It lives in your code and
has the same access as the built-in ones. The walkthroughs:
[Python](sdk/python.md#writing-your-own-integration), [Node](sdk/node.md#105-integrations).

For a single call, no integration is needed: `with ozy.tracer.trace("sqlite.query", resource=sql, type="db")`, as in
[`flask-app`](../examples/flask-app/app.py).

## A notifier

Anything with an HTTP API can be reached by the `webhook` type, with no code:

```yaml
# deploy/ozyd.yaml
notifiers:
  pager:
    type: webhook
    url_env: PAGER_URL                     # secrets come from the environment
    headers_env: {Authorization: PAGER_AUTH}
```

```yaml
# deploy/docker-compose.override.yml: ozyd sees only the variables compose passes on
services:
  ozyd:
    environment:
      PAGER_URL: ${PAGER_URL}       # the values go in deploy/.env, which is gitignored
      PAGER_AUTH: ${PAGER_AUTH}
```

Run `make up`: it rebuilds the image, which holds `ozyd.yaml`, and applies the override. `GET /api/v1/notifiers` says whether each notifier is
ready, and if not, why.

A monitor whose message has `@pager` then posts [this payload](operations.md#webhook-payload). If the receiver wants another
shape, put a small translator in between, or add a type:

1. Implement `Notify(ctx, Notification) error` in `internal/monitor/notify`. Wrap an error that a retry cannot fix in
   `notify.Permanent`; other errors are retried.
2. Add a `case` to `build` in [`build.go`](../internal/monitor/notify/build.go), and its settings and checks to
   `validateNotifiers` in [`internal/config/ozyd.go`](../internal/config/ozyd.go).

`Discord` in [`notify.go`](../internal/monitor/notify/notify.go) is a short one to copy.

## Dashboards and monitors as code

JSON files, read at startup and matched by `uid`. An app can keep its own in its own repo, here `shop`, next to `ozymandias`:

```yaml
# deploy/docker-compose.override.yml, applied by `make up`; paths start at deploy/
services:
  ozyd:
    volumes:
      - ../../shop/ozymandias/dashboards:/etc/ozy/shop-dashboards:ro
    environment:
      OZY_PROVISIONING_PATHS: /etc/ozy/dashboards,/etc/ozy/shop-dashboards
```

Monitors are the same with `OZY_PROVISIONING_MONITOR_PATHS`, in a directory of their own. A later directory wins, which is how to
replace a shipped dashboard. The format: [dashboards.md](dashboards.md); worked examples: [`deploy/dashboards/`](../deploy/dashboards),
[`deploy/monitors/`](../deploy/monitors). With `"template": true` a dashboard is offered
[once per service](dashboards.md#templates).

## A widget

The server checks definitions and the UI draws them, so a widget has two halves:

1. `internal/dashboard`: a `Type` in `dashboard.go`, and its rules in `validate.go`.
2. `web/src`: the same name in `lib/dashboard.ts`, a component taking `WidgetProps`, a line in `RENDERERS`
   (`pages/dashboards/DashboardGrid.tsx`), and one in `lib/dashboardEditor.ts` for the editor. TypeScript refuses to build while either
   table lacks the new type.

`toplist` is a small one to follow: search for it.

## A store

Metrics are kept behind an interface, `tsdb.MetricStore`, with two implementations: the real one and a naive one on SQLite that
tests compare it with. A third passes when it gives the same answers in those differential tests. The other stores are narrower: each
consumer declares the few methods it needs (`intake.LogStore`, `intake.SketchStore`), and `internal/server` connects them.
