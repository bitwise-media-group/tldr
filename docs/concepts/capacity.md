# Capacity & cost

What a tldr deployment of **1000 sites** serving **300 readers at once** needs, and what it costs in GCS or S3 calls.
Everything here comes from two things in the repository you can rerun: the serving benchmarks (`make bench`) and a cost
model that drives real server replicas with simulated readers (`make cost-profile`). Measure your own deployment with
the [metrics](observability.md#metrics).

## The short answer

- **Two replicas at the chart's defaults are plenty.** 300 active readers make about 15 requests a second. One replica
  sustains over 11,000 page requests a second against a bucket with 25 ms latency, and its CPU cost per page is in the
  tens of microseconds.
- **Bucket calls cost $21 a month in working hours at the defaults**, or $6 with `--pointer-ttl=5m`. Four fifths of the
  calls are the index refreshing every site's `site.json`.
- **Publishing costs more than serving.** 1000 sites publishing twice a working day is about $88 a month in uploads, one
  Class A call per file.
- **Egress is about $17–23 a month in working hours if readers come over the internet.** tldr gzips the index page (1.8
  MB of HTML at 1000 sites becomes 60 KiB) and the sites' HTML, CSS, JavaScript and search indexes, so readers transfer
  about a third of what the files take in the bucket.

## Benchmarks

`make bench` runs `internal/server/bench_test.go` against a generated bucket of 1000 zensical-shaped sites, through the
instrumented handler, with 300 concurrent clients. These figures are from a 10-core Apple M5. Expect a cloud vCPU to be
two to three times slower per core.

### Per route, bucket answering at once

`ns/op` is wall time over all cores; multiply by the core count for CPU per request. "Gzipped" is what a browser gets:
it accepts gzip, and the file is already compressed in the replica's memory. Compressing it the first time costs about 5
ms of CPU per MB.

| Route                        | ns/op     | B/op   | Class A | Class B | What it is                                            |
| ---------------------------- | --------- | ------ | ------- | ------- | ----------------------------------------------------- |
| page (`/<site>/a/b/`)        | 2,366     | 9.3 KB | 0       | 2       | attributes, then the object                           |
| page, gzipped                | 1,400     | 7.4 KB | 0       | 1       | attributes, then the gzipped copy from memory         |
| page, revalidated (304)      | 1,271     | 6.7 KB | 0       | 1       | attributes only                                       |
| fingerprinted asset          | 2,361     | 9.4 KB | 0       | 2       | as a page; browsers then keep it a year               |
| fingerprinted asset, gzipped | 1,505     | 7.5 KB | 0       | 1       | as a gzipped page                                     |
| `/<site>/a/b` → `a/b/`       | 2,489     | 12 KB  | 0       | 2       | a miss, then the directory's `index.html`             |
| missing page (site 404)      | 3,509     | 15 KB  | 0       | 3       | a miss, then the site's `404.html`                    |
| missing site                 | 45,132    | 240 KB | 0       | 0       | the nearest name, over 1000 sites (cached negatively) |
| `/_/sites.json`              | 79,292    | 530 KB | 0       | 0       | 1000 sites as JSON from the cache                     |
| `/_/sites/<s>/deploys.json`  | 1,829,659 | 1.2 MB | 1       | 0       | a list of the site's deploys, every time (uncached)   |
| index (`/`)                  | 2,367,301 | 12 MB  | 0       | 0       | 1000 rows of HTML from the cache                      |
| index, gzipped               | 2,488,911 | 13 MB  | 0       | 0       | the same, as a browser receives it: 60 KiB            |

The OpenTelemetry handler with no exporter configured adds about 0.45 µs and 33 allocations per request.

### Against a bucket with cloud latency

Each bucket call takes 25 ms here (`TLDR_BENCH_LATENCY`), a GCS or S3 call's time to first byte from a cluster in the
bucket's region. Set it to what `gocloud.dev/blob/latency` reports for yours.

| Benchmark                              | Result                                              |
| -------------------------------------- | --------------------------------------------------- |
| pages, 300 clients                     | 5,760 req/s per replica; p50 52 ms, p99 55 ms       |
| pages gzipped from memory, 300 clients | 11,480 req/s per replica; p50 26 ms, p99 30 ms      |
| revalidations (304), 300 clients       | 11,490 req/s per replica; p50 26 ms, p99 29 ms      |
| cold index, 10 / 100 / 1000 sites      | 54 ms / 134 ms / 920 ms                             |
| 300 readers ask for `/` as it expires  | 1 list and 1000 reads in total; 1.7 s for the burst |

Pages are bound by the bucket's latency, not by the CPU: two calls in sequence, or one when the gzipped copy is in
memory. One replica's 300 concurrent requests are hundreds of times the modelled load.

## The cost model

`make cost-profile` runs `internal/server/cost_test.go`: 300 readers browse a bucket of sites through two real server
replicas behind a round-robin balancer, in virtual time, for an hour after a ten-minute warm-up. Each reader:

- navigates every 30 s on average (exponentially distributed);
- goes back to the index 15% of the time and then opens another site, picked by popularity (Zipf, s = 1.1);
- hits a missing page 1% of the time;
- loads each page's stylesheet, script, image and search index through a browser cache that follows tldr's own
  `Cache-Control` and revalidates with `If-None-Match`;
- accepts gzip, as every browser does.

Every bucket call the replicas make is counted by billing class.

### One hour

| Scenario                        | Requests | Class A | Class B | Index rebuilds | Egress  |
| ------------------------------- | -------- | ------- | ------- | -------------- | ------- |
| 100 sites, `--pointer-ttl 30s`  | 51,887   | 228     | 73,522  | 228            | 0.75 GB |
| 100 sites, `--pointer-ttl 5m`   | 51,887   | 24      | 53,117  | 24             | 0.75 GB |
| 1000 sites, `--pointer-ttl 30s` | 53,459   | 230     | 288,507 | 230            | 1.1 GB  |
| 1000 sites, `--pointer-ttl 5m`  | 53,459   | 24      | 82,505  | 24             | 1.1 GB  |

At 1000 sites and the default TTL, an index visit costs 42 Class B calls on average: each replica rebuilds the index
once per TTL, reading all 1000 pointers, and that is 79% of every call made. A page costs 1.2: its attributes, and a
read only when its gzipped copy isn't in memory. Browser caches answer 85% of subresource loads, and fingerprinted
assets are fetched once per reader.

The modelled sites are small enough for every gzipped file to stay in `--gzip-cache`. Real sites at 1000 will not all
fit, and a file pushed out is read again (one more Class B call) when next asked for. The egress figures don't depend on
that: every text file goes gzipped either way.

### A month at 1000 sites

The model's month: **working hours** are 8 h × 22 days, and **24×7** has the same 300 readers around the clock, an upper
bound. Idle time costs nothing: caches refresh only when a request needs them. Other assumptions: 2 publishes per site
per working day of 400 files each, a daily cleanup, and 4 deploys × 25 MB stored per site (98 GB).

| Cloud | Hours         | `--pointer-ttl` | Serving | Publishing | Cleanup | Storage | **Bucket**  | Egress¹ |
| ----- | ------------- | --------------- | ------- | ---------- | ------- | ------- | ----------- | ------- |
| GCS   | working hours | 30s             | $20.51  | $88.44     | $0.32   | $1.95   | **$111.23** | $23     |
| GCS   | working hours | 5m              | $5.83   | $88.44     | $0.32   | $1.95   | **$96.54**  | $23     |
| GCS   | 24×7          | 30s             | $85.08  | $88.44     | $0.32   | $1.95   | **$175.80** | $97     |
| S3    | working hours | 30s             | $20.51  | $88.44     | $0.32   | $2.25   | **$111.52** | $17     |
| S3    | working hours | 5m              | $5.83   | $88.44     | $0.32   | $2.25   | **$96.84**  | $17     |
| S3    | 24×7          | 30s             | $85.08  | $88.44     | $0.32   | $2.25   | **$176.09** | $73     |

Prices are list prices in December 2026 for Standard storage in a single region (GCS us-central1, S3 us-east-1): Class A
(LIST, PUT) $0.005 and Class B (GET, HEAD) $0.0004 per 1,000 calls on both, with deletes free. Check the
[GCS](https://cloud.google.com/storage/pricing) and [S3](https://aws.amazon.com/s3/pricing/) pricing pages for your
region; storage in European regions costs a few percent more. Reading the bucket from a cluster in its own region
transfers data for free.

¹ Egress is the bytes served to readers at first-tier internet rates (GCP $0.12/GB, AWS $0.09/GB), gzipped where tldr
compresses them. The ratios are gzip's on a real zensical build: HTML 4.4×, CSS 5.6×, JavaScript 3.4× and the search
index 3.4×. Readers on a VPN, an interconnect or inside the VPC are billed differently or not at all. Load balancer
charges are not included.

### What moves the bill

- **`--pointer-ttl`** (`server.extraArgs`) is the serving cost's main dial: at `5m` the serving bill drops by two
  thirds, and a publish takes up to five minutes to appear rather than thirty seconds.
- **Publishing** scales with files × publishes. Skipping publishes for commits that don't touch the docs is the cheapest
  saving.
- **Egress**, if it applies, scales with what readers open. tldr already gzips every text file, and images and fonts are
  compressed already, so there is little left to save in transfer.

The model's assumptions are constants at the top of `internal/server/cost_test.go`: change them to model your
organisation and rerun `make cost-profile`.

## Sizing a replica

The chart's defaults (two replicas, 50m CPU and 64 Mi requested, 500m and 256 Mi limits) fit this load with room to
spare. Watch three things as it grows:

- **The index page is the heavy request.** Rendering 1000 rows takes about 25 ms of CPU and allocates 12 MB, and
  gzipping it adds 1.5 ms. A few a second is nothing, but hundreds at the same instant would press the memory limit.
  Raise `server.resources.limits.memory` before the index gets that busy.
- **`server.gzipCacheMiB`** (`--gzip-cache`, 32 MiB) holds gzipped site files. Beside it, compressing takes up to one 1
  MiB gzip writer per CPU; when all are busy, a file goes uncompressed rather than wait. A file in the cache costs one
  bucket call per request, not two. If `tldr.cache.lookups` with `kind="gzip"` keeps counting misses once the replica is
  warm, the popular files don't fit: raise it, and `server.resources.limits.memory` by as much.
- **`tldr.index.refresh.duration`** says how long readers wait when the index expires: about the bucket's latency × the
  site count ÷ 32, plus one list.
