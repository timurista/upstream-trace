<p align="center"><img src="docs/images/banner.png" alt="upstream-trace: who called this service, by which paths, and where did the failures start?" width="100%"></p>

# upstream-trace

A command-line tool that answers two questions from span logs or trace exports:

- How did requests reach this service? Which services called it, and by which paths?
- When those requests failed, where did the failure start?

It reads newline-delimited JSON span logs, Jaeger JSON exports, and Zipkin v2 JSON. It has no dependencies beyond the Go standard library.

<p align="center"><img src="docs/images/call-graph.png" alt="Upstream callers and downstream dependencies of checkout, with edge width proportional to request count and erroring edges in red" width="100%"></p>

## Why this repository exists

In 2019 I worked as a contract engineer at Facebook (now Meta). While I was there, I wrote a command-line tool for upstream service tracing that was widely adopted across my team. That tool was internal, and its code stays with Meta.

This repository is an independent, clean-room reimplementation of the idea, written in 2026. I built it from public concepts only: Google's Dapper paper, Zipkin, Jaeger, and OpenTelemetry. It contains no Meta code, internal system names, schemas, or other non-public details, and it doesn't try to reproduce how the original worked inside Meta. Instead of any company's internal logging system, it reads open trace formats.

## Install

```
go install github.com/timurista/upstream-trace/cmd/upstream-trace@latest
```

To build from a clone instead, run `make build`. The binary lands in `bin/`.

## Quick start

The `examples/` folder holds a synthetic checkout system: `web` and `mobile-api` call `api-gateway`, which calls `checkout`, and a nightly job calls `checkout` directly. Some payments time out in `fraud-check`, and some orders fail on out-of-stock errors in `inventory`.

<p align="center"><img src="docs/images/terminal-paths.png" alt="Terminal output of upstream-trace paths and blame for checkout" width="85%"></p>

See every path that leads into `checkout`:

```
$ upstream-trace paths --service checkout examples/checkout-spans.ndjson
Upstream paths into checkout (62 requests, 4 distinct paths)

COUNT  SHARE  ERR  P50   P95    PATH
38     61%    11   80ms  880ms  web → api-gateway → checkout
15     24%    2    78ms  843ms  mobile-api → api-gateway → checkout
7      11%    0    82ms  91ms   nightly-reconciler → checkout
2      3%     0    50ms  50ms   (unknown) → checkout
```

`(unknown)` marks requests whose earlier hops are missing from the data, for example because a parent span was sampled out.

See the same callers as a tree:

```
$ upstream-trace callers --service checkout examples/checkout-spans.ndjson
Upstream callers of checkout (each level is who called the level above)

checkout  62 req, 13 err (21%), p50 79ms, p95 849ms
├── api-gateway  53 req, 13 err (25%), p50 80ms, p95 867ms
│   ├── web  38 req, 11 err (29%), p50 80ms, p95 880ms
│   └── mobile-api  15 req, 2 err (13%), p50 78ms, p95 843ms
├── nightly-reconciler  7 req, p50 82ms, p95 91ms
└── (unknown)  2 req, p50 50ms, p95 50ms
```

Find where the failed requests started failing:

```
$ upstream-trace blame --service checkout examples/checkout-spans.ndjson
Where failed requests into checkout started failing (13 failed requests)

COUNT  SHARE  ORIGIN             EXAMPLE TRACE
7      54%    inventory Reserve  t0008
6      46%    fraud-check Score  t0017
```

Open one of the example traces. Drawn as a timeline, trace t0017 shows `fraud-check Score` taking 800 ms of the 847 ms request and failing first; every error above it is that failure moving upstream:

<p align="center"><img src="docs/images/trace-waterfall.png" alt="Span timeline of trace t0017 with fraud-check Score marked as the failure origin" width="100%"></p>

The same trace as a text tree:

```
$ upstream-trace tree --trace t0017 examples/checkout-spans.ndjson
Trace t0017 (9 spans)

web POST /checkout  +0 847ms  ERROR
└── api-gateway route /checkout  +500µs 846ms  ERROR
    └── checkout PlaceOrder  +1ms 845ms  ERROR
        ├── checkout validate_cart  +1.2ms 3ms
        │   └── cart GetCart  +1.5ms 3ms
        ├── pricing Quote  +5ms 6ms
        ├── inventory Reserve  +20ms 7ms
        └── payments Charge  +35ms 834ms  ERROR
            └── fraud-check Score  +36ms 800ms  ERROR
```

## Commands

| Command | What it shows |
| --- | --- |
| `services` | Every service, with trace, request, error, and span counts. |
| `paths --service NAME` | Each distinct upstream path into the service, ranked by request count, with errors and p50/p95 latency. |
| `callers --service NAME` | The upstream caller tree: direct callers, their callers, and so on. |
| `deps --service NAME` | The downstream dependency tree: what the service calls, and what those call. |
| `blame --service NAME` | For failed requests into the service, the operation where each failure started. |
| `tree --trace ID` | One trace as an indented span tree, with start offsets, durations, and errors. |

Flags:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--service` | | Service to trace. |
| `--trace` | | Trace ID for `tree`. |
| `--depth` | `0` | Levels to show in `callers` and `deps`. `0` shows all levels. |
| `--top` | `20` | Rows to show in `paths`. `0` shows all rows. |
| `--format` | `auto` | Input format: `auto`, `ndjson`, `jaeger`, or `zipkin`. |
| `--json` | off | Print JSON instead of text. Durations are in milliseconds. |
| `--dot` | off | Print a Graphviz graph for `callers` or `deps`. |

The tool reads every file you name, or stdin when you name none or pass `-`. To render a graph, pipe the DOT output to Graphviz:

```
upstream-trace callers --service checkout --dot examples/checkout-spans.ndjson | dot -Tsvg > callers.svg
```

## Input formats

The tool detects the format from the input's shape. A JSON array is Zipkin v2, a single object with a `data` array is a Jaeger export, and anything else is read as one JSON record per line.

### Newline-delimited JSON

Write one span per line. Blank lines and lines that start with `#` are skipped.

```json
{"trace_id": "t1", "span_id": "a", "service": "web", "operation": "POST /checkout", "start": "2026-01-15T09:00:00Z", "duration_ms": 58}
{"trace_id": "t1", "span_id": "b", "parent_id": "a", "service": "api-gateway", "operation": "route", "start": "2026-01-15T09:00:00.0005Z", "duration_ms": 57, "error": true}
```

| Field | Required | Also accepted as | Notes |
| --- | --- | --- | --- |
| `trace_id` | Yes | `traceId` | |
| `span_id` | Yes | `spanId` | |
| `parent_id` | No | `parent_span_id`, `parentId` | Leave it out for a root span. |
| `service` | No | | Missing values show as `(unknown)`. |
| `operation` | No | `name` | |
| `start` | No | `timestamp` | An RFC 3339 string, or a number of microseconds since the epoch. |
| `duration_ms` | No | `duration_us`, `duration` | `duration` takes a Go duration string such as `"12ms"`, or a number of milliseconds. |
| `error` | No | `status: "error"` | `true`, or a string such as `"true"`. |

### Jaeger

Use the JSON that the Jaeger UI downloads, or the response of the Jaeger query API's `/api/traces` endpoint. The tool reads the service name from each span's process, the parent from its `CHILD_OF` reference, and errors from the `error` tag or an `otel.status_code` of `ERROR`.

### Zipkin v2

Use a JSON array of Zipkin v2 spans. The tool reads the service from `localEndpoint.serviceName` and treats any `error` tag as a failure.

## What "upstream" means here

This tool follows the request: a service's upstream is whatever called it, all the way back to the request's entry point, and its downstream is whatever it calls. Envoy and some other proxies use the words the other way around, calling the services that a proxy sends traffic to its "upstreams."

## Regenerating the images

The images in `docs/images/` come from real output of the tool on `examples/checkout-spans.ndjson`. To rebuild them after changing the tool or the example data, run `make build && node docs/images/make-images.mjs`. This needs Node 18 or later and Google Chrome. The logo was generated once with an image model and is not rebuilt by the script.

## How it works

- **Spans become traces.** The tool groups spans by trace ID and links each span to its parent. A span whose parent isn't in the data becomes a root, and its path starts with `(unknown)`.
- **Requests count once per service.** An entry span is a span whose parent belongs to another service, or that has no parent. The tool counts each request at its entry span, so nested spans inside one service don't inflate the numbers.
- **Paths collapse repeated hops.** Several spans in a row from the same service count as one hop in a path.
- **Blame follows the failure down.** For each failed entry span, the tool follows the earliest failed child, then that child's earliest failed child, until it reaches a failed span with no failed children. That span is where the failure started.
- **Percentiles use nearest rank** over the durations of the spans in each group.

## Related tools

This tool is small on purpose: it answers a few questions from files you already have. If you need more, look at these:

- [Jaeger](https://www.jaegertracing.io/) and [Zipkin](https://zipkin.io/) store and search traces, and both draw service dependency graphs in their UIs.
- [jtree](https://github.com/tomarrell/jtree) prints a Jaeger trace as a tree in your terminal.
- Facebook described its own tracing system, Canopy, in a 2017 [SOSP paper](https://cs.brown.edu/~jcmace/papers/kaldor2017canopy.pdf). Canopy isn't open source, and this tool isn't based on it.

## Development

You need Go 1.22 or later.

```
make test   # go vet, then go test with the race detector
make build  # builds bin/upstream-trace
```

## License

MIT. See [LICENSE](LICENSE).
