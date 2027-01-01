# RolloutLab

A full-stack Go feature-flag rollout simulator for release engineering practice.
Compare two configurations against the same synthetic cohort, discover newly
enabled/removed IDs, inspect bucket and eligibility decisions, and download a
local JSON report, including exact sample impact and targeting coverage for each
region-and-tier intersection. The server never connects to a real feature-flag service,
stores request bodies, or collects analytics. Use synthetic IDs and values only.

## Run locally

Requires Go 1.24 or newer. The app uses only the standard library, with embedded
HTML, JavaScript and CSS.

```sh
go run .
```

Open http://127.0.0.1:8080, generate a synthetic cohort, compare 10% to 30%,
then test a targeting rule or cohort version change. The counts are exact for
the submitted sample, not an estimate guaranteed to describe a real population.

## How it works

A flag key and non-secret cohort version identify the stable bucketing namespace.
Rollout percentages use basis points (0–10000, representing 0–100% at 0.01%
precision). For each synthetic ID, the backend hashes four UTF-8 components:
algorithm version, flag key, cohort version, ID. Each component is prefixed
with its unsigned 32-bit big-endian byte length. The SHA-256 digest's first
64 bits, interpreted unsigned big-endian, are mapped to an integer bucket
by taking the high half of the 128-bit product of that number and 10000.
This is equivalent to floor(hash64 × 10000 / 2^64), without floating point.

Eligibility is the conjunction (AND) of zero, one, or two exact-match rules.
If eligible, a subject is enabled exactly when bucket < basisPoints, so 0
enables none and 10000 enables all eligible subjects. With fixed namespace and
eligibility, increasing percentage can add subjects but cannot remove them.
Changing the key or cohort version re-buckets; changing rules can alter
eligibility. Some subjects can land in the same bucket because there are only
10,000 buckets. RolloutLab does not claim hash compatibility with any actual
flag provider. It is a release planning exercise, not a production evaluator.

## API

POST /api/compare with application/json. All subjects must have unique synthetic
IDs beginning with demo-, lowercase letters/digits/hyphens. Allowed regions are
north, south, east, west, and tiers free, pro, enterprise. Names and cohort
versions are 1–32 lowercase letters/digits/hyphens starting with a letter.
Rules are optional and each attribute may appear at most once per configuration.

```sh
curl --fail-with-body http://127.0.0.1:8080/api/compare \
 -H 'Content-Type: application/json' \
 -d '{
  "before":{"flagKey":"checkout-ui","cohortVersion":"v1","basisPoints":1000},
  "after":{"flagKey":"checkout-ui","cohortVersion":"v1","basisPoints":3000,"rules":[{"attribute":"region","equals":"north"}]},
  "subjects":[{"id":"demo-0001","region":"north","tier":"free"},{"id":"demo-0002","region":"west","tier":"pro"}]
 }'
```

Response includes the algorithm version, both configs, whether bucketing is
unchanged, sample size, before/after eligible and enabled counts, disjoint
newly-enabled/removed/stayed-enabled/stayed-disabled counts, and per-subject
decisions (bucket, eligible/enabled booleans, reason and first failed rule if
ineligible). The `segments` array aggregates the same counts and sample size
for all 12 region/tier intersections, ordered north/south/east/west then
free/pro/enterprise. Segment totals reconcile to the overall summary. Empty
segments have zero observations; the dashboard displays a dash rather than
implying evidence about their population impact. Every segment also reports
`beforeTargeted` and `afterTargeted`, calculated from rules independent of
sample size and rollout percentage. The additive `targetingCoverage` object
counts targeted, observed targeted, and unobserved targeted intersections
for each configuration. A targeted intersection with zero subjects is an
explicit coverage gap; an excluded intersection is not. For example, a north
rule matches three intersections even at 0% rollout, and if the sample only
contains north/free, two of those intersections are unobserved. This is a
finite synthetic grid diagnostic, not population coverage, a confidence
interval, or a guarantee. Requests are limited to 128 KiB, 1,000 subjects and bounded nesting.
Duplicate JSON object keys (including case aliases), duplicate IDs, unknown
fields, invalid percentages or rules return an error. Each process admits at most
eight concurrent POST comparisons (including body reads); excess requests receive
503 with Retry-After: 1 instead of waiting in a server-side queue. HTTP/1
comparisons rejected before the upload is read (overload, wrong method or
media type, declared oversized bodies) close unread connections without
draining stalled bodies; accepted uploads keep their normal read timeout.
Chunked accepted uploads remain subject to the same 128 KiB limit. Static assets
and health checks do not consume comparison slots. SIGTERM or SIGINT stops accepting
connections and drains active requests for up to 20 seconds before force-closing.
GET /healthz returns process status only. No secrets, authentication or real external integration.

## Bucket distribution diagnostics

The additive `bucketDistribution` object reports ten ordered, half-open
ranges of width 1,000, covering buckets 0 through 9,999. Before and after
each include sampled, eligible and enabled subject counts. Every subject
counts exactly once on each side, even if two subjects share a bucket.
The counts reconcile to the sample and existing summary. `changedBucket`
counts subjects whose exact hash bucket changed, including moves within
the same range; a namespace change can still leave individual buckets
unchanged. Changing rules or rollout thresholds alone never changes buckets.

The dashboard displays the exact counts in a scrollable table and the report
download includes them. Empty ranges mean only that the submitted sample
has no subjects there. The ranges are descriptive, not a statistical
uniformity test, population estimate, or recommended rollout threshold.
The rollout decision still compares each individual bucket against the
exact basis-point limit, even if the limit falls inside a range.

## Build and deploy

```sh
go test -race ./...
go vet -race ./...
go build -o rolloutlab .
node --test web/*.test.cjs
docker build -t rolloutlab .
docker run --rm -p 127.0.0.1:8080:8080 rolloutlab
```

The stateless container binds to all interfaces (HOST=0.0.0.0), defaults
to port 8080, and runs as a non-root user. A host can set PORT; for local
development the default bare process host is loopback. No volume, database,
third-party credentials or paid dependency is required. If exposed publicly,
use HTTPS, standard ingress rate limits and resource controls. The local
admission limit bounds comparison work per process, not open connections or
traffic across replicas. The app is an educational simulator and must not receive real customer data. A sleeping/free
host may introduce cold-start latency; no latency or availability guarantees.

## Next steps (not implemented)

More targeting operators and segment changes, and versioned input/output
formats. No production feature flag control plane or persistent user history
is planned in the MVP.
