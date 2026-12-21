# Observability

tldr speaks [OpenTelemetry](https://opentelemetry.io): traces, metrics and logs, configured by the standard `OTEL_*`
environment, so it needs no flags of its own. Every subcommand reads it: `tldr serve` in the cluster, the cleanup job,
and `tldr publish` in CI.

## Turning it on

A signal is exported only when the environment asks for it. With nothing set, logs go to stderr as JSON and nothing else
is exported or even built.

| Variable                                         | Effect                                                                                                 |
| ------------------------------------------------ | ------------------------------------------------------------------------------------------------------ |
| `OTEL_EXPORTER_OTLP_ENDPOINT`                    | sends all three signals to this OTLP collector                                                         |
| `OTEL_EXPORTER_OTLP_<SIGNAL>_ENDPOINT`           | sends one signal (`TRACES`, `METRICS`, `LOGS`) there                                                   |
| `OTEL_EXPORTER_OTLP_PROTOCOL`                    | `http/protobuf` (port 4318) or `grpc` (4317)                                                           |
| `OTEL_TRACES_EXPORTER`, `OTEL_LOGS_EXPORTER`     | `otlp`, `console` or `none`                                                                            |
| `OTEL_METRICS_EXPORTER`                          | `otlp`, `console`, `prometheus` or `none`                                                              |
| `OTEL_EXPORTER_PROMETHEUS_HOST`, `…_PORT`        | where the `prometheus` exporter listens (`localhost:9464`)                                             |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`  | the resource; `service.name` defaults to `tldr`, and `tldr.command` is `serve`, `publish` or `cleanup` |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | sampling; the default keeps every trace                                                                |
| `OTEL_SDK_DISABLED=true`                         | turns everything off                                                                                   |

In the cluster, the chart writes these from `telemetry.*`. Point it at a collector:

```sh
helm upgrade tldr oci://ghcr.io/bitwise-media-group/tldr/charts/tldr --reuse-values \
  --set telemetry.otlpEndpoint=http://otel-collector.observability:4318 \
  --set-json 'telemetry.resourceAttributes={"deployment.environment.name":"prod"}'
```

The chart names the server `<fullname>` and the job `<fullname>-cleanup`, and adds `k8s.pod.name`, `k8s.namespace.name`
and `k8s.node.name` from the downward API. With `telemetry.prometheus.enabled`, the server's metrics are served for
scraping on a container port named `metrics` (9464) instead of pushed, while traces and logs still go to the collector.
Scrape it with a `PodMonitor` on that port. Anything else is an `OTEL_*` variable in `server.env` or `cleanup.env`. See
[Helm chart values](../reference/helm-values.md#telemetry).

A short-lived command flushes on exit, failure or not, for up to five seconds: a failed publish is the run most worth a
trace.

## Traces

- **One server span per request**, named for its route rather than its path, so traces group: `GET /`, `GET /{site}/*`,
  `GET /_/sites/{site}/deploys.json`, `GET /_/auth/callback`. Attributes add `http.route`, and once the path resolves,
  `tldr.site`, `tldr.deploy` and `tldr.object`. The probes (`/_/healthz`, `/_/readyz`) are measured but not traced, so
  the kubelet doesn't fill the trace store. An incoming W3C `traceparent` is honoured.
- **One child span per bucket call**, from the Go CDK: `gocloud.dev/blob.Attributes`, `.NewRangeReader`, `.ListPage`,
  `.NewWriter`, `.Delete`. A page is two of them, and a cold index is a list and a read per site.
- **The identity provider**: discovery and the code exchange are client spans under the sign-in request.
- **`publish`** is one span with `tldr.site`, `tldr.deploy`, `tldr.publish.files` and `tldr.publish.bytes`, over its
  uploads. **`cleanup`** is one span, a `cleanup site` span per site, and `tldr.cleanup.deletions` on each.

## Metrics

| Metric                                           | Type      | What it says                                                                                                                                      |
| ------------------------------------------------ | --------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| `http.server.request.duration`                   | histogram | latency by `http.route`, method and status; its count is requests                                                                                 |
| `gocloud.dev/blob/latency`                       | histogram | bucket call latency (ms) by `gocdk_method` and `gocdk_status`; its count is the calls billed                                                      |
| `gocloud.dev/blob/bytes_read`, `…/bytes_written` | counter   | bytes moved to and from the bucket                                                                                                                |
| `tldr.cache.lookups`                             | counter   | cache lookups by `kind` (`pointer`, `index`, `gzip`) and `result` (`hit`, `miss`; for `gzip` also `busy`: sent uncompressed, every writer in use) |
| `tldr.index.refresh.duration`                    | histogram | how long an index rebuild takes, by `outcome`                                                                                                     |
| `tldr.sites`                                     | gauge     | sites in the last index                                                                                                                           |
| `tldr.auth.sign_ins`                             | counter   | sign-in callbacks by `result`: `ok`, `denied` (outside every allowed group) or `failed`                                                           |
| `go.memory.*`, `go.goroutine.count`, …           | various   | the Go runtime                                                                                                                                    |

The latency histogram's count is every bucket call, and the calls map onto the bucket's billing classes. On both GCS and
S3, `ListPage` and `NewWriter` are Class A (LIST and PUT), `Attributes` and `NewRangeReader` are Class B (HEAD and GET),
and `Delete` is free. So the bucket's operations cost, in dollars per hour (PromQL, with the Prometheus exporter's
names):

```promql
3600 * (
    0.005 / 1000 * sum(rate(
      gocloud_dev_blob_latency_milliseconds_count{gocdk_method=~".*(ListPage|NewWriter|Copy)"}[1h]))
  + 0.0004 / 1000 * sum(rate(
      gocloud_dev_blob_latency_milliseconds_count{gocdk_method=~".*(Attributes|NewRangeReader)"}[1h]))
)
```

tldr lists through the paged `ListPage` call on purpose: the Go CDK measures it but not its `List` iterator, so a list
made that way would be billed without being counted. The Go CDK's own metric views are left out too: their
`completed_calls` adds up milliseconds rather than counting calls.

[Capacity & cost](capacity.md) is what to expect from these numbers.

## Logs

Logs are JSON on stderr at `--log-level`, with typed attributes (the code is linted to never log loose key-value pairs).
A line logged during a request or a job carries `trace_id` and `span_id`, so it leads to its trace. With the logs signal
on, the same records go to the collector as OTel log records, at the same level.

| Event                                     | Level | Attributes                                                        |
| ----------------------------------------- | ----- | ----------------------------------------------------------------- |
| `serving`                                 | info  | `addr`, `version`, `auth` (the `--auth` mode)                     |
| `serving WITHOUT sign-in (--auth=none)…`  | warn  | none: anyone who can reach the listener reads every site          |
| `signed in` / `sign-in denied by group`   | info  | `sub`, `email`                                                    |
| `sign-in failed`                          | warn  | `reason`, `err`                                                   |
| `bucket error`                            | error | `path`, `err`: the bucket failed a request (the reader saw a 502) |
| `bucket not accessible`                   | warn  | `err`: `/_/readyz` failed                                         |
| `oidc discovery failed`                   | error | `err`                                                             |
| `pruned deploy`                           | info  | `site`, `deploy`, `reason`, `objects`, `dry_run`                  |
| `skipping site with unreadable site.json` | warn  | `site`, `err`                                                     |
